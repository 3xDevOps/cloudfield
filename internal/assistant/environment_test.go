package assistant

import (
	"context"
	"database/sql"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	_ "modernc.org/sqlite"
)

func TestEnvironmentOperation(t *testing.T) {
	now := time.Unix(1000, 0)
	op := environmentOperation{environmentAuthority: environmentAuthority{Cluster: "a", Team: "b", Member: "c", Session: "d", ControllerRevision: 1, MembershipRevision: 2, PermissionRevision: 3}, Draft: "draft", Generation: 4, ID: "one", Action: "install", Package: "example", Version: "1.0", Expires: 1100}
	op.Digest = strings.Repeat("a", 64)
	op.ArgumentDigest = op.argumentDigest()
	first := op
	first.Generation = 0
	if err := first.validate(true, now); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*environmentOperation){
		func(x *environmentOperation) { x.Generation = -1 },
		func(x *environmentOperation) { x.Generation = math.MaxInt64 },
		func(x *environmentOperation) { x.ControllerRevision = 0 },
		func(x *environmentOperation) { x.PermissionRevision = -1 },
		func(x *environmentOperation) { x.MembershipRevision = 0 },
		func(x *environmentOperation) { x.Expires = now.Unix() },
	} {
		invalid := first
		change(&invalid)
		if invalid.validate(true, now) != errEnvironmentDenied {
			t.Fatal("invalid operation accepted")
		}
	}
	svc := new(Service)
	m := &member{id: op.Member, origin: Door(""), running: "turn", conv: t.Context(), read: t.Context()}
	live := op
	live.Expires = time.Now().Add(time.Minute).Unix()
	if c, err := svc.environmentCard(t.Context(), m, live, false); c != nil || err != nil {
		t.Fatal("ordinary session requested persistence")
	}
	if _, err := svc.environmentCard(t.Context(), m, live, true); err != errEnvironmentDenied {
		t.Fatal("repository turn")
	}
	m.read = nil
	m.fresh = m.conv
	m.origin.Door = "unknown"
	if _, err := svc.environmentCard(t.Context(), m, live, true); err != errEnvironmentDenied {
		t.Fatal("unknown origin")
	}
	m.origin = Door("")
	m.running = flushEntry
	if _, err := svc.environmentCard(t.Context(), m, live, true); err != errEnvironmentDenied {
		t.Fatal("expected a member turn")
	}
	m.running = "turn"
	if _, err := svc.environmentCard(t.Context(), m, live, true); err != nil {
		t.Fatal(err)
	}
}

func installFixture(t *testing.T, db *sql.DB, op environmentOperation) (environmentRecords, *environmentLive) {
	t.Helper()
	ctx := t.Context()
	m := &member{id: op.Member, origin: Door(""), running: "turn", conv: ctx, fresh: ctx}
	live := &environmentLive{environmentAuthority: op.environmentAuthority, Turn: "turn", Door: m.origin.Door, Granted: true, TrustedTurn: true}
	records, err := newEnvironmentRecords(ctx, db, func(context.Context, *sql.Tx, domain.MemberID) (environmentLive, error) { return *live, nil })
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = records.issue(ctx, tx, new(Service), m, op); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return records, live
}

