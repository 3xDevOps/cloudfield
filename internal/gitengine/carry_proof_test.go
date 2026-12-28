package gitengine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// newProofSession is a session of ws1 whose checkout holds one commit of
// its own and nothing a carry takes.
func newProofSession(t *testing.T) carriedSession {
	t.Helper()
	e, repo := carryEngine(t)
	e.cfg.CarryGitWork = true
	checkout, branch, err := e.CreateRunCheckout(t.Context(), "ws1", "run1", "main", "a task", "")
	if err != nil {
		t.Fatal(err)
	}
	s := carriedSession{e: e, repo: repo, checkout: checkout, branch: branch, base: runCheckoutGit(t, checkout, "rev-parse", "HEAD")}
	commitRandom(t, checkout, "work", 64)
	return s
}

// releaseProven ends s's checkout as a release does and proves what the
// check returned: one entry for the checkout; a carry whose digest is its
// manifest's, whose size is the manifest and no more than the archive's
// packs, and which is the checkout's latest; and no ref of the workspace
// repository at a carried object other than the session's own HEAD and
// fork point.
func releaseProven(t *testing.T, s carriedSession) (*Carry, carryManifest) {
	t.Helper()
	ctx := t.Context()
	const run domain.RunID = "run1"
	_, _ = s.e.CommitAll(ctx, run, "wip: a task", domain.GitIdentity{Name: "Member", Email: "member@example.com"}, nil)
	_, _ = s.e.PublishRunBranch(ctx, run)
	carries, err := s.e.CheckAndCarry(ctx, run)
	if err != nil || len(carries) != 1 || carries[0].Key != run {
		t.Fatalf("CheckAndCarry = %+v, %v, want one entry for the checkout", carries, err)
	}
	if err = s.e.RemoveRunCheckout(ctx, run); err != nil {
		t.Fatalf("cleanup = %v, want the checkout gone", err)
	}
	if _, err = os.Stat(s.checkout); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the checkout's stat = %v, want it gone", err)
	}
	var m carryManifest
	carry := carries[0].Carry
	if carry == nil {
		return nil, m
	}
	archive := savedRepo(s.repo, run)
	data, err := os.ReadFile(filepath.Join(carryDir(archive, run), carry.Digest+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != carry.Digest {
		t.Fatalf("the manifest hashes to %x, not the digest %s", sum, carry.Digest)
	}
	if err = json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	packs, err := filepath.Glob(filepath.Join(archive, "objects", "pack", "*"))
	if err != nil {
		t.Fatal(err)
	}
	var packed int64
	for _, pack := range packs {
		info, statErr := os.Stat(pack)
		if statErr != nil {
			t.Fatal(statErr)
		}
		packed += info.Size()
	}
	if manifest := int64(len(data)); carry.Size < manifest || carry.Size > manifest+packed {
		t.Fatalf("the carry's size = %d, want the manifest's %d and at most the archive's %d of packs more", carry.Size, manifest, packed)
	}
	latest, err := os.ReadFile(filepath.Join(carryDir(archive, run), carryLatest))
	if err != nil || string(latest) != carry.Digest {
		t.Fatalf("the latest carry = %q, %v, want %s", latest, err, carry.Digest)
	}
	for _, id := range m.ids() {
		if id == m.Head.ID || id == m.Base || !s.e.hasObject(ctx, s.repo, id) {
			continue
		}
		if refs := runCheckoutGit(t, s.repo, "for-each-ref", "--format=%(refname)", "--points-at", id); refs != "" {
			t.Fatalf("the workspace repository names the carried object %s: %s", id, refs)
		}
	}
	return carry, m
}

// reopenProven deletes every branch and tag of the workspace repository,
// prunes it, builds s's next checkout and proves it whole: every object the
// manifest names is there, git fsck finds nothing missing, and none of the
// archive's pins came along.
func reopenProven(t *testing.T, s carriedSession, m carryManifest) string {
	t.Helper()
	for ref := range strings.SplitSeq(runCheckoutGit(t, s.repo, "for-each-ref", "--format=%(refname)", "refs/heads/", "refs/tags/"), "\n") {
		runCheckoutGit(t, s.repo, "update-ref", "-d", ref)
	}
	runCheckoutGit(t, s.repo, "reflog", "expire", "--expire=now", "--all")
	runCheckoutGit(t, s.repo, "gc", "--quiet", "--prune=now")
	next := s.reopen(t)
	if m.Run != "" {
		for _, id := range m.ids() {
			runCheckoutGit(t, next, "cat-file", "-e", id)
		}
	}
	runCheckoutGit(t, next, "fsck", "--connectivity-only", "--no-dangling")
	if pins := runCheckoutGit(t, next, "for-each-ref", "--format=%(refname)", carryPins); pins != "" {
		t.Fatalf("the checkout keeps the archive's pins: %s", pins)
	}
	return next
}

func writeCarryFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Each kind of git work a release cannot commit is built alone in a
// session, released, and proven back in the next checkout after the
// workspace repository lost every branch.
func TestRestoreProof(t *testing.T) {
	agent := strings.Fields(testAuthor)
	git := func(t *testing.T, dir string, args ...string) string {
		t.Helper()
		return runCheckoutGit(t, dir, append(agent, args...)...)
	}
	type fixture struct {
		// build leaves the work in s's checkout and returns what check
		// compares with.
		build func(t *testing.T, s carriedSession) map[string]string
		check func(t *testing.T, next string, carried, want map[string]string)
	}
	for name, f := range map[string]fixture{
		"commits alone": {
			build: func(t *testing.T, s carriedSession) map[string]string {
				return map[string]string{"HEAD": runCheckoutGit(t, s.checkout, "rev-parse", "HEAD")}
			},
			check: func(t *testing.T, next string, carried, want map[string]string) {
				if len(carried) != 1 || carried["HEAD"] != want["HEAD"] {
					t.Fatalf("the carried refs = %v, want the session's last commit %s alone", carried, want["HEAD"])
				}
				if got := runCheckoutGit(t, next, "show", carried["HEAD"]+":work"); got == "" {
					t.Fatal("the last commit came back without its file")
				}
			},
		},
		"stashes": {
			build: func(t *testing.T, s carriedSession) map[string]string {
				for _, content := range []string{"oldest\n", "middle\n"} {
					writeCarryFile(t, filepath.Join(s.checkout, "work"), content)
					git(t, s.checkout, "stash", "push", "--quiet", "-m", strings.TrimSpace(content))
				}
				writeCarryFile(t, filepath.Join(s.checkout, "untracked"), "newest\n")
				git(t, s.checkout, "stash", "push", "--quiet", "--include-untracked", "-m", "newest")
				return map[string]string{"list": runCheckoutGit(t, s.checkout, "stash", "list", "--format=%H")}
			},
			check: func(t *testing.T, next string, _, want map[string]string) {
				if got := runCheckoutGit(t, next, "stash", "list", "--format=%H"); got != want["list"] || strings.Count(got, "\n") != 2 {
					t.Fatalf("the stashes = %q, want %q", got, want["list"])
				}
				if got := runCheckoutGit(t, next, "show", "stash@{0}^3:untracked"); got != "newest" {
					t.Fatalf("the newest stash's untracked file = %q", got)
				}
			},
		},
		"refs": {
			build: func(t *testing.T, s carriedSession) map[string]string {
				git(t, s.checkout, "tag", "light")
				git(t, s.checkout, "tag", "-a", "-m", "annotated", "annotated")
				git(t, s.checkout, "notes", "add", "-m", "a note", "HEAD")
				git(t, s.checkout, "update-ref", "refs/custom/thing", s.base)
				git(t, s.checkout, "branch", "side", s.base)
				want := map[string]string{}
				for _, ref := range []string{"refs/tags/light", "refs/tags/annotated", "refs/notes/commits", "refs/custom/thing", "refs/heads/side"} {
					want[ref] = runCheckoutGit(t, s.checkout, "rev-parse", ref)
				}
				return want
			},
			check: func(t *testing.T, next string, _, want map[string]string) {
				for ref, id := range want {
					if got := runCheckoutGit(t, next, "rev-parse", "--verify", ref); got != id {
						t.Errorf("%s = %s, want %s", ref, got, id)
					}
				}
			},
		},
		"linked worktrees": {
			build: func(t *testing.T, s carriedSession) map[string]string {
				want := map[string]string{}
				for _, name := range []string{"clean", "dirty"} {
					dir := filepath.Join(s.checkout, name)
					git(t, s.checkout, "worktree", "add", "--quiet", "-b", "in-"+name, name, s.base)
					want[name] = commitRandom(t, dir, name, 64)
				}
				writeCarryFile(t, filepath.Join(s.checkout, "dirty", "uncommitted"), "kept\n")
				return want
			},
			check: func(t *testing.T, next string, carried, want map[string]string) {
				if carried["worktrees/clean"] != want["clean"] {
					t.Errorf("the clean worktree's head = %q, want %s", carried["worktrees/clean"], want["clean"])
				}
				commit := carried["worktrees/dirty"]
				if commit == "" || runCheckoutGit(t, next, "rev-parse", commit+"^") != want["dirty"] {
					t.Fatalf("the dirty worktree's carried commit = %q, want one on %s", commit, want["dirty"])
				}
				if got := runCheckoutGit(t, next, "show", commit+":uncommitted"); got != "kept" {
					t.Errorf("the dirty worktree's file = %q", got)
				}
			},
		},
		"an unfinished rebase": {
			build: func(t *testing.T, s carriedSession) map[string]string {
				head := runCheckoutGit(t, s.checkout, "rev-parse", "HEAD")
				rebase := filepath.Join(s.checkout, ".git", "rebase-merge")
				if err := os.Mkdir(rebase, 0o755); err != nil {
					t.Fatal(err)
				}
				writeCarryFile(t, filepath.Join(rebase, "orig-head"), head+"\n")
				writeCarryFile(t, filepath.Join(rebase, "onto"), s.base+"\n")
				return map[string]string{"operations/0/rebase-merge/orig-head": head, "operations/1/rebase-merge/onto": s.base}
			},
			check: func(t *testing.T, _ string, carried, want map[string]string) {
				for ref, id := range want {
					if carried[ref] != id {
						t.Errorf("%s = %q, want %s", ref, carried[ref], id)
					}
				}
			},
		},
		"staging": {
			build: func(t *testing.T, s carriedSession) map[string]string {
				writeCarryFile(t, filepath.Join(s.checkout, "work"), "staged\n")
				runCheckoutGit(t, s.checkout, "add", "work")
				staged := runCheckoutGit(t, s.checkout, "write-tree")
				writeCarryFile(t, filepath.Join(s.checkout, "work"), "left unstaged\n")
				return map[string]string{"staged": staged}
			},
			check: func(t *testing.T, next string, carried, want map[string]string) {
				if carried["staged"] != want["staged"] {
					t.Fatalf("the carried staging = %q, want %s", carried["staged"], want["staged"])
				}
				if got := runCheckoutGit(t, next, "show", carried["staged"]+":work"); got != "staged" {
					t.Errorf("the staged file = %q", got)
				}
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newProofSession(t)
			want := f.build(t, s)
			if name == "linked worktrees" && s.e.view == nil {
				proveWorktreeKept(t, s)
				return
			}
			carry, m := releaseProven(t, s)
			if carry == nil {
				t.Fatal("a session with a commit of its own got no carry")
			}
			next := reopenProven(t, s, m)
			f.check(t, next, carriedRefs(t, next), want)
		})
	}
}

// A checkout still at its fork point, with no git work, is proven to have
// nothing to carry. Its fork point is kept all the same: after every
// branch of the workspace repository is deleted the next checkout is built
// there, under the session's branch alone, and deleting the session lets
// the fork point go.
func TestACheckoutAtItsForkPointKeepsOnlyItsForkPoint(t *testing.T) {
	e, _, repo := boundEngine(t)
	e.cfg.CarryGitWork = true
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "a task", "")
	if err != nil {
		t.Fatal(err)
	}
	s := carriedSession{e: e, repo: repo, checkout: checkout, branch: branch, base: runCheckoutGit(t, checkout, "rev-parse", "HEAD")}
	carries, err := e.CheckAndCarry(ctx, "run1")
	if err != nil || len(carries) != 1 || carries[0].Key != "run1" || carries[0].Carry != nil {
		t.Fatalf("CheckAndCarry = %+v, %v, want one entry with no carry", carries, err)
	}
	if _, err = os.Stat(savedRepo(repo, "run1")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an archive was made for a checkout with nothing to carry: %v", err)
	}
	if err = e.RemoveRunCheckout(ctx, "run1"); err != nil {
		t.Fatalf("cleanup = %v, want the checkout gone", err)
	}
	next := reopenProven(t, s, carryManifest{})
	if got := runCheckoutGit(t, next, "rev-parse", "HEAD"); got != s.base {
		t.Fatalf("the next checkout is at %s, want the fork point %s", got, s.base)
	}
	if got := runCheckoutGit(t, repo, "for-each-ref", "--format=%(refname)", "refs/heads/", "refs/tags/"); got != "refs/heads/"+branch {
		t.Fatalf("the workspace repository's branches and tags = %q, want the session's branch alone", got)
	}
	if got := runCheckoutGit(t, repo, "for-each-ref", "--format=%(refname) %(objectname)", "refs/cloudfield/saved-base/"); got != savedBaseRef("run1", s.base)+" "+s.base {
		t.Fatalf("the fork point's pin = %q", got)
	}
	if err = e.RemoveRunHistory(ctx, "run1"); err != nil {
		t.Fatal(err)
	}
	if got := runCheckoutGit(t, repo, "for-each-ref", "--format=%(refname)", "refs/cloudfield/saved-base/"); got != "" {
		t.Fatalf("a deleted session left its fork point pinned: %s", got)
	}
}

