package gitengine

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestMeasuredCaptureTransfersOnlyNewGitWork(t *testing.T) {
	s := newProofSession(t)
	ctx, run := t.Context(), capturedRun(s)
	archive := savedRepo(s.repo, run.ID)
	var retained int64
	capture := func(wake uint64) CaptureBytes {
		t.Helper()
		proofs, counts, err := s.e.CaptureWorkMeasured(ctx, run, captureAt(run, wake))
		if err != nil {
			t.Fatal(err)
		}
		if err = s.e.VerifyCaptured(ctx, run, proofs); err != nil {
			t.Fatal(err)
		}
		packs, err := filepath.Glob(filepath.Join(archive, "objects", "pack", "*.pack"))
		if err != nil {
			t.Fatal(err)
		}
		var size int64
		for _, pack := range packs {
			info, statErr := os.Stat(pack)
			if statErr != nil {
				t.Fatal(statErr)
			}
			size += info.Size()
		}
		if counts.Changed != size-retained {
			t.Fatalf("changed = %d, new pack files total %d", counts.Changed, size-retained)
		}
		retained = size
		return counts
	}

	const large = 128 << 10
	commitRandom(t, s.checkout, "committed", large)
	data := make([]byte, large)
	_, _ = rand.Read(data)
	if err := os.WriteFile(filepath.Join(s.checkout, "untracked"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	first := capture(1)
	if first.Read < 2*large || first.Read != first.Changed {
		t.Fatalf("first capture = %+v, want both packs", first)
	}
	if again := capture(2); again != (CaptureBytes{}) {
		t.Fatalf("unchanged capture = %+v, want no transfer", again)
	}
	commitRandom(t, s.checkout, "one-more", 32)
	writeCarryFile(t, filepath.Join(s.checkout, "draft"), "draft\n")
	if small := capture(3); small.Read <= 0 || small.Read >= large || small.Read != small.Changed {
		t.Fatalf("small change = %+v, want only the new objects", small)
	}
}

func TestMeasuredCaptureCountsTheRetryOnlyOnceOnDisk(t *testing.T) {
	s := newProofSession(t)
	ctx, run := t.Context(), capturedRun(s)
	c := captureAt(run, 1)
	stopped := errors.New("stopped before pinning")
	s.e.synced = func(path string) error {
		if filepath.Ext(path) == ".pack" {
			return stopped
		}
		return nil
	}
	got, first, err := s.e.CaptureWorkMeasured(ctx, run, c)
	if !errors.Is(err, stopped) || got != nil || first.Read == 0 || first.Read != first.Changed {
		t.Fatalf("interrupted capture = %d proofs, %+v, %v", len(got), first, err)
	}
	s.e.synced = nil
	got, retry, err := s.e.CaptureWorkMeasured(ctx, run, c)
	if err != nil || len(got) != 2 || retry.Read != first.Read || retry.Changed != 0 {
		t.Fatalf("retry = %d proofs, %+v, %v, want %d bytes reread", len(got), retry, err, first.Read)
	}
}

func TestMeasuredCaptureCountsPackBeforeIndex(t *testing.T) {
	quarantine, store := t.TempDir(), t.TempDir()
	src := filepath.Join(quarantine, "pack")
	blocker := filepath.Join(store, "test.idx")
	for _, dir := range []string{src, blocker} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const data = "pack data"
	writeCarryFile(t, filepath.Join(src, "test.pack"), data)
	writeCarryFile(t, filepath.Join(src, "test.idx"), "index")
	var first CaptureBytes
	if err := installPacks(quarantine, store, &first); err == nil || first.Changed != int64(len(data)) {
		t.Fatalf("interrupted install = %+v, %v, want pack counted before index fails", first, err)
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	writeCarryFile(t, filepath.Join(src, "test.pack"), data)
	var retry CaptureBytes
	if err := installPacks(quarantine, store, &retry); err != nil || retry.Changed != 0 {
		t.Fatalf("retry = %+v, %v, want no new pack", retry, err)
	}
}

func TestMeasuredCaptureNeedsThePriorPins(t *testing.T) {
	for _, kind := range []string{"tree", "carry"} {
		t.Run(kind, func(t *testing.T) {
			s := newProofSession(t)
			run := capturedRun(s)
			proofs := mustCapture(t, s.e, run, 1)
			ref := capturePrefix(run.ID) + hex.EncodeToString(proofs[0].Manifest[:]) + captureTree
			if kind == "carry" {
				ref = carryPrefix(run.ID) + hex.EncodeToString(proofs[1].Manifest[:]) + "/0"
			}
			runCheckoutGit(t, savedRepo(s.repo, run.ID), "update-ref", "-d", ref)
			got, counts, err := s.e.CaptureWorkMeasured(t.Context(), run, captureAt(run, 2))
			if err == nil || got != nil || counts != (CaptureBytes{}) {
				t.Fatalf("capture = %d proofs, %+v, %v, want refusal before transfer", len(got), counts, err)
			}
		})
	}
}
