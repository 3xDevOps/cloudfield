package gitengine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// endedSession is a session of ws1 whose work, one commit on its branch,
// was published and whose checkout was then removed, as at its end.
type endedSession struct {
	e                  *Engine
	repo, fork, commit string
	run                domain.Run
}

func newEndedSession(t *testing.T, id domain.RunID) endedSession {
	t.Helper()
	e := newUnitEngine(t)
	ctx := t.Context()
	repo, err := e.InitWorkspaceRepo(ctx, "ws1")
	if err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws1")
	fork := runCheckoutGit(t, repo, "rev-parse", "refs/heads/main")
	checkout, branch, err := e.CreateRunCheckoutAt(ctx, "ws1", id, fork, "main", domain.DefaultBranchPrefix, "a task", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(checkout, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commit, err := e.CommitAll(ctx, id, "work", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.PublishRunBranch(ctx, id); err != nil {
		t.Fatal(err)
	}
	// A diff watch's snapshot, which keeps the session's history.
	if err = e.writeSnapshotTreeOnce(t, id, checkout); err != nil {
		t.Fatal(err)
	}
	if err = e.RemoveRunCheckout(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(checkout); !os.IsNotExist(err) {
		t.Fatalf("the ended session's checkout is still there: %v", err)
	}
	return endedSession{e: e, repo: repo, fork: fork, commit: commit, run: domain.Run{
		ID: id, WorkspaceID: "ws1", Branch: branch, BaseBranch: "main", BaseCommit: fork,
	}}
}

// commitOn makes a commit with one new file on branch of repo, from from.
func commitOn(t *testing.T, repo, from, branch, file string) string {
	t.Helper()
	work := filepath.Join(t.TempDir(), "work")
	runCheckoutGit(t, t.TempDir(), "clone", "--quiet", repo, work)
	runCheckoutGit(t, work, "checkout", "--quiet", "-B", "next", from)
	if err := os.WriteFile(filepath.Join(work, file), []byte(file+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, work, "add", "-A")
	runCheckoutGit(t, work, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--quiet", "-m", file)
	runCheckoutGit(t, work, "push", "--quiet", "--force", "origin", "HEAD:refs/heads/"+branch)
	return runCheckoutGit(t, work, "rev-parse", "HEAD")
}

func (s endedSession) reopen(t *testing.T) ReopenedCheckout {
	t.Helper()
	got, err := s.e.ReopenRunCheckout(t.Context(), &s.run, map[domain.WorkspaceID]string{"ws1": "https://git.example.test/acme/app.git"}, false, false, "")
	if err != nil {
		t.Fatalf("ReopenRunCheckout: %v", err)
	}
	if len(got) != 1 || got[0].Key != s.run.ID {
		t.Fatalf("ReopenRunCheckout = %+v, want the main repository alone", got)
	}
	return got[0]
}

// checkedOut asserts a new checkout on the session's branch at commit, with
// the fork point and origin the session had.
func (s endedSession) checkedOut(t *testing.T, commit string) string {
	t.Helper()
	checkout, err := s.e.checkoutPath(s.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := runCheckoutGit(t, checkout, "symbolic-ref", "HEAD"); got != "refs/heads/"+s.run.Branch {
		t.Errorf("HEAD is %s, want the session's branch %s", got, s.run.Branch)
	}
	if got := runCheckoutGit(t, checkout, "rev-parse", "HEAD"); got != commit {
		t.Errorf("HEAD is at %s, want %s", got, commit)
	}
	if got := runCheckoutGit(t, checkout, "config", cfgBase); got != s.fork {
		t.Errorf("%s = %s, want the fork point %s", cfgBase, got, s.fork)
	}
	if got := runCheckoutGit(t, checkout, "remote", "get-url", "origin"); got != "https://git.example.test/acme/app.git" {
		t.Errorf("origin = %s", got)
	}
	meta, err := s.e.readRunMeta(s.run.ID)
	if err != nil || meta.Base != s.fork || meta.Branch != s.run.Branch || meta.BaseBranch != "main" {
		t.Errorf("identity = %+v, %v; want the fork point %s on %s", meta, err, s.fork, s.run.Branch)
	}
	if status := runCheckoutGit(t, checkout, "status", "--porcelain"); status != "" {
		t.Errorf("the new checkout has changes: %s", status)
	}
	return checkout
}

func (s endedSession) branch(t *testing.T) string {
	t.Helper()
	return readRefBestEffort(t.Context(), s.e, s.repo, "refs/heads/"+s.run.Branch)
}

func TestReopenBuildsOnTheBranchTipAndKeepsTheForkPoint(t *testing.T) {
	s := newEndedSession(t, "run-tip")
	commitOn(t, s.repo, s.fork, "main", "upstream.txt")
	got := s.reopen(t)
	if got.How != ReopenAtTip || got.At != s.commit || got.Published != s.commit {
		t.Fatalf("reopened %+v, want the tip %s the session published", got, s.commit)
	}
	checkout := s.checkedOut(t, s.commit)
	if _, err := os.Stat(filepath.Join(checkout, "work.txt")); err != nil {
		t.Errorf("the session's work is not in the checkout: %v", err)
	}
	if _, err := os.Stat(filepath.Join(checkout, "upstream.txt")); err == nil {
		t.Error("the checkout holds a commit of the base branch made after the fork point")
	}
}

// A server killed while it puts a reopened checkout on its branch leaves no
// checkout at the checkout's path: the reopen after its restart makes a
// whole one again instead of reusing what was half made.
func TestAReopenCutShortByACrashIsMadeAgain(t *testing.T) {
	s := newEndedSession(t, "run-crashed")
	dir := t.TempDir()
	crashed := filepath.Join(dir, "checkouts")
	// A copy of the checkouts as they are when the clone is put on its
	// branch is what a server killed right then leaves.
	useGitWrapper(t, s.e, filepath.Join(dir, "git"),
		"case \" $* \" in *\" checkout -B \"*) [ -e '"+crashed+"' ] || ( PATH=/usr/bin:/bin; cp -a '"+s.e.cfg.CheckoutsDir+"' '"+crashed+"' );; esac")
	s.reopen(t)
	if _, err := os.Stat(crashed); err != nil {
		t.Fatalf("the reopen never put a clone on its branch: %v", err)
	}

	restarted, err := newConfiguredEngine(Config{ReposDir: s.e.cfg.ReposDir, CheckoutsDir: crashed})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	if leftovers, _ := filepath.Glob(filepath.Join(crashed, "*"+reopenStaging)); len(leftovers) != 0 {
		t.Errorf("the restart left the unfinished reopen %v", leftovers)
	}
	s.e = restarted
	if got := s.reopen(t); got.How != ReopenAtTip {
		t.Fatalf("reopen after the crash = %+v, want a new checkout at the tip", got)
	}
	s.checkedOut(t, s.commit)
}

func TestReopenExcludesIntegratedUpstreamWork(t *testing.T) {
	s := newEndedSession(t, "run-rebased")
	s.reopen(t)
	checkout := s.checkedOut(t, s.commit)
	integrated := commitOn(t, s.repo, s.fork, "main", "upstream.txt")
	runCheckoutGit(t, checkout, "fetch", s.repo, "main:refs/remotes/origin/main")
	runCheckoutGit(t, checkout, "-c", "user.name=Agent", "-c", "user.email=agent@example.com", "rebase", "origin/main")
	rebased := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	if _, err := s.e.PublishRunBranch(t.Context(), s.run.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.e.RemoveRunCheckout(t.Context(), s.run.ID); err != nil {
		t.Fatal(err)
	}
	latest := commitOn(t, s.repo, integrated, "main", "later.txt")
	s.reopen(t)
	s.checkedOut(t, rebased)
	if tip := s.e.upstreamTip(checkout, "main"); tip != latest {
		t.Fatalf("origin/main = %s, want %s", tip, latest)
	}
	patch, err := s.e.RunPatch(t.Context(), s.run.ID, PatchRequest{})
	if err != nil || patch.Base != integrated || !strings.Contains(patch.Text, "work.txt") || strings.Contains(patch.Text, "upstream.txt") {
		t.Fatalf("reopened changes = %+v, %v; want only the session edit", patch, err)
	}
}

func TestReopenOfAMovedBranchStartsAtItsNewTip(t *testing.T) {
	s := newEndedSession(t, "run-moved")
	pushed := commitOn(t, s.repo, s.commit, s.run.Branch, "pushed.txt")
	got := s.reopen(t)
	if got.How != ReopenAtTip || got.At != pushed || got.Published != s.commit {
		t.Fatalf("reopened %+v, want the new tip %s and the published %s", got, pushed, s.commit)
	}
	s.checkedOut(t, pushed)
}

// A session reopened on a branch a person pushed to ends again: its
// evidence holds the person's file, which the new checkout was given, and
// what it commits there, with git or at its end, publishes.
func TestAReopenedSessionEndsAgainOnABranchAPersonPushedTo(t *testing.T) {
	s := newEndedSession(t, "run-again")
	pushed := commitOn(t, s.repo, s.commit, s.run.Branch, "person.txt")
	s.reopen(t)
	checkout := s.checkedOut(t, pushed)
	ctx := t.Context()
	if err := s.e.writeSnapshotTreeOnce(t, s.run.ID, checkout); err != nil {
		t.Fatal(err)
	}
	if _, err := s.e.CaptureEvidence(ctx, s.run.ID, "packet-again"); err != nil {
		t.Fatalf("evidence of the reopened session: %v", err)
	}
	for _, file := range []string{"agent.txt", "end.txt"} {
		if err := os.WriteFile(filepath.Join(checkout, file), []byte(file+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runCheckoutGit(t, checkout, "add", "agent.txt")
	runCheckoutGit(t, checkout, "-c", "user.name=Agent", "-c", "user.email=agent@example.com", "commit", "--quiet", "-m", "agent")
	commit, err := s.e.CommitAll(ctx, s.run.ID, "end", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatalf("commit at the end of the reopened session: %v", err)
	}
	if _, err = s.e.PublishRunBranch(ctx, s.run.ID); err != nil {
		t.Fatalf("publish the reopened session's branch: %v", err)
	}
	if tip := s.branch(t); tip != commit {
		t.Errorf("the published branch is at %q, want %s", tip, commit)
	}
	if err = s.e.RemoveRunCheckout(ctx, s.run.ID); err != nil {
		t.Fatalf("remove the reopened checkout at the end: %v", err)
	}
}

func TestReopenOfADeletedBranchMakesItAgainAtTheLastPublish(t *testing.T) {
	s := newEndedSession(t, "run-deleted")
	runCheckoutGit(t, s.repo, "update-ref", "-d", "refs/heads/"+s.run.Branch)
	got := s.reopen(t)
	if got.How != ReopenRecreated || got.At != s.commit {
		t.Fatalf("reopened %+v, want the branch made again at %s", got, s.commit)
	}
	if tip := s.branch(t); tip != s.commit {
		t.Errorf("the workspace's branch is at %q, want %s", tip, s.commit)
	}
	s.checkedOut(t, s.commit)
}

func TestReopenWithNothingPublishedLeftStartsAtTheForkPoint(t *testing.T) {
	s := newEndedSession(t, "run-lost")
	runCheckoutGit(t, s.repo, "update-ref", "-d", "refs/heads/"+s.run.Branch)
	store, err := s.e.snapshotStorePath(s.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(store); err != nil {
		t.Fatal(err)
	}
	s.run.LastCommit = strings.Repeat("a", 40)
	got := s.reopen(t)
	if got.How != ReopenAtForkPoint || got.At != s.fork {
		t.Fatalf("reopened %+v, want the fork point %s", got, s.fork)
	}
	if tip := s.branch(t); tip != s.fork {
		t.Errorf("the workspace's branch is at %q, want the fork point %s", tip, s.fork)
	}
	s.checkedOut(t, s.fork)
}

// Every repository of a session is reopened, or none: a failure in one
// leaves no new checkout of the others behind.
func TestReopenTakesEveryRepositoryOrNone(t *testing.T) {
	s := newEndedSession(t, "run-two")
	ctx := t.Context()
	key := domain.RepoKey(s.run.ID, 1)
	extra, branch, err := s.e.CreateRunCheckoutAt(ctx, "ws1", key, s.fork, "main", domain.DefaultBranchPrefix, "a task", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.e.RemoveRunCheckout(ctx, key); err != nil {
		t.Fatal(err)
	}
	s.run.Extras = []domain.RunRepo{{WorkspaceID: "ws1", Name: "extra", Branch: "bad..branch", BaseBranch: "main", BaseCommit: s.fork, Key: key}}
	if _, err = s.e.ReopenRunCheckout(ctx, &s.run, nil, false, false, ""); err == nil || !strings.Contains(err.Error(), `repo "extra"`) {
		t.Fatalf("ReopenRunCheckout with a bad extra branch = %v", err)
	}
	main, err := s.e.checkoutPath(s.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(main); !os.IsNotExist(err) {
		t.Errorf("a failed reopen left the main repository's new checkout: %v", err)
	}
	s.run.Extras[0].Branch = branch
	got, err := s.e.ReopenRunCheckout(ctx, &s.run, nil, false, false, "")
	if err != nil || len(got) != 2 || got[0].At != s.commit || got[1] != (ReopenedCheckout{Key: key, How: ReopenAtTip, Path: extra, At: s.fork}) {
		t.Fatalf("ReopenRunCheckout = %+v, %v; want both repositories at their tips", got, err)
	}
	if head := runCheckoutGit(t, extra, "rev-parse", "--abbrev-ref", "HEAD"); head != branch {
		t.Errorf("the extra repository is on %s, want %s", head, branch)
	}
}

// A checkout still on disk may hold work no commit carries: it is used as
// it is, and dropping what the reopen made leaves it there.
func TestReopenReusesACheckoutStillOnDisk(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	repo, err := e.InitWorkspaceRepo(ctx, "ws1")
	if err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws1")
	fork := runCheckoutGit(t, repo, "rev-parse", "refs/heads/main")
	checkout, branch, err := e.CreateRunCheckoutAt(ctx, "ws1", "run-kept", fork, "main", domain.DefaultBranchPrefix, "a task", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(checkout, "unsaved.txt"), []byte("unsaved\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitOn(t, repo, fork, branch, "pushed.txt")
	run := domain.Run{ID: "run-kept", WorkspaceID: "ws1", Branch: branch, BaseBranch: "main", BaseCommit: fork}
	got, err := e.ReopenRunCheckout(ctx, &run, nil, false, false, "")
	if err != nil || len(got) != 1 || got[0].How != ReopenReused {
		t.Fatalf("ReopenRunCheckout = %+v, %v; want the checkout reused", got, err)
	}
	if err = e.DropReopenedCheckout(ctx, got); err != nil {
		t.Fatal(err)
	}
	if head := runCheckoutGit(t, checkout, "rev-parse", "HEAD"); head != fork {
		t.Errorf("the reused checkout moved to %s", head)
	}
	if _, err = os.Stat(filepath.Join(checkout, "unsaved.txt")); err != nil {
		t.Errorf("the reused checkout lost its work: %v", err)
	}
}

// A start that fails before the agent removes the checkout the reopen made
// and the branch it made again, unless a push moved that branch since.
func TestDroppingAReopenRemovesWhatItMade(t *testing.T) {
	s := newEndedSession(t, "run-drop")
	runCheckoutGit(t, s.repo, "update-ref", "-d", "refs/heads/"+s.run.Branch)
	got := s.reopen(t)
	checkout := s.checkedOut(t, s.commit)
	if err := s.e.DropReopenedCheckout(t.Context(), Reopened{got}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(checkout); !os.IsNotExist(err) {
		t.Errorf("the checkout the reopen made is still there: %v", err)
	}
	if _, err := s.e.readRunMeta(s.run.ID); err == nil {
		t.Error("the identity of the checkout the reopen made is still there")
	}
	if tip := s.branch(t); tip != "" {
		t.Errorf("the branch the reopen made again is still at %s", tip)
	}

	got = s.reopen(t)
	pushed := commitOn(t, s.repo, s.commit, s.run.Branch, "pushed.txt")
	if err := s.e.DropReopenedCheckout(t.Context(), Reopened{got}); err != nil {
		t.Fatal(err)
	}
	if tip := s.branch(t); tip != pushed {
		t.Errorf("the branch a push moved is at %q, want %s", tip, pushed)
	}
}

// fakeDisks records the prepared disk each checkout disk is cut over.
type fakeDisks struct{ cut, kept []string }

func (d *fakeDisks) NewCheckoutDisk(_ context.Context, key string, _ int64, _ func(context.Context) (uint64, error), _ func(context.Context, string) error, path string) (string, error) {
	d.cut = append(d.cut, key)
	return "prepared:" + key, os.WriteFile(path, nil, 0o600)
}

func (d *fakeDisks) KeepCheckoutDisk(_ context.Context, _, _, key string, _ int64, _ func(context.Context) (uint64, error), _ func(context.Context, string) error) error {
	d.kept = append(d.kept, key)
	return nil
}

func (d *fakeDisks) KeptCheckoutDisks(string) ([]string, error) { return nil, nil }

func (d *fakeDisks) ForgetCheckoutDisks(string) error { return nil }

// A checkout in a VM is cut over the prepared disk of its base branch's
// head, which the server keeps, and its first boot moves it to the tip; a
// subsession's, whose base is its parent's branch, is cut at its fork
// point. Either way the fork point stays the session's own.
func TestAReopenedVMCheckoutIsCutOverItsBaseBranchHead(t *testing.T) {
	s := newEndedSession(t, "run-vm")
	head := commitOn(t, s.repo, s.fork, "main", "upstream.txt")
	disks := &fakeDisks{}
	s.e.cfg.VM = &VM{Disks: disks}
	for _, tc := range []struct {
		name, baseBranch, cut string
	}{{"session", "main", head}, {"subsession", "cloudfield/run-parent-1", s.fork}} {
		t.Run(tc.name, func(t *testing.T) {
			s.run.BaseBranch = tc.baseBranch
			got := s.reopen(t)
			if got.How != ReopenAtTip || got.At != s.commit {
				t.Fatalf("reopened %+v, want the tip %s", got, s.commit)
			}
			id, ok, err := s.e.VMCheckout(s.run.ID, 1000, 1000)
			if err != nil || !ok || id.Head != s.commit || id.Base != s.fork || id.Branch != s.run.Branch {
				t.Fatalf("VMCheckout = %+v, %v, %v; want head %s over the fork point %s", id, ok, err, s.commit, s.fork)
			}
			checkout, err := s.e.checkoutPath(s.run.ID)
			if err != nil {
				t.Fatal(err)
			}
			disks.cut, disks.kept = nil, nil
			if _, _, _, err = s.e.VMCheckoutDisk(t.Context(), checkout, "/workspace", 1000, 1000); err != nil {
				t.Fatal(err)
			}
			want := "checkout-ws1-" + tc.cut + "-1000-1000"
			if len(disks.cut) != 1 || disks.cut[0] != want {
				t.Errorf("cut over %v, want %s", disks.cut, want)
			}
			if tc.name == "session" && (len(disks.kept) != 1 || disks.kept[0] != want) {
				t.Errorf("kept %v, want the base branch's head %s", disks.kept, want)
			}
			// As a VM that was never made, so the next case cuts again.
			if err = errors.Join(os.RemoveAll(checkout), os.Remove(checkout+".json")); err != nil {
				t.Fatal(err)
			}
		})
	}
}
