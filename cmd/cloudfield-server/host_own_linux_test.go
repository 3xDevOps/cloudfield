package main

import (
	"net"
	"testing"
)

func TestMachineLinkExcludesOnlyLoopbackAndVMLinks(t *testing.T) {
	for _, tc := range []struct {
		name  string
		flags net.Flags
		want  bool
	}{
		{"lo", net.FlagLoopback, false},
		{"cfdvm1", 0, false},
		{"cfdvme2", 0, false},
		{"cfd-vmproxy", 0, false},
		{"cfd-vmproxy2", 0, true},
		{"cloudfield0", 0, true},
		{"eth0", 0, true},
	} {
		if got := machineLink(net.Interface{Name: tc.name, Flags: tc.flags}); got != tc.want {
			t.Errorf("machineLink(%q) = %t, want %t", tc.name, got, tc.want)
		}
	}
}
