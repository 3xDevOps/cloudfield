package draftterminal

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
	_ "modernc.org/sqlite"
)

type fixture struct {
	db              *sql.DB
	saved, reserved Transfer
	snapshot        draft.Snapshot
}

func (f *fixture) Retain(ctx context.Context, x Transfer) error {
	var e Edit
	err := f.db.QueryRowContext(ctx, "SELECT cluster,team,member,draft,operation,generation FROM edits WHERE operation=? AND session=?", x.Operation, string(x.Target.Source.Run)).Scan(&e.Cluster, &e.Team, &e.Member, &e.Draft, &e.Operation, &e.Generation)
	if err != nil {
		return err
	}
	if x.Edit != e {
		return errors.New("different edit")
	}
	if f.saved.Version != 0 {
		return errors.New("already retained")
	}
	f.saved = x
	return nil
}

func (f *fixture) Claim(_ context.Context, x Transfer) error {
	if x != f.reserved {
		return errors.New("no reservation")
	}
	f.reserved = Transfer{}
	return nil
}

func (*fixture) AuthorizePrevious(context.Context, *sql.Tx, draft.Request) error {
	return errors.New("no selection")
}
func (*fixture) Authorize(context.Context, *sql.Tx, draft.Request) error { return nil }
func (*fixture) Enqueue(ctx context.Context, tx *sql.Tx, r draft.Request, g int64) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO edits VALUES(?,?,?,?,?,?,?)", r.Cluster, r.Team, r.Member, r.Draft, r.Operation, g, r.Session)
	return err
}
func (f *fixture) Snapshot(context.Context, *sql.Tx, draft.Request) (draft.Snapshot, error) {
	return f.snapshot, nil
}

func TestInterruptedEdit(t *testing.T) {
	ctx := t.Context()
	owner := draft.Owner{Cluster: "cluster", Team: "team", Member: "member"}
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.ExecContext(ctx, "CREATE TABLE edits(cluster,team,member,draft,operation TEXT PRIMARY KEY,generation,session)"); err != nil {
		t.Fatal(err)
	}
	f := &fixture{db: db}
	store, err := draft.New(ctx, db, f)
	if err != nil {
		t.Fatal(err)
	}
	apply := func(action, op string, g int64) draft.Result {
		scope := "edit"
		if action == "pin" {
			scope = "launch"
		}
		r, err := store.Apply(ctx, draft.Request{Owner: owner, Version: 1, ControllerRevision: 1, MembershipRevision: 1, AuthorizationRevision: 1, Session: "terminal", Draft: "draft", Operation: op, Scope: scope, Action: action, ArgumentDigest: strings.Repeat("c", 64), Expected: g, Expires: time.Now().Add(time.Hour).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	edit := apply("edit", "start", 0)
	if edit.Status != "editing" {
		t.Fatal(edit)
	}
	root := filepath.Join(t.TempDir(), "objects")
	open := func() Adapter {
		objects, err := artifact.Open(root, owner.Team, [32]byte{1})
		if err != nil {
			t.Fatal(err)
		}
		return Adapter{owner, objects, t.TempDir(), f}
	}
	a := open()
	const data = "partial install"
	x := Transfer{Version: 1, Edit: Edit{owner, edit.Draft, edit.Operation, edit.Generation},
		Target: workerrecovery.Target{Source: workerrecovery.Session{Team: owner.Team, Run: "terminal", Worker: "first", Generation: 7}},
		Point:  artifact.Point{Capture: artifact.Capture{Run: "terminal", Generation: 7, At: time.Now()}, Size: int64(len(data)), Disk: sha256.Sum256([]byte(data))}}
	if _, err = a.Retain(ctx, x, strings.NewReader("changed install")); err == nil {
		t.Fatal("unexpected receipt")
	}
	other := x
	other.Generation++
	if _, err = a.Retain(ctx, other, strings.NewReader(data)); err == nil {
		t.Fatal("unexpected edit")
	}
	if _, err = a.Retain(ctx, x, strings.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if r := apply("interrupt", "disconnect", 1); r.Failure != "interrupted" {
		t.Fatal(r)
	}
	if r := apply("pin", "before", 1); r.Failure != "unavailable" {
		t.Fatal(r)
	}
	if r := apply("edit", "repair", 1); r.Status != "editing" {
		t.Fatal(r)
	}
	if r := apply("pin", "during", 2); r.Status != "pending" {
		t.Fatal(r)
	}
	a = open()
	x = f.saved
	x.Target.Worker = "second"
	x.Target.Generation = 8
	f.reserved = x
	calls := 0
	lost := errors.New("reply unavailable")
	stage := func(_ context.Context, dst workerrecovery.Target, d workerrecovery.Restore) error {
		calls++
		b, err := io.ReadAll(d.State)
		if err != nil || string(b) != data || dst != x.Target || d.Point != x.Point || !slices.Equal(d.Dirs, []string{"draft"}) || d.Checkout != nil || d.Park != nil {
			t.Fatal("unexpected stage")
		}
		if calls == 1 {
			return lost
		}
		return nil
	}
	for _, change := range []func(*Transfer){
		func(y *Transfer) { y.Version++ }, func(y *Transfer) { y.Member = "other" }, func(y *Transfer) { y.Generation++ }, func(y *Transfer) { y.Target.Generation-- }, func(y *Transfer) { y.Point.Disk[0]++ },
	} {
		y := x
		change(&y)
		if a.Stage(ctx, y, stage) == nil {
			t.Fatal("unexpected transfer")
		}
	}
	if !errors.Is(a.Stage(ctx, x, stage), lost) || a.Stage(ctx, x, stage) == nil || calls != 1 {
		t.Fatal("unexpected retry")
	}
	x.Target.Generation++
	x.Target.Worker = "third"
	f.reserved = x
	if err = a.Stage(ctx, x, stage); err != nil || calls != 2 {
		t.Fatal("replacement", err)
	}
	f.snapshot = draft.Snapshot{Owner: owner, Draft: x.Draft, Generation: 2, OS: 1, Complete: true, Verified: true, Digest: strings.Repeat("a", 64)}
	if r := apply("finish", "done", 2); r.Status != "published" {
		t.Fatal(r)
	}
	if r := apply("pin", "after", 2); r.Status != "pinned" || r.Digest != f.snapshot.Digest {
		t.Fatal(r)
	}
}
