package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/ops"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runrepo"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

func TestConnectorPublishAndCreatePR(t *testing.T) {
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	ctx := t.Context()
	fixture, base := newNativeRepoFixture(t)
	e := newTestEnv(t, func(cfg *Config) { cfg.Services.RunRepo = fixture })
	e.runs.admitInto = e.store
	const origin, branch = "https://github.com/acme/app.git", "feature"
	if err := e.store.SetWorkspaceOrigin(ctx, e.ws.ID, origin); err != nil {
		t.Fatal(err)
	}
	bare := t.TempDir()
	repoGit(t, bare, "clone", "--bare", fixture.dir, ".")
	newBase := repoGit(t, bare, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "Advance main")
	repoGit(t, bare, "update-ref", "refs/heads/main", newBase)
	repoGit(t, fixture.dir, "remote", "add", "origin", origin)

	// Only the GitHub API is simulated. Git pushes and reads the remote
	// branch in a local bare repository.
	fixture.native = runrepo.New(func(ctx context.Context, id runtime.ID, argv []string, dir string) (int, string, string, error) {
		if !slices.Contains(argv, "gh") {
			for i, arg := range argv {
				argv[i] = strings.ReplaceAll(arg, origin, bare)
			}
			return repoLocalExec(ctx, id, argv, dir)
		}
		switch {
		case slices.Contains(argv, "user"):
			return 0, "octo\n", "", nil
		case slices.Contains(argv, "repos/acme/app/git/ref/heads/"+branch):
			return repoLocalExec(ctx, id, []string{"git", "rev-parse", "refs/heads/" + branch}, bare)
		case slices.Contains(argv, "POST") && slices.Contains(argv, "repos/acme/app/pulls") && slices.Contains(argv, "head=acme:"+branch) && slices.Contains(argv, "base=main"):
			return 0, `{"number":7,"state":"open","title":"Fix","base":{"ref":"main","repo":{"full_name":"acme/app"}},"head":{"ref":"feature","repo":{"full_name":"acme/app"}}}`, "", nil
		default:
			return 0, "[]", "", nil
		}
	})
	local := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "Test client", []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl, protocol.ConnectorControlV2})
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "v0"}, nil)
	ops.RegisterConnector(srv, func(ctx context.Context, method string, params, out any) error {
		raw, err := tools.Prepare(string(e.member.ID), method, repoParams(t, params))
		if err != nil {
			return err
		}
		value, perr := local.Call(ctx, method, raw)
		if perr != nil {
			return perr
		}
		return json.Unmarshal(value, out)
	}, func(ops.Scope) bool { return true }, nil)
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "client", Version: "v0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	call := func(tool string, args map[string]any) map[string]any {
		t.Helper()
		res, callErr := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if callErr != nil {
			t.Fatal(callErr)
		}
		if res.IsError {
			t.Fatalf("%s: %s", tool, res.Content[0].(*mcp.TextContent).Text)
		}
		return res.StructuredContent.(map[string]any)
	}
	launch := call("cloudfield_launch_session", map[string]any{"workspace_id": e.ws.ID, "task": "Fix", "harness": "claude"})
	run, err := e.store.GetRun(ctx, domain.RunID(launch["run_id"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	if err = e.store.SetRunBranch(ctx, run.ID, branch, domain.BranchByAgent); err != nil {
		t.Fatal(err)
	}
	run.Status, run.BaseBranch, run.BaseCommit = domain.RunRunning, base.Branch, base.Head
	if err = e.store.UpdateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	repoGit(t, fixture.dir, "checkout", "-b", branch)
	repoGit(t, fixture.dir, "commit", "--allow-empty", "-m", "Fix")
	head := repoGit(t, fixture.dir, "rev-parse", "HEAD")
	changes := call("cloudfield_session_changes", map[string]any{"run_id": run.ID})
	args := map[string]any{"run_id": run.ID, "branch": changes["branch"], "expected_head": changes["head"]}
	pushed := call("cloudfield_publish_session", args)
	if pushed["write"] != "done" || pushed["head"] != head || strings.Contains(fmt.Sprint(pushed), origin) || repoGit(t, bare, "rev-parse", "refs/heads/"+branch) != head {
		t.Fatalf("publish = %v", pushed)
	}
	pr := call("cloudfield_pr_create", map[string]any{"run_id": run.ID, "title": "Fix", "body": "Changes", "expected_head": pushed["head"]})
	if pr["created"] != true || pr["pr"].(map[string]any)["number"] != float64(7) {
		t.Fatalf("pull request = %v", pr)
	}
}

func TestConnectorPublishBranch(t *testing.T) {
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	ctx := t.Context()
	fixture, base := newNativeRepoFixture(t)
	e := newTestEnv(t, func(cfg *Config) { cfg.Services.RunRepo = fixture })
	bare := t.TempDir()
	repoGit(t, bare, "clone", "--bare", fixture.dir, ".")
	repoGit(t, fixture.dir, "remote", "add", "origin", bare)
	const branch = "feature"
	repoGit(t, fixture.dir, "checkout", "-b", branch)
	repoGit(t, fixture.dir, "commit", "--allow-empty", "-m", "Fix")
	head := repoGit(t, fixture.dir, "rev-parse", "HEAD")
	extra := &domain.Workspace{Name: "extra", BaseBranch: base.Branch, Origin: bare}
	if err := e.db.CreateWorkspace(ctx, extra); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetRunRepos(ctx, e.run.ID, []domain.RunRepo{{WorkspaceID: extra.ID, Name: extra.Name, Path: fixture.dir, Branch: branch, BaseBranch: base.Branch, BaseCommit: base.Head}}); err != nil {
		t.Fatal(err)
	}
	connector := func(member domain.MemberID) *Local {
		return e.srv.ConnectorLocal(ConnectorGrant{Member: member}, "con-test", "Test client", []string{ConnectorScopeRead, ConnectorScopeControl, protocol.ConnectorControlV2})
	}
	caller := connector(e.member.ID)
	params := protocol.RunGitPushParams{RunID: string(e.run.ID), Repo: string(extra.ID), Expected: protocol.RunGitExpected{Branch: branch, Head: head}}
	refuse := func(local *Local, p protocol.RunGitPushParams, code int) {
		t.Helper()
		_, perr := local.Call(ctx, protocol.MethodRunGitPush, repoParams(t, p))
		if perr == nil || perr.Code != code || strings.Contains(perr.Message, bare) {
			t.Fatalf("run.git.push = %v, want code %d", perr, code)
		}
	}
	_, viewer := addMember(t, e, "Viewer", domain.RoleViewer, false)
	refuse(connector(viewer.ID), params, protocol.CodeDenied)
	_, other := addMember(t, e, "Other", domain.RoleAdmin, false)
	refuse(connector(other.ID), params, protocol.CodeDenied)
	bad := params
	bad.Target = protocol.RunGitPushTarget{Remote: "origin", Repository: bare, HeadBranch: "other"}
	refuse(caller, bad, protocol.CodeInvalidParams)
	bad = params
	bad.Expected.Head = ""
	refuse(caller, bad, protocol.CodeInvalidParams)
	bad.Expected.Head = strings.Repeat("0", 40)
	refuse(caller, bad, protocol.CodeConflict)
	repoGit(t, fixture.dir, "checkout", "-b", "another")
	refuse(caller, params, protocol.CodeConflict)
	repoGit(t, fixture.dir, "checkout", branch)
	repoGit(t, fixture.dir, "remote", "set-url", "--push", "origin", t.TempDir())
	refuse(caller, params, protocol.CodeConflict)
	if got := repoGit(t, bare, "branch", "--format=%(refname:short)"); got != base.Branch {
		t.Fatalf("remote branches before publish = %q", got)
	}
	repoGit(t, fixture.dir, "remote", "set-url", "--push", "origin", bare)
	alternate := t.TempDir()
	repoGit(t, alternate, "clone", "--bare", bare, ".")
	repoGit(t, fixture.dir, "config", "url."+alternate+".pushInsteadOf", bare)
	hooks := t.TempDir()
	hook := filepath.Join(hooks, "pre-push")
	const veto = `#!/bin/sh
printf '%s\n' "$1" "$2" > "$0.args"
git ls-remote --get-url "$1" >> "$0.args"
exit 1
`
	if err := os.WriteFile(hook, []byte(veto), 0700); err != nil {
		t.Fatal(err)
	}
	repoGit(t, fixture.dir, "config", "core.hooksPath", hooks)
	refuse(caller, params, protocol.CodeUnavailable)
	recorded, readErr := os.ReadFile(hook + ".args")
	if readErr != nil {
		t.Fatal(readErr)
	}
	name, destinations, _ := strings.Cut(string(recorded), "\n")
	u, parseErr := url.Parse(name)
	if parseErr != nil || !u.IsAbs() || destinations != bare+"\n"+bare+"\n" {
		t.Fatal("pre-push needs a URL that resolves to the reviewed repository")
	}
	repoGit(t, fixture.dir, "config", "--unset", "core.hooksPath")
	value, perr := caller.Call(ctx, protocol.MethodRunGitPush, repoParams(t, params))
	if perr != nil || strings.Contains(string(value), bare) || repoGit(t, bare, "rev-parse", branch) != head {
		t.Fatalf("publish extra repo = %s, %v", value, perr)
	}
	repoGit(t, bare, "symbolic-ref", "HEAD", "refs/heads/"+branch)
	refuse(caller, params, protocol.CodeDenied)
	repoGit(t, fixture.dir, "remote", "set-url", "--push", "origin", "reviewed")
	repoGit(t, fixture.dir, "config", "url."+bare+".insteadOf", "reviewed")
	repoGit(t, fixture.dir, "config", "url."+alternate+".insteadOf", bare)
	refuse(caller, params, protocol.CodeDenied)
	if got := repoGit(t, alternate, "branch", "--format=%(refname:short)"); got != base.Branch {
		t.Fatalf("alternate branches = %q", got)
	}
}
