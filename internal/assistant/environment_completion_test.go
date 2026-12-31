//go:build linux

package assistant

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

// Only the fixture's server can finish a committed edit. The approval
// source itself accepts no finish request and provides no snapshot.
type finishFixture struct {
	environmentSource
	finish  draft.Request
	sealed  draft.Snapshot
	readErr error
}

func (f finishFixture) Authorize(_ context.Context, _ *sql.Tx, r draft.Request) error {
	if r != f.finish {
		return ErrInstallDenied
	}
	return nil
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
			op := environmentOperation{InstallAuthority: InstallAuthority{"cluster", "team", "session", "member", 4, 3, 2}, Draft: "draft", ID: "edit", Action: "install", Package: "example", Version: "1", Digest: strings.Repeat("a", 64), Expires: time.Now().Add(time.Hour).Unix()}
			op.ArgumentDigest = op.argumentDigest()
			records, live := installFixture(t, db, op)
			now := time.Now()
			records.now = func() time.Time { return now }
			card, err := records.memberCard(ctx, db, op.Member, op.ID)
			must(err)
			if card.State != protocol.AssistantCardPending || card.EnvironmentResult != nil {
				t.Fatal("expected pending install")
			}
			source := environmentSource{records}
			edits, err := draft.New(ctx, db, source)
			must(err)
			begin := func() *sql.Tx {
				t.Helper()
				tx, beginErr := db.BeginTx(ctx, nil)
				must(beginErr)
				return tx
			}
			tx := begin()
			defer func() { _ = tx.Rollback() }()
			must(records.decide(ctx, tx, op.Member, op, true))
			edit, err := op.applyInstall(ctx, tx, edits, op.Member)
			must(err)
			if edit.Status != "editing" || edit.Generation != 1 {
				t.Fatal(edit)
			}
			must(tx.Commit())

			installs, err := NewEnvironmentInstalls(ctx, db, records.current)
			must(err)
			later := op
			later.ID = "later"
			installFixture(t, db, later)
			_, err = installs.Decide(ctx, op.Member, later.ID, false)
			must(err)
			now = time.Unix(op.Expires, 0)
			expired := begin()
			if _, err = op.applyInstall(ctx, expired, edits, op.Member); !errors.Is(err, ErrInstallDenied) {
				t.Fatal("expired card", err)
			}
			must(expired.Rollback())
			live.Turn, live.TrustedTurn = "", false
			running, err := records.memberCard(ctx, db, op.Member, op.ID)
			must(err)
			if running.State != protocol.AssistantCardRunning || running.EnvironmentResult != nil {
				t.Fatal("expected running install after the decision window")
			}
			finish := op.edit()
			finish.Expires = now.Add(time.Hour).Unix()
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
			f := &finishFixture{environmentSource: source, finish: finish, sealed: draft.Snapshot{Seal: seal, Total: size}}
			final, err := draft.New(ctx, db, f)
			must(err)
			complete := func(ctx context.Context, tx *sql.Tx, st *draft.Store, r draft.Request) (draft.Result, error) {
				return source.finishInstall(ctx, tx, st, op.reservation(), r)
			}
			if finish.Action == "finish" {
				objects, publishErr := artifact.OpenLocal(t.TempDir())
				must(publishErr)
				unavailable := func(context.Context, *sql.Tx, draft.Request, draftterminal.Transfer) (int64, workerrecovery.Target, error) {
					return 0, workerrecovery.Target{}, ErrInstallDenied
				}
				pub, publishErr := installs.Publisher(ctx, op.reservation(), objects, unavailable, &installPublications{environmentSource: source, finish: finish})
				must(publishErr)
				complete = pub.Complete
			}
			reject := func(step *sql.Tx, r draft.Request) {
				t.Helper()
				if _, finishErr := complete(ctx, step, final, r); finishErr == nil {
					t.Fatal("unexpected completion")
				}
				must(step.Rollback())
			}
			if finish.Action == "finish" {
				f.readErr = errors.New("snapshot unavailable")
				step := begin()
				if _, err = complete(ctx, step, final, finish); !errors.Is(err, f.readErr) {
					t.Fatal("expected a snapshot error", err)
				}
				must(step.Rollback())
				f.readErr = nil
			}
			live.PermissionRevision++
			reject(begin(), finish)
			live.PermissionRevision--
			live.OutsideRead = true
			reject(begin(), finish)
			live.OutsideRead = false
			changed := finish
			changed.ArgumentDigest = strings.Repeat("d", 64)
			reject(begin(), changed)
			for _, change := range []func(*draft.Request){
				func(r *draft.Request) { r.Action = "edit" },
				func(r *draft.Request) { r.Session = "other" },
				func(r *draft.Request) { r.AuthorizationRevision++ },
				func(r *draft.Request) { r.Expected++ },
			} {
				f.finish = finish
				change(&f.finish)
				reject(begin(), f.finish)
			}
			f.finish = finish
			for _, q := range []string{
				"UPDATE install_cards SET revoked=1",
				"UPDATE draft_operations SET result=X'00'",
				"UPDATE drafts SET generation=generation+1",
				"UPDATE install_jobs SET result=X'00'",
			} {
				step := begin()
				_, err = step.ExecContext(ctx, q)
				must(err)
				reject(step, finish)
			}
			want := environmentResult{Schema: 1, Operation: op, Generation: 1, Status: "failed", Failure: result}
			if result == "published" {
				want.Status, want.Failure, want.Digest, want.UncompressedBytes = result, "", seal.Digest, size
			}
			var receipt draft.Result
			for _, commit := range []bool{false, true} {
				step := begin()
				defer func() { _ = step.Rollback() }()
				if _, readErr := records.outcome(ctx, step, op.Member, op); !errors.Is(readErr, errEnvironmentPending) {
					t.Fatal("before completion", readErr)
				}
				receipt, err = complete(ctx, step, final, finish)
				must(err)
				if receipt.Replayed || receipt.Status != want.Status || receipt.Failure != want.Failure || receipt.Digest != want.Digest || (result == "published" || result == "oversize") && receipt.Total != size {
					t.Fatal(receipt)
				}
				got, readErr := records.outcome(ctx, step, op.Member, op)
				must(readErr)
				if got != want {
					t.Fatal("unexpected completion", got.Status, got.Failure)
				}
				if commit {
					must(step.Commit())
				} else {
					must(step.Rollback())
				}
			}
			must(db.Close())
			db, err = sql.Open("sqlite", path)
			must(err)
			installs, err = NewEnvironmentInstalls(ctx, db, records.current)
			must(err)
			pending, err := installs.Pending(ctx)
			must(err)
			if len(pending) != 0 {
				t.Fatal("still pending after completion")
			}
			cards, err := installs.Cards(ctx, op.Member)
			must(err)
			if len(cards) != 1 || cards[0].ID != op.ID {
				t.Fatal("expected the last completed job even after a newer proposal")
			}
			done := cards[0]
			wantState := protocol.AssistantCardFailed
			if result == "published" {
				wantState = protocol.AssistantCardSucceeded
			}
			if done.State != wantState || done.EnvironmentResult == nil || done.EnvironmentResult.Status != want.Status || done.EnvironmentResult.Failure != want.Failure ||
				!card.CreatedAt.Equal(done.CreatedAt) || !card.ExpiresAt.Equal(done.ExpiresAt) || string(card.Params) != string(done.Params) {
				t.Fatal("unexpected member card after restart")
			}
			if _, err = records.memberCard(ctx, db, "other", op.ID); !errors.Is(err, ErrInstallDenied) {
				t.Fatal("expected member check", err)
			}
			final, err = draft.New(ctx, db, f)
			must(err)
			live.PermissionRevision++
			if _, err = records.memberCard(ctx, db, op.Member, op.ID); !errors.Is(err, ErrInstallDenied) {
				t.Fatal("expected current permission check", err)
			}
			reject(begin(), finish)
			live.PermissionRevision--
			f.readErr = errors.New("snapshot requested again")
			mismatch := receipt
			mismatch.Operation = op.ID
			raw, err := json.Marshal(mismatch)
			must(err)
			step := begin()
			_, err = step.ExecContext(ctx, "UPDATE draft_operations SET result=? WHERE operation=?", raw, finish.Operation)
			must(err)
			reject(step, finish)
			step = begin()
			_, err = step.ExecContext(ctx, "UPDATE install_jobs SET result=NULL")
			must(err)
			reject(step, finish)
			f.finish.Operation = "another"
			reject(begin(), f.finish)
			f.finish = finish
			read := begin()
			defer func() { _ = read.Rollback() }()
			replay, err := complete(ctx, read, final, finish)
			must(err)
			receipt.Replayed = true
			if replay != receipt {
				t.Fatal(replay)
			}
			var jobs, receipts int
			must(read.QueryRowContext(ctx, "SELECT count(*),(SELECT count(*) FROM draft_operations) FROM install_jobs").Scan(&jobs, &receipts))
			if jobs != 1 || receipts != 2 {
				t.Fatal(jobs, receipts)
			}
			got, err := records.outcome(ctx, read, op.Member, op)
			must(err)
			if got != want {
				t.Fatal("stored result changed")
			}
			if records.completeInstall(ctx, read, got) == nil {
				t.Fatal("second result accepted")
			}
			if _, err = records.outcome(ctx, read, "other", op); !errors.Is(err, ErrInstallDenied) {
				t.Fatal("wrong recipient", err)
			}
			pin := draft.Result{Version: 1, Owner: finish.Owner, Draft: op.Draft, Operation: "launch", Generation: edit.Generation,
				Status: "pinned", Digest: seal.Digest, Total: size}
			check := func(out draft.Result) error {
				return installs.CheckPublication(ctx, read, op.reservation(), out)
			}
			if result != "published" {
				if check(pin) == nil {
					t.Fatal("accepted a failed install")
				}
				return
			}
			must(check(pin))
			_, err = read.ExecContext(ctx, "UPDATE drafts SET generation=generation+1")
			must(err)
			pin.Replayed = true
			must(check(pin))
			for _, change := range []func(*draft.Result){
				func(r *draft.Result) { r.Member = "other" },
				func(r *draft.Result) { r.Team = "other" },
				func(r *draft.Result) { r.Draft = "other" },
				func(r *draft.Result) { r.Generation++ },
				func(r *draft.Result) { r.Digest = op.Digest },
				func(r *draft.Result) { r.Total-- },
				func(r *draft.Result) { r.Status = "pending" },
			} {
				other := pin
				change(&other)
				if check(other) == nil {
					t.Fatal("accepted a changed pin", other)
				}
			}
			live.PermissionRevision++
			live.MembershipRevision++
			live.ControllerRevision++
			must(check(pin))
			if _, err = records.outcome(ctx, read, op.Member, op); !errors.Is(err, ErrInstallDenied) {
				t.Fatal("changed card authority", err)
			}
			live.Granted = false
			if check(pin) == nil {
				t.Fatal("missing permission")
			}
			live.Granted = true
			live.Session = "other"
			if check(pin) == nil {
				t.Fatal("different editor")
			}
			live.Session = op.Session
			must(records.revoke(ctx, read, op.Member, op))
			if check(pin) == nil {
				t.Fatal("accepted a revoked approval")
			}
		})
	}
}

