//go:build linux

package server

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// sessionRows is a controller's worker sessions over a real store, with
// nothing that reaches a worker, and what packs each base.
type sessionRows struct {
	t      *testing.T
	s      *workerSessions
	db     *store.DB
	ws     domain.WorkspaceID
	member domain.MemberID
	packed []string
}

func newSessionRows(t *testing.T) *sessionRows {
	t.Helper()
	db, err := store.OpenDurable(StorePath(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ws := &domain.Workspace{Name: "proj"}
	if err = db.CreateWorkspace(t.Context(), ws); err != nil {
		t.Fatal(err)
	}
	member := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Color: "#e6194b", Role: domain.RoleCollaborator}
	if err = db.CreateMember(t.Context(), member); err != nil {
		t.Fatal(err)
	}
	rows := &sessionRows{t: t, db: db, ws: ws.ID, member: member.ID}
	rows.s = &workerSessions{db: db, packs: &checkoutPacks{dir: t.TempDir()},
		basePack: func(_ context.Context, ws domain.WorkspaceID, base string, w io.Writer) error {
			rows.packed = append(rows.packed, string(ws)+" "+base)
			_, writeErr := w.Write([]byte("pack of " + base))
			return writeErr
		}}
	return rows
}

// run stores a session and returns its row as the store reads it.
func (r *sessionRows) run(change func(*domain.Run)) *domain.Run {
	r.t.Helper()
	run := &domain.Run{WorkspaceID: r.ws, MemberID: r.member, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunQueued,
		Branch: "work", BaseBranch: "main", BaseCommit: "c1"}
	if change != nil {
		change(run)
	}
	if err := r.db.CreateRun(r.t.Context(), run); err != nil {
		r.t.Fatal(err)
	}
	return r.row(run.ID)
}

func (r *sessionRows) row(id domain.RunID) *domain.Run {
	r.t.Helper()
	row, err := r.db.GetRun(r.t.Context(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	return row
}

// A new session with no machine becomes a session on workers once, and
// answers its worker while one holds its sandbox. A session of a joined
// machine is left as it is, and one no worker can make is refused and
// stays unassigned: nothing falls back to this server.
func TestANewSessionGoesOnWorkers(t *testing.T) {
	t.Parallel()
	rows := newSessionRows(t)
	ctx := t.Context()
	run := rows.run(nil)
	for range 2 {
		machine, err := rows.s.Session(ctx, rows.row(run.ID))
		if err != nil || machine != store.WorkersNone {
			t.Fatalf("Session = %q, %v; want %q", machine, err, store.WorkersNone)
		}
	}
	if row := rows.row(run.ID); row.Machine != store.WorkersNone {
		t.Fatalf("the session's row is on %q", row.Machine)
	}
	if _, err := rows.db.ReserveWorkerGeneration(ctx, run.ID, 0, time.Now()); err != nil {
		t.Fatal(err)
	}
	if machine, err := rows.s.Session(ctx, rows.row(run.ID)); err != nil || machine != store.WorkersNone {
		t.Fatalf("Session of a session that is placing = %q, %v", machine, err)
	}
	if err := rows.db.PlaceRunOnWorker(ctx, run.ID, 1, "worker-a", time.Now()); err != nil {
		t.Fatal(err)
	}
	if machine, err := rows.s.Session(ctx, rows.row(run.ID)); err != nil || machine != "worker-a" {
		t.Fatalf("Session of a placed session = %q, %v; want worker-a", machine, err)
	}

	joined := rows.run(func(r *domain.Run) { r.Machine = "host-a" })
	if machine, err := rows.s.Session(ctx, joined); err != nil || machine != "" || rows.row(joined.ID).Machine != "host-a" {
		t.Fatalf("Session of a joined machine's session = %q, %v, row on %q", machine, err, rows.row(joined.ID).Machine)
	}
	for name, change := range map[string]func(*domain.Run){
		"no base commit":    func(r *domain.Run) { r.BaseCommit = "" },
		"no base branch":    func(r *domain.Run) { r.BaseBranch = "" },
		"its base's branch": func(r *domain.Run) { r.Branch = "main" },
	} {
		refused := rows.run(change)
		machine, err := rows.s.Session(ctx, refused)
		if err == nil || machine != "" {
			t.Fatalf("a session with %s was taken: %q", name, machine)
		}
		if _, err = rows.db.WorkerPlacement(ctx, refused.ID); !errors.Is(err, store.ErrNotFound) || rows.row(refused.ID).Machine != "" {
			t.Fatalf("a refused session with %s was assigned: %v, row on %q", name, err, rows.row(refused.ID).Machine)
		}
	}
}

// A create's checkout is answered from the session's own row and packed
// once, and a create is taken only when its spec names exactly that
// checkout: nothing reaches the lifecycle otherwise.
func TestACreateNamesTheCheckoutThisServerAnswered(t *testing.T) {
	t.Parallel()
	rows := newSessionRows(t)
	ctx := t.Context()
	run := rows.run(nil)
	hosts := workerHosts{s: rows.s}
	var answered *hostpb.CheckoutStage
	for range 2 {
		var err error
		if answered, err = hosts.Checkout(ctx, string(run.ID), 1); err != nil {
			t.Fatal(err)
		}
	}
	if len(rows.packed) != 1 || rows.packed[0] != string(rows.ws)+" c1" {
		t.Fatalf("the packs written are %q; want one of the session's base in its workspace", rows.packed)
	}
	if answered.GetCommit() != "c1" || answered.GetBranch() != "work" || answered.GetBaseBranch() != "main" || answered.GetPackDigest() == "" {
		t.Fatalf("the checkout is %v", answered)
	}
	noBase := rows.run(func(r *domain.Run) { r.BaseCommit = "" })
	if _, err := hosts.Checkout(ctx, string(noBase.ID), 1); err == nil {
		t.Fatal("a checkout was answered for a session with no recorded base")
	}
	if _, err := hosts.Checkout(ctx, "run-none", 1); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Checkout of a session that is not stored = %v", err)
	}

	create := func(checkouts ...*hostpb.CheckoutStage) error {
		_, err := hosts.Call(ctx, "", &hostpb.CallRequest{Op: "create", RunId: string(run.ID), Generation: 1, Spec: &hostpb.HostSpec{Checkouts: checkouts}})
		return err
	}
	other := &hostpb.CheckoutStage{PackDigest: "sha256:00", Commit: "c1", Branch: "work", BaseBranch: "main", Target: "/work"}
	if err := create(); err == nil {
		t.Fatal("a create with no checkout was taken")
	}
	if err := create(other); err == nil {
		t.Fatal("a create that names a pack this server did not answer was taken")
	}
	if err := create(answered, answered); err == nil {
		t.Fatal("a create with two checkouts was taken")
	}
	if _, err := rows.s.packs.named(string(run.ID), 1); err == nil {
		t.Fatal("a refused create left a checkout to stage")
	}
}
