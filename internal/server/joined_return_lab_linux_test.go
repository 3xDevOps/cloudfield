package server

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workercapture"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

// TestJoinedReturnLab runs only from the test binary with the arguments in
// engineering/joined-return.md. The controller stays stopped for saved and choose.
func TestJoinedReturnLab(t *testing.T) {
	args := flag.Args()
	if len(args) == 0 {
		t.Skip("disposable joined machine lab only")
	}
	if len(args) < 3 || !(args[0] == "saved" && len(args) == 3 ||
		(args[0] == "choose" || args[0] == "check") && len(args) == 5) {
		t.Fatal("expected saved SESSION A, choose SESSION A B DIGEST or check SESSION A B DIGEST")
	}
	marker, err := os.ReadFile("/run/cloudfield-joined-return-lab")
	if err != nil || string(marker) != args[1]+"\n" {
		t.Fatal("expected an opt-in for this session on the disposable controller")
	}
	lab := returnLab{t: t, dir: DefaultDataDir, run: domain.RunID(args[1]), from: domain.HostID(args[2])}
	if len(args) == 5 {
		lab.to = domain.HostID(args[3])
		if lab.to == "" || lab.to == lab.from {
			t.Fatal("expected two distinct joined machines")
		}
	}
	path := filepath.Join(lab.dir, databaseName)
	var guard *os.File
	if args[0] != "check" {
		settings, readErr := serversetup.Load(serversetup.DefaultConfigPath)
		if readErr != nil || settings["data-dir"] != "" && settings["data-dir"] != lab.dir ||
			settings["session-runtime"] != SessionRuntimeVM || settings["durable-commits"] != "true" || settings["carry-git-work"] != "true" {
			t.Fatal("expected the default lab data directory and explicit VM, durable commit and carry settings")
		}
		guard, err = guardReturnLab(path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = guard.Close() }()
	}
	db, err := store.OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	lab.db = db
	src, err := lab.inspect(t.Context(), args[0])
	if err = errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	if args[0] != "saved" && fmt.Sprintf("%x", src.Digest) != args[4] {
		t.Fatal("the operation differs from the one checked before removing A")
	}
	if args[0] == "choose" {
		// OpenDurable can migrate. Only open for writing after the lab,
		// session, placement, confirmation and both images have checked out.
		if err = checkLabWriter(guard); err != nil {
			t.Fatal(err)
		}
		db, err = store.OpenDurable(path)
		if err != nil {
			t.Fatal(err)
		}
		if err = db.MoveRunMachine(t.Context(), lab.run, lab.from, lab.to, time.Now()); err == nil {
			after, rowErr := db.GetRun(t.Context(), lab.run)
			kept, sourceErr := db.WorkerReturnOf(t.Context(), lab.run)
			err = errors.Join(rowErr, sourceErr)
			if err == nil && (after.ChosenMachine != lab.to || after.Machine != store.WorkersNone ||
				after.VMGeneration != src.Generation || after.Status != domain.RunCompleted || kept != src) {
				err = errors.New("unexpected state after changing the choice")
			}
		}
		if err = errors.Join(err, db.Close()); err != nil {
			t.Fatal(err)
		}
		t.Logf("chosen machine %s, still unplaced", lab.to)
	}
	t.Logf("%s session=%s source=%s generation=%d wake=%d operation=%s digest=%x", args[0], lab.run, src.Worker, src.Generation, src.Wake, src.Operation, src.Digest)
	if args[0] == "check" {
		t.Logf("placed on %s at generation %d", lab.to, src.Generation+1)
	}
}

func guardReturnLab(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("expected an existing local database")
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err = os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("expected a clean shutdown with no database sidecars")
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err == nil {
		err = checkLabWriter(f)
	}
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("cannot exclude another user of the lab database: %w", err)
	}
	return f, nil
}

// Flock serializes the helpers. SQLite itself uses POSIX byte-range locks.
func checkLabWriter(f *os.File) error {
	lock := unix.Flock_t{Type: unix.F_WRLCK}
	if err := unix.FcntlFlock(f.Fd(), unix.F_GETLK, &lock); err != nil {
		return err
	}
	before, err := f.Stat()
	if err != nil {
		return err
	}
	after, err := os.Lstat(f.Name())
	if err != nil || !os.SameFile(before, after) || lock.Type != unix.F_UNLCK {
		return errors.New("lab database in use or replaced")
	}
	return nil
}

type returnLab struct {
	t        *testing.T
	dir      string
	db       *store.DB
	run      domain.RunID
	from, to domain.HostID
}

