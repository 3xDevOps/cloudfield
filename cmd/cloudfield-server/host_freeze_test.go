package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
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
	fence := `{"since":"2026-12-03T10:00:00Z","error":"/sys/fs/cgroup/cloudfield.slice did not read frozen within 5s"}`
	if err := os.WriteFile(filepath.Join(dir, "host", "fence.json"), []byte(fence), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := hostStatus(&out, dir, now); err != nil {
		t.Fatal(err)
	}
	if want := "session VMs: freeze not confirmed, since 2026-12-03T10:00:00Z: /sys/fs/cgroup/cloudfield.slice did not read frozen within 5s\n"; !strings.Contains(out.String(), want) {
		t.Fatalf("status lacks %q:\n%s", want, out.String())
	}
}

// fakeSystemctl answers systemctl calls from a table and records them.
type fakeSystemctl struct {
	answers map[string]string
	calls   []string
}

func (s *fakeSystemctl) run(_ context.Context, args ...string) (string, error) {
	call := strings.Join(args, " ")
	s.calls = append(s.calls, call)
	return s.answers[call], nil
}

// A start that wrote the units and died before the reload leaves them
// unchanged on disk for the next start, which still reloads because
// systemd says it needs to.
func TestReloadUnitsAsksSystemd(t *testing.T) {
	t.Parallel()
	show := "show --property=NeedDaemonReload --value cloudfield-host.service cloudfield-host-freeze.service"
	for _, c := range []struct {
		changed bool
		shown   string
		reload  bool
	}{
		{changed: true, reload: true},
		{shown: "no\n\nyes\n", reload: true},
		{shown: "no\n\nno\n"},
	} {
		s := &fakeSystemctl{answers: map[string]string{show: c.shown}}
		if err := reloadUnits(t.Context(), c.changed, s.run); err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(s.calls, "daemon-reload"); got != c.reload {
			t.Errorf("changed %t, systemd shows %q: reloaded %t, want %t (%v)", c.changed, c.shown, got, c.reload, s.calls)
		}
	}
}

// With systemd's service watchdogs off, the watchdog never fires, so host
// serve refuses to run and says how to turn them on.
func TestServiceWatchdogsOffRefuses(t *testing.T) {
	t.Parallel()
	on := &fakeSystemctl{answers: map[string]string{"service-watchdogs": "yes\n"}}
	if err := checkServiceWatchdogs(t.Context(), on.run); err != nil {
		t.Fatal(err)
	}
	off := &fakeSystemctl{answers: map[string]string{"service-watchdogs": "no\n"}}
	if err := checkServiceWatchdogs(t.Context(), off.run); err == nil || !strings.Contains(err.Error(), "systemctl service-watchdogs: no") || !strings.Contains(err.Error(), "sudo systemctl service-watchdogs yes") {
		t.Fatalf("watchdogs off: %v", err)
	}
}

// Every reason the usage names is one freeze-group takes.
func TestHostUsageNamesTheFreezeReasons(t *testing.T) {
	t.Parallel()
	_, after, ok := strings.Cut(hostUsage, "freeze-group [--data-dir <dir>] [--reason ")
	if !ok {
		t.Fatalf("no freeze-group reasons in:\n%s", hostUsage)
	}
	reasons, _, _ := strings.Cut(after, "]")
	for reason := range strings.SplitSeq(reasons, "|") {
		err := hostFreezeGroupCmd([]string{"--data-dir", t.TempDir(), "--reason", reason})
		if err == nil || strings.HasPrefix(err.Error(), "usage:") {
			t.Errorf("--reason %s: %v", reason, err)
		}
	}
}
