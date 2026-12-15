package gitengine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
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
