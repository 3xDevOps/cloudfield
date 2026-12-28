package gitengine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// A kept VM checkout whose recorded origin is not the carried endpoint,
// re-originated for a session not carried, still gets its reset after a
// confined sandbox: its next boot is given the new settings, once.
func TestVMResetAfterConfinedSandboxWithAnOrdinaryOrigin(t *testing.T) {
	e := newUnitEngine(t)
	e.cfg.VM = &VM{Disks: &fakeDisks{}}
	ctx := t.Context()
	repo, err := e.InitWorkspaceRepo(ctx, "ws1")
	if err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws1")
	fork := runCheckoutGit(t, repo, "rev-parse", "refs/heads/main")
	checkout, branch, err := e.CreateRunCheckoutAt(ctx, "ws1", "run-vm", fork, "main", domain.DefaultBranchPrefix, "a task", repo, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(checkout, vmCheckoutDisk), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	run := domain.Run{ID: "run-vm", WorkspaceID: "ws1", Branch: branch, BaseBranch: "main", BaseCommit: fork}
	origins := map[domain.WorkspaceID]string{"ws1": repo}

	if err = e.ReoriginRunCheckout(ctx, &run, origins, false, "sandbox-1"); err != nil {
		t.Fatal(err)
	}
	id, ok, err := e.VMCheckout(run.ID, 1000, 1000)
	if err != nil || !ok || !strings.Contains(id.Settings, "branch = "+branch) {
		t.Fatalf("VMCheckout = %+v, %v, %v; want the reset settings for the next boot", id, ok, err)
	}
	if err = e.CheckoutReset(run.ID, guest.Reset{}); err != nil {
		t.Fatal(err)
	}
	if err = e.ReoriginRunCheckout(ctx, &run, origins, false, "sandbox-1"); err != nil {
		t.Fatal(err)
	}
	if id, _, err = e.VMCheckout(run.ID, 1000, 1000); err != nil || id.Settings != "" {
		t.Errorf("a second start after the same sandbox gives settings %q, %v", id.Settings, err)
	}
}

// A reset's token is made once for the confined sandbox it follows, kept
// in the checkout's metadata across attempts, sent to the VM with the
// reset settings and the session's agent, and new for the next sandbox.
func TestResetTokenIsKeptPerSandbox(t *testing.T) {
	e := newUnitEngine(t)
	e.cfg.VM = &VM{Disks: &fakeDisks{}}
	ctx := t.Context()
	repo, err := e.InitWorkspaceRepo(ctx, "ws1")
	if err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws1")
	fork := runCheckoutGit(t, repo, "rev-parse", "refs/heads/main")
	checkout, branch, err := e.CreateRunCheckoutAt(ctx, "ws1", "run-vm", fork, "main", domain.DefaultBranchPrefix, "a task", repo, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(checkout, vmCheckoutDisk), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	run := domain.Run{ID: "run-vm", WorkspaceID: "ws1", Branch: branch, BaseBranch: "main", BaseCommit: fork, Harness: "gemini"}
	origins := map[domain.WorkspaceID]string{"ws1": repo}
	token := func(after string) string {
		t.Helper()
		if err = e.ReoriginRunCheckout(ctx, &run, origins, false, after); err != nil {
			t.Fatal(err)
		}
		var id guest.Checkout
		if id, _, err = e.VMCheckout(run.ID, 1000, 1000); err != nil {
			t.Fatal(err)
		}
		return id.ResetToken
	}
	first := token("sandbox-1")
	if id, _, idErr := e.VMCheckout(run.ID, 1000, 1000); idErr != nil || id.ResetAgent != "gemini" {
		t.Errorf("the VM checkout's reset agent %q, %v; want the session's, gemini", id.ResetAgent, idErr)
	}
	if len(first) != 32 || token("sandbox-1") != first {
		t.Fatalf("token %q, then %q on a retry; want 32 hex digits kept", first, token("sandbox-1"))
	}
	meta, err := e.readRunMeta(run.ID)
	if err != nil || meta.ResetToken != first {
		t.Fatalf("metadata token %q, %v; want %q", meta.ResetToken, err, first)
	}
	if next := token("sandbox-2"); next == first || len(next) != 32 {
		t.Errorf("the next sandbox's token %q; want a new one", next)
	}
	// A host checkout's reset asks for its token at each attempt.
	attempt := func() string {
		t.Helper()
		meta, err := e.readRunMeta(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		var got string
		if got, err = e.resetToken(run.ID, &meta, "sandbox-3"); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if once, again := attempt(), attempt(); once != again {
		t.Errorf("a retry's token %q, want the first attempt's %q", again, once)
	}
}
