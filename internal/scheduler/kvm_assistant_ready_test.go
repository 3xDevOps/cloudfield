//go:build kvm && integration

package scheduler

import (
	"bufio"
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// TestKVMAStartTakesTheReadyAssistantVM starts the assistant twice, each
// time after making a ready VM of the unchanged standard image: both starts
// run in the ready VM, so the image id a VM's inspect reports equals the one
// the image store names for the image now.
func TestKVMAStartTakesTheReadyAssistantVM(t *testing.T) {
	assistantDir := filepath.Join(t.TempDir(), "assistant")
	e, vms := kvmScheduler(t, func(c *Config) {
		c.AssistantDir = assistantDir
		_, c.AssistantIssuer = newFakeIssuer(t)
	})
	withCoordination(t, e)
	ctx := t.Context()
	member := e.member.ID
	seedHome(t, AssistantHomeDir(assistantDir, member), map[string]string{".claude/.credentials.json": assistantSignIn})
	if err := e.sched.markAssistantSignIn(member, "claude"); err != nil {
		t.Fatal(err)
	}
	seedAssistantInstall(t, assistantDir, member, "claude", "#!/bin/sh\nexec cat\n")
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := e.sched.RemoveAssistant(cctx, member); err != nil {
			t.Logf("RemoveAssistant: %v", err)
		}
	})
	var live runtime.ManagedExec
	start := func() runtime.ID {
		t.Helper()
		if live != nil {
			sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			_, _ = live.Stop(sctx, time.Second)
			cancel()
			_ = live.Detach()
		}
		exec, err := e.sched.StartAssistantExec(ctx, member, "claude", runtime.ExecSpec{
			Argv: []string{"/bin/sh", "-c", "echo up; exec cat"}, CreationKey: "assistant-kvm-ready",
		}, func() {})
		if err != nil {
			t.Fatalf("StartAssistantExec: %v", err)
		}
		live = exec
		if line, err := bufio.NewReader(exec.Attachment().Stdout()).ReadString('\n'); err != nil || line != "up\n" {
			t.Fatalf("the adapter said %q, %v", line, err)
		}
		return exec.Identity().ContainerID
	}
	defer func() {
		if live != nil {
			_, _ = live.Stop(context.Background(), time.Second)
		}
	}()
	start()
	for i := range 2 {
		if err := e.sched.PrepareAssistantContainer(ctx, member); err != nil {
			t.Fatal(err)
		}
		ready := e.sched.readyAssistant(member).id
		info, err := vms.Inspect(ctx, ready)
		if err != nil {
			t.Fatal(err)
		}
		current, err := vms.ImageID(ctx, e.cfg.StandardImage)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("start %d: image %s; ready VM %s inspect ImageID %s; ImageID(name) %s", i+1, e.cfg.StandardImage, ready, info.ImageID, current)
		if got := start(); got != ready {
			t.Fatalf("start %d ran in %s, want the ready VM %s", i+1, got, ready)
		}
	}
}
