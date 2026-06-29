//go:build darwin

package avf

import (
	"errors"
	"net"
)

// This file defines the boundary between the platform-independent Go backend
// (avf.go) and Apple Virtualization.framework. The framework is reachable only
// through cgo + Objective-C (avf_bridge.m), which must be built and exercised
// on macOS with the com.apple.security.virtualization entitlement and cannot be
// compiled in a Linux CI environment.
//
// To keep as-hostd buildable on macOS today, the bridge below returns a clear
// error rather than a half-working VM. Each function documents exactly what the
// native implementation must do; wiring the cgo bridge is the remaining step to
// close the macOS AVF backend (docs/design.md §AVF).

// errNativeBridge is returned by the native operations until the cgo bridge to
// Virtualization.framework is wired up.
var errNativeBridge = errors.New("AVF native bridge (Virtualization.framework) not yet wired up; build avf_bridge.m on macOS with the virtualization entitlement")

// nativeHandle is an opaque reference to a VZVirtualMachine owned by the native
// bridge. Zero means "no VM".
type nativeHandle uintptr

// nativeConfig carries the resolved, platform-independent VM parameters into
// the native bridge.
type nativeConfig struct {
	KernelPath    string
	InitrdPath    string
	RootfsPath    string // per-VM rootfs overlay (read/write)
	GuestpackPath string // optional read-only guestpack ("" when absent)
	CmdLine       string
	VCPUs         int
	MemoryMB      int
}

// nativeSupported reports whether Virtualization.framework is usable on this
// host. On macOS the framework is always present (11+); the native bridge
// additionally validates the configuration and entitlement at Start time.
func nativeSupported() bool {
	return true
}

// nativeStart builds a VZVirtualMachineConfiguration from cfg and starts the
// VM. The native bridge must, on a dedicated serial dispatch queue:
//
//   - set bootLoader to a VZLinuxBootLoader(kernelURL:) with InitrdPath as the
//     initial ramdisk and CmdLine as the command line;
//   - set cpuCount and memorySize from VCPUs/MemoryMB;
//   - add a VZVirtioBlockDeviceConfiguration for RootfsPath (read/write) and,
//     when GuestpackPath != "", a second read-only block device for it;
//   - add a VZVirtioSocketDeviceConfiguration (for the vsock control/data/9P
//     channels) plus entropy and memory-balloon devices;
//   - validate the configuration, create the VZVirtualMachine, and start it,
//     blocking until the completion handler fires.
//
// It returns a handle to the running VM.
func nativeStart(cfg nativeConfig) (nativeHandle, error) {
	return 0, errNativeBridge
}

// nativeStop stops the VM identified by h via -[VZVirtualMachine
// stopWithCompletionHandler:] on the VM's dispatch queue.
func nativeStop(h nativeHandle) error {
	if h == 0 {
		return nil
	}
	return errNativeBridge
}

// nativeDestroy releases the VZVirtualMachine and any associated native
// resources for h.
func nativeDestroy(h nativeHandle) {
	// no-op until the bridge owns native resources
}

// nativeVSockListen registers a VZVirtioSocketListener on the VM's
// VZVirtioSocketDevice for the given port and returns a net.Listener whose
// Accept yields one net.Conn per guest-initiated connection. The bridge wraps
// each accepted VZVirtioSocketConnection's file descriptor in a host socket
// (os.NewFile + net.FileConn) so callers get a standard net.Conn.
func nativeVSockListen(h nativeHandle, port uint32) (net.Listener, error) {
	return nil, errNativeBridge
}