// The server has fenced this editor independently of its install card.
// Authorize runs on both sides of the transition and on replay.
type interruptFixture struct {
	finishFixture
	original environmentOperation
	fenced   bool
}

func (f interruptFixture) Authorize(ctx context.Context, tx *sql.Tx, r draft.Request) error {
	edit := f.original.edit()
	if !f.fenced || r != f.finish || r.Action != "interrupt" || r.Owner != edit.Owner || r.Draft != edit.Draft ||
		r.Session != edit.Session || r.Expected != edit.Expected+1 {
		return ErrInstallDenied
	}
	live, err := f.approvals.current(ctx, tx, f.original.Member)
	if err != nil {
		return err
	}
	current := f.original.InstallAuthority
	current.ControllerRevision, current.MembershipRevision, current.PermissionRevision = r.ControllerRevision, r.MembershipRevision, r.AuthorizationRevision
	if !live.Granted || live.OutsideRead || live.InstallAuthority != current {
		return ErrInstallDenied
	}
	var request, result, stopped []byte
	var editor string
	err = tx.QueryRowContext(ctx, `SELECT o.request,o.result,d.editor,i.result FROM drafts d
 JOIN draft_operations o ON o.operation=? JOIN draft_operations i ON i.operation=?
 JOIN install_jobs j ON j.id=o.operation AND j.generation=d.generation AND j.result IS NULL
 WHERE d.cluster=? AND d.team=? AND d.member=? AND d.draft=? AND d.generation=?`,
		edit.Operation, r.Operation, r.Cluster, r.Team, r.Member, r.Draft, r.Expected).Scan(&request, &result, &editor, &stopped)
	if err != nil {
		return err
	}
	var original draft.Request
	var receipt draft.Result
	want := draft.Result{Version: 1, Owner: r.Owner, Draft: r.Draft, Operation: edit.Operation, Generation: r.Expected, Status: "editing"}
	if json.Unmarshal(request, &original) != nil || original != edit || json.Unmarshal(result, &receipt) != nil || receipt != want {
		return ErrInstallDenied
	}
	if editor == r.Session && stopped == nil {
		return nil
	}
	want.Operation, want.Status, want.Failure = r.Operation, "failed", "interrupted"
	var interrupted draft.Result
	if editor != "" || json.Unmarshal(stopped, &interrupted) != nil || interrupted != want {
		return ErrInstallDenied
	}
	return nil
}

