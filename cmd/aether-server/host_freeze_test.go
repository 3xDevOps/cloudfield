package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/hostlink"
)

// A fence standing for a freeze not confirmed shows in host status, with
// when it began and why; none shows nothing.
func TestHostStatusShowsAnUnconfirmedFence(t *testing.T) {
	t.Parallel()
	now := time.Now()
	dir := t.TempDir()
	for name, v := range map[string]any{
		"link.json":   hostlink.Link{Primary: "server.example:2222", ServerID: "sid", HostID: "host-1"},
		"status.json": hostlink.Status{State: hostlink.StateConnected, Since: now, UpdatedAt: now},
	} {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.MkdirAll(filepath.Join(dir, "host"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, "host", name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := hostStatus(&out, dir, now); err != nil || strings.Contains(out.String(), "session VMs") {
		t.Fatalf("no fence: %v\n%s", err, out.String())
	}
	fence := `{"since":"2026-12-03T10:00:00Z","error":"/sys/fs/cgroup/aether.slice did not read frozen within 5s"}`
	if err := os.WriteFile(filepath.Join(dir, "host", "fence.json"), []byte(fence), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := hostStatus(&out, dir, now); err != nil {
		t.Fatal(err)
	}
	if want := "session VMs: network cut, freeze not confirmed, since 2026-12-03T10:00:00Z: /sys/fs/cgroup/aether.slice did not read frozen within 5s\n"; !strings.Contains(out.String(), want) {
		t.Fatalf("status lacks %q:\n%s", want, out.String())
	}
}