func (l returnLab) inspect(ctx context.Context, step string) (store.WorkerReturn, error) {
	var none store.WorkerReturn
	r, err := l.db.GetRun(ctx, l.run)
	if err != nil {
		return none, err
	}
	if err = takes(r); err != nil {
		return none, err
	}
	if r.Harness != "fake" || r.Mode != domain.LaunchTUI || r.ACP || r.ParentRunID != "" ||
		r.HomeMember() != r.MemberID || r.AccountMember() != r.MemberID || r.AccountLogin != "" ||
		r.Permission == domain.PermissionIsolated || r.ArchivedAt != nil || r.AdoptionNeeded || r.HeldForOwnerAt != nil {
		return none, errors.New("expected the lab's single-owner Standard fake session")
	}
	if _, err = l.db.RunTransfer(ctx, l.run); !errors.Is(err, store.ErrNotFound) {
		return none, errors.New("cannot rule out a transfer to the main machine")
	}
	p, err := l.db.WorkerPlacement(ctx, l.run)
	if err != nil {
		return none, err
	}
	made, err := l.db.WorkerGenerationMade(ctx, l.run)
	if err != nil {
		return none, err
	}
	src, err := l.db.WorkerReturnOf(ctx, l.run)
	if err != nil {
		return none, err
	}
	if src.Worker != string(l.from) || src.Worker == "" || src.Wake == 0 || src.Generation != 1 ||
		src.Operation != fmt.Sprintf("end-%s-%d-%d", l.run, src.Generation, src.Wake) || src.Digest == ([32]byte{}) ||
		made != r.VMGeneration || p.Generation != made {
		return none, errors.New("expected A's first generation and a recorded ordinary release")
	}
	if step == "check" {
		return src, l.resumed(ctx, r, p, src)
	}
	if r.Status != domain.RunCompleted || r.FinishedAt == nil || r.SandboxReleasedAt == nil ||
		r.ChosenMachine != l.from || r.Machine != store.WorkersNone || p.State != store.WorkerUnplaced ||
		p.Worker != "" || made != src.Generation {
		return none, errors.New("expected the completed, released session on A with no sandbox")
	}
	switch step {
	case "saved":
		host, readErr := l.db.GetHost(ctx, l.from)
		if readErr != nil || host.RemovedAt != nil || host.LostAt != nil {
			return none, errors.New("check the save before removing A")
		}
	case "choose":
		if err = l.eligible(ctx, r); err != nil {
			return none, err
		}
	default:
		return none, errors.New("unknown lab step")
	}
	fleet, err := l.fleet(step == "choose")
	if err != nil {
		return none, err
	}
	dir := filepath.Join(l.dir, "workers", "releases")
	if info, statErr := os.Lstat(dir); statErr != nil || !info.IsDir() {
		return none, errors.New("expected existing release records")
	}
	kept, err := workerrelease.OpenDeliveries(dir, workerrelease.LocalDisk)
	if err != nil {
		return none, err
	}
	scope, err := l.saved(ctx, kept, src)
	if err != nil {
		return none, err
	}
	if scope != fleet {
		return none, errors.New("the release belongs to a different controller")
	}
	return src, nil
}

func (l returnLab) saved(ctx context.Context, kept *workerrelease.Deliveries, src store.WorkerReturn) (workerplacement.Scope, error) {
	var none workerplacement.Scope
	op, answer, err := kept.Delivered(src.Operation)
	if err != nil {
		return none, err
	}
	q := op.Request
	if op.Frozen != nil || op.Wake != src.Wake || q.Run != l.run || q.Worker != src.Worker || q.Generation != src.Generation ||
		answer != (workerrelease.Confirmation{ID: src.Operation, OperationDigest: src.Digest}) {
		return none, errors.New("the worker did not confirm this release")
	}
	root, err := OpenCutRoot(l.dir)
	if err != nil {
		return none, err
	}
	defer func() { _ = root.Close() }()
	scope, err := releaseScope(ctx, root, op, func(name string) ([]byte, error) {
		f, openErr := OpenCutFile(root, name)
		if openErr != nil {
			return nil, openErr
		}
		raw, readErr := io.ReadAll(f)
		return raw, errors.Join(readErr, f.Close())
	}, "")
	if err != nil {
		return none, err
	}
	point, park, err := workercapture.Stored(ctx, l.db, op)
	if err != nil {
		return none, err
	}
	if err = workerrelease.VerifyInventory(op, workerrelease.Inventory{
		Worker: src.Worker, Booted: true, Stopped: true, Wake: point.Wake, Disk: point.Disk, Checkouts: []domain.RunID{l.run},
	}); err != nil {
		return none, err
	}
	if err = artifact.InspectLocal(ctx, func(name string) (*os.File, error) {
		return OpenCutFile(root, name)
	}, point, park); err != nil {
		return none, err
	}
	receipts, err := json.Marshal(q.Receipts)
	if err != nil {
		return none, err
	}
	l.t.Logf("verified receipts %s", receipts)
	return scope, nil
}

