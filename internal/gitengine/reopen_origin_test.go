package gitengine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// A carried session's checkout a reopen keeps takes the origin it is given
// when the move is to or from the carried endpoint, and keeps its own
// otherwise.
func TestReopenOfAKeptCheckoutMovesItsOriginToAndFromTheEndpoint(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	repo, err := e.InitWorkspaceRepo(ctx, "ws1")
	if err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws1")
	fork := runCheckoutGit(t, repo, "rev-parse", "refs/heads/main")
	const workspace, moved, endpoint = "https://git.example.test/acme/app.git", "https://git.example.test/acme/moved.git", "http://git.cloudfield.internal/ws1.git"
	checkout, branch, err := e.CreateRunCheckoutAt(ctx, "ws1", "run-kept", fork, "main", domain.DefaultBranchPrefix, "a task", workspace, false)
	if err != nil {
		t.Fatal(err)
	}
	run := domain.Run{ID: "run-kept", WorkspaceID: "ws1", Branch: branch, BaseBranch: "main", BaseCommit: fork}
	steps := []struct{ given, want string }{
		{moved, workspace},
		{endpoint, endpoint},
		{endpoint, endpoint},
		{workspace, workspace},
	}
	t.Run("reopen", func(t *testing.T) {
		for _, step := range steps {
			got, err := e.ReopenRunCheckout(ctx, &run, map[domain.WorkspaceID]string{"ws1": step.given}, false, true)
			if err != nil || len(got) != 1 || got[0].How != ReopenReused {
				t.Fatalf("ReopenRunCheckout = %+v, %v; want the checkout reused", got, err)
			}
			if origin := runCheckoutGit(t, checkout, "remote", "get-url", "origin"); origin != step.want {
				t.Errorf("given %s: origin = %s, want %s", step.given, origin, step.want)
			}
		}
	})
	t.Run("account move", func(t *testing.T) {
		for _, step := range steps {
			if err := e.ReoriginRunCheckout(ctx, &run, map[domain.WorkspaceID]string{"ws1": step.given}, true); err != nil {
				t.Fatal(err)
			}
			if origin := runCheckoutGit(t, checkout, "remote", "get-url", "origin"); origin != step.want {
				t.Errorf("given %s: origin = %s, want %s", step.given, origin, step.want)
			}
		}
	})
}

// A reopen or an account move of a session never carried runs no git
// against a checkout it keeps.
func TestReopenOfANeverCarriedSessionRunsNoGitOnAKeptCheckout(t *testing.T) {
	e, bin := wrappedGitEngine(t, "remote", "\t\techo \"$*\" >> \"$(dirname \"$0\")/remote\"")
	ctx := t.Context()
	repo, err := e.InitWorkspaceRepo(ctx, "ws1")
	if err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws1")
	fork := runCheckoutGit(t, repo, "rev-parse", "refs/heads/main")
	const workspace = "https://git.example.test/acme/app.git"
	_, branch, err := e.CreateRunCheckoutAt(ctx, "ws1", "run-kept", fork, "main", domain.DefaultBranchPrefix, "a task", workspace, false)
	if err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(bin, "remote")
	if err = os.Remove(calls); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	run := domain.Run{ID: "run-kept", WorkspaceID: "ws1", Branch: branch, BaseBranch: "main", BaseCommit: fork}
	origins := map[domain.WorkspaceID]string{"ws1": "http://git.cloudfield.internal/ws1.git"}
	got, err := e.ReopenRunCheckout(ctx, &run, origins, false, false)
	if err != nil || len(got) != 1 || got[0].How != ReopenReused {
		t.Fatalf("ReopenRunCheckout = %+v, %v; want the checkout reused", got, err)
	}
	if err = e.ReoriginRunCheckout(ctx, &run, origins, false); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(calls); !os.IsNotExist(err) {
		t.Errorf("git remote ran on the kept checkout: %q, %v", data, err)
	}
}

// A checkout a reopen keeps whose origin is the carried endpoint takes the
// origin it is given even when the session is not carried now: its last
// start pointed it at the endpoint and failed before its sandbox counted.
func TestUncarriedReopenRestoresAnEndpointOrigin(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	repo, err := e.InitWorkspaceRepo(ctx, "ws1")
	if err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws1")
	fork := runCheckoutGit(t, repo, "rev-parse", "refs/heads/main")
	const workspace, endpoint = "https://git.example.test/acme/app.git", "http://git.cloudfield.internal/ws1.git"
	for name, reopen := range map[string]func(*domain.Run, map[domain.WorkspaceID]string) error{
		"reopen": func(run *domain.Run, origins map[domain.WorkspaceID]string) error {
			_, err := e.ReopenRunCheckout(ctx, run, origins, false, false)
			return err
		},
		"account move": func(run *domain.Run, origins map[domain.WorkspaceID]string) error {
			return e.ReoriginRunCheckout(ctx, run, origins, false)
		},
	} {
		t.Run(name, func(t *testing.T) {
			key := domain.RunID("run-" + strings.ReplaceAll(name, " ", ""))
			checkout, branch, err := e.CreateRunCheckoutAt(ctx, "ws1", key, fork, "main", domain.DefaultBranchPrefix, "a task", endpoint, false)
			if err != nil {
				t.Fatal(err)
			}
			run := domain.Run{ID: key, WorkspaceID: "ws1", Branch: branch, BaseBranch: "main", BaseCommit: fork}
			if err = reopen(&run, map[domain.WorkspaceID]string{"ws1": workspace}); err != nil {
				t.Fatal(err)
			}
			if origin := runCheckoutGit(t, checkout, "remote", "get-url", "origin"); origin != workspace {
				t.Errorf("origin = %s, want the workspace's %s", origin, workspace)
			}
		})
	}
}
