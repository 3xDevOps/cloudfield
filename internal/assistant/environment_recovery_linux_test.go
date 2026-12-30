package assistant

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

type installPublications struct {
	environmentSource
	finish, pin    draft.Request
	point          draftterminal.Transfer
	root, image    string
	opened, sealed int
}

func (p *installPublications) Authorize(_ context.Context, _ *sql.Tx, r draft.Request) error {
	if r != p.finish && r != p.pin {
		return ErrInstallDenied
	}
	return nil
}

func (p *installPublications) Open(_ context.Context, point draftterminal.Transfer, r draft.Request) (*os.File, error) {
	if point != p.point || r != p.finish {
		return nil, ErrInstallDenied
	}
	p.opened++
	return os.Open(p.root)
}

func (p *installPublications) Seal(_ context.Context, _ *sql.Tx, point draftterminal.Transfer, r draft.Request) (draft.Seal, error) {
	if point != p.point || r != p.finish {
		return draft.Seal{}, ErrInstallDenied
	}
	p.sealed++
	return draft.Seal{Owner: r.Owner, Draft: r.Draft, Generation: r.Expected, Version: 1, Complete: true, Verified: true, RootMount: 1, Digest: p.image}, nil
}

func (*installPublications) Program(context.Context, *sql.Tx, draft.Request, draft.Result, *draft.Snapshot) (draft.Publication, string, error) {
	return draft.Publication{}, "", ErrInstallDenied
}

