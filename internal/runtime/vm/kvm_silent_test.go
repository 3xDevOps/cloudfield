//go:build kvm

package vm

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// TestKVMSilentGuestIsStopped freezes the helper of a real guest from
// inside, as root, and waits out ten short probes. To the server that is
// what a dead kernel looks like; it is not a kernel lockup, so the NMI
// reaches the guest and does not wake it.
func TestKVMSilentGuestIsStopped(t *testing.T) {
	e := kvmEngine(t)
	e.silentProbe = time.Second
	const key = "run-silent"
	kvmSession(t, e, key)
	waited := make(chan runtime.ExitStatus, 1)
	go func() {
		st, _ := e.wait(context.Background(), key)
		waited <- st
	}()
	select {
	case st := <-waited:
		t.Fatalf("the VM of a guest that answers ended with %+v", st)
	case <-time.After(2 * silentEnd * time.Second):
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	code, out, errOut, err := e.exec(ctx, key, []string{"/bin/sh", "-c",
		"mkdir /sys/fs/cgroup/stuck && echo 1 >/sys/fs/cgroup/stuck/cgroup.procs && echo 1 >/sys/fs/cgroup/stuck/cgroup.freeze"}, "")
	t.Logf("the exec that froze the helper ended with %d, %q, %v", code, out+errOut, err)
	start := time.Now()
	select {
	case st := <-waited:
		if st.Code != lostExitCode {
			t.Errorf("wait after the guest fell silent = %+v", st)
		}
		t.Logf("the VM ended %s after its guest fell silent", time.Since(start))
	case <-time.After(2 * time.Minute):
		t.Fatal("a guest that answers nothing still counts as running")
	}
	if up, _ := e.running(t.Context(), key); up {
		t.Error("the VM still runs")
	}
	if rec := mustLoad(t, e, key); !rec.Lost || !rec.Silent {
		t.Errorf("the VM reads lost %v, silent %v", rec.Lost, rec.Silent)
	}
	console, err := os.ReadFile(e.path(key, consoleLog))
	if err != nil || !strings.Contains(string(console), "NMI received") {
		t.Errorf("the guest's console shows no NMI (%v): %s", err, console)
	}
}
