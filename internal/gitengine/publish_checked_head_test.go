package gitengine

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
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
	if err = os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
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
	if err = os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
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
