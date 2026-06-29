//go:build darwin

// Package avf implements the VM backend for macOS using Apple
// Virtualization.framework (AVF).
//
// The design mirrors the Windows HCS backend: a single Linux guest VM booted
// with a direct kernel (vmlinuz + initramfs + rootfs), virtio-vsock for the
// host<->guest control/data channels, and the self-hosted 9P2000.L server on
// vsock port 1002 for file sharing (see docs/design.md §AVF). No AVF-specific
// file-share device is needed.
//
// Boot files live in BootDir, mirroring the HCS layout but using raw disk
// images instead of VHDX:
//
//	vmlinuz          - uncompressed Linux kernel image
//	initramfs        - initial ramdisk
//	rootfs.img       - base root filesystem (raw, kept read-only)
//	as-guestpack.img - optional read-only guestpack with as-guestd
//
// Each VM gets a private copy-on-write-ish overlay of rootfs.img so the base
// image stays pristine across runs, matching the HCS differencing-disk flow.
//
// VM lifecycle (Start/Stop/Destroy/VSockListen) is driven through
// Virtualization.framework, which is a cgo + Objective-C bridge. That native
// bridge (avf_bridge.m) must be built and exercised on macOS with the
// com.apple.security.virtualization entitlement; it cannot be compiled in a
// Linux CI environment. The Go surface below is complete and does all the
// platform-independent preparation (boot-file resolution, overlay creation,
// config assembly, lifecycle bookkeeping) so the remaining work is confined to
// the native VZVirtualMachine calls.
package avf

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"

	vmapi "github.com/anthropics/agent-sandbox/as-hostd/vm"
)

var _ vmapi.VM = (*avfVM)(nil)

// Backend creates AVF-backed VMs. BootDir holds the kernel, initramfs and
// disk images used for direct kernel boot.
type Backend struct {
	BootDir string
}

// New returns an AVF backend rooted at bootDir.
func New(bootDir string) *Backend {
	return &Backend{BootDir: bootDir}
}

// Available reports whether this host can run AVF VMs. Virtualization.framework
// is present on macOS 11+; whether a VM can actually start additionally depends
// on the process carrying the com.apple.security.virtualization entitlement,
// which is verified at Start time.
func (b *Backend) Available() bool {
	return nativeSupported()
}

// Create assembles the VM configuration and per-VM rootfs overlay. It performs
// all platform-independent setup; the VM is not started until Start.
func (b *Backend) Create(cfg vmapi.Config) (vmapi.VM, error) {
	id := fmt.Sprintf("sandbox-%d", nextID())

	kernelPath, err := filepath.Abs(filepath.Join(b.BootDir, "vmlinuz"))
	if err != nil {
		return nil, fmt.Errorf("resolve kernel path: %w", err)
	}
	initrdPath, err := filepath.Abs(filepath.Join(b.BootDir, "initramfs"))
	if err != nil {
		return nil, fmt.Errorf("resolve initramfs path: %w", err)
	}
	rootfsPath, err := filepath.Abs(filepath.Join(b.BootDir, "rootfs.img"))
	if err != nil {
		return nil, fmt.Errorf("resolve rootfs path: %w", err)
	}
	guestpackPath, err := filepath.Abs(filepath.Join(b.BootDir, "as-guestpack.img"))
	if err != nil {
		return nil, fmt.Errorf("resolve guestpack path: %w", err)
	}

	for _, p := range []string{kernelPath, initrdPath, rootfsPath} {
		if _, err := os.Stat(p); err != nil {
			return nil, fmt.Errorf("boot file missing: %w", err)
		}
	}

	// Per-VM overlay of the base rootfs so the base image stays read-only,
	// matching the HCS differencing-disk behaviour. AVF has no native
	// differencing-disk support, so we copy the base image to a scratch file.
	overlay := filepath.Join(os.TempDir(), fmt.Sprintf("%s-rootfs.img", id))
	if err := copyFile(rootfsPath, overlay); err != nil {
		return nil, fmt.Errorf("create rootfs overlay: %w", err)
	}

	// as-guestpack is optional: attached read-only when present so the guest
	// bootstrap can mount it and exec as-guestd from it.
	hasGuestpack := false
	if _, err := os.Stat(guestpackPath); err == nil {
		hasGuestpack = true
	}

	// Standard vsock ports: 1000 control, 1001 data, plus any caller ports.
	vsockPorts := map[uint32]bool{1000: true, 1001: true}
	for _, p := range cfg.VSockPorts {
		vsockPorts[p] = true
	}

	v := &avfVM{
		id:           id,
		cfg:          cfg,
		state:        vmapi.StateStopped,
		shares:       make(map[string]string),
		kernelPath:   kernelPath,
		initrdPath:   initrdPath,
		rootfsPath:   overlay,
		cmdLine:      kernelCmdLine,
		shareDevices: nil,
	}
	if hasGuestpack {
		v.guestpackPath = guestpackPath
	}
	return v, nil
}

