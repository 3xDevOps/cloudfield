//go:build draftintegration

package assistant

import (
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
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	_ "modernc.org/sqlite"
)

func TestEnvironmentDraft(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "draft.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close() }()
	op := environmentOperation{environmentAuthority: environmentAuthority{Cluster: "a", Team: "b", Member: "c", Session: "d", ControllerRevision: 1<<54 + 1, MembershipRevision: 2, PermissionRevision: 3}, Draft: "first", ID: "one", Action: "install", Package: "example", Version: "1.0", Digest: strings.Repeat("a", 64), Expires: time.Now().Add(time.Hour).Unix()}
	op.ArgumentDigest = fmt.Sprintf("%x", sha256.Sum256([]byte(`{"package":"example","version":"1.0","digest":"`+op.Digest+`"}`)))
	raw, err := json.Marshal(op)
	if err != nil {
		t.Fatal(err)
	}
	records, live := installFixture(t, db, op)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = records.decide(ctx, tx, op.Member, op, true); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	store, err := draft.New(ctx, db, environmentSource{records})
	if err != nil {
		t.Fatal(err)
	}
	apply := func(in environmentOperation, commit bool) (draft.Result, error) {
		t.Helper()
		tx, applyErr := db.BeginTx(ctx, nil)
		if applyErr != nil {
			t.Fatal(applyErr)
		}
		defer func() { _ = tx.Rollback() }()
		out, applyErr := in.applyInstall(ctx, tx, store, op.Member)
		if applyErr == nil && commit {
			applyErr = tx.Commit()
		}
		return out, applyErr
	}
	check := func(want int) {
		t.Helper()
		var claimed, jobs, receipts, generation int
		if readErr := db.QueryRow(`SELECT claimed,(SELECT count(*) FROM install_jobs WHERE payload=? AND generation=1),(SELECT count(*) FROM draft_operations),coalesce((SELECT generation FROM drafts),0) FROM install_cards`, raw).Scan(&claimed, &jobs, &receipts, &generation); readErr != nil {
			t.Fatal(readErr)
		}
		if claimed != want || jobs != want || receipts != want || generation != want {
			t.Fatal(claimed, jobs, receipts, generation)
		}
	}
	if _, err = db.Exec("CREATE UNIQUE INDEX one_job ON install_jobs(generation); INSERT INTO install_jobs VALUES('conflict',X'00',1,NULL)"); err != nil {
		t.Fatal(err)
	}
	if _, err = apply(op, true); err == nil {
		t.Fatal("enqueue conflict committed")
	}
	check(0)
	if _, err = db.Exec("DELETE FROM install_jobs"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if i == 2 {
			if err = db.Close(); err != nil {
				t.Fatal(err)
			}
			db, err = sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			store, err = draft.New(ctx, db, environmentSource{records})
			if err != nil {
				t.Fatal(err)
			}
		}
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
	live.PermissionRevision++
	if _, err := apply(op, true); !errors.Is(err, errEnvironmentDenied) {
		t.Fatal(err)
	}
	live.environmentAuthority = op.environmentAuthority
	if _, err := db.Exec("UPDATE install_cards SET revoked=1"); err != nil {
		t.Fatal(err)
	}
	if _, err := apply(op, true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	check(1)
}

func TestEnvironmentDraftGeneration(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "jobs.db")+"?_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	a := environmentOperation{environmentAuthority: environmentAuthority{"a", "b", "session", "member", 1, 2, 3}, Draft: "first", ID: "one", Action: "install", Package: "example", Version: "1", Digest: strings.Repeat("a", 64), Expires: time.Now().Add(time.Hour).Unix()}
	a.ArgumentDigest = a.argumentDigest()
	b := a
	b.ID, b.Package = "two", "another"
	b.ArgumentDigest = b.argumentDigest()
	r, live := installFixture(t, db, a)
	installFixture(t, db, b)
	s, err := draft.New(ctx, db, environmentSource{r})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, op := range []environmentOperation{a, b} {
		if err = r.decide(ctx, tx, op.Member, op, true); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	start, done := make(chan struct{}), make(chan string, 2)
	for _, op := range []environmentOperation{a, b} {
		go func() {
			<-start
			write, beginErr := db.BeginTx(ctx, nil)
			if beginErr != nil {
				done <- beginErr.Error()
				return
			}
			defer func() { _ = write.Rollback() }()
			out, applyErr := op.applyInstall(ctx, write, s, op.Member)
			if applyErr == nil {
				applyErr = write.Commit()
			}
			if applyErr != nil {
				done <- applyErr.Error()
				return
			}
			done <- out.Status + "/" + out.Failure
		}()
	}
	close(start)
	one, two := <-done, <-done
	if one == "failed/stale" {
		one, two = two, one
	}
	if one != "editing/" || two != "failed/stale" {
		t.Fatalf("results %q %q", one, two)
	}
	var jobs, claimed, generation int
	if err = db.QueryRowContext(ctx, "SELECT count(*),(SELECT sum(claimed) FROM install_cards),(SELECT generation FROM drafts) FROM install_jobs").Scan(&jobs, &claimed, &generation); err != nil || jobs != 1 || claimed != 1 || generation != 1 {
		t.Fatal(jobs, claimed, generation, err)
	}
	busy := a
	busy.ID, busy.Generation = "next", 1
	installFixture(t, db, busy)
	step, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = step.Rollback() }()
	if err = r.decide(ctx, step, busy.Member, busy, true); err != nil {
		t.Fatal(err)
	}
	for _, replay := range []bool{false, true} {
		out, applyErr := busy.applyInstall(ctx, step, s, busy.Member)
		if applyErr != nil || out.Failure != "busy" || out.Replayed != replay {
			t.Fatal(out, applyErr)
		}
	}
	if err = step.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, expired := range []bool{false, true} {
		if expired {
			live.Turn, live.TrustedTurn = "", false
			r.now = func() time.Time { return time.Unix(a.Expires, 0) }
		}
		var failures []string
		for _, op := range []environmentOperation{a, b, busy} {
			card, readErr := r.memberCard(ctx, db, op.Member, op.ID)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if card.State == protocol.AssistantCardRunning {
				continue
			}
			if card.State != protocol.AssistantCardFailed || card.EnvironmentResult == nil || card.EnvironmentResult.Status != "failed" {
				t.Fatalf("expected failed install, got %s", card.State)
			}
			failures = append(failures, card.EnvironmentResult.Failure)
		}
		if strings.Join(failures, ",") != "stale,busy" {
			t.Fatalf("unexpected install results %v", failures)
		}
	}
}