func TestEnvironmentDraftInterrupt(t *testing.T) {
	for _, reason := range []string{"revision", "revoked"} {
		t.Run(reason, func(t *testing.T) {
			ctx := t.Context()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "draft.db"))
			must(err)
			defer func() { _ = db.Close() }()
			begin := func() *sql.Tx {
				t.Helper()
				tx, beginErr := db.BeginTx(ctx, nil)
				must(beginErr)
				return tx
			}
			op := environmentOperation{InstallAuthority: InstallAuthority{"cluster", "team", "session", "member", 4, 3, 2}, Draft: "draft", ID: "edit", Action: "install", Package: "example", Version: "1", Digest: strings.Repeat("a", 64), Expires: time.Now().Add(time.Hour).Unix()}
			op.ArgumentDigest = op.argumentDigest()
			records, live := installFixture(t, db, op)
			source := environmentSource{records}
			edits, err := draft.New(ctx, db, source)
			must(err)
			approve := func(candidate environmentOperation) draft.Result {
				t.Helper()
				step := begin()
				defer func() { _ = step.Rollback() }()
				must(records.decide(ctx, step, candidate.Member, candidate, true))
				out, editErr := candidate.applyInstall(ctx, step, edits, candidate.Member)
				must(editErr)
				must(step.Commit())
				return out
			}
			edit := approve(op)
			if edit.Status != "editing" || edit.Generation != 1 {
				t.Fatal(edit)
			}
			wantDenied := ErrInstallDenied
			if reason == "revoked" {
				revoke := begin()
				must(records.revoke(ctx, revoke, op.Member, op))
				must(revoke.Commit())
				wantDenied = sql.ErrNoRows
			} else {
				live.PermissionRevision++
			}
			next := op
			next.InstallAuthority, next.Generation, next.ID = live.InstallAuthority, edit.Generation, "busy"
			installFixture(t, db, next)
			if blocked := approve(next); blocked.Status != "failed" || blocked.Failure != "busy" {
				t.Fatal(blocked)
			}

			stop := op.edit()
			stop.Expected, stop.AuthorizationRevision = edit.Generation, live.PermissionRevision
			stop.Action, stop.Operation, stop.ArgumentDigest = "interrupt", "stop", strings.Repeat("c", 64)
			f := &interruptFixture{finishFixture: finishFixture{environmentSource: source, finish: stop}, original: op}
			terminal, err := draft.New(ctx, db, f)
			must(err)
			if _, err = terminal.Apply(ctx, stop); !errors.Is(err, ErrInstallDenied) {
				t.Fatal("missing fence", err)
			}
			f.fenced = true
			live.PermissionRevision++
			if _, err = terminal.Apply(ctx, stop); !errors.Is(err, ErrInstallDenied) {
				t.Fatal("changed terminal authority", err)
			}
			live.PermissionRevision--
			for _, revision := range []int64{op.PermissionRevision, op.PermissionRevision + 1} {
				step := begin()
				request := stop
				request.AuthorizationRevision = revision
				if _, err = source.finishInstall(ctx, step, terminal, op.reservation(), request); !errors.Is(err, ErrInstallDenied) && !errors.Is(err, sql.ErrNoRows) {
					t.Fatal("stale approval", err)
				}
				must(step.Rollback())
			}
			changed := begin()
			_, err = changed.ExecContext(ctx, "UPDATE drafts SET editor='other'")
			must(err)
			if _, err = terminal.ApplyTx(ctx, changed, stop); !errors.Is(err, ErrInstallDenied) {
				t.Fatal("changed editor", err)
			}
			must(changed.Rollback())

			want := draft.Result{Version: 1, Owner: stop.Owner, Draft: stop.Draft, Operation: stop.Operation, Generation: edit.Generation, Status: "failed", Failure: "interrupted"}
			for _, commit := range []bool{false, true} {
				step := begin()
				got, stopErr := terminal.ApplyTx(ctx, step, stop)
				must(stopErr)
				if got != want {
					t.Fatal(got)
				}
				if commit {
					must(step.Commit())
				} else {
					must(step.Rollback())
				}
			}
			want.Replayed = true
			if replay, replayErr := terminal.Apply(ctx, stop); replayErr != nil || replay != want {
				t.Fatal(replay, replayErr)
			}
			next.ID = "next"
			installFixture(t, db, next)
			fresh := approve(next)
			if fresh.Status != "editing" || fresh.Generation != edit.Generation+1 {
				t.Fatal(fresh)
			}
			if _, err = terminal.Apply(ctx, stop); !errors.Is(err, sql.ErrNoRows) {
				t.Fatal("stale interrupt", err)
			}
			read := begin()
			defer func() { _ = read.Rollback() }()
			if _, err = records.outcome(ctx, read, op.Member, op); !errors.Is(err, wantDenied) {
				t.Fatal("original result", err)
			}
			var matches int
			must(read.QueryRowContext(ctx, `SELECT count(*) FROM drafts d JOIN install_jobs j ON j.id=?
 WHERE d.generation=? AND d.editor=? AND d.published=0 AND d.total=0 AND d.digest='' AND j.result IS NULL`,
				op.ID, fresh.Generation, next.Session).Scan(&matches))
			if matches != 1 {
				t.Fatal("expected only the new editor and no publication")
			}
		})
	}
}