// kernelCmdLine mirrors the HCS direct-kernel boot args. The root device is the
// first virtio-blk disk; AVF surfaces virtio-blk devices as /dev/vda.
const kernelCmdLine = "console=hvc0 root=/dev/vda rootfstype=ext4 rootdelay=5 rw init=/sbin/init quiet panic=-1"

type avfVM struct {
	mu    sync.Mutex
	id    string
	cfg   vmapi.Config
	state vmapi.State

	kernelPath    string
	initrdPath    string
	rootfsPath    string // per-VM overlay
	guestpackPath string // empty when absent
	cmdLine       string

	shares       map[string]string
	shareDevices []string

	// handle refers to the underlying VZVirtualMachine managed by the native
	// bridge. It is opaque to Go.
	handle nativeHandle
}

func (v *avfVM) ID() string { return v.id }

func (v *avfVM) Start() error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if v.state == vmapi.StateRunning {
		return nil
	}
	v.state = vmapi.StateStarting

	h, err := nativeStart(nativeConfig{
		KernelPath:    v.kernelPath,
		InitrdPath:    v.initrdPath,
		RootfsPath:    v.rootfsPath,
		GuestpackPath: v.guestpackPath,
		CmdLine:       v.cmdLine,
		VCPUs:         v.cfg.VCPUs,
		MemoryMB:      v.cfg.MemoryMB,
	})
	if err != nil {
		v.state = vmapi.StateStopped
		return fmt.Errorf("start AVF vm: %w", err)
	}
	v.handle = h
	v.state = vmapi.StateRunning
	return nil
}

func (v *avfVM) Stop() error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if v.state != vmapi.StateRunning && v.state != vmapi.StateStarting {
		return nil
	}
	v.state = vmapi.StateStopping
	if err := nativeStop(v.handle); err != nil {
		return fmt.Errorf("stop AVF vm: %w", err)
	}
	v.state = vmapi.StateStopped
	return nil
}

func (v *avfVM) Destroy() error {
	v.Stop()
	v.mu.Lock()
	defer v.mu.Unlock()
	nativeDestroy(v.handle)
	v.handle = 0
	if v.rootfsPath != "" {
		os.Remove(v.rootfsPath)
	}
	return nil
}

// VSockListen accepts guest-initiated virtio-vsock connections on the given
// port and exposes them as a net.Listener. AVF's VZVirtioSocketDevice hands
// each accepted connection back as a file descriptor, which the native bridge
// returns and we wrap in a *net.UnixConn via os.File.
func (v *avfVM) VSockListen(port uint32) (net.Listener, error) {
	v.mu.Lock()
	h := v.handle
	v.mu.Unlock()
	return nativeVSockListen(h, port)
}

// ShareDir records a host directory to expose to the guest. On AVF, file
// sharing is served entirely by the host-side 9P server over vsock 1002 (see
// docs/design.md §AVF), so there is no AVF device to configure here; the share
// is bookkept and the guest mounts it through the 9P path.
func (v *avfVM) ShareDir(tag string, hostPath string) error {
	abs, err := filepath.Abs(hostPath)
	if err != nil {
		return fmt.Errorf("abs path %s: %w", hostPath, err)
	}
	v.mu.Lock()
	v.shares[tag] = abs
	v.mu.Unlock()
	return nil
}

func (v *avfVM) State() vmapi.State {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.state
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}

var (
	idCounter uint64
	idMu      sync.Mutex
)

func nextID() uint64 {
	idMu.Lock()
	defer idMu.Unlock()
	idCounter++
	return idCounter
}
