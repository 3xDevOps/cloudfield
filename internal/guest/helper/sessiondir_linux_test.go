package helper

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/guest"
)

func TestSessionDirMountedNeedsTheSessionDirectorysMount(t *testing.T) {
	for name, tc := range map[string]struct {
		mounts []guest.Mount
		want   bool
	}{
		"file service": {[]guest.Mount{{Volume: guest.VolumeHome, Source: "0", Target: "/root"}, {Volume: guest.VolumeHome, Source: "1", Target: "/run/cloudfield", ReadOnly: true}}, true},
		"share":        {[]guest.Mount{{Volume: guest.VolumeShare, Source: "run-cloudfield", Target: "/run/cloudfield", ReadOnly: true}}, true},
		"no session":   {[]guest.Mount{{Volume: guest.VolumeHome, Source: "0", Target: "/run/cloudfield-signing", ReadOnly: true}}, false},
		"nothing":      {nil, false},
	} {
		if got := sessionDirMounted(tc.mounts); got != tc.want {
			t.Errorf("%s: sessionDirMounted = %v, want %v", name, got, tc.want)
		}
	}
}

// The second path costs no kernel command line bytes: a session VM with as
// many checkout disks as its line holds still gets it, from what an older
// server's line says too.
func TestSessionDirAliasFitsAFullKernelCommandLine(t *testing.T) {
	cfg := guest.Config{
		Hostname: "run-0123456789", MemoryLimit: 8 << 30, Swap: 2 << 30,
		Mounts: []guest.Mount{
			{Volume: guest.VolumeData, Source: "tmp", Target: "/tmp"},
			{Volume: guest.VolumeCache, Source: ".", Target: "/root/.cache"},
			{Volume: guest.VolumeHelper, Source: ".", Target: "/opt/cloudfield/cloudfield-server", ReadOnly: true},
			{Volume: guest.VolumeHelper, Source: ".", Target: "/opt/cloudfield/cloudfield-server", ReadOnly: true},
			{Volume: guest.VolumeHelper, Source: ".", Target: "/usr/local/bin/cloudfield-internal", ReadOnly: true},
			{Volume: guest.VolumeHelper, Source: ".", Target: "/usr/local/bin/cloudfield-internal", ReadOnly: true},
			{Volume: guest.VolumeHome, Source: "0", Target: "/root"},
			{Volume: guest.VolumeHome, Source: "1", Target: "/run/cloudfield", ReadOnly: true},
			{Volume: guest.VolumeHome, Source: "2", Target: "/run/cloudfield-signing", ReadOnly: true},
		},
		Sockets: []guest.Socket{{Port: 1025, Path: "/run/cloudfield/coord3.sock"}, {Port: 1026, Path: "/run/cloudfield-signing/agent.sock"}},
	}
	const base = "root=/dev/vda ro rootfstype=ext4 init=/init console=ttyS0 quiet panic=-1 page_reporting.page_reporting_order=0"
	var line string
	for i := 0; ; i++ {
		next := cfg
		next.Checkouts = append(cfg.Checkouts, guest.CheckoutMount{Serial: fmt.Sprintf("repo%d", i), Key: fmt.Sprintf("run-%010d", i), Target: fmt.Sprintf("/repos/platform-service-%02d", i)})
		l, err := next.KernelArgs(base)
		if errors.Is(err, guest.ErrCmdlineTooLong) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		cfg, line = next, l
	}
	if len(line) < 1950 || strings.Contains(line, "/run/cloudfield") {
		t.Fatalf("with %d checkouts the line is %d bytes:\n%s", len(cfg.Checkouts), len(line), line)
	}
	parsed, err := guest.ParseCmdline(line)
	if err != nil {
		t.Fatal(err)
	}
	if !sessionDirMounted(parsed.Mounts) {
		t.Fatalf("a VM booted with %d checkouts on a %d-byte line gets no second path: %+v", len(cfg.Checkouts), len(line), parsed.Mounts)
	}
}