// A listing a session VM sent is data: a name or an id git would not take
// back refuses the carry, and a name no carry takes is left out.
func TestAnUntrustedListingIsRefused(t *testing.T) {
	const id = "1111111111111111111111111111111111111111"
	listing := func(change func(*guest.CarryListing)) guest.CarryListing {
		l := guest.CarryListing{HeadRef: "refs/heads/task", Head: id}
		change(&l)
		return l
	}
	for name, l := range map[string]guest.CarryListing{
		"a HEAD that is no id":      listing(func(l *guest.CarryListing) { l.Head = "HEAD" }),
		"a HEAD outside refs/heads": listing(func(l *guest.CarryListing) { l.HeadRef = "refs/tags/v1" }),
		"a ref that is no id":       listing(func(l *guest.CarryListing) { l.Refs = []guest.CarriedRef{{Name: "tags/v1", ID: "zz"}} }),
		"a ref that leaves refs":    listing(func(l *guest.CarryListing) { l.Refs = []guest.CarriedRef{{Name: "tags/../../HEAD", ID: id}} }),
		"a ref with a space":        listing(func(l *guest.CarryListing) { l.Refs = []guest.CarriedRef{{Name: "tags/a b", ID: id}} }),
		"a ref named twice": listing(func(l *guest.CarryListing) {
			l.Refs = []guest.CarriedRef{{Name: "tags/v1", ID: id}, {Name: "tags/v1", ID: id}}
		}),
		"a long stash log": listing(func(l *guest.CarryListing) {
			for range maxCarryStashes + 1 {
				l.Stashes = append(l.Stashes, id)
			}
		}),
		"a stash that is no id":       listing(func(l *guest.CarryListing) { l.Stashes = []string{"stash@{0}"} }),
		"a worktree with a path":      listing(func(l *guest.CarryListing) { l.Worktrees = []guest.CarriedRef{{Name: "a/b", ID: id}} }),
		"an operation file not git's": listing(func(l *guest.CarryListing) { l.Operations = []guest.CarriedRef{{Name: "config", ID: id}} }),
		"a worktree's staging with a path": listing(func(l *guest.CarryListing) {
			l.Staged = []guest.CarriedRef{{Name: "../wt", ID: id}}
		}),
	} {
		if m, err := manifestOf("run1", id, nil, l); err == nil {
			t.Errorf("%s: manifestOf = %+v, want it refused", name, m)
		}
	}
	m, err := manifestOf("run1", id, nil, listing(func(l *guest.CarryListing) {
		l.Refs = []guest.CarriedRef{{Name: "cloudfield/carry/x/0", ID: id}, {Name: "stash", ID: id}, {Name: "remotes/origin/main", ID: id}, {Name: "tags/v1", ID: id}}
	}))
	if err != nil || len(m.Refs) != 1 || m.Refs[0].Name != "tags/v1" {
		t.Fatalf("manifestOf = %+v, %v, want the tag alone", m, err)
	}
}