func TestEnvironmentRecords(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "records.db")
	open := func() *sql.DB {
		db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_txlock=immediate")
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	db := open()
	defer func() { _ = db.Close() }()
	op := environmentOperation{environmentAuthority: environmentAuthority{"a", "b", "s", "m", 1, 2, 3}, Draft: "draft", ID: "one", Action: "install", Package: "example", Version: "1", Digest: strings.Repeat("a", 64), Expires: time.Now().Add(time.Hour).Unix()}
	op.ArgumentDigest = op.argumentDigest()
	r, live := installFixture(t, db, op)
	begin := func() *sql.Tx {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		return tx
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	deny := func(err error) {
		t.Helper()
		if err == nil {
			t.Fatal("unexpected acceptance")
		}
	}
	checkCard := func(state string) {
		t.Helper()
		c, readErr := r.memberCard(ctx, db, op.Member, op.ID)
		must(readErr)
		if c.State != state || c.EnvironmentResult != nil {
			t.Fatalf("card state %s, want %s without a result", c.State, state)
		}
	}
	checkCard(protocol.AssistantCardPending)
	r.now = func() time.Time { return time.Unix(op.Expires, 0) }
	checkCard(protocol.AssistantCardExpired)
	r.now = time.Now
	tx := begin()
	deny(r.claimInstall(ctx, tx, op, 1))
	deny(r.decide(ctx, tx, "other", op, true))
	changed := op
	changed.Package = "example; echo"
	changed.ArgumentDigest = changed.argumentDigest()
	deny(changed.validate(true, time.Now()))
	deny(r.decide(ctx, tx, op.Member, changed, true))
	live.OutsideRead = true
	deny(r.decide(ctx, tx, op.Member, op, true))
	live.OutsideRead = false
	must(r.decide(ctx, tx, op.Member, op, false))
	deny(r.decide(ctx, tx, op.Member, op, true))
	deny(r.claimInstall(ctx, tx, op, 1))
	must(tx.Rollback())
	tx = begin()
	must(r.decide(ctx, tx, op.Member, op, true))
	must(tx.Commit())
	must(db.Close())
	db = open()
	checkCard(protocol.AssistantCardApproved)
	tx = begin()
	changed.Package = "another"
	changed.ArgumentDigest = changed.argumentDigest()
	deny(r.claimInstall(ctx, tx, changed, 1))
	deny(r.claimInstall(ctx, tx, op, 2))
	original := *live
	for _, change := range []func(*environmentLive){
		func(l *environmentLive) { l.Member = "other" }, func(l *environmentLive) { l.MembershipRevision++ }, func(l *environmentLive) { l.ControllerRevision++ }, func(l *environmentLive) { l.PermissionRevision++ }, func(l *environmentLive) { l.Granted = false }, func(l *environmentLive) { l.TrustedTurn = false }, func(l *environmentLive) { l.OutsideRead = true }, func(l *environmentLive) { l.Turn = "other" }, func(l *environmentLive) { l.Door = "other" }, func(l *environmentLive) { l.Cluster = "other" }, func(l *environmentLive) { l.Team = "other" }, func(l *environmentLive) { l.Session = "other" },
	} {
		change(live)
		deny(r.claimInstall(ctx, tx, op, 1))
		*live = original
	}
	must(r.revoke(ctx, tx, op.Member, op))
	deny(r.claimInstall(ctx, tx, op, 1))
	must(tx.Rollback())
	tx = begin()
	r.now = func() time.Time { return time.Unix(op.Expires, 0) }
	deny(r.claimInstall(ctx, tx, op, 1))
	r.now = time.Now
	must(tx.Rollback())
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			attempt, e := db.BeginTx(ctx, nil)
			if e == nil {
				defer func() { _ = attempt.Rollback() }()
				e = r.claimInstall(ctx, attempt, op, 1)
				if e == nil {
					e = attempt.Commit()
				}
			}
			results <- e
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a == nil {
		a, b = b, a
	}
	if a != sql.ErrNoRows || b != nil {
		t.Fatalf("claims: %v, %v", a, b)
	}
	must(db.Close())
	db = open()
	checkCard(protocol.AssistantCardRunning)
	tx = begin()
	deny(r.claimInstall(ctx, tx, op, 1))
	if _, err := r.outcome(ctx, tx, op.Member, op); err != errEnvironmentPending {
		t.Fatal(err)
	}
	out := environmentResult{Schema: 1, Operation: op, Generation: 2, Status: "failed", Failure: "invalid"}
	err := r.completeInstall(ctx, tx, out)
	deny(err)
	live.Turn = ""
	live.TrustedTurn = false
	r.now = func() time.Time { return time.Unix(op.Expires, 0) }
	live.Granted = false
	out.Generation = 1
	err = r.completeInstall(ctx, tx, out)
	must(err)
	err = r.completeInstall(ctx, tx, out)
	deny(err)
	must(tx.Commit())
	must(db.Close())
	db = open()
	tx = begin()
	defer func() { _ = tx.Rollback() }()
	retry := out
	retry.Failure = "different"
	deny(r.completeInstall(ctx, tx, retry))
	_, err = r.outcome(ctx, tx, op.Member, op)
	deny(err)
	live.Granted = true
	_, err = r.outcome(ctx, tx, "other", op)
	deny(err)
	deny(r.claimInstall(ctx, tx, op, 1))
	got, err := r.outcome(ctx, tx, op.Member, op)
	must(err)
	if got != out {
		t.Fatal("wrong result")
	}
	must(r.revoke(ctx, tx, op.Member, op))
	_, err = r.outcome(ctx, tx, op.Member, op)
	deny(err)
}

func TestEnvironmentPublication(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "records.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	op := environmentOperation{environmentAuthority: environmentAuthority{"a", "b", "s", "m", 1, 2, 3}, Draft: "draft", ID: "one", Action: "install", Package: "example", Version: "1", Digest: strings.Repeat("a", 64), Expires: time.Now().Add(time.Hour).Unix()}
	op.ArgumentDigest = op.argumentDigest()
	r, live := installFixture(t, db, op)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = r.decide(ctx, tx, op.Member, op, true); err != nil {
		t.Fatal(err)
	}
	if err = r.claimInstall(ctx, tx, op, 1); err != nil {
		t.Fatal(err)
	}
	out := environmentResult{Schema: 1, Operation: op, Status: "published", Generation: 1, UncompressedBytes: 123, Digest: strings.Repeat("b", 64)}
	if err = r.completeInstall(ctx, tx, out); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	live.Turn = ""
	live.TrustedTurn = false
	r.now = func() time.Time { return time.Unix(op.Expires, 0) }
	read, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = read.Rollback() }()
	got, err := r.outcome(ctx, read, op.Member, op)
	if err != nil || got != out {
		t.Fatal("expected the recorded publication", err)
	}
}
