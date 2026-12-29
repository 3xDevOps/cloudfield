package gitengine

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/shellquote"
)

// A diff watch publishes the HEAD it checked: when the branch and the
// checkout's HEAD both move between the watch's read of HEAD and its
// publish, the publish moves the branch nowhere, and the next check reads
// the new HEAD.
func TestAWatchPublishesTheHEADItChecked(t *testing.T) {
	dir := t.TempDir()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(dir, "git")
	if err = os.WriteFile(wrapper, []byte("#!/bin/sh\nexec '"+realGit+"' \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e, told, repo := boundEngineWith(t, wrapper)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "reset", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = e.StartDiffWatch(ctx, "ws1", "run1"); err != nil {
		t.Fatal(err)
	}
	ref := "refs/heads/" + branch
	first := commitRandom(t, checkout, "small.bin", 100)
	waitFor(t, func() bool { return runCheckoutGit(t, repo, "rev-parse", ref) == first })
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	// Once armed, the next read of the branch by a publish, which follows the
	// watch's read of HEAD, first moves the branch on and resets the
	// checkout to the tip published before.
	armed, moved := filepath.Join(dir, "armed"), filepath.Join(dir, "moved")
	script := "#!/bin/sh\n" +
		"if [ -f '" + armed + "' ]; then case \" $* \" in *\" -C " + repo + " \"*\" rev-parse --verify --quiet " + ref + " \"*)\n" +
		"rm -f '" + armed + "'\n" +
		"tip=$('" + realGit + "' -C '" + repo + "' -c user.name=Test -c user.email=test@example.com commit-tree -p " + ref + " -m moved " + ref + "^{tree})\n" +
		"'" + realGit + "' -C '" + repo + "' update-ref " + ref + " \"$tip\"\n" +
		"echo \"$tip\" > '" + moved + "'\n" +
		"'" + realGit + "' -C '" + checkout + "' reset --quiet --hard " + first + "\n" +
		";; esac; fi\nexec '" + realGit + "' \"$@\"\n"
	replaceWrapper(t, wrapper, script)
	commitRandom(t, checkout, "big.bin", 100_000)
	waitFor(t, func() bool { return told.tries() > 0 })
	if err = os.WriteFile(armed, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { _, statErr := os.Stat(moved); return statErr == nil })
	e.StopDiffWatch("run1")
	data, err := os.ReadFile(moved)
	if err != nil {
		t.Fatal(err)
	}
	want := string(data[:len(data)-1])
	if tip := runCheckoutGit(t, repo, "rev-parse", ref); tip != want {
		t.Fatalf("%s = %s, want %s, where it moved between the watch's read of HEAD and its publish", branch, tip, want)
	}
}

// A publish moves the branch only from the tip the session published or by
// a fast-forward: a branch moved to a tip the HEAD does not descend from,
// just before the publish reads it, stays there.
func TestAPublishMovesTheBranchOnlyFromItsOwnTipOrForward(t *testing.T) {
	dir := t.TempDir()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(dir, "git")
	if err = os.WriteFile(wrapper, []byte("#!/bin/sh\nexec '"+realGit+"' \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e, _, repo := boundEngineWith(t, wrapper)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "forward", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = e.StartDiffWatch(ctx, "ws1", "run1"); err != nil {
		t.Fatal(err)
	}
	ref := "refs/heads/" + branch
	first := commitRandom(t, checkout, "small.bin", 100)
	waitFor(t, func() bool { return runCheckoutGit(t, repo, "rev-parse", ref) == first })
	// Once armed, the next read of the branch by a publish first moves the
	// branch to a commit of its own on the published tip.
	armed, moved := filepath.Join(dir, "armed"), filepath.Join(dir, "moved")
	script := "#!/bin/sh\n" +
		"if [ -f '" + armed + "' ]; then case \" $* \" in *\" -C " + repo + " \"*\" rev-parse --verify --quiet " + ref + " \"*)\n" +
		"rm -f '" + armed + "'\n" +
		"tip=$('" + realGit + "' -C '" + repo + "' -c user.name=Test -c user.email=test@example.com commit-tree -p " + ref + " -m moved " + ref + "^{tree})\n" +
		"'" + realGit + "' -C '" + repo + "' update-ref " + ref + " \"$tip\"\n" +
		"echo \"$tip\" > '" + moved + "'\n" +
		";; esac; fi\nexec '" + realGit + "' \"$@\"\n"
	replaceWrapper(t, wrapper, script)
	if err = os.WriteFile(armed, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	commitRandom(t, checkout, "next.bin", 100)
	waitFor(t, func() bool { _, statErr := os.Stat(moved); return statErr == nil })
	e.StopDiffWatch("run1")
	data, err := os.ReadFile(moved)
	if err != nil {
		t.Fatal(err)
	}
	want := string(data[:len(data)-1])
	if tip := runCheckoutGit(t, repo, "rev-parse", ref); tip != want {
		t.Fatalf("%s = %s, want %s, the tip it moved to before the publish read it", branch, tip, want)
	}
}

// A session whose HEAD moves off its fork point onto an unrelated commit
// before its first publish has it published: the branch's creation tip is
// the session's own.
func TestAPublishMovesTheBranchFromItsCreationTip(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "elsewhere", "")
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "checkout", "--quiet", "--orphan", "other")
	head := commitRandom(t, checkout, "other.bin", 100)
	runCheckoutGit(t, checkout, "checkout", "--quiet", "-B", branch, head)
	if got, pubErr := e.PublishRunBranch(ctx, "run1"); pubErr != nil || got != head {
		t.Fatalf("PublishRunBranch = %q, %v; want %s", got, pubErr, head)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); tip != head {
		t.Fatalf("%s = %s, want %s", branch, tip, head)
	}
}

// A session with no record of its published tip, as one older than the
// record, whose branch the server's publish moved to its tip gets that
// tip as its own, and publishes an amend of it. A tip a push moved the
// branch to does not count.
func TestASessionWithNoRecordSeedsItsPublishedTip(t *testing.T) {
	for name, wantOwn := range map[string]bool{"published": true, "pushed": false} {
		t.Run(name, func(t *testing.T) {
			e, _, repo := boundEngine(t)
			ctx := t.Context()
			checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "seed", "")
			if err != nil {
				t.Fatal(err)
			}
			ref := "refs/heads/" + branch
			first := commitRandom(t, checkout, "small.bin", 100)
			if name == "published" {
				// The publish before the record: a fetch from the session's store.
				_, store, stageErr := e.checkoutHeadSource(ctx, "run1", checkout, ref)
				if stageErr != nil {
					t.Fatal(stageErr)
				}
				runCheckoutGit(t, repo, "fetch", "--quiet", store, "+"+ref+":"+ref)
				if subject := runCheckoutGit(t, repo, "reflog", "show", "-n", "1", "--format=%gs", ref); !strings.HasPrefix(subject, "fetch --quiet "+store+" +") {
					t.Fatalf("the publish's reflog entry reads %q", subject)
				}
			} else {
				runCheckoutGit(t, checkout, "push", "--quiet", repo, "HEAD:"+ref)
				if subject := runCheckoutGit(t, repo, "reflog", "show", "-n", "1", "--format=%gs", ref); subject != "push" {
					t.Fatalf("the push's reflog entry reads %q", subject)
				}
			}
			if tip := runCheckoutGit(t, repo, "rev-parse", ref); tip != first {
				t.Fatalf("%s = %s, want %s", branch, tip, first)
			}
			runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "commit", "--quiet", "--amend", "-m", "amended")...)
			amend := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
			_, err = e.PublishRunBranch(ctx, "run1")
			want := first
			if wantOwn {
				want = amend
				if err != nil {
					t.Fatalf("PublishRunBranch of the amend: %v", err)
				}
			} else if !errors.Is(err, errNotForward) {
				t.Fatalf("PublishRunBranch of the amend = %v, want it refused", err)
			}
			if tip := runCheckoutGit(t, repo, "rev-parse", ref); tip != want {
				t.Fatalf("%s = %s, want %s", branch, tip, want)
			}
		})
	}
}