func TestCarryRestoresTagsAcrossPrefixConflicts(t *testing.T) {
	for local, other := range map[string]string{"release": "release/v1", "release/v1": "release"} {
		t.Run(local, func(t *testing.T) {
			s := newProofSession(t)
			runCheckoutGit(t, s.checkout, "tag", local)
			want := runCheckoutGit(t, s.checkout, "rev-parse", "HEAD")
			releaseProven(t, s)
			runCheckoutGit(t, s.repo, "tag", other, s.base)
			next := filepath.Join(t.TempDir(), "clone")
			runCheckoutGit(t, s.repo, "clone", "--branch", "main", s.repo, next)
			if err := s.e.restoreCarry(t.Context(), "run1", s.repo, next); err != nil {
				t.Fatal(err)
			}
			if got := carriedRefs(t, next)["tags/"+local]; got != want {
				t.Fatalf("carried tag %q at %q, want %q", local, got, want)
			}
			if got := runCheckoutGit(t, next, "rev-parse", "refs/tags/"+other); got != s.base {
				t.Fatalf("moved the workspace tag to %q", got)
			}
		})
	}
}

func TestCarryRetainsNamesThatCannotRoundTrip(t *testing.T) {
	s := newProofSession(t)
	for _, suffix := range []string{"\xfe", "\xff"} {
		runCheckoutGit(t, s.checkout, "tag", "name-"+suffix)
	}
	if receipts, err := s.e.CheckAndCarry(t.Context(), "run1"); err == nil || len(receipts) != 0 {
		t.Fatalf("accepted lossy names: %+v, %v", receipts, err)
	}
	for _, suffix := range []string{"\xfe", "\xff"} {
		runCheckoutGit(t, s.checkout, "rev-parse", "refs/tags/name-"+suffix)
	}
}

func TestCarryKeepsARebaseAutostash(t *testing.T) {
	s := newProofSession(t)
	writeCarryFile(t, filepath.Join(s.checkout, "work"), "unfinished\n")
	autostash := runCheckoutGit(t, s.checkout, append(strings.Fields(testAuthor), "stash", "create")...)
	runCheckoutGit(t, s.checkout, "reset", "--hard", "HEAD")
	rebase := filepath.Join(s.checkout, ".git", "rebase-merge")
	if err := os.Mkdir(rebase, 0o755); err != nil {
		t.Fatal(err)
	}
	writeCarryFile(t, filepath.Join(rebase, "orig-head"), s.base+"\n")
	writeCarryFile(t, filepath.Join(rebase, "autostash"), autostash+"\n")
	_, m := releaseProven(t, s)
	next := reopenProven(t, s, m)
	if got := runCheckoutGit(t, next, "show", autostash+":work"); got != "unfinished" {
		t.Fatalf("rebase autostash content %q", got)
	}
}
