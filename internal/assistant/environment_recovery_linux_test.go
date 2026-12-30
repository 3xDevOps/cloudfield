//go:build draftintegration

package assistant

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

func TestEnvironmentRecovery(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "draft.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	op := environmentOperation{environmentAuthority: environmentAuthority{"cluster", "team", "session", "member", 4, 3, 2}, Draft: "draft", ID: "edit", Action: "install", Package: "example", Version: "1", Digest: strings.Repeat("a", 64), Expires: time.Now().Add(time.Hour).Unix()}
	op.ArgumentDigest = op.argumentDigest()
	records, live := installFixture(t, db, op)
	source := environmentSource{records}
	store, err := draft.New(ctx, db, source)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = records.decide(ctx, tx, op.Member, op, true); err != nil {
		t.Fatal(err)
	}
	if err = source.committedEdit(ctx, tx, op.edit(), 1); err == nil {
		t.Fatal("unclaimed edit")
	}
	if _, err = op.applyInstall(ctx, tx, store, op.Member); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	owner := op.edit().Owner
	folder, err := artifact.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	route := workerrecovery.Target{Source: workerrecovery.Session{Run: domain.RunID(op.Session), Team: op.Team, Worker: "first", Generation: 7}}
	current := func(ctx context.Context, tx *sql.Tx, r draft.Request, x draftterminal.Transfer) (int64, workerrecovery.Target, error) {
		return 1, route, source.committedEdit(ctx, tx, r, x.Generation)
	}
	journal, err := draftterminal.NewJournal(ctx, db, owner, folder, current)
	if err != nil {
		t.Fatal(err)
	}
	adapter := draftterminal.Adapter{Owner: owner, Objects: folder, Scratch: t.TempDir(), Journal: journal}
	const data = "draft files"
	point := artifact.Point{Capture: artifact.Capture{Run: route.Source.Run, Generation: 7, At: time.Now().UTC()}, Size: int64(len(data)), Disk: sha256.Sum256([]byte(data))}
	x := draftterminal.Transfer{Version: 1, Edit: draftterminal.Edit{Owner: owner, Draft: op.Draft, Operation: op.ID, Generation: 1}, Target: route, Point: point}
	x, err = adapter.Retain(ctx, x, strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	route.Worker, route.Generation = "other", 8
	x.Target = route
	live.PermissionRevision++
	if journal.Claim(ctx, x) == nil {
		t.Fatal("changed authority")
	}
	live.PermissionRevision--
	for _, q := range []string{"UPDATE install_cards SET revoked=1", "UPDATE install_jobs SET payload=X'00'", "UPDATE install_jobs SET generation=2", "UPDATE install_cards SET claimed=0"} {
		var check *sql.Tx
		if check, err = db.BeginTx(ctx, nil); err != nil {
			t.Fatal(err)
		}
		if _, err = check.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
		if source.committedEdit(ctx, check, op.edit(), 1) == nil {
			t.Fatal("accepted changed record")
		}
		if err = check.Rollback(); err != nil {
			t.Fatal(err)
		}
	}
	if err = journal.Claim(ctx, x); err != nil {
		t.Fatal(err)
	}
	if journal.Claim(ctx, x) == nil {
		t.Fatal("second destination claim")
	}
}
