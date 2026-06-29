//go:build !windows && !darwin

package main

import "github.com/anthropics/agent-sandbox/as-hostd/vm"

const platformBackendName = "none"

// platformBackend returns the VM backend for the host OS. Only Windows (HCS)
// and macOS (AVF) ship a real VM backend; on every other platform there is no
// backend and the daemon runs with VM features disabled. This still lets the
// rest of as-hostd (RPC, file share, netstack) be built and tested anywhere.
func platformBackend(bootDir string) vm.Backend {
	return nil
}