func (l returnLab) eligible(ctx context.Context, r *domain.Run) error {
	a, err := l.db.GetHost(ctx, l.from)
	if err != nil {
		return err
	}
	b, err := l.db.GetHost(ctx, l.to)
	if err != nil {
		return err
	}
	if a.RemovedAt == nil || a.Mode != domain.HostOff || a.LostAt != nil || a.RemovedAt.Before(*r.SandboxReleasedAt) ||
		b.ID == a.ID || !b.JoinedAt.After(*a.RemovedAt) || b.RemovedAt != nil || b.LostAt != nil ||
		b.EnabledAt == nil || b.Mode != domain.HostOn || b.LastSeenAt == nil || b.LastSeenAt.Before(b.JoinedAt) ||
		a.Protocol != hostproto.Version || b.Protocol != a.Protocol || a.Release == "" || b.Release != a.Release {
		return errors.New("expected A removed after release, then a newly enabled B at the same release and protocol")
	}
	assigned, err := l.db.MembersOnMachine(ctx, b.ID)
	if err != nil {
		return err
	}
	held, err := l.db.WorkerPlacements(ctx)
	if err != nil {
		return err
	}
	if len(assigned) != 0 || len(held) != 0 {
		return errors.New("expected an unused B and no outstanding placements")
	}
	ws, err := l.db.GetWorkspace(ctx, r.WorkspaceID)
	if err != nil {
		return err
	}
	m, err := l.db.GetMember(ctx, r.MemberID)
	if err != nil {
		return err
	}
	if ws.Name != "return-lab" || ws.Environment.Egress.On || !domain.MachineOriginAllowed(ws.Origin) || m.Pending || m.Image != "" {
		return errors.New("expected the return-lab workspace and standard environment")
	}
	if err = permissions.Check(permissions.Launch, permissions.ActorOf(m), permissions.RunTarget(r, ws.SteerOthers)); err != nil {
		return err
	}
	ok, err := l.db.MachineTakes(ctx, b.ID, ws.ID, m.ID)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("B refuses the workspace or member")
	}
	return nil
}

// Read just the assignment and withdrawal records. Opening the issuer would
// reissue documents under the test binary's build.
func (l returnLab) fleet(choosing bool) (workerplacement.Scope, error) {
	var state struct {
		workerplacement.Scope
		Version      int
		Reservations map[string]json.RawMessage
		Machines     map[domain.HostID]struct {
			Order           string
			Holdings        []json.RawMessage
			WithdrawnAt     *time.Time `json:"withdrawn_at"`
			SessionsStopped bool       `json:"sessions_stopped"`
		}
	}
	data, err := os.ReadFile(filepath.Join(l.dir, "workers", "issuer", "state.json"))
	if err != nil {
		return state.Scope, err
	}
	if err = json.Unmarshal(data, &state); err != nil {
		return state.Scope, err
	}
	if state.Version != 1 || state.Operator != "self-hosted" || state.Cell != "local" {
		return state.Scope, errors.New("expected this build's joined machine issuer")
	}
	a, b := state.Machines[l.from], state.Machines[l.to]
	if l.to == "" {
		if len(state.Machines) != 1 || a.WithdrawnAt != nil || a.Order == "" {
			return state.Scope, errors.New("expected A still assigned")
		}
	} else if len(state.Machines) != 2 || a.WithdrawnAt == nil || !a.SessionsStopped || b.WithdrawnAt != nil || b.Order == "" {
		return state.Scope, errors.New("expected A withdrawn with sessions stopped and B assigned")
	}
	if choosing && (len(b.Holdings) != 0 || len(state.Reservations) != 0) {
		return state.Scope, errors.New("expected no outstanding reservations or holdings on B")
	}
	state.Epoch = 1 // A joined machine's issuer keeps the same epoch across restarts.
	return state.Scope, nil
}

