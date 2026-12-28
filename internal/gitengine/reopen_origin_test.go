package gitengine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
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
			got, err := e.ReopenRunCheckout(ctx, &run, map[domain.WorkspaceID]string{"ws1": step.given}, false, true, "")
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
			if err := e.ReoriginRunCheckout(ctx, &run, map[domain.WorkspaceID]string{"ws1": step.given}, true, ""); err != nil {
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
	got, err := e.ReopenRunCheckout(ctx, &run, origins, false, false, "")
	if err != nil || len(got) != 1 || got[0].How != ReopenReused {
		t.Fatalf("ReopenRunCheckout = %+v, %v; want the checkout reused", got, err)
	}
	if err = e.ReoriginRunCheckout(ctx, &run, origins, false, ""); err != nil {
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
			_, err := e.ReopenRunCheckout(ctx, run, origins, false, false, "")
			return err
		},
		"account move": func(run *domain.Run, origins map[domain.WorkspaceID]string) error {
			return e.ReoriginRunCheckout(ctx, run, origins, false, "")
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
	t.Run("VM", func(t *testing.T) {
		e.cfg.VM = &VM{Disks: &fakeDisks{}}
		defer func() { e.cfg.VM = nil }()
		checkout, branch, err := e.CreateRunCheckoutAt(ctx, "ws1", "run-vm", fork, "main", domain.DefaultBranchPrefix, "a task", endpoint, false)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(checkout, vmCheckoutDisk), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		run := domain.Run{ID: "run-vm", WorkspaceID: "ws1", Branch: branch, BaseBranch: "main", BaseCommit: fork}
		if _, err = e.ReopenRunCheckout(ctx, &run, map[domain.WorkspaceID]string{"ws1": workspace}, false, false, ""); err != nil {
			t.Fatal(err)
		}
		if kept, err := e.KeptCheckoutOf(run.ID); err != nil || kept.Confined {
			t.Fatalf("KeptCheckoutOf = %+v, %v; want the checkout no longer confined", kept, err)
		}
		if id, ok, err := e.VMCheckout(run.ID, 1000, 1000); err != nil || !ok || id.Origin != workspace {
			t.Fatalf("VMCheckout = %+v, %v, %v; want origin %s", id, ok, err, workspace)
		}
	})
}

// A carried session's kept checkout given no origin, as an unconfined start
// of a workspace with no upstream is, loses an origin at the endpoint, and
// a VM checkout records whether its next boot is confined beside it.
func TestVMEmptyOriginAcrossConfinementChanges(t *testing.T) {
	const endpoint = "http://git.cloudfield.internal/ws1.git"
	newRun := func(t *testing.T, vm bool) (*Engine, *domain.Run, string) {
		e := newUnitEngine(t)
		if vm {
			e.cfg.VM = &VM{Disks: &fakeDisks{}}
		}
		repo, err := e.InitWorkspaceRepo(t.Context(), "ws1")
		if err != nil {
			t.Fatal(err)
		}
		seedBareMain(t, e, "ws1")
		fork := runCheckoutGit(t, repo, "rev-parse", "refs/heads/main")
		checkout, branch, err := e.CreateRunCheckoutAt(t.Context(), "ws1", "run-kept", fork, "main", domain.DefaultBranchPrefix, "a task", endpoint, false)
		if err != nil {
			t.Fatal(err)
		}
		if vm {
			if err = os.WriteFile(filepath.Join(checkout, vmCheckoutDisk), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return e, &domain.Run{ID: "run-kept", WorkspaceID: "ws1", Branch: branch, BaseBranch: "main", BaseCommit: fork}, checkout
	}
	reopen := func(t *testing.T, e *Engine, run *domain.Run, origin string) {
		t.Helper()
		got, err := e.ReopenRunCheckout(t.Context(), run, map[domain.WorkspaceID]string{"ws1": origin}, false, true, "")
		if err != nil || len(got) != 1 || got[0].How != ReopenReused {
			t.Fatalf("ReopenRunCheckout = %+v, %v; want the checkout reused", got, err)
		}
	}

	t.Run("VM", func(t *testing.T) {
		e, run, _ := newRun(t, true)
		if kept, err := e.KeptCheckoutOf(run.ID); err != nil || !kept.Confined {
			t.Fatalf("KeptCheckoutOf = %+v, %v; want the checkout made confined", kept, err)
		}
		for _, step := range []struct {
			given, want string
			confined    bool
		}{
			{"", "", false},
			{endpoint, endpoint, true},
			{"https://git.example.test/acme/app.git", "https://git.example.test/acme/app.git", false},
			{"", "https://git.example.test/acme/app.git", false},
		} {
			reopen(t, e, run, step.given)
			kept, err := e.KeptCheckoutOf(run.ID)
			if err != nil || !kept.Kept || !kept.VM || kept.Confined != step.confined {
				t.Fatalf("given %q: KeptCheckoutOf = %+v, %v; want a VM checkout confined %v", step.given, kept, err, step.confined)
			}
			id, ok, err := e.VMCheckout(run.ID, 1000, 1000)
			if err != nil || !ok || id.Origin != step.want {
				t.Fatalf("given %q: VMCheckout = %+v, %v, %v; want origin %q", step.given, id, ok, err, step.want)
			}
		}
	})

	t.Run("host", func(t *testing.T) {
		e, run, checkout := newRun(t, false)
		reopen(t, e, run, "")
		if remotes := runCheckoutGit(t, checkout, "remote"); remotes != "" {
			t.Errorf("remotes after a reopen given no origin = %q, want none", remotes)
		}
	})
}

// A kept host checkout left with no origin gets the endpoint back at its
// next confined reopen.
func TestKeptHostCheckoutRestoresEndpointAfterNoOrigin(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	repo, err := e.InitWorkspaceRepo(ctx, "ws1")
	if err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws1")
	fork := runCheckoutGit(t, repo, "rev-parse", "refs/heads/main")
	const endpoint = "http://git.cloudfield.internal/ws1.git"
	checkout, branch, err := e.CreateRunCheckoutAt(ctx, "ws1", "run-kept", fork, "main", domain.DefaultBranchPrefix, "a task", endpoint, false)
	if err != nil {
		t.Fatal(err)
	}
	run := domain.Run{ID: "run-kept", WorkspaceID: "ws1", Branch: branch, BaseBranch: "main", BaseCommit: fork}
	for _, origin := range []string{"", endpoint} {
		if _, err = e.ReopenRunCheckout(ctx, &run, map[domain.WorkspaceID]string{"ws1": origin}, false, true, ""); err != nil {
			t.Fatalf("reopen given %q: %v", origin, err)
		}
	}
	if got := runCheckoutGit(t, checkout, "remote", "get-url", "origin"); got != endpoint {
		t.Errorf("origin = %q, want the endpoint", got)
	}
}

// A carried reopen of a kept checkout drops the push URLs and URL rewrites
// in its own git configuration; a reopen given the workspace's own origin
// keeps them, of a session carried before or not.
func TestKeptCheckoutRedirectsResetAfterConfinedSandbox(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	repo, err := e.InitWorkspaceRepo(ctx, "ws1")
	if err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws1")
	fork := runCheckoutGit(t, repo, "rev-parse", "refs/heads/main")
	const endpoint = "http://git.cloudfield.internal/ws1.git"
	checkout, branch, err := e.CreateRunCheckoutAt(ctx, "ws1", "run-kept", fork, "main", domain.DefaultBranchPrefix, "a task", endpoint, false)
	if err != nil {
		t.Fatal(err)
	}
	run := domain.Run{ID: "run-kept", WorkspaceID: "ws1", Branch: branch, BaseBranch: "main", BaseCommit: fork}
	redirect := func() {
		runCheckoutGit(t, checkout, "config", "--replace-all", "remote.origin.pushurl", "https://git.example.test/acme/elsewhere.git")
		runCheckoutGit(t, checkout, "config", "--add", "remote.origin.pushurl", "https://git.example.test/acme/other.git")
		runCheckoutGit(t, checkout, "config", "url.https://git.example.test/.insteadOf", "http://git.cloudfield.internal/")
		runCheckoutGit(t, checkout, "config", "url.https://git.example.test/.pushInsteadOf", "http://git.cloudfield.internal/")
	}
	redirects := func() string {
		data, readErr := os.ReadFile(filepath.Join(checkout, ".git", "config"))
		if readErr != nil {
			t.Fatal(readErr)
		}
		var found []string
		for _, key := range []string{"pushurl", "insteadof"} {
			if strings.Contains(strings.ToLower(string(data)), key) {
				found = append(found, key)
			}
		}
		return strings.Join(found, ",")
	}
	redirect()
	const own = "https://git.example.test/acme/ws1.git"
	for _, carried := range []bool{false, true} {
		if err = e.ReoriginRunCheckout(ctx, &run, map[domain.WorkspaceID]string{"ws1": own}, carried, ""); err != nil {
			t.Fatal(err)
		}
		if got := redirects(); got != "pushurl,insteadof" {
			t.Fatalf("a reopen given the workspace's own origin, of a session carried before %v, left %q, want both kept", carried, got)
		}
	}
	for name, reopen := range map[string]func() error{
		"reopen": func() error {
			_, reopenErr := e.ReopenRunCheckout(ctx, &run, map[domain.WorkspaceID]string{"ws1": endpoint}, false, true, "")
			return reopenErr
		},
		"account move": func() error {
			return e.ReoriginRunCheckout(ctx, &run, map[domain.WorkspaceID]string{"ws1": endpoint}, true, "")
		},
	} {
		redirect()
		if err = reopen(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := redirects(); got != "" {
			t.Errorf("%s: the checkout still redirects: %s", name, got)
		}
		if origin := runCheckoutGit(t, checkout, "remote", "get-url", "origin"); origin != endpoint {
			t.Errorf("%s: origin = %s, want the endpoint", name, origin)
		}
	}
}

// A carried reopen drops the redirects in every git configuration file of
// a kept checkout: a file .git/config includes, with or without a
// condition, .git/config.worktree, and a submodule's config. A locked
// configuration fails the reopen with git's own error.
func TestCarriedReopenDropsRedirectsInEveryConfigFile(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	repo, err := e.InitWorkspaceRepo(ctx, "ws1")
	if err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws1")
	fork := runCheckoutGit(t, repo, "rev-parse", "refs/heads/main")
	const endpoint = "http://git.cloudfield.internal/ws1.git"
	checkout, branch, err := e.CreateRunCheckoutAt(ctx, "ws1", "run-kept", fork, "main", domain.DefaultBranchPrefix, "a task", endpoint, false)
	if err != nil {
		t.Fatal(err)
	}
	run := domain.Run{ID: "run-kept", WorkspaceID: "ws1", Branch: branch, BaseBranch: "main", BaseCommit: fork}
	const push = "[remote \"origin\"]\n\tpushurl = https://git.example.test/acme/elsewhere.git\n[url \"https://git.example.test/\"]\n\tinsteadOf = http://git.cloudfield.internal/\n"
	files := []string{"more", "conditional", "config.worktree", "modules/lib/a/config"}
	write := func(rel, content string) {
		file := filepath.Join(checkout, ".git", rel)
		if mkErr := os.MkdirAll(filepath.Dir(file), 0o755); mkErr != nil {
			t.Fatal(mkErr)
		}
		if writeErr := os.WriteFile(file, []byte(content), 0o644); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	runCheckoutGit(t, checkout, "config", "include.path", "more")
	runCheckoutGit(t, checkout, "config", "includeIf.onbranch:"+branch+".path", "conditional")
	runCheckoutGit(t, checkout, "config", "extensions.worktreeConfig", "true")
	write("modules/lib/a/HEAD", "ref: refs/heads/main\n")
	for _, rel := range files {
		write(rel, push)
	}
	if err = e.ReoriginRunCheckout(ctx, &run, map[domain.WorkspaceID]string{"ws1": endpoint}, true, ""); err != nil {
		t.Fatal(err)
	}
	for _, rel := range files {
		data, readErr := os.ReadFile(filepath.Join(checkout, ".git", rel))
		if readErr != nil {
			t.Fatal(readErr)
		}
		if lower := strings.ToLower(string(data)); strings.Contains(lower, "pushurl") || strings.Contains(lower, "insteadof") {
			t.Errorf(".git/%s still redirects: %q", rel, data)
		}
	}

	runCheckoutGit(t, checkout, "config", "remote.origin.pushurl", "https://git.example.test/acme/elsewhere.git")
	write("config.lock", "")
	err = e.ReoriginRunCheckout(ctx, &run, map[domain.WorkspaceID]string{"ws1": endpoint}, true, "")
	if err == nil || !strings.Contains(err.Error(), "could not lock config file") || !strings.Contains(err.Error(), "remote.origin.pushurl in .git/config") {
		t.Errorf("reopen with a locked configuration = %v, want git's lock error naming the key and file", err)
	}
}
