package workerpoint

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

// fixedState is the pair the controller of these tests is configured
// with.
var fixedState = Mapping{Dir: "var/lib/state", Target: "/var/lib/state"}

// fakeWorker answers exports as a worker's fleetsession.Exports does, of
// one sandbox.
type fakeWorker struct {
	name          string
	data          string
	wake          uint64
	stopped       bool
	clean         bool
	name0, target string
	// change, when set, alters an answer before take is given it.
	change func(*fleetsession.Export)
	// refuse, when set, is answered in place of an export.
	refuse error
	// lingers says the stopped sandbox is still up for its checkout's
	// work, and twice asks take a second time.
	lingers bool
	twice   bool
	// checkout is the flattened checkout a parked export sends.
	checkout string
	// taking is set while take runs, and after fails the export once
	// take has returned.
	taking   bool
	after    error
	requests []fleetsession.ExportRequest
	// read counts the state bytes take read.
	read int64
	log  *[]string
}

func workerInventory(worker string, stopped bool, wake uint64, data string, run domain.RunID) workerrelease.Inventory {
	return workerrelease.Inventory{
		Worker: worker, Booted: true, Stopped: stopped, Wake: wake, Disk: sha256.Sum256([]byte(data)), Checkouts: []domain.RunID{run},
	}
}

type counted struct {
	r io.Reader
	n *int64
}

func (c counted) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	*c.n += int64(n)
	return n, err
}

func (w *fakeWorker) Export(_ context.Context, req fleetsession.ExportRequest, take func(fleetsession.Export) error) error {
	w.requests = append(w.requests, req)
	*w.log = append(*w.log, "export")
	if w.refuse != nil {
		return w.refuse
	}
	stopped := req.Kind == fleetsession.ExportStopped || req.Kind == fleetsession.ExportParked
	if stopped != w.stopped || stopped && w.lingers && req.Finish != w.wake || req.Finish != 0 && req.Finish != w.wake {
		return errors.New("the sandbox is not in that state")
	}
	if stopped {
		w.lingers = false
	}
	e := fleetsession.Export{
		Kind:      req.Kind,
		Inventory: workerInventory(w.name, w.stopped, w.wake, w.data, req.Run),
		Instance:  "instance-1", Clean: w.stopped && w.clean, StateName: w.name0, StateTarget: w.target,
		Size: int64(len(w.data)), State: counted{strings.NewReader(w.data), &w.read},
	}
	if req.Kind == fleetsession.ExportParked {
		e.Checkout, e.CheckoutSize, e.CheckoutDigest = strings.NewReader(w.checkout), int64(len(w.checkout)), sha256.Sum256([]byte(w.checkout))
	}
	if w.change != nil {
		w.change(&e)
	}
	w.taking = true
	err := take(e)
	if w.twice {
		err = take(e)
	}
	w.taking = false
	if err == nil {
		err = w.after
	}
	return err
}

type trial struct {
	root    string
	db      *store.DB
	objects *artifact.Folder
	s       Session
	worker  *fakeWorker
	now     time.Time
	log     []string
	holdErr error
}

