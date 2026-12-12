package sshd

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// An admin sets the workspace's branch prefix, "" included, and reads it
// back; a collaborator is refused, and so is every prefix the server
// cannot use, with the reason, leaving the prefix and steer_others as they
// were.
func TestWorkspaceSettingsBranchPrefix(t *testing.T) {
	t.Parallel()
	git, err := gitengine.New(gitengine.Config{ReposDir: filepath.Join(t.TempDir(), "repos"), CheckoutsDir: filepath.Join(t.TempDir(), "checkouts")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = git.Close() })
	e := newTestEnv(t, func(c *Config) { c.Git = git })
	repo, err := git.InitWorkspaceRepo(t.Context(), e.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	commit, err := exec.Command("git", "-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit-tree", "4b825dc642cb6eb9a060e54bf8d69288fbee4904", "-m", "seed").Output()
	if err != nil {
		t.Fatal(err)
	}
	if out, refErr := exec.Command("git", "-C", repo, "update-ref", "refs/heads/team", strings.TrimSpace(string(commit))).CombinedOutput(); refErr != nil {
		t.Fatalf("%v: %s", refErr, out)
	}
	ctx := t.Context()
	if err = e.store.SetWorkspaceSteerOthers(ctx, e.ws.ID, domain.SteerOthersAdminsOnly); err != nil {
		t.Fatal(err)
	}
	admin := controlClient(t, e)
	set := func(c *protocol.Client, prefix string) (protocol.WorkspaceSettingsResult, error) {
		var res protocol.WorkspaceSettingsResult
		callErr := c.Call(protocol.MethodWorkspaceSettings, protocol.WorkspaceSettingsParams{WorkspaceID: string(e.ws.ID), BranchPrefix: &prefix}, &res)
		return res, callErr
	}
	stored := func() *domain.Workspace {
		t.Helper()
		ws, getErr := e.store.GetWorkspace(ctx, e.ws.ID)
		if getErr != nil {
			t.Fatal(getErr)
		}
		return ws
	}

	collab, _ := addMember(t, e, "Cody", domain.RoleCollaborator, false)
	_, err = set(controlAs(t, e, collab), "x/")
	wantDenied(t, err, "a collaborator's branch prefix")
	for prefix, why := range map[string]string{
		"team/":                 `invalid session branch prefix "team/": the branch team is in the way; git cannot hold it and branches under team/`,
		"team":                  `invalid session branch prefix "team": it must end in / or -`,
		"-x/":                   `invalid session branch prefix "-x/": it starts with -`,
		"refs/x/":               `invalid session branch prefix "refs/x/": it starts with refs/`,
		"a..b/":                 `invalid session branch prefix "a..b/": git check-ref-format refuses names under it`,
		strings.Repeat("p", 33): `it is longer than 32 bytes`,
	} {
		_, err = set(admin, prefix)
		var perr *protocol.Error
		if !errors.As(err, &perr) || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, why) {
			t.Fatalf("branch prefix %q = %v, want invalid params saying %q", prefix, err, why)
		}
	}
	if ws := stored(); ws.BranchPrefix != domain.DefaultBranchPrefix || ws.SteerOthers != domain.SteerOthersAdminsOnly {
		t.Fatalf("after refusals the workspace has prefix %q and steer_others %q", ws.BranchPrefix, ws.SteerOthers)
	}

	for _, prefix := range []string{"Team-", ""} {
		res, err := set(admin, prefix)
		if err != nil || res.Workspace.BranchPrefix == nil || *res.Workspace.BranchPrefix != prefix {
			t.Fatalf("set branch prefix %q = %+v, %v", prefix, res.Workspace.BranchPrefix, err)
		}
		if ws := stored(); ws.BranchPrefix != prefix || ws.SteerOthers != domain.SteerOthersAdminsOnly {
			t.Fatalf("after setting %q the workspace has prefix %q and steer_others %q", prefix, ws.BranchPrefix, ws.SteerOthers)
		}
	}
}

// A branch_prefix of null is refused and changes neither the prefix nor
// who may steer sessions.
func TestWorkspaceSettingsNullBranchPrefix(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	if err := e.store.SetWorkspaceSteerOthers(ctx, e.ws.ID, domain.SteerOthersAdminsOnly); err != nil {
		t.Fatal(err)
	}
	if err := e.store.SetWorkspaceBranchPrefix(ctx, e.ws.ID, "team/"); err != nil {
		t.Fatal(err)
	}
	var res protocol.WorkspaceSettingsResult
	err := controlClient(t, e).Call(protocol.MethodWorkspaceSettings, map[string]any{"workspace_id": string(e.ws.ID), "branch_prefix": nil}, &res)
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("branch_prefix null = %v, want invalid params", err)
	}
	ws, err := e.store.GetWorkspace(ctx, e.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ws.BranchPrefix != "team/" || ws.SteerOthers != domain.SteerOthersAdminsOnly {
		t.Fatalf("after branch_prefix null the workspace has prefix %q and steer_others %q", ws.BranchPrefix, ws.SteerOthers)
	}
}
