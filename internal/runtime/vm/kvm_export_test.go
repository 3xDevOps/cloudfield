//go:build kvm

package vm

import "testing"

// KVMHost is a host on the engine of the KVM tests, for a test outside
// this package.
func KVMHost(t *testing.T) *Host {
	e := kvmEngine(t)
	e.cfg.HostCheck = func() error { return nil }
	return &Host{e: e}
}