// The publish of a session's branch logs the message the record is seeded
// from.
func TestAPublishLogsTheMessageTheRecordIsSeededFrom(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "logged", "")
	if err != nil {
		t.Fatal(err)
	}
	commitRandom(t, checkout, "small.bin", 100)
	if _, err = e.PublishRunBranch(ctx, "run1"); err != nil {
		t.Fatal(err)
	}
	if subject := runCheckoutGit(t, repo, "reflog", "show", "-n", "1", "--format=%gs", "refs/heads/"+branch); subject != "cloudfield: publish session run1" {
		t.Fatalf("the publish's reflog entry reads %q", subject)
	}
}

// A publish refused because the branch is at a tip the session did not
// publish, and its HEAD does not contain, tells the session once per tip
// and HEAD, with a command that replaces the branch with the HEAD.
func TestARefusedMoveTellsTheSessionOnceWithACommandThatWorks(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "team's data")
	told := &toldRuns{bodies: map[string]string{}}
	e, err := New(Config{ReposDir: filepath.Join(dir, "repos"), CheckoutsDir: filepath.Join(dir, "checkouts"), TellRun: told.tell})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	repo, err := e.InitWorkspaceRepo(t.Context(), "ws1")
	if err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws1")
	ctx := t.Context()
	base := runCheckoutGit(t, repo, "rev-parse", "refs/heads/main")
	checkout, branch, err := e.CreateNamedRunCheckoutAt(ctx, "ws1", "run1", base, "main", "Team/Brién", "", false)
	if err != nil {
		t.Fatal(err)
	}
	ref := "refs/heads/" + branch
	commitRandom(t, checkout, "small.bin", 100)
	if _, err = e.PublishRunBranch(ctx, "run1"); err != nil {
		t.Fatal(err)
	}
	moved := runCheckoutGit(t, repo, append(strings.Fields(testAuthor), "commit-tree", "-p", ref, "-m", "moved", ref+"^{tree}")...)
	runCheckoutGit(t, repo, "update-ref", ref, moved)
	runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "commit", "--quiet", "--amend", "-m", "amended")...)
	head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	for range 2 {
		if _, err = e.PublishRunBranch(ctx, "run1"); !errors.Is(err, errNotForward) {
			t.Fatalf("PublishRunBranch = %v, want it refused", err)
		}
	}
	command := "sudo git -C " + shellquote.Quote(repo) + " update-ref " + shellquote.Quote(ref) + " " + head + " " + moved
	want := "Cloudfield did not publish branch " + branch + ": it is at " + moved + ", which this session did not publish, and the session's HEAD " + head +
		" does not contain it. The commits stay in the session. To replace the branch with the session's HEAD, an operator runs on the server the command below; the commits at " + moved + " that " + head +
		" lacks then leave the branch, and stay in its reflog. If git reports a missing object, the session's next publish copies the commits again:\n" + command
	if got := told.messages(); len(got) != 1 || got[0] != want {
		t.Fatalf("the session was told %q, want once:\n%s", got, want)
	}
	if out, runErr := exec.Command("sh", "-c", strings.TrimPrefix(command, "sudo ")).CombinedOutput(); runErr != nil {
		t.Fatalf("%s: %v: %s", command, runErr, out)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", ref); tip != head {
		t.Fatalf("%s = %s after the command, want %s", branch, tip, head)
	}
}