func newTrial(t *testing.T) *trial {
	t.Helper()
	ctx := t.Context()
	root := t.TempDir()
	db, err := storetest.OpenDurable(filepath.Join(root, "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ws := &domain.Workspace{Name: "workspace", BaseBranch: "main"}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	member := &domain.Member{DisplayName: "Member", TailnetLogin: "trial@example.invalid", Color: "#e6194b", Role: domain.RoleCollaborator}
	if err = db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	r := &domain.Run{WorkspaceID: ws.ID, MemberID: member.ID, Task: "trial", Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunRunning, Machine: "first", VMGeneration: 3}
	if err = db.CreateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	objects, err := artifact.Open(root, "team-a", [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	f := &trial{
		root: root, db: db, objects: objects, now: time.Unix(600, 0).UTC(),
		s: Session{Session: workerrecovery.Session{Team: "team-a", Worker: "first", Run: r.ID, Generation: 3}, CreateID: "create-1", Epoch: 7},
	}
	f.worker = &fakeWorker{name: "first", data: "agent database, first", wake: 2, name0: fixedState.Dir, target: fixedState.Target, log: &f.log}
	return f
}

// recording is a Recovery that notes when it is asked.
type recording struct {
	Recovery
	log *[]string
}

func (r recording) SaveState(ctx context.Context, src workerrecovery.Session, state workerrecovery.State) (artifact.Point, error) {
	*r.log = append(*r.log, "save")
	return r.Recovery.SaveState(ctx, src, state)
}

func (f *trial) points(t *testing.T) Points {
	t.Helper()
	c, err := workerrecovery.New(f.s.Team, f.db, f.objects, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return Points{
		Recovery: recording{c, &f.log}, Records: f.db, State: fixedState,
		Reach: func(_ context.Context, worker string) (Worker, error) {
			if worker != f.worker.name {
				return nil, errors.New("no link to that worker")
			}
			return f.worker, nil
		},
		Hold: func(context.Context, domain.RunID) (func(), error) {
			if f.holdErr != nil {
				return nil, f.holdErr
			}
			f.log = append(f.log, "hold")
			return func() { f.log = append(f.log, "release") }, nil
		},
		Now: func() time.Time { return f.now },
	}
}

func (f *trial) kept(t *testing.T, want ...artifact.Point) {
	t.Helper()
	points, err := f.db.StatePoints(t.Context(), f.s.Run)
	if err != nil || !slices.Equal(points, want) {
		t.Fatalf("points = %+v, %v, want %+v", points, err, want)
	}
}

func (f *trial) after(d time.Duration) { f.now = f.now.Add(d) }

// lose removes one stored object from the controller's disk.
func (f *trial) lose(t *testing.T, id artifact.Digest) {
	t.Helper()
	if err := os.Remove(f.objectPath(t, id)); err != nil {
		t.Fatal(err)
	}
}

func (f *trial) objectPath(t *testing.T, id artifact.Digest) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(f.root, "*", hex.EncodeToString(id[:])+"*"))
	if err != nil || len(files) != 1 {
		t.Fatalf("the stored object: %v, %v", files, err)
	}
	return files[0]
}

// reopen is the controller after a restart, over the same files.
func (f *trial) reopen(t *testing.T) Points {
	t.Helper()
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := storetest.OpenDurable(filepath.Join(f.root, "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	objects, err := artifact.Open(f.root, "team-a", [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	f.db, f.objects = db, objects
	return f.points(t)
}

// restores fails the test unless point restores as the disk data.
func (f *trial) restores(t *testing.T, point artifact.Point, data string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	if err := f.objects.RestoreState(t.Context(), point, dir); err != nil {
		t.Fatalf("point %+v does not restore: %v", point, err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "disk.img"))
	if err != nil || string(got) != data {
		t.Fatalf("point %+v restored %q, %v", point, got, err)
	}
}

// noSaves is a session with no saved checkout.
type noSaves struct{}

func (noSaves) SavedState(*domain.Run) (artifact.Digest, error) { return artifact.Digest{}, nil }

func TestALivePointIsOptionalAndAPausedOneIsNot(t *testing.T) {
	f := newTrial(t)
	p := f.points(t)

	live, err := p.Live(t.Context(), f.s)
	if err != nil {
		t.Fatal(err)
	}
	want := artifact.Capture{Run: f.s.Run, Generation: 3, Wake: 2, At: time.Unix(600, 0).UTC(), Live: true}
	if live.Capture != want || live.Disk != sha256.Sum256([]byte(f.worker.data)) || live.Size != int64(len(f.worker.data)) {
		t.Fatalf("the live point = %+v", live)
	}
	if req := f.worker.requests[0]; req != (fleetsession.ExportRequest{Run: f.s.Run, Generation: 3, CreateID: "create-1", Epoch: 7, Kind: fleetsession.ExportLive}) {
		t.Fatalf("the worker was asked %+v", req)
	}
	// The session is held from before the worker is asked until the
	// point is stored.
	if !slices.Equal(f.log, []string{"hold", "export", "save", "release"}) {
		t.Fatalf("the order of a point: %v", f.log)
	}
	f.kept(t, live)

	// An optional point a minute later is held back, and nothing changes.
	f.after(time.Minute)
	f.worker.data = "agent database, second"
	if _, err = p.Live(t.Context(), f.s); !errors.Is(err, workerrecovery.ErrTooSoon) {
		t.Fatalf("a live point a minute after another = %v", err)
	}
	f.kept(t, live)

	// The point a pause is owed is stored inside the two minutes, at its
	// own later time, and is neither live nor clean.
	f.after(10 * time.Second)
	paused, err := p.Paused(t.Context(), f.s)
	if err != nil {
		t.Fatal(err)
	}
	want = artifact.Capture{Run: f.s.Run, Generation: 3, Wake: 2, At: time.Unix(670, 0).UTC()}
	if paused.Capture != want || paused.Disk != sha256.Sum256([]byte(f.worker.data)) {
		t.Fatalf("the paused point = %+v", paused)
	}
	if last := f.worker.requests[len(f.worker.requests)-1]; last.Kind != fleetsession.ExportFrozen {
		t.Fatalf("a paused point asked the worker for %+v", last)
	}
	f.kept(t, paused, live)

	// A pause asked again of the same disk stores nothing new and reads
	// nothing: the older good point keeps its place.
	f.after(time.Minute)
	read := f.worker.read
	if again, againErr := p.Paused(t.Context(), f.s); againErr != nil || again != paused || f.worker.read != read {
		t.Fatalf("the same paused disk again = %+v, %v, after reading %d more bytes", again, againErr, f.worker.read-read)
	}
	f.kept(t, paused, live)

	// The controller restarts with the paused point's manifest lost. The
	// pause asked again answers a point that restores, stored from the same
	// disk, and the older good point keeps its place.
	f.lose(t, paused.Manifest)
	p = f.reopen(t)
	f.after(time.Minute)
	repaired, err := p.Paused(t.Context(), f.s)
	if err != nil || repaired.Live || repaired.Wake != 2 || repaired.Disk != paused.Disk {
		t.Fatalf("a paused point over a lost manifest = %+v, %v", repaired, err)
	}
	f.restores(t, repaired, f.worker.data)
	f.kept(t, repaired, live)
	// Asked once more, the point that restores is answered as it is.
	f.after(time.Minute)
	read = f.worker.read
	if again, againErr := p.Paused(t.Context(), f.s); againErr != nil || again != repaired || f.worker.read != read {
		t.Fatalf("the repaired paused disk again = %+v, %v, after reading %d more bytes", again, againErr, f.worker.read-read)
	}
	f.kept(t, repaired, live)

	// After the resume the session's next live point is taken as before.
	f.after(10 * time.Minute)
	f.worker.data = "agent database, third"
	resumed, err := p.Live(t.Context(), f.s)
	if err != nil || !resumed.Live || resumed.Wake != 2 {
		t.Fatalf("a live point after the resume = %+v, %v", resumed, err)
	}
	f.kept(t, resumed, repaired)
}

func TestAStoppedDiskIsStoredOnce(t *testing.T) {
	f := newTrial(t)
	p := f.points(t)
	live, err := p.Live(t.Context(), f.s)
	if err != nil {
		t.Fatal(err)
	}
	f.after(30 * time.Second)
	f.worker.stopped, f.worker.clean = true, true
	if _, err = p.Live(t.Context(), f.s); err == nil {
		t.Fatal("a live point was taken of a stopped sandbox")
	}
	stopped, err := p.Stopped(t.Context(), f.s)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.Live || !stopped.Clean || stopped.Wake != 2 || !stopped.At.Equal(time.Unix(630, 0)) {
		t.Fatalf("the stopped point = %+v", stopped)
	}
	f.kept(t, stopped, live)
	for range 2 {
		f.after(time.Hour)
		if again, againErr := p.Stopped(t.Context(), f.s); againErr != nil || again != stopped {
			t.Fatalf("the same stopped disk again = %+v, %v", again, againErr)
		}
		f.kept(t, stopped, live)
	}

	// The disk's one block, which both kept points hold, is lost. The stop
	// asked again answers a point that restores, and every point kept after
	// it does.
	f.lose(t, stopped.Disk)
	f.after(time.Hour)
	repaired, err := p.Stopped(t.Context(), f.s)
	if err != nil || repaired.Live || !repaired.Clean || repaired.Disk != stopped.Disk {
		t.Fatalf("a stopped point over a lost block = %+v, %v", repaired, err)
	}
	f.kept(t, repaired, live)
	for _, point := range []artifact.Point{repaired, live} {
		f.restores(t, point, f.worker.data)
	}
	f.after(time.Hour)
	read := f.worker.read
	if again, againErr := p.Stopped(t.Context(), f.s); againErr != nil || again != repaired || f.worker.read != read {
		t.Fatalf("the repaired stopped disk again = %+v, %v, after reading %d more bytes", again, againErr, f.worker.read-read)
	}

	// A sandbox its worker keeps up for its checkout's work is not read
	// for a point: nothing here says that work is done.
	lingering := newTrial(t)
	lingering.worker.stopped, lingering.worker.lingers = true, true
	if _, err = lingering.points(t).Stopped(t.Context(), lingering.s); err == nil || lingering.worker.requests[0].Finish != 0 {
		t.Fatalf("a stopped point of a sandbox that is still up = %v, asked with %+v", err, lingering.worker.requests[0])
	}
	lingering.kept(t)

	// A guest that did not power off cleanly is stored as it is.
	g := newTrial(t)
	g.worker.stopped = true
	unclean, err := g.points(t).Stopped(t.Context(), g.s)
	if err != nil || unclean.Clean || unclean.Live {
		t.Fatalf("a stopped sandbox that is not clean = %+v, %v", unclean, err)
	}
}

// pausedOverLive is a trial with a live point of one disk kept under a
// pause's point of another.
func pausedOverLive(t *testing.T) (f *trial, p Points, paused, live artifact.Point) {
	t.Helper()
	f = newTrial(t)
	p = f.points(t)
	live, err := p.Live(t.Context(), f.s)
	if err != nil {
		t.Fatal(err)
	}
	f.after(time.Minute)
	f.worker.data = "agent database, second"
	if paused, err = p.Paused(t.Context(), f.s); err != nil {
		t.Fatal(err)
	}
	f.kept(t, paused, live)
	return f, p, paused, live
}

// A pause's point loses a block that only it holds. The pause asked again
// puts the block back under the point as it was kept, at its own time, so
// the older point of another disk keeps its place: with the block lost
// once more, the session restores from that older point.
func TestALostBlockIsPutBackUnderTheKeptPoint(t *testing.T) {
	f, _, paused, live := pausedOverLive(t)
	f.lose(t, paused.Disk)
	p := f.reopen(t)
	f.after(time.Minute)
	repaired, err := p.Paused(t.Context(), f.s)
	if err != nil || repaired != paused {
		t.Fatalf("a paused point over a lost block = %+v, %v, want %+v", repaired, err, paused)
	}
	f.kept(t, paused, live)
	f.restores(t, paused, f.worker.data)
	f.restores(t, live, "agent database, first")

	f.lose(t, paused.Disk)
	c, err := workerrecovery.New(f.s.Team, f.db, f.objects, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var restored []byte
	point, err := c.Restore(t.Context(), workerrecovery.Target{Source: f.s.Session, Worker: "second", Generation: 4}, noSaves{},
		func(_ context.Context, _ workerrecovery.Target, r workerrecovery.Restore) (readErr error) {
			restored, readErr = io.ReadAll(r.State)
			return readErr
		})
	if err != nil || point != live || string(restored) != "agent database, first" {
		t.Fatalf("the session restored from %+v as %q, %v, want the older point %+v", point, restored, err, live)
	}
}

// A kept point whose manifest is damaged where it lies cannot be put
// back. The pause is stored as a new point, and the damaged one gives up
// its place, not the older good point.
func TestADamagedPointIsStoredAnew(t *testing.T) {
	f, p, paused, live := pausedOverLive(t)
	files, err := filepath.Glob(filepath.Join(f.root, "*", hex.EncodeToString(paused.Manifest[:])+"*"))
	if err != nil || len(files) != 1 {
		t.Fatalf("the stored manifest: %v, %v", files, err)
	}
	if err = os.WriteFile(files[0], []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.after(time.Minute)
	anew, err := p.Paused(t.Context(), f.s)
	if err != nil || anew == paused || anew.Disk != paused.Disk || !anew.At.Equal(f.now) {
		t.Fatalf("a paused point over a damaged manifest = %+v, %v", anew, err)
	}
	f.kept(t, anew, live)
	f.restores(t, anew, f.worker.data)
	f.restores(t, live, "agent database, first")
}

func TestAnAnswerThatIsNotTheSessionsStoresNothing(t *testing.T) {
	refusal := errors.New("the worker refused")
	for _, tc := range []struct {
		name   string
		worker func(*fakeWorker)
		trial  func(*trial)
		points func(*Points)
	}{
		{"another worker's answer", func(w *fakeWorker) {
			w.change = func(e *fleetsession.Export) { e.Inventory.Worker = "second" }
		}, nil, nil},
		{"another kind of export", func(w *fakeWorker) {
			w.change = func(e *fleetsession.Export) { e.Kind = fleetsession.ExportFrozen }
		}, nil, nil},
		{"another name for the state directory", func(w *fakeWorker) { w.name0 = "var/lib/other" }, nil, nil},
		{"another target for the state directory", func(w *fakeWorker) { w.target = "/var/lib/other" }, nil, nil},
		{"a sandbox that never booted", func(w *fakeWorker) {
			w.change = func(e *fleetsession.Export) { e.Inventory.Booted = false }
		}, nil, nil},
		{"no stored wake", func(w *fakeWorker) { w.wake = 0 }, nil, nil},
		{"a stopped sandbox answered for a running one", func(w *fakeWorker) {
			w.change = func(e *fleetsession.Export) { e.Inventory.Stopped = true }
		}, nil, nil},
		{"a clean running sandbox", func(w *fakeWorker) {
			w.change = func(e *fleetsession.Export) { e.Clean = true }
		}, nil, nil},
		{"no instance", func(w *fakeWorker) {
			w.change = func(e *fleetsession.Export) { e.Instance = "" }
		}, nil, nil},
		{"no digest", func(w *fakeWorker) {
			w.change = func(e *fleetsession.Export) { e.Inventory.Disk = artifact.Digest{} }
		}, nil, nil},
		{"bytes of another digest", func(w *fakeWorker) {
			w.change = func(e *fleetsession.Export) { e.State = strings.NewReader(strings.Repeat("x", int(e.Size))) }
		}, nil, nil},
		{"a stream that ends early", func(w *fakeWorker) {
			w.change = func(e *fleetsession.Export) { e.State = strings.NewReader("agent") }
		}, nil, nil},
		{"a stream that goes on", func(w *fakeWorker) {
			w.change = func(e *fleetsession.Export) { e.State = strings.NewReader(w.data + "more") }
		}, nil, nil},
		{"a worker that refuses", func(w *fakeWorker) { w.refuse = refusal }, nil, nil},
		{"a worker of another name", nil, func(f *trial) { f.s.Worker = "second" }, nil},
		{"a session that cannot be held", nil, func(f *trial) { f.holdErr = errors.New("the session is moving") }, nil},
		{"another generation than the session's", nil, func(f *trial) { f.s.Generation = 4 }, nil},
		{"no configured directory", nil, nil, func(p *Points) { p.State = Mapping{} }},
		{"a configured name that is a path of the machine", nil, nil, func(p *Points) { p.State.Dir = "/var/lib/state" }},
		{"no clock", nil, nil, func(p *Points) { p.Now = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTrial(t)
			p := f.points(t)
			first, err := p.Live(t.Context(), f.s)
			if err != nil {
				t.Fatal(err)
			}
			f.after(time.Hour)
			f.log = nil
			f.worker.data = "agent database, later"
			if tc.worker != nil {
				tc.worker(f.worker)
			}
			if tc.trial != nil {
				tc.trial(f)
			}
			if tc.points != nil {
				tc.points(&p)
			}
			point, err := p.Live(t.Context(), f.s)
			if err == nil || point != (artifact.Point{}) {
				t.Fatalf("a point was answered: %+v, %v", point, err)
			}
			if tc.name == "a worker that refuses" && !errors.Is(err, refusal) {
				t.Fatalf("the worker's refusal came back as %v", err)
			}
			f.kept(t, first)
			if holds, releases := count(f.log, "hold"), count(f.log, "release"); holds != releases {
				t.Fatalf("the session was held %d times and released %d: %v", holds, releases, f.log)
			}
		})
	}
}

// A worker that answers one export twice has its second answer refused:
// the bytes of the first are the only ones stored.
func TestASecondAnswerToOneExportIsRefused(t *testing.T) {
	f := newTrial(t)
	f.worker.twice = true
	point, err := f.points(t).Live(t.Context(), f.s)
	if err == nil || point != (artifact.Point{}) {
		t.Fatalf("an export answered twice = %+v, %v", point, err)
	}
	if saves := count(f.log, "save"); saves != 1 {
		t.Fatalf("the controller stored %d answers", saves)
	}
}

func count(log []string, what string) (n int) {
	for _, entry := range log {
		if entry == what {
			n++
		}
	}
	return n
}

func TestParkedIsTheWorkersAnswerAsACaptureTakesIt(t *testing.T) {
	f := newTrial(t)
	p := f.points(t)
	state, checkout := "agent database", "flattened checkout"
	e := fleetsession.Export{
		Kind:      fleetsession.ExportParked,
		Inventory: workerInventory("first", true, 2, state, f.s.Run),
		Instance:  "instance-1", Clean: true, StateName: fixedState.Dir, StateTarget: fixedState.Target,
		Size: int64(len(state)), State: strings.NewReader(state),
		Checkout: strings.NewReader(checkout), CheckoutSize: int64(len(checkout)), CheckoutDigest: sha256.Sum256([]byte(checkout)),
	}
	at := time.Unix(900, 0).UTC()
	snapshot, images, err := p.Parked(f.s, e, at, true)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Inventory.Disk != e.Inventory.Disk || !slices.Equal(snapshot.Inventory.Checkouts, []domain.RunID{f.s.Run}) ||
		!snapshot.At.Equal(at) || !snapshot.Clean || !snapshot.Readable || !slices.Equal(snapshot.Dirs, []string{"var/lib/state"}) ||
		snapshot.Checkout != e.CheckoutDigest || snapshot.CheckoutSize != e.CheckoutSize || images.State != e.State || images.Checkout != e.Checkout {
		t.Fatalf("the snapshot = %+v", snapshot)
	}
	for name, change := range map[string]func(*fleetsession.Export){
		"an export with no checkout":    func(x *fleetsession.Export) { x.Kind, x.Checkout = fleetsession.ExportStopped, nil },
		"no checkout bytes":             func(x *fleetsession.Export) { x.Checkout = nil },
		"no checkout digest":            func(x *fleetsession.Export) { x.CheckoutDigest = artifact.Digest{} },
		"another name for the state":    func(x *fleetsession.Export) { x.StateName = "var/lib/other" },
		"another worker":                func(x *fleetsession.Export) { x.Inventory.Worker = "second" },
		"a sandbox that is not stopped": func(x *fleetsession.Export) { x.Inventory.Stopped = false },
	} {
		changed := e
		change(&changed)
		if _, _, err = p.Parked(f.s, changed, at, true); err == nil {
			t.Errorf("%s was taken for a capture", name)
		}
	}
}
