package draftterminal

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

func TestJournalRecovery(t *testing.T) {
	ctx := t.Context()
	owner := draft.Owner{Cluster: "cluster", Team: "team", Member: "member"}
	path := filepath.Join(t.TempDir(), "draft.db")
	objects, err := artifact.Open(filepath.Join(t.TempDir(), "objects"), owner.Team, [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	source := workerrecovery.Session{Team: owner.Team, Run: "terminal", Worker: "first", Generation: 7}
	route := workerrecovery.Target{Source: source}
	current := func(ctx context.Context, tx *sql.Tx, r draft.Request, x Transfer) (int64, workerrecovery.Target, error) {
		target := workerrecovery.Target{Source: source}
		var seq int64
		err := tx.QueryRowContext(ctx, `SELECT sequence,destination,next FROM edits WHERE cluster=? AND team=? AND member=? AND operation=? AND session=? AND generation=? AND active=1 AND writer=?`, r.Cluster, r.Team, r.Member, r.Operation, r.Session, x.Generation, x.Target.Source.Generation).Scan(&seq, &target.Worker, &target.Generation)
		return seq, target, err
	}
	var db *sql.DB
	var a Adapter
	var journal *SQLiteJournal
	open := func() {
		db, err = sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
		if err != nil {
			t.Fatal(err)
		}
		opened := db
		t.Cleanup(func() { opened.Close() })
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
	store, err := draft.New(ctx, db, &fixture{db: db})
	if err != nil {
		t.Fatal(err)
	}
	r := draft.Request{Owner: owner, Version: 1, ControllerRevision: 1, MembershipRevision: 1, AuthorizationRevision: 1, Session: "terminal", Draft: "draft", Operation: "start", Scope: "edit", Action: "edit", ArgumentDigest: strings.Repeat("a", 64), Expires: time.Now().Add(time.Hour).Unix()}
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