func (l returnLab) resumed(ctx context.Context, r *domain.Run, p store.WorkerPlacement, src store.WorkerReturn) error {
	if !r.Status.Live() || r.SandboxReleasedAt != nil || r.ChosenMachine != l.to || r.Machine != string(l.to) ||
		p != (store.WorkerPlacement{State: store.WorkerPlaced, Worker: string(l.to), Generation: src.Generation + 1}) {
		return errors.New("expected the same session live on B at the next generation")
	}
	placements, err := l.db.WorkerPlacements(ctx)
	if err != nil {
		return err
	}
	if len(placements) != 1 || placements[l.run] != p {
		return errors.New("expected a single placement on B")
	}
	scope, err := l.fleet(false)
	if err != nil {
		return err
	}
	reservations := workerplacement.Dir(filepath.Join(l.dir, "workers", "reservations"))
	made, found, err := reservations.Load(workerplacement.Key{
		Operator: scope.Operator, Cell: scope.Cell, Team: scope.Team, Session: string(l.run), Generation: p.Generation,
	})
	if err != nil {
		return err
	}
	if _, err = madeCreate(made, found, scope, l.run, p.Generation, p.Worker); err != nil {
		return err
	}
	if made.Boot.State != hostcall.StatusDone {
		return errors.New("B has not confirmed boot")
	}
	return nil
}

func TestJoinedReturnLabNeedsStoppedDatabase(t *testing.T) {
	path := StorePath(t.TempDir())
	db, err := openDurableStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if f, guardErr := guardReturnLab(path); guardErr == nil {
		_ = f.Close()
		t.Error("accepted an active database")
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	guard, err := guardReturnLab(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = guard.Close() }()
	if f, guardErr := guardReturnLab(path); guardErr == nil {
		_ = f.Close()
		t.Fatal("accepted a second helper")
	}
}

func TestJoinedReturnLabRefusals(t *testing.T) {
	ctx := t.Context()
	rows := newSessionRows(t)
	db := rows.db
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	a := rows.joinMachine()
	must(db.SetHostHello(ctx, a.ID, "", "lab", hostproto.Version, ""))
	run := rows.run(func(r *domain.Run) {
		r.ChosenMachine, r.Harness, r.Status = a.ID, "fake", domain.RunCompleted
	})
	l := returnLab{t: t, db: db, run: run.ID, from: a.ID}
	must(db.AssignRunToWorkers(ctx, run.ID, time.Now()))
	_, err := db.ReserveWorkerGeneration(ctx, run.ID, 0, time.Now())
	must(err)
	must(db.PlaceRunOnWorker(ctx, run.ID, 1, string(a.ID), time.Now()))
	if _, err = l.inspect(ctx, "saved"); err == nil {
		t.Fatal("accepted a session still on A")
	}
	must(db.UnplaceRun(ctx, run.ID, 1, "without a confirmed return", time.Now()))
	must(db.SetRunSandboxReleased(ctx, run.ID, time.Now()))
	off := domain.HostOff
	_, err = db.UpdateHost(ctx, a.ID, domain.HostChange{Mode: &off}, "", time.Now())
	must(err)
	must(db.RemoveIdleHost(ctx, a.ID, "", time.Now()))
	b := rows.joinMachine()
	l.to = b.ID
	run = rows.row(run.ID)
	ws, err := db.GetWorkspace(ctx, rows.ws)
	must(err)
	ws.Name = "return-lab"
	must(db.UpdateWorkspace(ctx, ws))
	must(db.GrantWorkspace(ctx, rows.ws, rows.member, ""))
	must(db.TouchHost(ctx, b.ID, time.Now()))
	refuse := func(why string) {
		t.Helper()
		if l.eligible(ctx, run) == nil {
			t.Errorf("accepted %s", why)
		}
	}
	must(db.SetHostHello(ctx, b.ID, "", "other", hostproto.Version, ""))
	refuse("different release")
	must(db.SetHostHello(ctx, b.ID, "", "lab", hostproto.Version, ""))
	must(l.eligible(ctx, run))
	if _, err = l.inspect(ctx, "choose"); !errors.Is(err, store.ErrNotFound) || rows.row(run.ID).ChosenMachine != a.ID {
		t.Fatal("failed to refuse an unconfirmed return before changing the choice")
	}
	for _, mode := range []domain.HostMode{domain.HostOff, domain.HostNamed} {
		_, err = db.UpdateHost(ctx, b.ID, domain.HostChange{Mode: &mode}, "", time.Now())
		must(err)
		refuse(string(mode))
	}
	on := domain.HostOn
	_, err = db.UpdateHost(ctx, b.ID, domain.HostChange{Mode: &on}, "", time.Now())
	must(err)
	must(db.SetHostWorkspace(ctx, b.ID, rows.ws, false, "", time.Now()))
	refuse("workspace exclusion")
	must(db.SetHostWorkspace(ctx, b.ID, rows.ws, true, "", time.Now()))
	must(db.SetHostMember(ctx, b.ID, rows.member, false, time.Now()))
	refuse("member exclusion")
	must(db.SetHostMember(ctx, b.ID, rows.member, true, time.Now()))
	must(l.eligible(ctx, run))
	rows.run(func(r *domain.Run) { r.ChosenMachine = b.ID })
	refuse("another session already assigned to B")
}
