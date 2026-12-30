package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func TestWorkerEditorRecoveryChecksTheCommittedClaimAndCurrentGrant(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "editor.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	run := "terminal-" + strings.Repeat("a", 32)
	edit := draft.Request{Version: 1, Owner: draft.Owner{Cluster: "cluster", Team: "team", Member: "member"}, Draft: "draft", Session: run, Operation: "edit", Action: "edit", Scope: "edit", Expected: 4}
	job := assistant.InstallJob{Edit: edit, Package: "tool", Version: "1", Digest: strings.Repeat("e", 64)}
	route := EditorRoute{WorkerCreate: WorkerCreate{Session: run, Worker: "original", OrderRef: "order", Generation: 1, CreateID: "create"}, Wake: 1}
	src := workerrecovery.Session{Team: edit.Team, Run: domain.RunID(run), Worker: route.Worker, Generation: 1}
	dst := workerrecovery.Target{Source: src, Worker: "replacement", Generation: 2}
	point := artifact.Point{Capture: artifact.Capture{Run: src.Run, Generation: src.Generation, Wake: 1, At: time.Now().UTC()}, Size: vm.DraftDiskBytes, Disk: artifact.Digest{1}, Manifest: artifact.Digest{2}}
	retained := draftterminal.Transfer{Version: 1, Edit: editorEdit(edit), Target: workerrecovery.Target{Source: src}, Point: point}
	claim := retained
	claim.Target = dst
	sequence, target := int64(3), dst
	r := workerplacement.Reservation{Worker: src.Worker, OrderRef: route.OrderRef, Seq: 1, Held: true, HoldID: "hold",
		Request: workerplacement.Request{Team: src.Team, Session: run, Generation: 1, CreateID: route.CreateID, Controller: "controller", Epoch: 1, Kind: string(vmkind.Terminal)},
		Create:  workerplacement.Call{Seq: 2, State: hostcall.StatusDone}, Boot: workerplacement.Call{Seq: 3, State: hostcall.StatusDone}}
	capture := editorCapture{EditorStop: EditorStop{Reservation: r, Wake: 1, Edit: edit, Point: point, Sequence: sequence}, Stopped: true,
		Admission: workercheck.Admission{Under: workercheck.UnderOrder, Epoch: 1, Seq: 1, CreateID: route.CreateID, GrantID: route.OrderRef, CreatedAt: signed.At(point.At)}}
	capture.Point.Manifest = artifact.Digest{}
	destroy, err := capture.destroy()
	if err != nil {
		t.Fatal(err)
	}
	capture.RemovalID = destroy.GetOpId()
	var denied error
	i := &installations{db: db, InstallController: InstallController{cluster: edit.Cluster, team: edit.Team}}
	i.grants.Current = func(_ context.Context, tx *sql.Tx, original draft.Request, transfer draftterminal.Transfer) (int64, workerrecovery.Target, error) {
		if tx == nil || original != edit || transfer != claim {
			t.Fatal("authorization used a different edit or claim")
		}
		return sequence, target, denied
	}
	encode := func(v any) []byte {
		t.Helper()
		b, marshalErr := json.Marshal(v)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		return b
	}
	write := func(query string, args ...any) {
		t.Helper()
		if _, writeErr := db.ExecContext(ctx, query, args...); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	write(`CREATE TABLE install_editors(operation TEXT, job BLOB, route BLOB);
 CREATE TABLE install_reservations(operation TEXT, request BLOB);
 CREATE TABLE editor_captures(operation TEXT,evidence BLOB,removed INTEGER);
 CREATE TABLE draft_points(cluster TEXT,team TEXT,member TEXT,sequence INTEGER,point BLOB);
 CREATE TABLE draft_claims(cluster TEXT,team TEXT,run TEXT,generation INTEGER,transfer BLOB)`)
	write("INSERT INTO install_editors VALUES(?,?,?)", edit.Operation, encode(job), encode(route))
	write("INSERT INTO install_reservations VALUES(?,?)", edit.Operation, encode(edit))
	write("INSERT INTO editor_captures VALUES(?,?,1)", edit.Operation, encode(capture))
	write("INSERT INTO draft_points VALUES(?,?,?,?,?)", edit.Cluster, edit.Team, edit.Member, sequence, encode(retained))
	read := func(dst workerrecovery.Target, point artifact.Point) error {
		t.Helper()
		got, claimErr := i.claimedEditor(ctx, dst, point)
		if claimErr == nil && got != job {
			t.Fatal("read the wrong retained job")
		}
		return claimErr
	}
	if err = read(dst, point); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unclaimed transfer: %v", err)
	}
	write("INSERT INTO draft_claims VALUES(?,?,?,?,?)", edit.Cluster, edit.Team, run, dst.Generation, encode(claim))
	if err = read(dst, point); err != nil {
		t.Fatal(err)
	}
	write("UPDATE editor_captures SET removed=0")
	if read(dst, point) == nil {
		t.Fatal("accepted an editor without confirmed removal")
	}
	write("UPDATE editor_captures SET removed=1")
	foreign := claim
	foreign.Target.Source.Worker = "another"
	write("UPDATE draft_claims SET transfer=?", encode(foreign))
	if read(foreign.Target, point) == nil {
		t.Fatal("accepted another source worker")
	}
	write("UPDATE draft_claims SET transfer=?", encode(claim))
	wrong := dst
	wrong.Worker = src.Worker
	changed := point
	changed.Manifest[0]++
	if read(wrong, point) == nil || read(dst, changed) == nil {
		t.Fatal("accepted a different worker or point")
	}
	denied = errors.New("revoked")
	if err = read(dst, point); !errors.Is(err, denied) {
		t.Fatal("ignored revocation")
	}
	denied = nil
	target.Worker = "moved"
	if read(dst, point) == nil {
		t.Fatal("ignored changed destination")
	}
	target = dst
	sequence++
	if read(dst, point) == nil {
		t.Fatal("ignored newer capture")
	}
	sequence--
	retained.Point.Disk[0]++
	write("UPDATE draft_points SET point=?", encode(retained))
	if read(dst, point) == nil {
		t.Fatal("read obsolete journal point")
	}
	retained.Point = point
	write("UPDATE draft_points SET point=?", encode(retained))
	changedJob := job
	changedJob.Version = "2"
	s := &Server{installs: i}
	if _, err = s.ReserveRecoveryEditor(ctx, changedJob, src); !errors.Is(err, errInstallScope) {
		t.Fatal("the submitted job differs from the retained editor")
	}
	claim.Member = "another"
	write("UPDATE draft_claims SET transfer=?", encode(claim))
	if read(dst, point) == nil {
		t.Fatal("accepted another member's claim")
	}
}
