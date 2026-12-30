package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func TestWorkerEditorHeldDispatchAndRemoval(t *testing.T) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	encode := func(v any) []byte {
		t.Helper()
		b, err := json.Marshal(v)
		must(err)
		return b
	}
	site, _ := configuredEvidenceSite(t, func(cfg *WorkerSessions) {
		cfg.HoldPath, cfg.FinalizePath, cfg.SandboxImage = "/test/hold", "/test/finalize", "cloudfield/standard:1"
	})
	link := linkBedFor(t, site).link(t, "w1")
	w := site.s
	s := &Server{db: w.db, workers: w}
	i := &installations{InstallController: InstallController{cluster: "cluster", team: workersTeam}, server: s, objects: site.objects}
	s.installs = i
	must(w.db.AttachDraftJournal(ctx, func(db *sql.DB) error {
		i.db = db
		_, err := db.ExecContext(ctx, installTables+`CREATE TABLE IF NOT EXISTS install_editors(operation TEXT PRIMARY KEY,job BLOB,route BLOB,session TEXT NOT NULL,generation INTEGER NOT NULL)`)
		return err
	}))
	live := assistant.InstallAccess{InstallAuthority: assistant.InstallAuthority{
		Cluster: i.cluster, Team: i.team, Member: "member", Session: "terminal-" + strings.Repeat("a", 32),
		ControllerRevision: 1, MembershipRevision: 2, PermissionRevision: 3,
	}, Turn: "turn", Door: protocol.AssistantDoorPhone, Granted: true, TrustedTurn: true}
	var err error
	i.installs, err = assistant.NewEnvironmentInstalls(ctx, i.db, func(context.Context, *sql.Tx, domain.MemberID) (assistant.InstallAccess, error) { return live, nil })
	must(err)
	// Start with a pending install card and let the normal decision create the job.
	digest := strings.Repeat("b", 64)
	args := fmt.Appendf(nil, `{"package":"tool","version":"1","digest":"%s"}`, digest)
	card := struct {
		assistant.InstallAuthority
		Draft, ID, Action, Package, Version, Digest, ArgumentDigest string
		Generation, Expires                                         int64
	}{live.InstallAuthority, "draft", assistant.InstallCardPrefix + "editor", "install", "tool", "1", digest, fmt.Sprintf("%x", sha256.Sum256(args)), 0, time.Now().Add(time.Hour).Unix()}
	_, err = i.db.ExecContext(ctx, "INSERT INTO install_cards(id,terms,door,turn_id,created_ns) VALUES(?,?,?,?,?)", card.ID, encode(card), live.Door, live.Turn, time.Now().UnixNano())
	must(err)
	out, err := i.installs.Decide(ctx, live.Member, card.ID, true)
	must(err)
	edit := draftterminal.Edit{Owner: out.Owner, Draft: out.Draft, Operation: out.Operation, Generation: out.Generation}
	tx, err := i.db.BeginTx(ctx, nil)
	must(err)
	job, err := i.installs.Pickup(ctx, tx, edit)
	must(err)
	must(tx.Rollback())
	route, err := s.ReserveEditor(ctx, job)
	must(err)
	held, err := w.editorReservation(job, route.Generation)
	must(err)
	if !held.Held || !held.Request.IssuedAt.IsZero() || held.Create.State != "" || createOf(held) != route.WorkerCreate {
		t.Fatal("reservation opened the create window")
	}
	if err = (WorkerSessions{SandboxImage: w.sandboxImage}).environmentDispatch()(ctx, held); !errors.Is(err, errWorkerEnvironment) {
		t.Fatalf("dispatch without a live check: %v", err)
	}
	if _, _, err = s.RunEditor(ctx, job, route); err == nil {
		t.Fatal("dispatched without a committed route")
	}
	if calls, stages := link.took(); calls != "" || len(stages) != 0 {
		t.Fatal("worker received an uncommitted edit")
	}
	_, err = i.installs.Reserve(ctx, edit, func(ctx context.Context, tx *sql.Tx, current assistant.InstallJob) error {
		if current != job {
			return errInstallScope
		}
		if _, reserveErr := tx.ExecContext(ctx, "INSERT INTO install_reservations(operation,request) VALUES(?,?)", card.ID, encode(job.Edit)); reserveErr != nil {
			return reserveErr
		}
		_, insertErr := tx.ExecContext(ctx, "INSERT INTO install_editors(operation,job,route,session,generation) VALUES(?,?,?,?,?)", card.ID, encode(job), encode(route), route.Session, route.Generation)
		return insertErr
	})
	must(err)
	// The link takes the stage, create and boot but lists no running VM.
	_, _, err = s.RunEditor(ctx, job, route)
	if calls, stages := link.took(); !errors.Is(err, errInstallScope) || calls != "create boot" || len(stages) != 1 || stages[0].Op != linkwire.OpDraft || stages[0].Create != route.CreateID {
		t.Fatalf("dispatch: %q, %d stages, %v", calls, len(stages), err)
	}
	r, err := w.editorReservation(job, route.Generation)
	must(err)
	src := editorReservationSource(r)
	p := artifact.Point{Capture: artifact.Capture{Run: src.Run, Generation: 1, Wake: 1, At: time.Now().UTC(), Clean: true}, Size: vm.DraftDiskBytes, Disk: artifact.Digest{1}}
	e := editorCapture{EditorStop: EditorStop{Reservation: r, Edit: job.Edit, Wake: 1, Point: p, Sequence: r.Boot.Seq}, Stopped: true,
		Admission: workercheck.Admission{Under: workercheck.UnderOrder, GrantID: r.OrderRef, Epoch: r.Request.Epoch, Seq: r.Seq, CreateID: route.CreateID, CreatedAt: signed.At(p.At)}}
	// The synthetic image references a single authenticated block for all holes.
	block := make([]byte, artifact.BlockSize)
	id := artifact.Digest(sha256.Sum256(block))
	must(i.objects.Put(ctx, id, block))
	journal, err := draftterminal.NewJournal(ctx, i.db, edit.Owner, i.objects, func(ctx context.Context, tx *sql.Tx, _ draft.Request, tr draftterminal.Transfer) (int64, workerrecovery.Target, error) {
		seq, checkErr := s.CheckEditor(ctx, tx, job, route, tr)
		return seq, tr.Target, checkErr
	})
	must(err)
	retain := func(e editorCapture) artifact.Point {
		t.Helper()
		point := e.Point
		_, captureErr := i.rememberCapture(ctx, job, route, e)
		must(captureErr)
		raw := encode(struct {
			artifact.Capture
			Kind   string            `json:"kind"`
			Dirs   []string          `json:"dirs"`
			Blocks []artifact.Digest `json:"blocks"`
			Size   int64             `json:"size"`
			Disk   artifact.Digest   `json:"disk"`
		}{point.Capture, "state", []string{"draft"}, slices.Repeat([]artifact.Digest{id}, vm.DraftDiskBytes/artifact.BlockSize), point.Size, point.Disk})
		point.Manifest = sha256.Sum256(raw)
		must(i.objects.Put(ctx, point.Manifest, raw))
		must(journal.Retain(ctx, draftterminal.Transfer{Version: 1, Edit: edit, Target: workerrecovery.Target{Source: src}, Point: point}))
		return point
	}
	checkpoint := e
	checkpoint.Sequence++
	checkpoint.Stopped = false
	checkpoint.Point.Clean = false
	partial := route
	partial.Point, partial.Sequence = retain(checkpoint), checkpoint.Sequence
	if s.RemoveEditor(ctx, job, partial) == nil {
		t.Fatal("accepted a paused checkpoint for removal")
	}
	resumed := &hostpb.VMState{Wake: 2, Seq: checkpoint.Sequence + 2}
	if _, err = i.resumedEditor(ctx, job, route, r, resumed); err == nil {
		t.Fatal("accepted another call after pause")
	}
	resumed.Seq--
	route, err = i.resumedEditor(ctx, job, route, r, resumed)
	must(err)
	e.Wake, e.Sequence, e.Point.Wake = route.Wake, resumed.Seq, route.Wake
	req, err := e.destroy()
	must(err)
	e.RemovalID = req.GetOpId()
	p = retain(e)
	route.Point, route.Sequence = p, e.Sequence
	inspect := func() (EditorStop, error) {
		tx, beginErr := i.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		must(beginErr)
		defer func() { _ = tx.Rollback() }()
		return InspectEditorStop(ctx, tx, job.Edit)
	}
	wrong := route
	wrong.Sequence++
	if s.RemoveEditor(ctx, job, wrong) == nil {
		t.Fatal("removed a different capture")
	}
	link.set(func(l *linkEnd) { l.loseAnswer = "destroy" })
	if s.RemoveEditor(ctx, job, route) == nil {
		t.Fatal("treated a lost reply as removal")
	}
	if _, err = inspect(); err == nil {
		t.Fatal("unconfirmed removal produced evidence")
	}
	live.Granted = false
	if s.RemoveEditor(ctx, job, route) == nil {
		t.Fatal("retried removal after revocation")
	}
	live.Granted = true
	must(s.RemoveEditor(ctx, job, route))
	must(s.RemoveEditor(ctx, job, route))
	got, err := inspect()
	must(err)
	e.Point = p
	if calls, _ := link.took(); calls != "create boot destroy destroy" || got != e.EditorStop {
		t.Fatalf("removal replay changed the evidence or repeated a confirmed call: %q", calls)
	}
}
