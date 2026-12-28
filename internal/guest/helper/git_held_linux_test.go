package helper

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// bigFile writes size bytes to path: tag, then zeros, so each tag is a blob
// of its own whose pack stays small.
func bigFile(t *testing.T, path string, size int, tag string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString(tag + "\n"); err == nil {
		err = f.Truncate(int64(size))
	}
	if err = errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
}

// heavyContext bounds a test that writes and counts more than 100 MiB.
func heavyContext(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

func (p *gitPair) store() string {
	return filepath.Join(filepath.Dir(p.repo), "..", "checkouts", string(testRun)+".diffsnap")
}

// objectFiles lists every file under a store's object directory but its
// alternates.
func objectFiles(t *testing.T, store string) []string {
	t.Helper()
	var files []string
	objects := filepath.Join(store, "objects")
	err := filepath.WalkDir(objects, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if rel, _ := filepath.Rel(objects, path); !d.IsDir() && rel != filepath.Join("info", "alternates") {
			files = append(files, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func wantRefusal(t *testing.T, err, limitErr error, limit int, file string) {
	t.Helper()
	if !errors.Is(err, limitErr) {
		t.Fatalf("err = %v, want %v", err, limitErr)
	}
	for _, part := range []string{fmt.Sprintf("over the limit of %d bytes", limit), fmt.Sprintf("%q (", file), "The work is not lost"} {
		if !strings.Contains(err.Error(), part) {
			t.Fatalf("refusal %q lacks %q", err, part)
		}
	}
}

func TestVMCountsOnlyContentTheWorkspaceLacks(t *testing.T) {
	t.Run("a session cut from a main past both limits reports, renders and diffs", func(t *testing.T) {
		p := newGitPairOn(t, nil, func(dir string) {
			bigFile(t, filepath.Join(dir, "data.bin"), gitengine.MaxSnapshotInputBytes+1<<20, "main")
		})
		ctx := heavyContext(t)
		if err := os.WriteFile(filepath.Join(p.checkout, "notes.txt"), []byte("a change\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := p.host.CaptureEvidence(ctx, testRun, "packet-main"); err != nil {
			t.Fatalf("capture on a large main = %v", err)
		}
		if patch, err := p.host.RunPatch(ctx, testRun, gitengine.PatchRequest{}); err != nil || !strings.Contains(patch.Text, "notes.txt") {
			t.Fatalf("live patch on a large main = %+v, %v", patch, err)
		}
		if _, err := p.host.FileDiff(ctx, testRun, "notes.txt"); err != nil {
			t.Fatalf("file diff on a large main = %v", err)
		}
	})

	t.Run("held content merged from another branch is neither counted nor sent", func(t *testing.T) {
		p := newGitPair(t, nil)
		ctx := heavyContext(t)
		seed := t.TempDir()
		runGit(t, seed, "clone", "--quiet", p.repo, ".")
		// No have of the server reaches this branch. Random bytes do not
		// compress, so the pack shows whether held blobs were left out;
		// the zeros take the branch past the evidence limit.
		data := make([]byte, 10<<20)
		for i := range 3 {
			_, _ = rand.Read(data)
			if err := os.WriteFile(filepath.Join(seed, fmt.Sprintf("research-%d.bin", i)), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		bigFile(t, filepath.Join(seed, "zeros.bin"), gitengine.MaxEvidenceInputBytes, "research")
		runGit(t, seed, "-c", "core.compression=0", "add", "-A")
		runGit(t, seed, "commit", "--quiet", "-m", "research data")
		runGit(t, seed, "-c", "pack.compression=0", "push", "--quiet", "origin", "HEAD:research")
		runGit(t, p.checkout, "fetch", "--quiet", "origin", "research")
		runGit(t, p.checkout, "merge", "--quiet", "--no-edit", "FETCH_HEAD")
		// A tree the workspace repository lacks, around blobs it holds.
		if err := os.WriteFile(filepath.Join(p.checkout, "notes.txt"), []byte("a change\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := p.host.CaptureEvidence(ctx, testRun, "packet-research"); err != nil {
			t.Fatalf("capture after merging held content = %v", err)
		}
		var sent int64
		for _, name := range objectFiles(t, p.store()) {
			info, err := os.Stat(filepath.Join(p.store(), "objects", name))
			if err != nil {
				t.Fatal(err)
			}
			sent += info.Size()
		}
		if sent > 1<<20 {
			t.Fatalf("the VM sent %d bytes of objects for a merge of content the workspace repository holds", sent)
		}
	})

	for name, notes := range map[string]bool{"a held tree": false, "a held blob in a new tree": true} {
		t.Run(name+" the store relies on outlives a prune in the workspace repository", func(t *testing.T) {
			p := newGitPair(t, nil)
			ctx := heavyContext(t)
			if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
				t.Fatal(err)
			}
			seed := t.TempDir()
			runGit(t, seed, "clone", "--quiet", p.repo, ".")
			bigFile(t, filepath.Join(seed, "research.bin"), 1<<20, "held only under a ref that goes")
			runGit(t, seed, "add", "research.bin")
			runGit(t, seed, "commit", "--quiet", "-m", "research data")
			runGit(t, seed, "push", "--quiet", "origin", "HEAD:refs/heads/research")
			// The same content, uncommitted, so no published branch holds it.
			if notes {
				if err := os.WriteFile(filepath.Join(p.checkout, "notes.txt"), []byte("a change\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			bigFile(t, filepath.Join(p.checkout, "research.bin"), 1<<20, "held only under a ref that goes")
			diff := p.nextDiff(t, func(d events.RunDiffPayload) bool {
				return hasFile("research.bin")(d) && (!notes || hasFile("notes.txt")(d))
			})
			runGit(t, p.repo, "update-ref", "-d", "refs/heads/research")
			runGit(t, p.repo, "reflog", "expire", "--expire=now", "--all")
			runGit(t, p.repo, "gc", "--prune=now", "--quiet")
			if out, err := exec.Command("git", "-C", p.store(), "rev-list", "--objects", "--quiet", diff.Tree).CombinedOutput(); err != nil {
				t.Fatalf("the recorded snapshot lost an object to the prune: %v: %s", err, out)
			}
		})
	}

	t.Run("a prune right after the server answers held leaves the store whole until the history goes", func(t *testing.T) {
		liar := &lyingGit{}
		p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
		ctx := heavyContext(t)
		seed := t.TempDir()
		runGit(t, seed, "clone", "--quiet", p.repo, ".")
		bigFile(t, filepath.Join(seed, "research.bin"), 1<<20, "held only under a ref that goes")
		runGit(t, seed, "add", "research.bin")
		runGit(t, seed, "commit", "--quiet", "-m", "research data")
		runGit(t, seed, "push", "--quiet", "origin", "HEAD:refs/heads/research")
		var pruned atomic.Int32
		liar.answered = func() {
			if pruned.Add(1) > 1 {
				return
			}
			for _, args := range [][]string{{"update-ref", "-d", "refs/heads/research"}, {"reflog", "expire", "--expire=now", "--all"}, {"gc", "--prune=now", "--quiet"}} {
				if out, err := exec.Command("git", append([]string{"-C", p.repo}, args...)...).CombinedOutput(); err != nil {
					t.Errorf("git %v: %v: %s", args, err, out)
				}
			}
		}
		if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p.checkout, "notes.txt"), []byte("a change\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		bigFile(t, filepath.Join(p.checkout, "research.bin"), 1<<20, "held only under a ref that goes")
		diff := p.nextDiff(t, func(d events.RunDiffPayload) bool { return hasFile("research.bin")(d) && hasFile("notes.txt")(d) })
		if pruned.Load() == 0 {
			t.Fatal("the guest never read a held answer for its snapshot's objects")
		}
		if out, err := exec.Command("git", "-C", p.store(), "rev-list", "--objects", "--quiet", diff.Tree).CombinedOutput(); err != nil {
			t.Fatalf("a prune right after the held answer took an object the snapshot relies on: %v: %s", err, out)
		}
		pin := "refs/cloudfield/held/" + string(testRun)
		if runGit(t, p.repo, "for-each-ref", pin) == "" {
			t.Fatalf("no %s while the session's history lives", pin)
		}
		p.host.StopDiffWatch(testRun)
		if err := p.host.RemoveRunHistory(ctx, testRun); err != nil {
			t.Fatal(err)
		}
		if refs := runGit(t, p.repo, "for-each-ref", pin, "refs/cloudfield/sessions/"+string(testRun)); refs != "" {
			t.Fatalf("removing the history left %s", refs)
		}
	})

	t.Run("a data directory whose path holds a colon receives counted objects", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "data:dir")
		if err := os.Mkdir(root, 0o755); err != nil {
			t.Fatal(err)
		}
		p := newGitPairIn(t, root, nil, nil)
		ctx := heavyContext(t)
		if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p.checkout, "notes.txt"), []byte("a change\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		p.nextDiff(t, hasFile("notes.txt"))
		p.host.StopDiffWatch(testRun)
		if _, err := p.host.CaptureEvidence(ctx, testRun, "packet-colon"); err != nil {
			t.Fatalf("evidence under a data directory with a colon = %v", err)
		}
	})

	for name, c := range map[string]struct {
		out  *guestpb.CountedOut
		call string
		want string
	}{
		"a pack call that sends an empty chunk":    {&guestpb.CountedOut{Kind: &guestpb.CountedOut_Chunk{Chunk: &guestpb.Chunk{}}}, "objects", "not pack bytes"},
		"a pack call that sends a diff":            {&guestpb.CountedOut{Kind: &guestpb.CountedOut_Patch{Patch: &guestpb.PatchReply{}}}, "objects", "not pack bytes"},
		"a pack call that sends an empty question": {&guestpb.CountedOut{Kind: &guestpb.CountedOut_Query{Query: &guestpb.HeldQuery{}}}, "objects", "asked about 0 blobs"},
		"a stage call that sends pack bytes":       {&guestpb.CountedOut{Kind: &guestpb.CountedOut_Chunk{Chunk: &guestpb.Chunk{Data: []byte("PACK")}}}, "stage", "not a tree"},
		"a diff call that sends pack bytes":        {&guestpb.CountedOut{Kind: &guestpb.CountedOut_Chunk{Chunk: &guestpb.Chunk{Data: []byte("PACK")}}}, "patch", "not a diff"},
	} {
		t.Run(name+" is refused", func(t *testing.T) {
			liar := &lyingGit{prefix: []*guestpb.CountedOut{c.out}, prefixCall: c.call}
			p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
			if err := os.WriteFile(filepath.Join(p.checkout, "notes.txt"), []byte("a change\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			var err error
			if c.call == "patch" {
				_, err = p.host.RunPatch(heavyContext(t), testRun, gitengine.PatchRequest{})
			} else {
				_, err = p.host.CaptureEvidence(heavyContext(t), testRun, "packet-noise")
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("%s: %v, want a refusal saying %q", name, err, c.want)
			}
		})
	}

	t.Run("new content over the limit is refused before any pack is sent", func(t *testing.T) {
		liar := &lyingGit{}
		p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
		ctx := heavyContext(t)
		if _, err := p.host.CaptureEvidence(ctx, testRun, "packet-small"); err != nil {
			t.Fatal(err)
		}
		before, calls := objectFiles(t, p.store()), liar.objectCalls.Load()
		bigFile(t, filepath.Join(p.checkout, "results.bin"), gitengine.MaxEvidenceInputBytes+1<<20, "new")
		_, err := p.host.CaptureEvidence(ctx, testRun, "packet-new")
		wantRefusal(t, err, gitengine.ErrEvidenceStorageLimit, gitengine.MaxEvidenceInputBytes, "results.bin")
		if got := liar.objectCalls.Load(); got != calls {
			t.Fatalf("the server asked for objects %d times after the guest refused", got-calls)
		}
		if after := objectFiles(t, p.store()); !slices.Equal(after, before) {
			t.Fatalf("the refusal left objects in the server's store: %v, before %v", after, before)
		}
	})

	t.Run("a guest that skips its own refusal is refused by the server", func(t *testing.T) {
		liar := &lyingGit{lieStage: true}
		p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
		ctx := heavyContext(t)
		if _, err := p.host.CaptureEvidence(ctx, testRun, "packet-small"); err != nil {
			t.Fatal(err)
		}
		before, calls := objectFiles(t, p.store()), liar.objectCalls.Load()
		bigFile(t, filepath.Join(p.checkout, "results.bin"), gitengine.MaxEvidenceInputBytes+1<<20, "lie")
		_, err := p.host.CaptureEvidence(ctx, testRun, "packet-lie")
		wantRefusal(t, err, gitengine.ErrEvidenceStorageLimit, gitengine.MaxEvidenceInputBytes, "results.bin")
		if liar.objectCalls.Load() == calls {
			t.Fatal("the lying guest was never asked for its objects, so the server's own count did not run")
		}
		if after := objectFiles(t, p.store()); !slices.Equal(after, before) {
			t.Fatalf("the refusal left objects in the server's store: %v, before %v", after, before)
		}
	})

	t.Run("a snapshot the server refuses for size does not stay pinned", func(t *testing.T) {
		liar := &lyingGit{refused: make(chan string, 16)}
		liar.hideMissing.Store(true)
		p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
		ctx := heavyContext(t)
		if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
			t.Fatal(err)
		}
		huge := filepath.Join(p.checkout, "huge.bin")
		bigFile(t, huge, gitengine.MaxSnapshotInputBytes+1<<20, "pinned")
		// Tracked, so the guest counts it rather than leave it out.
		runGit(t, p.checkout, "add", "huge.bin")
		blob := runGit(t, p.checkout, "hash-object", "huge.bin")
		limit := fmt.Sprintf("over the limit of %d bytes", gitengine.MaxSnapshotInputBytes)
		deadline := time.After(30 * time.Second)
		for refused := false; !refused; {
			select {
			case reason := <-liar.refused:
				refused = strings.Contains(reason, limit)
			case <-deadline:
				t.Fatal("the server never refused the oversized snapshot")
			}
		}
		guestStore := filepath.Join(p.guestDir, string(testRun)+".diffsnap")
		for runGitQuiet(guestStore, "for-each-ref", "refs/cloudfield/inflight/") != "" {
			select {
			case <-deadline:
				t.Fatal("the refused tree stayed pinned as the guest's inflight snapshot")
			case <-time.After(20 * time.Millisecond):
			}
		}
		if runGitQuiet(p.store(), "cat-file", "-t", blob) != "" {
			t.Fatal("the refused snapshot's blob reached the server's store")
		}
		if liar.heldStarts.Load() == 0 {
			t.Fatal("the guest's counts on its watch never marked their first question")
		}
		for _, ref := range strings.Fields(runGitQuiet(guestStore, "for-each-ref", "--format=%(refname)", "refs/cloudfield/history/", "refs/cloudfield/latest")) {
			if strings.Contains(runGitQuiet(guestStore, "ls-tree", "-r", "--name-only", ref), "huge.bin") {
				t.Fatalf("the refused tree stayed retained in the guest as %s", ref)
			}
		}
		liar.hideMissing.Store(false)
		if err := os.Remove(huge); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p.checkout, "small.txt"), []byte("small\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		p.nextDiff(t, hasFile("small.txt"))
	})

	t.Run("live patch and file diff are bound by the count", func(t *testing.T) {
		p := newGitPair(t, nil)
		ctx := heavyContext(t)
		bigFile(t, filepath.Join(p.checkout, "huge.bin"), gitengine.MaxSnapshotInputBytes+1<<20, "patch")
		if err := os.WriteFile(filepath.Join(p.checkout, "small.txt"), []byte("small\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if patch, err := p.host.RunPatch(ctx, testRun, gitengine.PatchRequest{}); err != nil || !strings.Contains(patch.Text, "+small") || strings.Contains(patch.Text, "huge.bin") {
			t.Fatalf("live patch beside an untracked file over the limit = %q, %v; want small.txt alone", patch.Text, err)
		}
		if diff, err := p.host.FileDiff(ctx, testRun, "small.txt"); err != nil || !strings.Contains(diff.Text, "+small") {
			t.Fatalf("file diff beside an untracked file over the limit = %q, %v", diff.Text, err)
		}
		runGit(t, p.checkout, "add", "huge.bin")
		_, err := p.host.RunPatch(ctx, testRun, gitengine.PatchRequest{})
		wantRefusal(t, err, gitengine.ErrSnapshotStorageLimit, gitengine.MaxSnapshotInputBytes, "huge.bin")
		_, err = p.host.FileDiff(ctx, testRun, "small.txt")
		wantRefusal(t, err, gitengine.ErrSnapshotStorageLimit, gitengine.MaxSnapshotInputBytes, "huge.bin")
	})
}

func TestVMCountAcrossVersions(t *testing.T) {
	t.Run("an old guest with a new server works as before", func(t *testing.T) {
		liar := &lyingGit{oldGuest: true, refused: make(chan string, 16)}
		p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
		ctx := heavyContext(t)
		if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p.checkout, "notes.txt"), []byte("a change\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		p.waitDiff(t, ctx, hasFile("notes.txt"))
		if _, err := p.host.CaptureEvidence(ctx, testRun, "packet-old"); err != nil {
			t.Fatalf("evidence from an old guest = %v", err)
		}
		if patch, err := p.host.RunPatch(ctx, testRun, gitengine.PatchRequest{}); err != nil || !strings.Contains(patch.Text, "notes.txt") {
			t.Fatalf("live patch from an old guest = %q, %v", patch.Text, err)
		}
		if diff, err := p.host.FileDiff(ctx, testRun, "notes.txt"); err != nil || !strings.Contains(diff.Text, "a change") {
			t.Fatalf("file diff from an old guest = %q, %v", diff.Text, err)
		}
		if n := liar.heldSent.Load(); n != 0 {
			t.Fatalf("an old guest sent %d held events", n)
		}
	})

	t.Run("an old guest's checkout past the evidence limit reports when its new content is under it", func(t *testing.T) {
		liar := &lyingGit{oldGuest: true}
		p := newGitPairOn(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar }, func(dir string) {
			bigFile(t, filepath.Join(dir, "data.bin"), gitengine.MaxEvidenceInputBytes+1<<20, "main")
		})
		ctx := heavyContext(t)
		if err := os.WriteFile(filepath.Join(p.checkout, "notes.txt"), []byte("a change\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := p.host.CaptureEvidence(ctx, testRun, "packet-old-main"); err != nil {
			t.Fatalf("evidence from an old guest on a large main = %v", err)
		}
	})

	t.Run("an old guest's new content past the evidence limit is refused and leaves the store as it was", func(t *testing.T) {
		liar := &lyingGit{oldGuest: true}
		p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
		ctx := heavyContext(t)
		if err := os.WriteFile(filepath.Join(p.checkout, "notes.txt"), []byte("a change\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := p.host.CaptureEvidence(ctx, testRun, "packet-old"); err != nil {
			t.Fatalf("evidence from an old guest = %v", err)
		}
		before := objectFiles(t, p.store())
		bigFile(t, filepath.Join(p.checkout, "results.bin"), gitengine.MaxEvidenceInputBytes+1<<20, "old guest")
		_, err := p.host.CaptureEvidence(ctx, testRun, "packet-old-big")
		wantRefusal(t, err, gitengine.ErrEvidenceStorageLimit, gitengine.MaxEvidenceInputBytes, "results.bin")
		if errors.Is(err, guest.ErrGuestOutdated) {
			t.Fatalf("a refusal that counted only new content names the relaunch: %v", err)
		}
		if after := objectFiles(t, p.store()); !slices.Equal(before, after) {
			t.Fatalf("a refused capture changed the store's objects from %v to %v", before, after)
		}
	})

	t.Run("an old guest's pack past the bound is refused as past the evidence limit", func(t *testing.T) {
		liar := &lyingGit{oldGuest: true}
		p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
		// Random bytes do not compress, so the pack passes the bound.
		f, err := os.Create(filepath.Join(p.checkout, "results.bin"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.CopyN(f, rand.Reader, gitengine.MaxSnapshotInputBytes+1<<20); err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
		_, err = p.host.CaptureEvidence(heavyContext(t), testRun, "packet-old-over")
		if !errors.Is(err, gitengine.ErrEvidenceStorageLimit) {
			t.Fatalf("evidence whose pack passes the bound = %v, want %v", err, gitengine.ErrEvidenceStorageLimit)
		}
	})

	t.Run("an old guest that names a tree its pack does not hold is refused", func(t *testing.T) {
		liar := &lyingGit{oldGuest: true}
		p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
		readme := runGit(t, p.repo, "rev-parse", p.base+":README")
		pack := exec.Command("git", "-C", p.repo, "pack-objects", "--stdout", "-q")
		pack.Stdin = strings.NewReader(readme + "\n")
		data, err := pack.Output()
		if err != nil {
			t.Fatal(err)
		}
		liar.objects = func(send func([]byte) error) error { return send(data) }
		if err = os.WriteFile(filepath.Join(p.checkout, "notes.txt"), []byte("a change\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err = p.host.CaptureEvidence(heavyContext(t), testRun, "packet-old-forged")
		if err == nil || !strings.Contains(err.Error(), "sent a pack without") {
			t.Fatalf("evidence whose pack lacks the staged tree = %v, want a refusal", err)
		}
	})

	t.Run("a new guest with an old server refuses only what needs an answer", func(t *testing.T) {
		liar := &lyingGit{oldServer: true}
		p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
		ctx := heavyContext(t)
		if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			p.git.mu.Lock()
			w := p.git.watches[string(testRun)]
			p.git.mu.Unlock()
			if w != nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the server never watched the checkout")
			}
		}
		// An old server stages evidence with the unary call, which carries
		// no held channel.
		stage := &guestpb.StageRequest{Key: string(testRun), Purpose: guestpb.StageRequest_PURPOSE_EVIDENCE}
		if err := os.WriteFile(filepath.Join(p.checkout, "notes.txt"), []byte("a change\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := p.git.Stage(ctx, stage); err != nil {
			t.Fatalf("evidence within the limit for an old server = %v", err)
		}
		bigFile(t, filepath.Join(p.checkout, "results.bin"), gitengine.MaxEvidenceInputBytes+1<<20, "old server")
		if _, err := p.git.Stage(ctx, stage); err == nil || !strings.Contains(err.Error(), "update the Cloudfield server") {
			t.Fatalf("evidence past the limit for an old server = %v, want a refusal naming the update", err)
		}
		// The guest's own diff watch, too, counts every blob rather than ask,
		// but leaves out an untracked file over the limit with no question.
		bigFile(t, filepath.Join(p.guestDir, "snapshot.part"), gitengine.MaxSnapshotInputBytes+1<<20, "old server snapshot")
		if err := os.Rename(filepath.Join(p.guestDir, "snapshot.part"), filepath.Join(p.checkout, "snapshot.bin")); err != nil {
			t.Fatal(err)
		}
		p.waitDiff(t, ctx, func(d events.RunDiffPayload) bool { return d.LeftOut != nil })
		runGit(t, p.checkout, "add", "snapshot.bin")
		gap := p.waitDiff(t, ctx, func(d events.RunDiffPayload) bool { return d.NotCurrent != nil })
		if !strings.Contains(gap.NotCurrent.Reported, "exceeds storage limit") {
			t.Fatalf("snapshot past the limit for an old server = %+v, want the diff not current for its size", gap.NotCurrent)
		}
		if n := liar.heldSent.Load(); n != 0 {
			t.Fatalf("the guest sent %d held events to a server that cannot answer them", n)
		}
		// An old server may call with no watch open, as after it stopped one.
		p.host.StopDiffWatch(testRun)
		if _, err := p.git.Stage(ctx, stage); err == nil || !strings.Contains(err.Error(), "update the Cloudfield server") {
			t.Fatalf("evidence past the limit for an old server with no watch = %v, want a refusal naming the update", err)
		}
		if n := liar.heldSent.Load(); n != 0 {
			t.Fatalf("the guest sent %d held events to a server that cannot answer them", n)
		}
	})
}
