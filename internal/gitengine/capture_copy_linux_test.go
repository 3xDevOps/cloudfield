package gitengine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifyCapturedCopy(t *testing.T) {
	s := newProofSession(t)
	run := capturedRun(s)
	leaveUncommitted(t, s.checkout)
	receipts := mustCapture(t, s.e, run, 2)
	archive := savedRepo(s.repo, run.ID)
	root, err := os.OpenRoot(filepath.Dir(s.e.cfg.ReposDir))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	verify := func(ctx context.Context) error {
		return VerifyCapturedCopy(ctx, run, receipts, func(rel string) (*os.File, error) {
			if filepath.Base(rel) == "config" || strings.Contains(rel, "/hooks/") || strings.HasPrefix(rel, "checkouts/"+string(run.ID)+"/") {
				t.Fatal("unexpected source", rel)
			}
			return root.Open(rel)
		})
	}
	ctx := t.Context()
	if err = verify(ctx); err != nil {
		t.Fatal("loose refs", err)
	}
	for _, path := range []string{
		pinsPath(s.repo, savedBaseRef(run.ID, run.BaseCommit)),
		filepath.Join(carryDir(archive, run.ID), carryLatest),
		filepath.Join(captureDir(archive, run.ID), carryLatest),
		filepath.Join(archive, "objects", "info", "alternates"),
	} {
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if err = os.WriteFile(path, []byte("other\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err = verify(ctx); err == nil {
			t.Fatal("accepted changed", path)
		}
		if err = os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{s.repo, archive} {
		runCheckoutGit(t, dir, "pack-refs", "--all")
	}
	if err = verify(ctx); err != nil {
		t.Fatal("packed refs", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err = verify(canceled); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled", err)
	}
	if err = os.RemoveAll(filepath.Join(archive, "objects", "pack")); err != nil {
		t.Fatal(err)
	}
	if err = verify(ctx); err == nil {
		t.Fatal("accepted an incomplete archive")
	}
}
