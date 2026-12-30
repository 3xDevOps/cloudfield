package draft

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

type fixture struct {
	consent     Request
	snapshot    Snapshot
	snapshotErr error
	revoked     bool
	failQueue   bool
}

func (f *fixture) AuthorizePrevious(_ context.Context, _ *sql.Tx, r Request) error {
	if r != f.consent {
		return errors.New("selection unavailable")
	}
	return nil
}

func (f *fixture) Enqueue(ctx context.Context, tx *sql.Tx, r Request, generation int64) error {
	if _, err := tx.ExecContext(ctx, "INSERT INTO queue VALUES (?,?)", r.Operation, generation); err != nil {
		return err
	}
	if f.failQueue {
		return errors.New("queue unavailable")
	}
	return nil
}

func (f *fixture) Authorize(_ context.Context, _ *sql.Tx, r Request) error {
	if f.revoked || r.MembershipRevision != 1 {
		return errors.New("denied")
	}
	return nil
}
func (f *fixture) Snapshot(context.Context, *sql.Tx, Request) (Snapshot, error) {
	return f.snapshot, f.snapshotErr
}

func TestDraft(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "draft.db") + "?_pragma=busy_timeout(5000)"
	owner := Owner{"cluster", "team", "member"}
	f := &fixture{snapshot: sealedFixture(owner, limit-1)}
	open := func() *Store {
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		s, err := New(ctx, db, f)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	request := func(action, op string, g int64) Request {
		r := Request{Owner: owner, Version: 1, ControllerRevision: 1, MembershipRevision: 1, AuthorizationRevision: 1, Session: "terminal", Draft: "draft", Operation: op, Scope: "edit", Action: action, ArgumentDigest: strings.Repeat("c", 64), Expected: g, Expires: time.Now().Add(time.Hour).Unix()}
		if action == "pin" {
			r.Scope = "launch"
			r.Session = "launch"
		}
		return r
	}
	apply := func(r Request) Result {
		t.Helper()
		out, err := s.Apply(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	reject := func(r Request) {
		t.Helper()
		if out, err := s.Apply(ctx, r); err == nil || out != (Result{}) {
			t.Fatal(out, err)
		}
	}
	if _, err := s.db.ExecContext(ctx, "CREATE TABLE queue(operation TEXT PRIMARY KEY, generation INTEGER)"); err != nil {
		t.Fatal(err)
	}
	start := request("edit", "start", 0)
	f.failQueue = true
	reject(start)
	f.failQueue = false
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.ApplyTx(ctx, tx, start); err != nil || got.Status != "editing" {
		t.Fatal(got, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	bad := start
	bad.Version++
	reject(bad)
	bad = start
	bad.Scope = "launch"
	reject(bad)
	bad = start
	bad.Expires = 1
	reject(bad)
	type reply struct {
		out Result
		err error
	}
	replies := make(chan reply, 2)
	for range 2 {
		go func() {
			out, err := s.Apply(ctx, start)
			replies <- reply{out, err}
		}()
	}
	fresh := 0
	for range 2 {
		got := <-replies
		if got.err != nil || got.out.Generation != 1 || got.out.Status != "editing" {
			t.Fatal(got)
		}
		if !got.out.Replayed {
			fresh++
		}
	}
	if fresh != 1 {
		t.Fatal(fresh)
	}
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	if got := apply(start); !got.Replayed || got.Generation != 1 {
		t.Fatal(got)
	}
	var count int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM queue WHERE operation=? AND generation=1", start.Operation).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	finish := request("finish", "first", 1)
	f.snapshotErr = errors.New("traversal interrupted")
	if _, err := s.Apply(ctx, finish); !errors.Is(err, f.snapshotErr) {
		t.Fatal(err)
	}
	f.snapshotErr = nil
	first := apply(finish)
	if first.Status != "published" || first.Total != 32_000_000_000 || first.Digest != f.snapshot.Digest {
		t.Fatal(first)
	}
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	first.Replayed = true
	if apply(finish) != first {
		t.Fatal("receipt changed")
	}
	bad = finish
	bad.ArgumentDigest = strings.Repeat("d", 64)
	reject(bad)
	f.revoked = true
	reject(finish)
	f.revoked = false
	pin := request("pin", "original", 1)
	original := apply(pin)
	if original.Status != "pinned" || original.Total != first.Total || original.Digest != first.Digest {
		t.Fatal(original)
	}
	apply(request("edit", "second", 1))
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	if got := apply(request("interrupt", "stop", 2)); got.Failure != "interrupted" {
		t.Fatal(got)
	}
	if got := apply(request("pin", "after-stop", 2)); got.Failure != "selection-required" || got.Digest != "" {
		t.Fatal(got)
	}
	previous := request("pin", "previous", 2)
	previous.PreviousGeneration, previous.PreviousDigest = 1, first.Digest
	reject(previous)
	f.consent = previous
	if got := apply(previous); got.Status != "pinned" || got.Generation != 1 || got.Digest != first.Digest {
		t.Fatal(got)
	}
	bad = previous
	bad.PreviousDigest = strings.Repeat("e", 64)
	reject(bad)
	bad.Operation = "different"
	f.consent = bad
	if got := apply(bad); got.Failure != "stale" || got.Digest != "" {
		t.Fatal(got)
	}
	gen := int64(2)
	for _, name := range []string{"oversize", "measured-oversize", "measured-invalid", "measured-other", "overflow", "partial", "unverified", "digest", "generation", "owner"} {
		if got := apply(request("edit", name, gen)); got.Status != "editing" {
			t.Fatal(got)
		}
		gen++
		snap := f.snapshot
		f.snapshot.Generation = gen
		switch name {
		case "oversize", "measured-oversize", "measured-other":
			f.snapshot = sealedFixture(owner, limit)
			f.snapshot.Generation = gen
			if name == "measured-other" {
				f.snapshot.Member = "other"
			}
		case "measured-invalid":
			f.snapshot.Digest = "invalid"
		case "overflow":
			f.snapshot = sealedFixture(owner, math.MaxInt64)
			f.snapshot.Generation = gen
		case "partial":
			f.snapshot.Complete = false
		case "unverified":
			f.snapshot.Verified = false
		case "digest":
			f.snapshot.Digest = "invalid"
		case "generation":
			f.snapshot.Generation--
		case "owner":
			f.snapshot.Member = "other"
		}
		if strings.HasPrefix(name, "measured-") {
			f.snapshot, f.snapshotErr = NewSnapshot(f.snapshot.Seal)
			if f.snapshotErr == nil {
				t.Fatal(name, "expected measurement error")
			}
		}
		finishRequest := request("finish", "finish-"+name, gen)
		got := apply(finishRequest)
		f.snapshotErr = nil
		wantFailure, wantTotal := "invalid", int64(0)
		if name == "oversize" || name == "measured-oversize" {
			wantFailure, wantTotal = "oversize", limit+1
		}
		if got.Status != "failed" || got.Failure != wantFailure || got.Digest != "" || got.Total != wantTotal {
			t.Fatal(name, got)
		}
		got.Replayed = true
		if replay := apply(finishRequest); replay != got {
			t.Fatal(name, replay)
		}
		if got := apply(request("pin", "pin-"+name, gen)); got.Failure != "selection-required" || got.Digest != "" {
			t.Fatal(name, got)
		}
		f.snapshot = snap
	}
	if got := apply(request("finish", "late", 1)); got.Failure != "stale" {
		t.Fatal(got)
	}
	apply(request("edit", "last", gen))
	gen++
	f.snapshot.Generation = gen
	f.snapshot.Digest = strings.Repeat("b", 64)
	race := request("pin", "race", gen)
	if got := apply(race); got.Status != "pending" || got.Digest != "" {
		t.Fatal(got)
	}
	bad = race
	bad.Session = "changed"
	reject(bad)
	previous.Operation = "late-selection"
	f.consent = previous
	if got := apply(previous); got.Failure != "stale" {
		t.Fatal(got)
	}
	done := make(chan error, 1)
	go func() {
		got, err := s.Apply(ctx, race)
		pending := got.Status == "pending" && got.Digest == ""
		published := got.Generation == gen && got.Digest == f.snapshot.Digest
		if err == nil && !pending && !published {
			err = errors.New("inconsistent pin")
		}
		done <- err
	}()
	if got := apply(request("finish", "publish", gen)); got.Status != "published" {
		t.Fatal(got)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := apply(race); got.Status != "pinned" || got.Generation != gen || got.Digest != f.snapshot.Digest {
		t.Fatal(got)
	}
	original.Replayed = true
	if err := ValidateImport(original, sealedFixture(owner, limit-1)); err != nil {
		t.Fatal(err)
	}
	if apply(pin) != original {
		t.Fatal("original pin changed")
	}
	if got := apply(request("pin", "current", gen)); got.Digest != f.snapshot.Digest {
		t.Fatal(got)
	}
}
