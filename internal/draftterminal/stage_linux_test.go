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
	snapshot draft.Snapshot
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
	defer func() { _ = db.Close() }()
	if _, err = db.ExecContext(ctx, "CREATE TABLE edits(cluster,team,member,draft,operation TEXT PRIMARY KEY,generation,session)"); err != nil {
		t.Fatal(err)
	}
	f := &fixture{}
	store, err := draft.New(ctx, db, f)
	if err != nil {
		t.Fatal(err)
	}
	apply := func(action, op string, g int64) draft.Result {
		scope := "edit"
		if action == "pin" {
			scope = "launch"
		}
		r, applyErr := store.Apply(ctx, draft.Request{Owner: owner, Version: 1, ControllerRevision: 1, MembershipRevision: 1, AuthorizationRevision: 1, Session: "terminal", Draft: "draft", Operation: op, Scope: scope, Action: action, ArgumentDigest: strings.Repeat("c", 64), Expected: g, Expires: time.Now().Add(time.Hour).Unix()})
		if applyErr != nil {
			t.Fatal(applyErr)
		}
		return r
	}
	edit := apply("edit", "start", 0)
	if edit.Status != "editing" {
		t.Fatal(edit)
	}
	root := filepath.Join(t.TempDir(), "objects")
	source := workerrecovery.Session{Team: owner.Team, Run: "terminal", Worker: "first", Generation: 7}
	reserved := workerrecovery.Target{Source: source}
	current := func(ctx context.Context, tx *sql.Tx, r draft.Request, x Transfer) (int64, workerrecovery.Target, error) {
		var seq int64
		queryErr := tx.QueryRowContext(ctx, `SELECT 1 FROM edits
 WHERE cluster=? AND team=? AND member=? AND draft=? AND operation=? AND session=? AND generation=?`,
			r.Cluster, r.Team, r.Member, r.Draft, r.Operation, r.Session, x.Generation).Scan(&seq)
		return seq, reserved, queryErr
	}
	var journal *SQLiteJournal
	open := func() Adapter {
		objects, openErr := artifact.Open(root, owner.Team, [32]byte{1})
		if openErr != nil {
			t.Fatal(openErr)
		}
		journal, openErr = NewJournal(ctx, db, owner, objects, current)
		if openErr != nil {
			t.Fatal(openErr)
		}
		return Adapter{owner, objects, t.TempDir(), journal}
	}
	a := open()
	const data = "partial install"
	x := Transfer{Version: 1, Edit: Edit{owner, edit.Draft, edit.Operation, edit.Generation},
		Target: reserved,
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
	a = open()
	x, err = journal.Latest(ctx, x.Edit)
	if err != nil {
		t.Fatal(err)
	}
	x.Target.Worker = "second"
	x.Target.Generation = 8
	reserved = x.Target
	calls := 0
	lost := errors.New("reply unavailable")
	stage := func(_ context.Context, dst workerrecovery.Target, d workerrecovery.Restore) error {
		calls++
		b, readErr := io.ReadAll(d.State)
		if readErr != nil || string(b) != data || dst != x.Target || d.Point != x.Point || !slices.Equal(d.Dirs, []string{"draft"}) || d.Checkout != nil || d.Park != nil {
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
	reserved = x.Target
	if err = a.Stage(ctx, x, stage); err != nil || calls != 2 {
		t.Fatal("replacement", err)
	}
	if r := apply("edit", "repair", 1); r.Status != "editing" {
		t.Fatal(r)
	}
	if r := apply("pin", "during", 2); r.Status != "pending" {
		t.Fatal(r)
	}
	reserved = workerrecovery.Target{Source: source}
	if _, err = journal.Latest(ctx, x.Edit); err == nil {
		t.Fatal("previous edit after repair started")
	}
	f.snapshot, err = draft.NewSnapshot(draft.Seal{
		Owner: owner, Draft: x.Draft, Generation: 2, Digest: strings.Repeat("a", 64),
		Version: 1, RootMount: 1, Complete: true, Verified: true,
		Files: []draft.SealedFile{{
			Path: "etc/config", Mount: 1, Device: 1, Inode: 1, Links: 1, Size: 1,
			Ranges: []draft.FileRange{{Start: 0, End: 1, Kind: "data"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if r := apply("finish", "done", 2); r.Status != "published" {
		t.Fatal(r)
	}
	if r := apply("pin", "after", 2); r.Status != "pinned" || draft.ValidateImport(r, f.snapshot) != nil {
		t.Fatal(r)
	}
}
