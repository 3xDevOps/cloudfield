//go:build draftintegration

package assistant

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/draft"
)

// Only the fixture's server can finish a committed edit. The approval
// source itself accepts no finish request and provides no snapshot.
type finishFixture struct {
	environmentSource
	edit, finish draft.Request
	sealed       draft.Snapshot
	readErr      error
}

func (f finishFixture) Authorize(ctx context.Context, tx *sql.Tx, r draft.Request) error {
	if r != f.finish {
		return errEnvironmentDenied
	}
	return f.committedEdit(ctx, tx, f.edit, r.Expected)
}

func (f finishFixture) Snapshot(context.Context, *sql.Tx, draft.Request) (draft.Snapshot, error) {
	return f.sealed, f.readErr
}

func TestEnvironmentDraftCompletion(t *testing.T) {
	for _, result := range []string{"published", "oversize", "invalid", "interrupted"} {
		t.Run(result, func(t *testing.T) {
			ctx := t.Context()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(t.TempDir(), "draft.db")
			db, err := sql.Open("sqlite", path)
			must(err)
			defer func() {
				if db != nil {
					_ = db.Close()
				}
			}()
			op := environmentOperation{environmentAuthority: environmentAuthority{"cluster", "team", "session", "member", 4, 3, 2}, Draft: "draft", ID: "edit", Action: "install", Package: "example", Version: "1", Digest: strings.Repeat("a", 64), Expires: time.Now().Add(time.Hour).Unix()}
			op.ArgumentDigest = op.argumentDigest()
			records, live := installFixture(t, db, op)
			source := environmentSource{records}
			edits, err := draft.New(ctx, db, source)
			must(err)
			tx, err := db.BeginTx(ctx, nil)
			must(err)
			defer func() { _ = tx.Rollback() }()
			must(records.decide(ctx, tx, op.Member, op, true))
			edit, err := op.applyInstall(ctx, tx, edits, op.Member)
			must(err)
			if edit.Status != "editing" || edit.Generation != 1 {
				t.Fatal(edit)
			}
			must(tx.Commit())

			finish := op.edit()
			finish.Operation, finish.Action, finish.Expected = "completion", "finish", edit.Generation
			finish.ArgumentDigest = strings.Repeat("c", 64)
			if result == "interrupted" {
				finish.Action = "interrupt"
			}
			if _, err = edits.Apply(ctx, finish); err == nil {
				t.Fatal("an approval accepted a completion")
			}
			const limit int64 = 32_000_000_000
			size := limit
			if result == "oversize" {
				size++
			}
			seal := draft.Seal{
				Owner: finish.Owner, Draft: finish.Draft, Generation: finish.Expected, Version: 1, RootMount: 1,
				Complete: true, Verified: result != "invalid", Digest: strings.Repeat("b", 64),
				Files: []draft.SealedFile{{Path: "bin/example", Mount: 1, Device: 1, Inode: 1, Links: 1, Size: size, Ranges: []draft.FileRange{{End: size, Kind: "data"}}}},
			}
			f := &finishFixture{environmentSource: source, edit: op.edit(), finish: finish, sealed: draft.Snapshot{Seal: seal, Total: size}}
			final, err := draft.New(ctx, db, f)
			must(err)
			if finish.Action == "finish" {
				f.readErr = errors.New("snapshot unavailable")
				if _, err = final.Apply(ctx, finish); !errors.Is(err, f.readErr) {
					t.Fatal("expected a snapshot error", err)
				}
				f.readErr = nil
			}
			live.PermissionRevision++
			if _, err = final.Apply(ctx, finish); err == nil {
				t.Fatal("expected current authority")
			}
			live.PermissionRevision--
			want := environmentResult{Schema: 1, Operation: op, Generation: 1, Status: "failed", Failure: result}
			if result == "published" {
				want.Status, want.Failure, want.Digest, want.UncompressedBytes = result, "", seal.Digest, size
			}
			for _, commit := range []bool{false, true} {
				step, beginErr := db.BeginTx(ctx, nil)
				must(beginErr)
				defer func() { _ = step.Rollback() }()
				if _, readErr := records.outcome(ctx, step, op.Member, op); !errors.Is(readErr, errEnvironmentPending) {
					t.Fatal("before completion", readErr)
				}
				receipt, finishErr := final.ApplyTx(ctx, step, finish)
				must(finishErr)
				if receipt.Replayed || receipt.Owner != finish.Owner || receipt.Operation != finish.Operation || receipt.Draft != op.Draft {
					t.Fatal(receipt)
				}
				out := environmentResult{Schema: int64(receipt.Version), Operation: op, Generation: receipt.Generation, Status: receipt.Status, Failure: receipt.Failure, Digest: receipt.Digest}
				// The draft retains the measured size even on an oversize failure.
				// The member result counts only published bytes.
				if receipt.Status == "published" {
					out.UncompressedBytes = receipt.Total
				}
				if result == "oversize" && receipt.Total != size {
					t.Fatal("missing draft measurement", receipt.Total)
				}
				if out != want {
					t.Fatal("unexpected completion", out.Status, out.Failure)
				}
				must(records.completeInstall(ctx, step, out))
				if commit {
					must(step.Commit())
				} else {
					must(step.Rollback())
				}
			}
			must(db.Close())
			db, err = sql.Open("sqlite", path)
			must(err)
			final, err = draft.New(ctx, db, f)
			must(err)
			live.PermissionRevision++
			if _, err = final.Apply(ctx, finish); err == nil {
				t.Fatal("expected current authority on retry")
			}
			live.PermissionRevision--
			f.readErr = errors.New("snapshot requested again")
			replay, err := final.Apply(ctx, finish)
			must(err)
			if !replay.Replayed || replay.Status != want.Status || replay.Failure != want.Failure || replay.Digest != want.Digest || (result == "published" || result == "oversize") && replay.Total != size {
				t.Fatal(replay)
			}
			read, err := db.BeginTx(ctx, nil)
			must(err)
			defer func() { _ = read.Rollback() }()
			got, err := records.outcome(ctx, read, op.Member, op)
			must(err)
			if got != want {
				t.Fatal("stored result changed")
			}
			if records.completeInstall(ctx, read, got) == nil {
				t.Fatal("second result accepted")
			}
			if _, err = records.outcome(ctx, read, "other", op); !errors.Is(err, errEnvironmentDenied) {
				t.Fatal("wrong recipient", err)
			}
		})
	}
}
