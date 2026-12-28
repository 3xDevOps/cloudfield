package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	mirrorservice "github.com/cloudfield-ai/cloudfield/internal/mirror"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestWorkspaceBranchesIncludesSessionButNotTagOrPrivateRef(t *testing.T) {
	e, engine, source, commit := workspaceImportEnv(t, true)
	repo, err := engine.InitWorkspaceRepo(t.Context(), e.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	workspaceImportGit(t, source, "push", repo, "HEAD:refs/heads/cloudfield/Topic", "HEAD:refs/tags/refs/heads/cloudfield/missing")
	workspaceImportGit(t, repo, "update-ref", "refs/cloudfield/cloudfield/hidden", commit)
	p := protocol.WorkspaceBranchesParams{WorkspaceID: string(e.ws.ID), Query: "cloudfield"}
	raw, perr := callJSON(t, e, e.member.ID, protocol.MethodWorkspaceBranches, p)
	var result protocol.WorkspaceBranchesResult
	if perr != nil || json.Unmarshal(raw, &result) != nil || !slices.Equal(result.Branches, []protocol.WorkspaceBranch{{Name: "cloudfield/Topic"}}) {
		t.Fatalf("workspace branches = %s, %v", raw, perr)
	}
	var refs strings.Builder
	for i := range 51 {
		fmt.Fprintf(&refs, "create refs/heads/review/%02d %s\n", i, commit)
	}
	cmd := exec.CommandContext(t.Context(), "git", "-C", repo, "update-ref", "--stdin")
	cmd.Stdin, cmd.Env = strings.NewReader(refs.String()), workspaceImportGitEnv()
	if out, seedErr := cmd.CombinedOutput(); seedErr != nil {
		t.Fatalf("seed branches: %v: %s", seedErr, out)
	}
	p.Query = "REVIEW/"
	raw, perr = callJSON(t, e, e.member.ID, protocol.MethodWorkspaceBranches, p)
	if perr != nil || json.Unmarshal(raw, &result) != nil || result.NextPage == 0 {
		t.Fatalf("first page = %s, %v", raw, perr)
	}
	start, err := e.srv.captureBranchStart(t.Context(), e.member.ID, protocol.RunLaunchParams{WorkspaceID: p.WorkspaceID, FromBranch: "review/50"})
	if err != nil || start.Commit != commit || start.Branch != "review/50" {
		t.Fatalf("off-page start = %+v, %v", start, err)
	}
	p.Page, result = result.NextPage, protocol.WorkspaceBranchesResult{}
	raw, perr = callJSON(t, e, e.member.ID, protocol.MethodWorkspaceBranches, p)
	if perr != nil || json.Unmarshal(raw, &result) != nil || result.NextPage != 0 || !slices.Contains(result.Branches, protocol.WorkspaceBranch{Name: start.Branch}) {
		t.Fatalf("last page = %s, %v", raw, perr)
	}
	if _, perr := callJSON(t, e, "nobody", protocol.MethodWorkspaceBranches, p); perr == nil {
		t.Fatal("non-member listed branches")
	}
	params, _ := json.Marshal(p)
	if _, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodWorkspaceBranches, params); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("Assistant listed branches: %v", perr)
	}
	for _, branch := range []string{"cloudfield/missing", "cloudfield/Topic~1", "refs/cloudfield/cloudfield/hidden", "../HEAD"} {
		if _, captureErr := e.srv.captureBranchStart(t.Context(), e.member.ID, protocol.RunLaunchParams{WorkspaceID: p.WorkspaceID, FromBranch: branch}); captureErr == nil {
			t.Fatalf("resolved %q as a branch", branch)
		}
	}
}

type branchGitHub struct {
	*githubRepositoryFixture
	member domain.MemberID
	tip    string
}

func (g *branchGitHub) PullHead(_ context.Context, member domain.MemberID, repo string, n int) (domain.BranchPR, string, error) {
	if member != g.member || repo != "upstream/source" || n != 7 {
		return domain.BranchPR{}, "", fmt.Errorf("unexpected PR lookup %s %s#%d", member, repo, n)
	}
	return domain.BranchPR{Repository: repo, HeadRepository: "fork/source", HeadBranch: "topic", BaseBranch: "release", Number: n}, g.tip, nil
}

func (g *branchGitHub) OpenPulls(context.Context, domain.MemberID, string, string, int) ([]domain.BranchPR, bool, error) {
	return nil, false, fmt.Errorf("expected an exact PR lookup")
}

