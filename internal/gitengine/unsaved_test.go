package gitengine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func TestASubsessionIsSavedOnlyWhenABranchHoldsAllItsWork(t *testing.T) {
	agent := strings.Fields(testAuthor)
	git := func(t *testing.T, dir string, args ...string) string {
		t.Helper()
		return runCheckoutGit(t, dir, append(agent, args...)...)
	}
	mkdir := func(t *testing.T, path string) {
		t.Helper()
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ignore := func(t *testing.T, s carriedSession, lines string) {
		t.Helper()
		writeCarryFile(t, filepath.Join(s.checkout, ".gitignore"), lines)
		git(t, s.checkout, "add", ".gitignore")
		git(t, s.checkout, "commit", "-q", "-m", "ignore")
	}
	// onParent puts the checkout's HEAD on the parent's branch alone.
	onParent := func(t *testing.T, s carriedSession) {
		t.Helper()
		git(t, s.checkout, "push", "-q", s.repo, "HEAD:refs/heads/parent")
	}
	for _, tc := range []struct {
		name string
		// work runs before the branch is published, unless unpublished is
		// set, and after runs once it is.
		work, after func(t *testing.T, s carriedSession)
		unpublished bool
		// unsaved is in the reason, "" when the work is saved.
		unsaved string
		// unsure is set for a place that only may hold work.
		unsure bool
		// ignored are the paths the proof names for the checkout to be
		// kept for.
		ignored []string
	}{
		{name: "published commits"},
		{name: "commits the server never published", unpublished: true, unsaved: "on neither branch"},
		{name: "a commit on the parent's branch alone", unpublished: true, work: onParent},
		{name: "a commit on the parent's branch, with its own branch moved elsewhere", unpublished: true, unsaved: "moved to", work: func(t *testing.T, s carriedSession) {
			onParent(t, s)
			other := git(t, s.checkout, "commit-tree", "-m", "other", "-p", s.base, "HEAD^{tree}")
			git(t, s.checkout, "push", "-q", s.repo, other+":refs/heads/elsewhere")
			git(t, s.repo, "update-ref", "refs/heads/"+s.branch, other)
		}},
		{name: "a commit on the parent's branch, with its own branch deleted", unpublished: true, unsaved: "is gone", work: func(t *testing.T, s carriedSession) {
			onParent(t, s)
			git(t, s.repo, "update-ref", "-d", "refs/heads/"+s.branch)
		}},
		{name: "a file not added", unsaved: "not committed", after: func(t *testing.T, s carriedSession) {
			writeCarryFile(t, filepath.Join(s.checkout, "notes.txt"), "notes")
		}},
		{name: "a change not committed", unsaved: "not committed", after: func(t *testing.T, s carriedSession) {
			writeCarryFile(t, filepath.Join(s.checkout, "work"), "edited")
		}},
		{name: "a change staged and taken back in the file", unsaved: "staged", after: func(t *testing.T, s carriedSession) {
			before, err := os.ReadFile(filepath.Join(s.checkout, "work"))
			if err != nil {
				t.Fatal(err)
			}
			writeCarryFile(t, filepath.Join(s.checkout, "work"), "staged")
			git(t, s.checkout, "add", "work")
			writeCarryFile(t, filepath.Join(s.checkout, "work"), string(before))
		}},
		{name: "a commit made after the publish", unsaved: "on neither branch", after: func(t *testing.T, s carriedSession) {
			commitRandom(t, s.checkout, "later", 8)
		}},
		{name: "a stash", unsaved: "a stash", after: func(t *testing.T, s carriedSession) {
			writeCarryFile(t, filepath.Join(s.checkout, "work"), "stashed")
			git(t, s.checkout, "stash", "-q")
		}},
		{name: "another local branch", unsaved: `local branch "side"`, after: func(t *testing.T, s carriedSession) {
			git(t, s.checkout, "checkout", "-q", "-b", "side")
			commitRandom(t, s.checkout, "side", 8)
			git(t, s.checkout, "checkout", "-q", "-")
		}},
		{name: "a tag at a commit no branch holds", unsaved: `ref "tags/keep"`, after: func(t *testing.T, s carriedSession) {
			git(t, s.checkout, "tag", "keep", git(t, s.checkout, "commit-tree", "-m", "kept", "HEAD^{tree}"))
		}},
		{name: "a linked worktree outside the checkout", unsaved: "linked worktree", unsure: true, after: func(t *testing.T, s carriedSession) {
			git(t, s.checkout, "worktree", "add", "-q", "--detach", filepath.Join(t.TempDir(), "wt"))
		}},
		{name: "a change the index hides", unsaved: "git shows no changes", unsure: true, after: func(t *testing.T, s carriedSession) {
			git(t, s.checkout, "update-index", "--assume-unchanged", "work")
			writeCarryFile(t, filepath.Join(s.checkout, "work"), "hidden")
		}},
		{name: "an ignored file", ignored: []string{".env"}, work: func(t *testing.T, s carriedSession) {
			ignore(t, s, ".env\n")
			writeCarryFile(t, filepath.Join(s.checkout, ".env"), "NOTE=1")
		}},
		{name: "a hand edit in an ignored package tree", ignored: []string{"node_modules/"}, work: func(t *testing.T, s carriedSession) {
			ignore(t, s, "node_modules/\n")
			mkdir(t, filepath.Join(s.checkout, "node_modules", "dep"))
			writeCarryFile(t, filepath.Join(s.checkout, "node_modules", "dep", "index.js"), "patched by hand")
		}},
		{name: "a tagged cache", work: func(t *testing.T, s carriedSession) {
			ignore(t, s, "target/\n")
			mkdir(t, filepath.Join(s.checkout, "target", "debug"))
			writeCarryFile(t, filepath.Join(s.checkout, "target", "CACHEDIR.TAG"), cacheTagSignature+"\n# made by a build")
			writeCarryFile(t, filepath.Join(s.checkout, "target", "debug", "out"), "built")
		}},
		{name: "an ignored file and one not added", unsaved: "not committed", work: func(t *testing.T, s carriedSession) {
			ignore(t, s, ".env\n")
			writeCarryFile(t, filepath.Join(s.checkout, ".env"), "NOTE=1")
		}, after: func(t *testing.T, s carriedSession) {
			writeCarryFile(t, filepath.Join(s.checkout, "notes.txt"), "notes")
		}},
		{name: "an ignored file and a stash", unsaved: "a stash", work: func(t *testing.T, s carriedSession) {
			ignore(t, s, ".env\n")
			writeCarryFile(t, filepath.Join(s.checkout, ".env"), "NOTE=1")
		}, after: func(t *testing.T, s carriedSession) {
			writeCarryFile(t, filepath.Join(s.checkout, "work"), "stashed")
			git(t, s.checkout, "stash", "-q")
		}},
		{name: "an ignored file and a place not checked", unsaved: "linked worktree", unsure: true, work: func(t *testing.T, s carriedSession) {
			ignore(t, s, ".env\n")
			writeCarryFile(t, filepath.Join(s.checkout, ".env"), "NOTE=1")
		}, after: func(t *testing.T, s carriedSession) {
			git(t, s.checkout, "worktree", "add", "-q", "--detach", filepath.Join(t.TempDir(), "wt"))
		}},
		{name: "more ignored names than an ended session keeps", unsaved: "the names of the paths git ignores", work: func(t *testing.T, s carriedSession) {
			ignore(t, s, "*.skip\n")
			for i := range maxIgnoredKept/200 + 1 {
				writeCarryFile(t, filepath.Join(s.checkout, fmt.Sprintf("%0200d.skip", i)), "")
			}
		}},
		{name: "a cache tag without its signature", ignored: []string{"target/"}, work: func(t *testing.T, s carriedSession) {
			ignore(t, s, "target/\n")
			mkdir(t, filepath.Join(s.checkout, "target"))
			writeCarryFile(t, filepath.Join(s.checkout, "target", "CACHEDIR.TAG"), "cache")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newProofSession(t)
			ctx := t.Context()
			run := &domain.Run{ID: "run1", WorkspaceID: "ws1", Branch: s.branch}
			parent := &domain.Run{ID: "lead", WorkspaceID: "ws1", Branch: "parent"}
			if tc.work != nil {
				tc.work(t, s)
			}
			if !tc.unpublished {
				if _, err := s.e.PublishRunBranch(ctx, run.ID); err != nil {
					t.Fatal(err)
				}
			}
			if tc.after != nil {
				tc.after(t, s)
			}
			refs := git(t, s.repo, "for-each-ref")
			status := git(t, s.checkout, "status", "--porcelain", "--ignored")
			saved, err := s.e.ProveSaved(ctx, run, parent)
			if after := git(t, s.repo, "for-each-ref"); after != refs {
				t.Fatalf("the proof moved refs:\n%s\nwas\n%s", after, refs)
			}
			if after := git(t, s.checkout, "status", "--porcelain", "--ignored"); after != status {
				t.Fatalf("the proof changed the checkout:\n%s\nwas\n%s", after, status)
			}
			if tc.unsaved != "" {
				var work *UnsavedError
				if !errors.As(err, &work) || !strings.Contains(work.Reason, tc.unsaved) || work.Unsure != tc.unsure {
					t.Fatalf("ProveSaved = %+v, %v; want unsaved work naming %q", saved, err, tc.unsaved)
				}
				return
			}
			head := git(t, s.checkout, "rev-parse", "HEAD")
			if err != nil || len(saved) != 1 || !reflect.DeepEqual(saved[0], domain.SavedCheckout{Key: "run1", Workspace: "ws1", Commit: head, Ignored: tc.ignored}) {
				t.Fatalf("ProveSaved = %+v, %v; want the checkout at %s", saved, err, head)
			}
		})
	}
}

func TestSavedCommitsOutliveTheBranchThatHeldThem(t *testing.T) {
	s := newProofSession(t)
	ctx := t.Context()
	run := &domain.Run{ID: "run1", WorkspaceID: "ws1", Branch: s.branch}
	if _, err := s.e.PublishRunBranch(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	saved, err := s.e.ProveSaved(ctx, run, run)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.e.PinSaved(ctx, saved); err != nil {
		t.Fatal(err)
	}
	onBranch, err := s.e.CheckSaved(ctx, run, saved)
	if err != nil || !onBranch {
		t.Fatalf("CheckSaved = %v, %v", onBranch, err)
	}
	runCheckoutGit(t, s.repo, "update-ref", "refs/heads/"+s.branch, s.base)
	if onBranch, err = s.e.CheckSaved(ctx, run, saved); err != nil || onBranch {
		t.Fatalf("CheckSaved on a branch behind the commit = %v, %v", onBranch, err)
	}
	other := runCheckoutGit(t, s.repo, append(strings.Fields(testAuthor), "commit-tree", "-m", "other", "-p", s.base, s.base+"^{tree}")...)
	runCheckoutGit(t, s.repo, "update-ref", "refs/heads/"+s.branch, other)
	if _, err = s.e.CheckSaved(ctx, run, saved); err == nil || !strings.Contains(err.Error(), "moved to") {
		t.Fatalf("CheckSaved on a branch moved back = %v", err)
	}
	runCheckoutGit(t, s.repo, "update-ref", "-d", "refs/heads/"+s.branch)
	if _, err = s.e.CheckSaved(ctx, run, saved); err == nil || !strings.Contains(err.Error(), "is gone") {
		t.Fatalf("CheckSaved on a deleted branch = %v", err)
	}
	into, _, err := s.e.CreateRunCheckout(ctx, "ws1", "lead", "main", "the lead", "")
	if err != nil {
		t.Fatal(err)
	}
	const ref = "refs/remotes/children/run1"
	if got, fetchErr := s.e.FetchSaved(ctx, saved[0], "lead", ref); fetchErr != nil || got != saved[0].Commit || runCheckoutGit(t, into, "rev-parse", ref) != got {
		t.Fatalf("FetchSaved with the branch gone = %q, %v; want %s in the lead's checkout", got, fetchErr, saved[0].Commit)
	}
	runCheckoutGit(t, s.repo, "reflog", "expire", "--expire=now", "--all")
	runCheckoutGit(t, s.repo, "gc", "-q", "--prune=now")
	if kind := s.e.objectType(ctx, s.repo, saved[0].Commit); kind != "commit" {
		t.Fatalf("the saved commit is %q after the branch went, want it kept", kind)
	}
}

func TestACheckoutKeptForIgnoredFilesOutlastsEveryCleanup(t *testing.T) {
	s := newProofSession(t)
	ctx := t.Context()
	agent := strings.Fields(testAuthor)
	writeCarryFile(t, filepath.Join(s.checkout, ".gitignore"), "it's kept\n.env\n")
	runCheckoutGit(t, s.checkout, "add", ".gitignore")
	runCheckoutGit(t, s.checkout, append(agent, "commit", "-q", "-m", "ignore")...)
	writeCarryFile(t, filepath.Join(s.checkout, ".env"), "edited by hand")
	writeCarryFile(t, filepath.Join(s.checkout, "it's kept"), "too")
	if _, err := s.e.PublishRunBranch(ctx, "run1"); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{ID: "run1", WorkspaceID: "ws1", Branch: s.branch}
	saved, err := s.e.ProveSaved(ctx, run, run)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".env", "it's kept"}
	if err = s.e.KeepIgnored(saved); err != nil {
		t.Fatal(err)
	}
	if got, readErr := s.e.IgnoredKept("run1"); readErr != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("IgnoredKept = %q, %v; want %q", got, readErr, want)
	}
	// The end's removal, the hourly pass and the startup pass all ask here.
	for range 2 {
		if err = s.e.CheckUncarried(ctx, "run1"); err != nil {
			t.Fatal(err)
		}
		err = s.e.RemoveRunCheckout(ctx, "run1")
		failed := FinalFailures(err)
		if !errors.Is(err, ErrCheckoutKept) || len(failed) != 1 || failed[0].Outcome != domain.PublishCheckoutKept ||
			failed[0].Failure != domain.KeptIgnored+`".env", "it's kept"` {
			t.Fatalf("RemoveRunCheckout = %v, want the checkout kept for its ignored files", err)
		}
		if got, readErr := os.ReadFile(filepath.Join(s.checkout, ".env")); readErr != nil || string(got) != "edited by hand" {
			t.Fatalf("the kept file reads %q, %v", got, readErr)
		}
	}
	if err = s.e.ForgetReturn(saved); err != nil {
		t.Fatal(err)
	}
	if err = s.e.RemoveRunCheckout(ctx, "run1"); err != nil {
		t.Fatalf("RemoveRunCheckout once the record is gone = %v", err)
	}
	if _, err = os.Stat(s.checkout); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the checkout is still there: %v", err)
	}
}
