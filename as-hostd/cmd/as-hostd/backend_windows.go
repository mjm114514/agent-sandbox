//go:build windows

package main

import (
	"github.com/anthropics/agent-sandbox/as-hostd/vm"
	"github.com/anthropics/agent-sandbox/as-hostd/vm/hcs"
)

const platformBackendName = "HCS"

// platformBackend returns the VM backend for the host OS. On Windows this is
// the Host Compute Service (HCS) backend driving an LCOW utility VM.
func platformBackend(bootDir string) vm.Backend {
	return hcs.New(bootDir)
}