func TestEnvironmentQueueRestart(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "draft.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	op := environmentOperation{InstallAuthority: InstallAuthority{"cluster", "team", "session", "member", 4, 3, 2}, Draft: "draft", ID: "first", Action: "install", Package: "example", Version: "1", Digest: strings.Repeat("a", 64), Expires: time.Now().Add(time.Hour).Unix()}
	op.ArgumentDigest = op.argumentDigest()
	records, _ := installFixture(t, db, op)
	installs, err := NewEnvironmentInstalls(ctx, db, records.current)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = installs.Decide(ctx, op.Member, op.ID, true); err != nil {
		t.Fatal(err)
	}
	calls := 0
	check := func(context.Context, *sql.Tx, InstallJob, bool) error { calls++; return nil }
	if err = installs.ExpireQueued(ctx, op.reservation(), check, nil); !errors.Is(err, ErrInstallDenied) || calls != 0 {
		t.Fatal("early expiry", err)
	}
	installs.records.now = func() time.Time { return time.Unix(op.Expires, 0) }
	if err = installs.ExpireQueued(ctx, op.reservation(), check, nil); err != nil || calls != 1 {
		t.Fatal("expiry", err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	installs, err = NewEnvironmentInstalls(ctx, db, records.current)
	if err != nil {
		t.Fatal(err)
	}
	if card, readErr := installs.Card(ctx, op.Member, op.ID); readErr != nil || card.State != protocol.AssistantCardExpired || card.EnvironmentResult != nil {
		t.Fatal("lost expiry", readErr)
	}
	if _, err = installs.Reserve(ctx, op.reservation(), func(context.Context, *sql.Tx, InstallJob) error { calls++; return nil }); err == nil || calls != 1 {
		t.Fatal("reserved a finished edit", err)
	}
	if _, err = installs.Decide(ctx, op.Member, op.ID, true); err == nil {
		t.Fatal("reused approval")
	}
	op.ID, op.Generation = "next", 1
	installFixture(t, db, op)
	if out, decideErr := installs.Decide(ctx, op.Member, op.ID, true); decideErr != nil || out.Status != "editing" || out.Generation != 2 {
		t.Fatal("next edit", out, decideErr)
	}
}

func TestEnvironmentRecovery(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "draft.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	op := environmentOperation{InstallAuthority: InstallAuthority{"cluster", "team", "session", "member", 4, 3, 2}, Draft: "draft", ID: "edit", Action: "install", Package: "example", Version: "1", Digest: strings.Repeat("a", 64), Expires: time.Now().Add(time.Hour).Unix()}
	op.ArgumentDigest = op.argumentDigest()
	records, live := installFixture(t, db, op)
	source := environmentSource{records}
	installs, err := NewEnvironmentInstalls(ctx, db, records.current)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = source.committedEdit(ctx, tx, op.reservation()); err == nil {
		t.Fatal("unclaimed edit")
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err = installs.Decide(ctx, op.Member, op.ID, true); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	live.Turn, live.TrustedTurn = "", false
	db, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	installs, err = NewEnvironmentInstalls(ctx, db, records.current)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := installs.Pending(ctx)
	if err != nil || len(pending) != 1 || pending[0] != op.reservation() {
		t.Fatal("missing approved edit after restart", err)
	}
	if _, err = db.Exec("CREATE TABLE worker_reservations(id TEXT PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	reserve := func(ctx context.Context, tx *sql.Tx, job InstallJob) error {
		_, insertErr := tx.ExecContext(ctx, "INSERT INTO worker_reservations VALUES(?)", job.Edit.Operation)
		return insertErr
	}
	wrong := op.reservation()
	wrong.Member = "other"
	if job, wrongErr := installs.Reserve(ctx, wrong, reserve); wrongErr == nil || job != (InstallJob{}) {
		t.Fatal("pickup for another member")
	}
	changeEditor := func(ctx context.Context, tx *sql.Tx, job InstallJob) error {
		if reserveErr := reserve(ctx, tx, job); reserveErr != nil {
			return reserveErr
		}
		_, changeErr := tx.ExecContext(ctx, "UPDATE drafts SET editor='other'")
		return changeErr
	}
	if job, changedErr := installs.Reserve(ctx, op.reservation(), changeEditor); changedErr == nil || job != (InstallJob{}) {
		t.Fatal("pickup for a replaced editor")
	}
	late := *installs
	delayed := func(ctx context.Context, tx *sql.Tx, job InstallJob) error {
		if reserveErr := reserve(ctx, tx, job); reserveErr != nil {
			return reserveErr
		}
		late.records.now = func() time.Time { return time.Unix(op.Expires, 0) }
		return nil
	}
	if job, lateErr := late.Reserve(ctx, pending[0], delayed); !errors.Is(lateErr, ErrInstallDenied) || job != (InstallJob{}) {
		t.Fatal("reservation at the deadline", lateErr)
	}
	job, err := installs.Reserve(ctx, pending[0], reserve)
	if err != nil || job.Edit != op.edit() || job.Package != op.Package || job.Version != op.Version || job.Digest != op.Digest {
		t.Fatal("worker did not receive the exact approved job", err)
	}
	if duplicate, duplicateErr := installs.Reserve(ctx, op.reservation(), reserve); duplicateErr == nil || duplicate != (InstallJob{}) {
		t.Fatal("duplicate reservation")
	}
	if err = late.ExpireQueued(ctx, op.reservation(), func(context.Context, *sql.Tx, InstallJob, bool) error {
		t.Fatal("cancelled a committed reservation")
		return nil
	}, nil); err == nil {
		t.Fatal("expired a committed reservation")
	}
	owner := op.edit().Owner
	folder, err := artifact.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	route := workerrecovery.Target{Source: workerrecovery.Session{Run: domain.RunID(op.Session), Team: op.Team, Worker: "first", Generation: 7}}
	current := func(_ context.Context, _ *sql.Tx, r draft.Request, _ draftterminal.Transfer) (int64, workerrecovery.Target, error) {
		if r != op.edit() {
			return 0, workerrecovery.Target{}, ErrInstallDenied
		}
		return 1, route, nil
	}
	evidence := &installPublications{environmentSource: source, root: t.TempDir(), image: strings.Repeat("b", 64)}
	pub, err := installs.Publisher(ctx, op.reservation(), folder, current, evidence)
	if err != nil {
		t.Fatal(err)
	}
	journal := pub.Journal
	adapter := draftterminal.Adapter{Owner: owner, Objects: folder, Scratch: t.TempDir(), Journal: journal}
	const data = "draft files"
	point := artifact.Point{Capture: artifact.Capture{Run: route.Source.Run, Generation: 7, At: time.Now().UTC(), Clean: true}, Size: int64(len(data)), Disk: sha256.Sum256([]byte(data))}
	x := draftterminal.Transfer{Version: 1, Edit: op.reservation(), Target: route, Point: point}
	x, err = adapter.Retain(ctx, x, strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	evidence.point = x
	finish := op.edit()
	finish.Operation, finish.Action, finish.Expected, finish.ArgumentDigest = "finish", "finish", x.Generation, strings.Repeat("c", 64)
	pin := finish
	pin.Operation, pin.Action, pin.Scope, pin.Session, pin.ArgumentDigest = "pin", "pin", "launch", "next", strings.Repeat("d", 64)
	evidence.finish, evidence.pin = finish, pin
	launch := draftterminal.Launch{Edit: x.Edit, Finish: finish, Pin: pin, Dir: filepath.Join(t.TempDir(), "program")}
	reject := func(l draftterminal.Launch) {
		t.Helper()
		if _, disk, pinErr := pub.Pin(ctx, l, evidence.image); pinErr == nil || disk.Path != "" {
			t.Fatal("unexpected publication")
		}
	}
	other := launch
	other.Pin.Session = "other"
	reject(other)
	live.OutsideRead = true
	reject(launch)
	live.OutsideRead = false
	route.Source.Generation++
	reject(launch)
	route.Source.Generation--
	if evidence.opened != 0 {
		t.Fatal("unauthorized worker read")
	}
	// An unsealed, writable inventory must roll the completion back.
	reject(launch)
	if evidence.opened != 1 || evidence.sealed != 1 {
		t.Fatal("expected a capture check in the completion transaction")
	}
	var finished int
	if err = db.QueryRow("SELECT count(*) FROM draft_operations WHERE operation=?", finish.Operation).Scan(&finished); err != nil || finished != 0 {
		t.Fatal("completion survived rollback", err)
	}
	card, err := installs.Card(ctx, op.Member, op.ID)
	if err != nil || card.State != protocol.AssistantCardRunning || card.EnvironmentResult != nil {
		t.Fatal("install lost after a rejected publication", err)
	}
	route.Worker, route.Generation = "other", 8
	x.Target = route
	live.PermissionRevision++
	if journal.Claim(ctx, x) == nil {
		t.Fatal("changed authority")
	}
	live.PermissionRevision--
	for _, q := range []string{"UPDATE install_cards SET revoked=1", "UPDATE install_jobs SET payload=X'00'", "UPDATE install_jobs SET generation=2", "UPDATE install_cards SET claimed=0"} {
		check, txErr := db.BeginTx(ctx, nil)
		if txErr != nil {
			t.Fatal(txErr)
		}
		if _, txErr = check.ExecContext(ctx, q); txErr != nil {
			t.Fatal(txErr)
		}
		if _, checkErr := source.committedEdit(ctx, check, op.reservation()); checkErr == nil {
			t.Fatal("accepted changed record")
		}
		if txErr = check.Rollback(); txErr != nil {
			t.Fatal(txErr)
		}
	}
	if err = journal.Claim(ctx, x); err != nil {
		t.Fatal(err)
	}
	if journal.Claim(ctx, x) == nil {
		t.Fatal("second destination claim")
	}
}
