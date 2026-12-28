package helper

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// The first boot that is not confined after a confined sandbox gives a
// kept VM checkout the git settings and info/exclude its first boot gave
// it, sets aside the agent settings and, for a Gemini session, the .env
// the sandbox wrote, removes the
// hooks the sandbox planted, and tells the server what it removed, once.
func TestABootAfterAConfinedSandboxResetsTheCheckoutsGitSettings(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	const endpoint = "http://git.cloudfield.internal/ws1.git"
	first := runGit(t, p.checkout, "config", "--local", "--list")
	exclude := filepath.Join(p.checkout, ".git", "info", "exclude")
	firstExclude, err := os.ReadFile(exclude)
	if err != nil {
		t.Fatal(err)
	}
	client, err := guest.DialGit(p.socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	run := domain.Run{ID: testRun, WorkspaceID: testWorkspace, Branch: p.branch, BaseBranch: "main", BaseCommit: p.base, Harness: "gemini"}
	boot := func() map[string]guest.Reset {
		t.Helper()
		id, ok, idErr := p.host.VMCheckout(testRun, os.Getuid(), os.Getgid())
		if idErr != nil || !ok {
			t.Fatalf("VMCheckout = %v, %v", ok, idErr)
		}
		resets, setupErr := client.Setup(ctx, []guest.Checkout{id})
		if setupErr != nil {
			t.Fatal(setupErr)
		}
		return resets
	}

	// The server keeps the checkout's disk while the session has one.
	disk := filepath.Join(filepath.Dir(filepath.Dir(p.repo)), "checkouts", string(testRun), "disk.qcow2")
	if err = os.MkdirAll(filepath.Dir(disk), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(disk, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = p.host.ReoriginRunCheckout(ctx, &run, map[domain.WorkspaceID]string{testWorkspace: endpoint}, true, ""); err != nil {
		t.Fatal(err)
	}
	plan := filepath.Join(p.checkout, ".git", "cloudfield-reset-plan")
	if err = os.WriteFile(plan, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if resets := boot(); len(resets) != 0 {
		t.Fatalf("the confined boot reset %v", resets)
	}
	if _, statErr := os.Lstat(plan); statErr != nil {
		t.Errorf("a boot of a session that never had a reset touched .git/cloudfield-reset-plan: %v", statErr)
	}
	if err = os.Remove(plan); err != nil {
		t.Fatal(err)
	}
	marks := t.TempDir()
	hook := filepath.Join(p.checkout, ".git", "hooks", "pre-commit")
	if err = os.WriteFile(hook, []byte("#!/bin/sh\ntouch "+filepath.Join(marks, "hook")+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, p.checkout, "config", "core.hooksPath", filepath.Join(p.checkout, ".git", "hooks"))
	runGit(t, p.checkout, "config", "credential.helper", "!"+hook)
	if err = os.WriteFile(exclude, []byte("work.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	settings := filepath.Join(p.checkout, ".claude", "settings.json")
	if err = os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	env := filepath.Join(p.checkout, ".env")
	for _, name := range []string{settings, filepath.Join(p.checkout, "notes.txt"), env} {
		if err = os.WriteFile(name, []byte("planted\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if err = p.host.ReoriginRunCheckout(ctx, &run, nil, false, "sandbox-1"); err != nil {
		t.Fatal(err)
	}
	resets := boot()
	if retry := boot(); !slices.Equal(retry[string(testRun)].Notes, resets[string(testRun)].Notes) {
		t.Errorf("a boot again before the reset is recorded notes %q, want the first boot's %q", retry[string(testRun)].Notes, resets[string(testRun)].Notes)
	}
	if got := runGit(t, p.checkout, "config", "--local", "--list"); got != first {
		t.Errorf("the reset checkout's settings are\n%s\nwant its first boot's\n%s", got, first)
	}
	if _, statErr := os.Lstat(hook); statErr == nil {
		t.Error("the planted hook is still there")
	}
	if got, _ := os.ReadFile(exclude); string(got) != string(firstExclude) {
		t.Errorf("the reset checkout's info/exclude is %q, want its first boot's %q", got, firstExclude)
	}
	runGit(t, p.checkout, "commit", "--quiet", "--allow-empty", "-m", "work")
	if ran, _ := os.ReadDir(marks); len(ran) > 0 {
		t.Error("git ran the planted hook")
	}
	reset := resets[string(testRun)]
	removed := reset.Removed
	for _, want := range []string{"core.hookspath", "credential.helper", ".git/hooks/pre-commit"} {
		if !slices.Contains(removed, want) {
			t.Errorf("the boot removed %v, want %s among them", removed, want)
		}
	}
	if _, statErr := os.Lstat(settings); statErr == nil {
		t.Error("the planted agent settings are still in the work tree")
	}
	moved := slices.ContainsFunc(reset.Notes, func(n string) bool {
		return strings.HasPrefix(n, "Agent settings file '.claude/settings.json', new or changed since the base commit, was moved to '.git/cloudfield-set-aside-")
	})
	if !moved || !slices.Contains(reset.Notes, "Changed or deleted since the base commit and not moved: 'notes.txt'.") {
		t.Errorf("the boot notes %q, want the agent settings moved and notes.txt named", reset.Notes)
	}
	envMoved := slices.ContainsFunc(reset.Notes, func(n string) bool {
		return strings.HasPrefix(n, "'.env', new or changed since the base commit, was moved to '.git/cloudfield-set-aside-") && strings.Contains(n, "because Gemini loads it as the session's environment")
	})
	if _, statErr := os.Lstat(env); statErr == nil || !envMoved {
		t.Errorf("a Gemini session's .env: %v, notes %q; want it moved with its line", statErr, reset.Notes)
	}
	if slices.Contains(reset.Notes, gitengine.LFSConfigChanged) {
		t.Errorf("the boot notes an .lfsconfig neither the work tree nor the base commit has: %v", reset.Notes)
	}
	if err = p.host.CheckoutReset(testRun, reset); err != nil {
		t.Fatal(err)
	}
	if got, takeErr := p.host.TakeCheckoutReset(testRun); takeErr != nil || !slices.Equal(got.Removed, removed) {
		t.Errorf("TakeCheckoutReset = %v, %v; want %v", got, takeErr, removed)
	}
	if got, _ := p.host.TakeCheckoutReset(testRun); got.Removed != nil || got.Notes != nil {
		t.Errorf("the reset was given twice: %v", got)
	}

	if err = p.host.ReoriginRunCheckout(ctx, &run, nil, false, "sandbox-1"); err != nil {
		t.Fatal(err)
	}
	if id, _, idErr := p.host.VMCheckout(testRun, os.Getuid(), os.Getgid()); idErr != nil || len(id.Settings) != 0 {
		t.Errorf("a second start after the same sandbox gives settings %q, %v", id.Settings, idErr)
	}
	if _, statErr := os.Lstat(plan); statErr != nil {
		t.Errorf("the reset's record before a boot after the reset is recorded: %v", statErr)
	}
	if resets = boot(); len(resets) != 0 {
		t.Errorf("a boot after the reset is recorded reset %v", resets)
	}
	if _, statErr := os.Lstat(plan); statErr == nil {
		t.Error("the reset's record outlived a boot after the reset is recorded")
	}
}
