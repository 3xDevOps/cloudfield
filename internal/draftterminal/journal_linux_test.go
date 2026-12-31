package draftterminal

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

func TestJournalRecovery(t *testing.T) {
	ctx := t.Context()
	owner := draft.Owner{Cluster: "cluster", Team: "team", Member: "member"}
	path := filepath.Join(t.TempDir(), "draft.db")
	objects, openErr := artifact.Open(filepath.Join(t.TempDir(), "objects"), owner.Team, [32]byte{1})
	if openErr != nil {
		t.Fatal(openErr)
	}
	source := workerrecovery.Session{Team: owner.Team, Run: "terminal", Worker: "first", Generation: 7}
	route := workerrecovery.Target{Source: source}
	current := func(ctx context.Context, tx *sql.Tx, r draft.Request, x Transfer) (int64, workerrecovery.Target, error) {
		target := workerrecovery.Target{Source: source}
		var seq int64
		raw, err := json.Marshal(r)
		if err != nil {
			return 0, target, err
		}
		err = tx.QueryRowContext(ctx, `SELECT sequence,destination,next FROM edits JOIN approvals USING(operation)
 WHERE cluster=? AND team=? AND member=? AND draft=? AND operation=? AND session=? AND generation=?
 AND active=1 AND writer=? AND original=? AND controller=? AND membership=? AND authorization=?`,
			r.Cluster, r.Team, r.Member, r.Draft, r.Operation, r.Session, x.Generation, x.Target.Source.Generation,
			raw, r.ControllerRevision, r.MembershipRevision, r.AuthorizationRevision).Scan(&seq, &target.Worker, &target.Generation)
		return seq, target, err
	}
	var db *sql.DB
	var a Adapter
	var journal *SQLiteJournal
	open := func() {
		var err error
		db, err = sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
		if err != nil {
			t.Fatal(err)
		}
		opened := db
		t.Cleanup(func() { _ = opened.Close() })
		journal, err = NewJournal(ctx, db, owner, objects, current)
		if err != nil {
			t.Fatal(err)
		}
		a = Adapter{owner, objects, t.TempDir(), journal}
	}
	open()
	exec := func(q string) {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE edits(cluster,team,member,draft,operation TEXT PRIMARY KEY,generation,session)")
	store, storeErr := draft.New(ctx, db, &fixture{})
	if storeErr != nil {
		t.Fatal(storeErr)
	}
	r := draft.Request{Owner: owner, Version: 1, ControllerRevision: 1, MembershipRevision: 1, AuthorizationRevision: 1, Session: "terminal", Draft: "draft", Operation: "start", Scope: "edit", Action: "edit", ArgumentDigest: strings.Repeat("a", 64), Expires: time.Now().Add(time.Hour).Unix()}
	exec("CREATE TABLE approvals(operation TEXT PRIMARY KEY, original BLOB, controller, membership, authorization)")
	exec(`CREATE TRIGGER queued AFTER INSERT ON edits BEGIN
 INSERT INTO approvals SELECT operation,request,1,1,1 FROM draft_operations WHERE operation=NEW.operation;
 END`)
	expired := r
	expired.Expires = time.Now().Add(-time.Hour).Unix()
	if _, err := store.Apply(ctx, expired); err == nil {
		t.Fatal("expired edit")
	}
	if result, err := store.Apply(ctx, r); err != nil || result.Status != "editing" {
		t.Fatal(result, err)
	}
	exec("ALTER TABLE edits ADD COLUMN sequence INTEGER DEFAULT 1")
	exec("ALTER TABLE edits ADD COLUMN active INTEGER DEFAULT 1")
	exec("ALTER TABLE edits ADD COLUMN writer INTEGER DEFAULT 7")
	exec("ALTER TABLE edits ADD COLUMN destination TEXT DEFAULT ''")
	exec("ALTER TABLE edits ADD COLUMN next INTEGER DEFAULT 0")
	retain := func(data string) Transfer {
		x := Transfer{Version: 1, Edit: Edit{owner, r.Draft, r.Operation, 1}, Target: route, Point: artifact.Point{Capture: artifact.Capture{Run: source.Run, Generation: 7, At: time.Now().UTC()}, Disk: sha256.Sum256([]byte(data)), Size: int64(len(data))}}
		saved, err := a.Retain(ctx, x, strings.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	first := retain("one")
	if err := journal.Retain(ctx, first); err != nil {
		t.Fatal(err)
	}
	exec("UPDATE edits SET sequence=2")
	latest := retain("two")
	exec("UPDATE edits SET sequence=1")
	if journal.Retain(ctx, first) == nil {
		t.Fatal("earlier capture")
	}
	exec("UPDATE edits SET sequence=2")
	r.Action, r.Operation, r.Expected = "interrupt", "stop", 1
	if result, err := store.Apply(ctx, r); err != nil || result.Failure != "interrupted" {
		t.Fatal(result, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	open()
	recovered, err := journal.Latest(ctx, latest.Edit)
	if err != nil || recovered != latest {
		t.Fatal("reopen", err)
	}
	latest = recovered
	exec("UPDATE approvals SET membership=2")
	if _, err := journal.Latest(ctx, latest.Edit); err == nil {
		t.Fatal("membership changed")
	}
	exec("UPDATE approvals SET membership=1")
	route.Worker, route.Generation = "second", 8
	exec("UPDATE edits SET destination='second',next=8")
	latest.Target, first.Target = route, route
	other := latest
	other.Target.Worker = "third"
	unknown := latest
	unknown.Version++
	for _, x := range []Transfer{first, other, unknown} {
		if journal.Claim(ctx, x) == nil {
			t.Fatal("unexpected claim")
		}
	}
	exec("UPDATE approvals SET authorization=2")
	if journal.Claim(ctx, latest) == nil {
		t.Fatal("authorization changed")
	}
	exec("UPDATE approvals SET authorization=1")
	exec("UPDATE edits SET active=0")
	if journal.Claim(ctx, latest) == nil {
		t.Fatal("inactive")
	}
	exec("UPDATE edits SET active=1,writer=8")
	if journal.Claim(ctx, latest) == nil {
		t.Fatal("writer changed")
	}
	exec("UPDATE edits SET writer=7")
	lost := errors.New("reply unavailable")
	install := func(context.Context, workerrecovery.Target, workerrecovery.Restore) error { return lost }
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- a.Stage(ctx, latest, install) }()
	}
	issued := 0
	for range 2 {
		if err := <-results; errors.Is(err, lost) {
			issued++
		} else if err == nil {
			t.Fatal("unexpected acknowledgement")
		}
	}
	if issued != 1 {
		t.Fatal(issued)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	open()
	if journal.Claim(ctx, latest) == nil {
		t.Fatal("duplicate claim")
	}
	exec("UPDATE edits SET next=9")
	latest.Target.Generation = 9
	exec("UPDATE drafts SET generation=2")
	if journal.Claim(ctx, latest) == nil {
		t.Fatal("different generation")
	}
}

func TestJournalSweep(t *testing.T) {
	ctx := t.Context()
	db, openErr := store.OpenDurable(filepath.Join(t.TempDir(), "state.db"))
	if openErr != nil {
		t.Fatal(openErr)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.RecoveryManifests(ctx); err != nil {
		t.Fatal("before journal creation", err)
	}
	owner := draft.Owner{Cluster: "cluster", Team: "team", Member: "member"}
	objects, folderErr := artifact.Open(t.TempDir(), owner.Team, [32]byte{1})
	if folderErr != nil {
		t.Fatal(folderErr)
	}
	route := workerrecovery.Target{Source: workerrecovery.Session{Team: owner.Team, Run: "terminal", Worker: "worker", Generation: 1}}
	var sequence int64
	current := func(ctx context.Context, _ *sql.Tx, _ draft.Request, _ Transfer) (int64, workerrecovery.Target, error) {
		sweepErr := objects.Sweep(ctx, time.Now(), func(context.Context) ([]artifact.Digest, error) {
			return nil, errors.New("sweep started before the draft point committed")
		})
		return sequence, route, sweepErr
	}
	var journal *SQLiteJournal
	setupErr := db.AttachDraftJournal(ctx, func(conn *sql.DB) error {
		if _, err := conn.ExecContext(ctx, "CREATE TABLE edits(cluster,team,member,draft,operation TEXT PRIMARY KEY,generation,session)"); err != nil {
			return err
		}
		edits, err := draft.New(ctx, conn, &fixture{})
		if err != nil {
			return err
		}
		if _, err = edits.Apply(ctx, draft.Request{Owner: owner, Version: 1, ControllerRevision: 1, MembershipRevision: 1, AuthorizationRevision: 1,
			Session: "terminal", Draft: "draft", Operation: "edit", Scope: "edit", Action: "edit", ArgumentDigest: strings.Repeat("a", 64), Expires: time.Now().Add(time.Hour).Unix()}); err != nil {
			return err
		}
		journal, err = NewJournal(ctx, conn, owner, objects, current)
		return err
	})
	if setupErr != nil {
		t.Fatal(setupErr)
	}
	a := Adapter{Owner: owner, Objects: objects, Journal: journal}
	save := func(data string) artifact.Point {
		t.Helper()
		sequence++
		x := Transfer{Version: 1, Edit: Edit{owner, "draft", "edit", 1}, Target: route,
			Point: artifact.Point{Capture: artifact.Capture{Run: route.Source.Run, Generation: 1, At: time.Now()}, Size: int64(len(data)), Disk: sha256.Sum256([]byte(data))}}
		saved, err := a.Retain(ctx, x, strings.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return saved.Point
	}
	old, latest := save("first"), save("second")
	for _, days := range []time.Duration{31, 33} {
		if err := objects.Sweep(ctx, time.Now().Add(days*24*time.Hour), db.RecoveryManifests); err != nil {
			t.Fatal(err)
		}
	}
	if err := objects.CheckState(ctx, latest); err != nil {
		t.Fatal("retained draft", err)
	}
	if _, err := objects.Get(ctx, old.Manifest); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("superseded draft", err)
	}
}
