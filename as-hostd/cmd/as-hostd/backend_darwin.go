//go:build darwin

package main

import (
	"github.com/anthropics/agent-sandbox/as-hostd/vm"
	"github.com/anthropics/agent-sandbox/as-hostd/vm/avf"
)

const platformBackendName = "AVF"

// platformBackend returns the VM backend for the host OS. On macOS this is the
// Apple Virtualization.framework (AVF) backend.
func platformBackend(bootDir string) vm.Backend {
	return avf.New(bootDir)
}