// When the checkout's HEAD moves between the watch's read of HEAD and its
// publish, the watch does not take the HEAD it read for the one published:
// a return to that HEAD afterwards is published too.
func TestAWatchDoesNotTakeAMovedHEADForTheOneItChecked(t *testing.T) {
	dir := t.TempDir()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(dir, "git")
	if err = os.WriteFile(wrapper, []byte("#!/bin/sh\nexec '"+realGit+"' \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e, _, repo := boundEngineWith(t, wrapper)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "moved", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = e.StartDiffWatch(ctx, "ws1", "run1"); err != nil {
		t.Fatal(err)
	}
	ref := "refs/heads/" + branch
	first := commitRandom(t, checkout, "small.bin", 100)
	waitFor(t, func() bool { return runCheckoutGit(t, repo, "rev-parse", ref) == first })
	other := runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "commit-tree", "-p", first, "-m", "other", first+"^{tree}")...)
	// Once armed, the next read of the branch by a publish, which follows the
	// watch's read of HEAD, first moves the checkout's HEAD to other; the
	// next move of the branch by a publish then moves the checkout's HEAD
	// back to what the watch read.
	armed, checkedFile, back := filepath.Join(dir, "armed"), filepath.Join(dir, "checked"), filepath.Join(dir, "back")
	script := "#!/bin/sh\n" +
		"if [ -f '" + armed + "' ]; then case \" $* \" in *\" -C " + repo + " \"*\" rev-parse --verify --quiet " + ref + " \"*)\n" +
		"rm -f '" + armed + "'\n" +
		"'" + realGit + "' -C '" + checkout + "' rev-parse HEAD > '" + checkedFile + "'\n" +
		"'" + realGit + "' -C '" + checkout + "' reset --quiet --hard " + other + "\n" +
		"touch '" + back + "'\n" +
		";; esac; fi\n" +
		"if [ -f '" + back + "' ]; then case \" $* \" in *\" -C " + repo + " \"*\" update-ref -m cloudfield: publish session \"*)\n" +
		"rm -f '" + back + "'\n" +
		"'" + realGit + "' \"$@\"; rc=$?\n" +
		"'" + realGit + "' -C '" + checkout + "' reset --quiet --hard \"$(cat '" + checkedFile + "')\"\n" +
		"exit $rc\n" +
		";; esac; fi\nexec '" + realGit + "' \"$@\"\n"
	replaceWrapper(t, wrapper, script)
	if err = os.WriteFile(armed, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	checked := commitRandom(t, checkout, "next.bin", 100)
	waitFor(t, func() bool {
		_, armErr := os.Stat(armed)
		_, backErr := os.Stat(back)
		return os.IsNotExist(armErr) && os.IsNotExist(backErr)
	})
	// The watch publishes the return on a later check of its own.
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if runCheckoutGit(t, repo, "rev-parse", ref) == checked {
			break
		}
	}
	e.StopDiffWatch("run1")
	if tip := runCheckoutGit(t, repo, "rev-parse", ref); tip != checked {
		t.Fatalf("%s = %s, want %s, the HEAD the checkout returned to", branch, tip, checked)
	}
}

// replaceWrapper puts script in place of the git wrapper at path in one
// rename: writing over a file a running watch may be executing fails the
// exec with "text file busy".
func replaceWrapper(t *testing.T, path, script string) {
	t.Helper()
	next := path + ".next"
	if err := os.WriteFile(next, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next, path); err != nil {
		t.Fatal(err)
	}
}
