//go:build draftintegration

package assistant

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/draft"
	_ "modernc.org/sqlite"
)

type sqlInstallFixture struct{ current environmentAuthority }

func (f *sqlInstallFixture) LoadInstall(ctx context.Context, tx *sql.Tx, id string) (environmentOperation, environmentAuthority, error) {
	var op environmentOperation
	var raw []byte
	if err := tx.QueryRowContext(ctx, "SELECT payload FROM approvals WHERE id=? AND revoked=0", id).Scan(&raw); err != nil {
		return op, f.current, err
	}
	err := json.Unmarshal(raw, &op)
	return op, f.current, err
}

func (*sqlInstallFixture) ClaimInstall(ctx context.Context, tx *sql.Tx, op environmentOperation, generation int64) error {
	raw, err := json.Marshal(op)
	if err != nil {
		return err
	}
	var id string
	if err := tx.QueryRowContext(ctx, "UPDATE approvals SET claimed=1 WHERE id=? AND payload=? AND claimed=0 AND revoked=0 RETURNING id", op.ID, raw).Scan(&id); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO jobs VALUES(?,?)", raw, generation)
	return err
}

func TestEnvironmentDraft(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "draft.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	op := environmentOperation{environmentAuthority: environmentAuthority{Cluster: "a", Team: "b", Member: "c", Session: "d", ControllerRevision: 1<<54 + 1, MembershipRevision: 2, PermissionRevision: 3}, Draft: "first", ID: "one", Action: "install", Package: "example", Version: "1.0", Digest: strings.Repeat("a", 64), Expires: time.Now().Add(time.Hour).Unix()}
	op.ArgumentDigest = fmt.Sprintf("%x", sha256.Sum256([]byte(`{"package":"example","version":"1.0","digest":"`+op.Digest+`"}`)))
	raw, err := json.Marshal(op)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`CREATE TABLE approvals(id TEXT PRIMARY KEY,payload BLOB,claimed INTEGER,revoked INTEGER);
 CREATE TABLE jobs(payload BLOB,generation INTEGER);`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO approvals VALUES(?,?,0,0)", op.ID, raw); err != nil {
		t.Fatal(err)
	}
	f := &sqlInstallFixture{op.environmentAuthority}
	store, err := draft.New(ctx, db, environmentSource{f})
	if err != nil {
		t.Fatal(err)
	}
	apply := func(in environmentOperation, commit bool) (draft.Result, error) {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		out, err := in.applyInstall(ctx, tx, store, op.Member)
		if err == nil && commit {
			err = tx.Commit()
		}
		return out, err
	}
	check := func(want int) {
		t.Helper()
		var claimed, jobs, receipts, generation int
		if err := db.QueryRow(`SELECT claimed,(SELECT count(*) FROM jobs WHERE payload=? AND generation=1),(SELECT count(*) FROM draft_operations),coalesce((SELECT generation FROM drafts),0) FROM approvals`, raw).Scan(&claimed, &jobs, &receipts, &generation); err != nil {
			t.Fatal(err)
		}
		if claimed != want || jobs != want || receipts != want || generation != want {
			t.Fatal(claimed, jobs, receipts, generation)
		}
	}
	if _, err := db.Exec("CREATE UNIQUE INDEX one_job ON jobs(generation); INSERT INTO jobs VALUES(NULL,1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := apply(op, true); err == nil {
		t.Fatal("enqueue conflict committed")
	}
	check(0)
	if _, err := db.Exec("DELETE FROM jobs"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		out, err := apply(op, i != 0)
		if err != nil || out.Status != "editing" || out.Generation != 1 || out.Replayed != (i == 2) {
			t.Fatalf("attempt %d: %v, %s", i, err, out.Status)
		}
		check(min(i, 1))
	}
	for _, change := range []func(*environmentOperation){
		func(x *environmentOperation) { x.Action = "finish" },
		func(x *environmentOperation) { x.Version = "2"; x.ArgumentDigest = x.argumentDigest() },
		func(x *environmentOperation) { x.ControllerRevision++ },
		func(x *environmentOperation) { x.Expires++ },
		func(x *environmentOperation) { x.Generation++ },
	} {
		changed := op
		change(&changed)
		if _, err := apply(changed, true); !errors.Is(err, errEnvironmentDenied) {
			t.Fatalf("changed approval: %v", err)
		}
	}
	f.current.PermissionRevision++
	if _, err := apply(op, true); !errors.Is(err, errEnvironmentDenied) {
		t.Fatal(err)
	}
	f.current = op.environmentAuthority
	if _, err := db.Exec("UPDATE approvals SET revoked=1"); err != nil {
		t.Fatal(err)
	}
	if _, err := apply(op, true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	check(1)
}
