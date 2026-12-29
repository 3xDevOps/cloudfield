package gitengine

import (
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

const testAuthor = "-c user.name=Test -c user.email=test@example.com"

func commitInCheckout(t *testing.T, checkout, message string) string {
	t.Helper()
	runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "commit", "--allow-empty", "-m", message)...)
	return runCheckoutGit(t, checkout, "rev-parse", "HEAD")
}

// spareRepo is a workspace repository with main, and a teammate's clone of
// it whose fetches ask for every ref the server offers.
func spareRepo(t *testing.T) (e *Engine, repo string, fetched func() string) {
	t.Helper()
	e = newUnitEngine(t)
	if _, err := e.InitWorkspaceRepo(t.Context(), "ws1"); err != nil {
		t.Fatalf("InitWorkspaceRepo: %v", err)
	}
	seedBareMain(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	clone := t.TempDir()
	runCheckoutGit(t, clone, "clone", "--quiet", repo, clone)
	return e, repo, func() string {
		t.Helper()
		runCheckoutGit(t, clone, "fetch", "--quiet", "--prune", "origin", "+refs/*:refs/fetched/*")
		offered := runCheckoutGit(t, clone, "ls-remote", "origin")
		for line := range strings.SplitSeq(offered, "\n") {
			if _, ref, _ := strings.Cut(line, "\t"); ref != "HEAD" && !strings.HasPrefix(ref, "refs/heads/") {
				t.Fatalf("the server offers %q to a fetch", ref)
			}
		}
		return runCheckoutGit(t, clone, "for-each-ref", "--format=%(refname)", "refs/fetched")
	}
}

func heads(t *testing.T, repo string) string {
	t.Helper()
	return runCheckoutGit(t, repo, "for-each-ref", "--format=%(refname:short)", "refs/heads")
}

func newSpare(t *testing.T, e *Engine, run domain.RunID) (checkout, branch string) {
	t.Helper()
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	base := runCheckoutGit(t, repo, "rev-parse", "refs/heads/main")
	checkout, branch, err = e.CreateSpareCheckoutAt(t.Context(), "ws1", run, base, "main", domain.DefaultBranchPrefix, "", false)
	if err != nil {
		t.Fatalf("CreateSpareCheckoutAt: %v", err)
	}
	return checkout, branch
}

// A spare session has no branch in the workspace's repository until a
// launch claims it: a teammate's fetch sees nothing when it is made, when
// it publishes what a hook committed, or when it is removed, and after the
// claim sees only the branch a cold launch of that task gets.
func TestASpareHasNoBranchUntilALaunchNamesIt(t *testing.T) {
	e, repo, fetched := spareRepo(t)
	ctx := t.Context()
	_, cold, err := e.CreateRunCheckout(ctx, "ws1", "run-cold1", "main", "Fix login bug", "")
	if err != nil {
		t.Fatalf("CreateRunCheckout: %v", err)
	}
	_, coldNoTask, err := e.CreateRunCheckout(ctx, "ws1", "run-cold2", "main", "", "")
	if err != nil {
		t.Fatalf("CreateRunCheckout: %v", err)
	}
	before := fetched()

	checkout, made := newSpare(t, e, "run-spare1")
	if want := strings.Replace(coldNoTask, "cold2", "spare1", 1); made != want {
		t.Fatalf("the spare's checkout is on %q, want %q, as a launch with no task", made, want)
	}
	if on := runCheckoutGit(t, checkout, "symbolic-ref", "--short", "HEAD"); on != made {
		t.Fatalf("the checkout is on %q, want %q", on, made)
	}
	if got := fetched(); got != before {
		t.Fatalf("a fetch after the spare was made:\n%s\nwant what it saw before:\n%s", got, before)
	}

	hook := commitInCheckout(t, checkout, "a hook's commit")
	published, err := e.PublishRunBranch(ctx, "run-spare1")
	if err != nil || published != hook {
		t.Fatalf("PublishRunBranch of the spare = %q, %v; want %s", published, err, hook)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", spareRef("run-spare1")); tip != hook {
		t.Fatalf("%s is at %s, want the hook's commit %s", spareRef("run-spare1"), tip, hook)
	}
	if got := fetched(); got != before {
		t.Fatalf("a fetch after the spare published:\n%s\nwant what it saw before:\n%s", got, before)
	}

	if err = e.StartDiffWatch(ctx, "ws1", "run-spare1"); err != nil {
		t.Fatalf("StartDiffWatch: %v", err)
	}
	t.Cleanup(func() { e.StopDiffWatch("run-spare1") })
	branch, err := e.NameRunBranch(ctx, "run-spare1", domain.DefaultBranchPrefix, "Fix login bug", "")
	if err != nil {
		t.Fatalf("NameRunBranch: %v", err)
	}
	// The cold launch holds the task's name, so the claim takes the id form.
	if want := cold + "-spare1"; branch != want {
		t.Fatalf("the claimed branch = %q, want %q, as the cold launch got %q", branch, want, cold)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); tip != hook {
		t.Fatalf("%s starts at %s, want what the spare published, %s", branch, tip, hook)
	}
	if refs := runCheckoutGit(t, repo, "for-each-ref", spareRefRoot); refs != "" {
		t.Fatalf("after the claim the spare's ref is still there:\n%s", refs)
	}
	e.mu.Lock()
	watching, registered := e.watches["run-spare1"] != nil, e.registry["run-spare1"].branch
	e.mu.Unlock()
	if !watching || registered != branch {
		t.Fatalf("after the claim: diff watch running = %v under branch %q, want it running under %q", watching, registered, branch)
	}
	if got, want := fetched(), strings.Replace(before, "\nrefs/fetched/heads/main", "\nrefs/fetched/heads/"+branch+"\nrefs/fetched/heads/main", 1); got != want {
		t.Fatalf("a fetch after the claim:\n%s\nwant:\n%s", got, want)
	}

	runCheckoutGit(t, checkout, "branch", "-m", made, branch)
	work := commitInCheckout(t, checkout, "work")
	if published, err = e.PublishRunBranch(ctx, "run-spare1"); err != nil || published != work {
		t.Fatalf("PublishRunBranch of the claimed session = %q, %v; want %s", published, err, work)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); tip != work {
		t.Fatalf("%s is at %s, want the session's commit %s", branch, tip, work)
	}

	// A launch with no task keeps the name the spare's checkout is on.
	_, made = newSpare(t, e, "run-spare2")
	if branch, err = e.NameRunBranch(ctx, "run-spare2", domain.DefaultBranchPrefix, "", ""); err != nil || branch != made {
		t.Fatalf("NameRunBranch with no task = %q, %v; want %q", branch, err, made)
	}
	if _, err = e.NameRunBranch(ctx, "run-cold1", domain.DefaultBranchPrefix, "again", ""); err == nil {
		t.Fatal("NameRunBranch named a session that is not a spare")
	}
}

// The name a launch gets may be a branch somebody pushed. The claim then
// takes it with the session id and leaves theirs alone.
func TestNamingASpareAddsTheIDWhenTheNameIsTaken(t *testing.T) {
	e, repo, _ := spareRepo(t)
	ctx := t.Context()
	newSpare(t, e, "run-spare1")
	names := branchNames(domain.DefaultBranchPrefix, "Fix login bug", "run-spare1")
	theirs := names[0]
	runCheckoutGit(t, repo, "update-ref", "refs/heads/"+theirs, "refs/heads/main")

	branch, err := e.NameRunBranch(ctx, "run-spare1", domain.DefaultBranchPrefix, "Fix login bug", "")
	if want := names[1]; err != nil || branch != want {
		t.Fatalf("NameRunBranch = %q, %v; want %q", branch, err, want)
	}
	if err = e.ReleaseSpareBranch(ctx, "ws1", "run-spare1"); err != nil {
		t.Fatalf("ReleaseSpareBranch: %v", err)
	}
	if got, want := heads(t, repo), theirs+"\nmain"; got != want {
		t.Fatalf("branches after the spare was removed:\n%s\nwant:\n%s", got, want)
	}
}

// Removing a spare leaves no branch and no ref behind, wherever its claim
// stopped: before the branch was made, between the branch and the record,
// or after both with the session never claimed.
func TestRemovingASpareLeavesNoRefWhereverItsClaimStopped(t *testing.T) {
	const run = domain.RunID("run-spare1")
	stops := map[string]func(t *testing.T, e *Engine, repo string){
		"never claimed": func(*testing.T, *Engine, string) {},
		"published a hook's commit": func(t *testing.T, e *Engine, _ string) {
			checkout, err := e.existingCheckoutPath(run)
			if err != nil {
				t.Fatal(err)
			}
			commitInCheckout(t, checkout, "a hook's commit")
			if _, err = e.PublishRunBranch(t.Context(), run); err != nil {
				t.Fatalf("PublishRunBranch: %v", err)
			}
		},
		"the name recorded, the branch not made": func(t *testing.T, e *Engine, repo string) {
			meta, err := e.readRunMeta(run)
			if err != nil {
				t.Fatal(err)
			}
			// Somebody else's branch of that name is not the spare's.
			meta.Claim = "theirs"
			runCheckoutGit(t, repo, "update-ref", "refs/heads/theirs", "refs/heads/main")
			if err = e.writeRunMeta(run, meta); err != nil {
				t.Fatal(err)
			}
		},
		"the branch made, the record not finished": func(t *testing.T, e *Engine, _ string) {
			made, err := e.readRunMeta(run)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = e.NameRunBranch(t.Context(), run, domain.DefaultBranchPrefix, "Fix login bug", ""); err != nil {
				t.Fatalf("NameRunBranch: %v", err)
			}
			meta, err := e.readRunMeta(run)
			if err != nil {
				t.Fatal(err)
			}
			meta.Branch, meta.Spare = made.Branch, true
			if err = e.writeRunMeta(run, meta); err != nil {
				t.Fatal(err)
			}
			// A publish now would bring the hidden ref back, and the
			// removal would take the branch for somebody else's.
			if _, err = e.PublishRunBranch(t.Context(), run); err == nil {
				t.Fatal("a spare whose claim made its branch published again")
			}
		},
		"named, the session never claimed": func(t *testing.T, e *Engine, _ string) {
			if _, err := e.NameRunBranch(t.Context(), run, domain.DefaultBranchPrefix, "Fix login bug", ""); err != nil {
				t.Fatalf("NameRunBranch: %v", err)
			}
		},
	}
	for name, stop := range stops {
		t.Run(name, func(t *testing.T) {
			e, repo, fetched := spareRepo(t)
			ctx := t.Context()
			newSpare(t, e, run)
			if err := e.StartDiffWatch(ctx, "ws1", run); err != nil {
				t.Fatalf("StartDiffWatch: %v", err)
			}
			stop(t, e, repo)
			want := heads(t, repo)
			if name == "the branch made, the record not finished" || name == "named, the session never claimed" {
				want = "main"
			}
			// The second release is the retry of a removal that failed
			// after the first.
			for range 2 {
				if err := e.ReleaseSpareBranch(ctx, "ws1", run); err != nil {
					t.Fatalf("ReleaseSpareBranch: %v", err)
				}
			}
			if got := heads(t, repo); got != want {
				t.Fatalf("branches after the spare was removed:\n%s\nwant:\n%s", got, want)
			}
			if refs := runCheckoutGit(t, repo, "for-each-ref", spareRefRoot); refs != "" {
				t.Fatalf("the spare's ref is still there:\n%s", refs)
			}
			if got := fetched(); strings.Contains(got, "run-") {
				t.Fatalf("a fetch after the spare was removed:\n%s", got)
			}
			e.mu.Lock()
			watching := e.watches[run] != nil
			e.mu.Unlock()
			if watching {
				t.Fatal("the removed spare's diff watch still runs, and would publish again")
			}
			if err := e.RemoveRunCheckout(ctx, run); err != nil {
				t.Fatalf("RemoveRunCheckout: %v", err)
			}
			if err := e.ReleaseSpareBranch(ctx, "ws1", run); err != nil {
				t.Fatalf("ReleaseSpareBranch after the checkout was removed: %v", err)
			}
		})
	}
}