func TestBranchStartPinsSourceWorkspaceAndForkIndependently(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	source := filepath.Join(root, "source")
	workspaceImportGit(t, root, "init", "--initial-branch=stable", source)
	base := workspaceImportCommit(t, source)
	workspaceImportGit(t, source, "checkout", "-b", "topic")
	topic := workspaceImportCommit(t, source)
	workspaceImportGit(t, source, "checkout", "--detach")
	fork := workspaceImportCommit(t, source)
	workspaceImportGit(t, source, "update-ref", "refs/pull/7/head", fork)
	const url = "https://github.com/upstream/source.git"
	engine, err := gitengine.New(gitengine.Config{
		ReposDir: filepath.Join(root, "repos"), CheckoutsDir: filepath.Join(root, "checkouts"),
		GitConfig: []string{"url." + source + ".insteadOf=" + url, "protocol.https.allow=never"},
		MirrorResolve: func(context.Context, string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("203.0.113.9")}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	gh := &branchGitHub{githubRepositoryFixture: newGitHubRepositoryFixture(), tip: fork}
	var svc *mirrorservice.Service
	e := newTestEnv(t, func(c *Config) {
		svc, err = mirrorservice.New(mirrorservice.Config{Root: filepath.Join(root, "mirrors"), Store: c.Store, Git: engine})
		if err != nil {
			t.Fatal(err)
		}
		c.Services.Mirrors, c.Services.GitHub = svc, gh
	})
	gh.member = e.member.ID
	conf, err := svc.Configure(ctx, e.ws.ID, mirrorservice.ConfigureRequest{Branch: "stable", SourceURL: url, Auth: domain.MirrorAuthPublic})
	if err != nil {
		t.Fatal(err)
	}
	p := protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), FromBranch: "topic"}
	if _, err = e.srv.captureBranchStart(ctx, e.member.ID, p); err == nil {
		t.Fatal("unadopted mirror allowed a branch start")
	}
	if _, err = svc.Adopt(ctx, e.ws.ID, conf.Mirror.Generation, base); err != nil {
		t.Fatal(err)
	}
	repo, err := engine.InitWorkspaceRepo(ctx, e.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	workspaceImportGit(t, repo, "update-ref", "refs/heads/topic", base)
	branches, err := svc.Branches(ctx, e.ws.ID, "TOPIC", 1)
	if err != nil || !slices.Equal(branches.Workspace, []string{"topic"}) || !slices.Equal(branches.Branches, []string{"topic"}) {
		t.Fatalf("ambiguous names lost their source: %+v, %v", branches, err)
	}
	for _, local := range []bool{false, true} {
		want := topic
		if local {
			want = base
		}
		p.FromWorkspace = local
		p.ContinueBranch = false
		start, startErr := e.srv.captureBranchStart(ctx, e.member.ID, p)
		if startErr != nil || start.Commit != want || start.Branch != "topic" || start.CheckedAt.IsZero() {
			t.Fatalf("local=%v: %+v, %v", local, start, startErr)
		}
		p.ContinueBranch = true
		continued, continueErr := e.srv.selectedStart(ctx, e.member.ID, p)
		if continueErr != nil || continued.Commit != want || continued.WorkingBranch != "topic" || continued.Branch != "stable" {
			t.Fatalf("continued local=%v: %+v, %v", local, continued, continueErr)
		}
	}
	query := protocol.WorkspaceBranchesParams{WorkspaceID: p.WorkspaceID, Query: "#7"}
	raw, perr := callJSON(t, e, e.member.ID, protocol.MethodWorkspaceBranches, query)
	var got protocol.WorkspaceBranchesResult
	if perr != nil || json.Unmarshal(raw, &got) != nil || len(got.PullRequests) != 1 || got.PullRequests[0].HeadRepository != "fork/source" {
		t.Fatalf("PR lookup = %s, %v", raw, perr)
	}
	p = protocol.RunLaunchParams{WorkspaceID: p.WorkspaceID, PullRequest: 7}
	start, err := e.srv.captureBranchStart(ctx, e.member.ID, p)
	if err != nil || start.Commit != fork || start.WorkingBranch != "topic" || start.Branch != "release" || start.StartPR == nil || *start.StartPR != got.PullRequests[0] {
		t.Fatalf("fork start = %+v, %v", start, err)
	}
	p.PullRequestRepository = "previous/source"
	if _, staleErr := e.srv.selectedStart(ctx, e.member.ID, p); staleErr == nil || staleErr.Code != protocol.CodeConflict {
		t.Fatalf("stale draft matched the new source's PR #7: %v", staleErr)
	}
	p.PullRequestRepository = "Upstream/Source"
	e.runs.admitInto = e.store
	e.setRoom(false)
	wait := waitEnv{e, t}
	p.IdempotencyKey, p.Wait, p.Task = "pr-7", true, "Review"
	pending, launchErr := wait.launch(e.member.ID, p)
	if launchErr != nil || pending.Waiting == nil {
		t.Fatalf("queue PR: %+v, %v", pending, launchErr)
	}
	pinned := wait.intent(pending.Waiting.ID).Base
	if pinned.Commit != fork || pinned.WorkingBranch != "topic" || pinned.Branch != "release" || pinned.StartPR == nil || pinned.StartPR.HeadRepository != "fork/source" {
		t.Fatalf("lost the PR while waiting: %+v", pinned)
	}
	gh.tip = topic
	if again, replayErr := wait.launch(e.member.ID, p); replayErr != nil || again.Waiting == nil || again.Waiting.ID != pending.Waiting.ID {
		t.Fatalf("replay looked up a moving pull request: %+v, %v", again, replayErr)
	}
	if _, movedErr := e.srv.captureBranchStart(ctx, e.member.ID, p); movedErr == nil || !strings.Contains(movedErr.Error(), "moved") {
		t.Fatalf("accepted a PR whose head moved: %v", movedErr)
	}
	for _, branch := range []string{"stable", "topic"} {
		if sha, lookupErr := engine.WorkspaceBranchCommit(ctx, e.ws.ID, branch); lookupErr != nil || sha != base {
			t.Fatalf("start overwrote %s: %s, %v", branch, sha, lookupErr)
		}
	}
}
