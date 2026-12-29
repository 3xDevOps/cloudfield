package workerrecovery

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"github.com/cloudfield-ai/cloudfield/internal/workercapture"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

const (
	releasedState    = "state disk as the release stored it"
	releasedCheckout = "checkout as the release parked it"
	fallbackState    = "an older state disk"
	releaseWake      = 7
)

var releasedAt = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// releaseCase changes how a returning session's release went.
type releaseCase struct {
	// unreadable parks a checkout no guest could read.
	unreadable bool
	// lostAnswer keeps the operation with no confirmation.
	lostAnswer bool
	// record changes the release the session's record keeps, and
	// noRecord unplaces the session with none kept.
	record   func(*store.WorkerReturn)
	noRecord bool
	// stored runs after the release is stored and before the session
	// leaves its worker.
	stored func(t *testing.T, f *returning)
}

// returning is a controller whose session on workers was stored by a
// real capture, released by a kept operation, unplaced and reserved for
// its next generation.
type returning struct {
	*trial
	keptDir string
	kept    *workerrelease.Deliveries
	// sends counts the operations the worker was sent.
	sends int
	op    workerrelease.Operation
	// fallback is the older point and point the one the release stored.
	fallback, point artifact.Point
	dst             Released
}

func newReturning(t *testing.T, c releaseCase) *returning {
	t.Helper()
	ctx := t.Context()
	root := t.TempDir()
	db, err := storetest.OpenDurable(filepath.Join(root, "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	f := &returning{trial: &trial{db: db, root: root, scratch: t.TempDir()}, keptDir: t.TempDir()}
	t.Cleanup(func() { _ = f.db.Close() })
	ws := &domain.Workspace{Name: "workspace", BaseBranch: "main"}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	member := &domain.Member{DisplayName: "Member", TailnetLogin: "trial@example.invalid", Color: "#e6194b", Role: domain.RoleCollaborator}
	if err = db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	r := &domain.Run{WorkspaceID: ws.ID, MemberID: member.ID, Task: "trial", Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunQueued}
	if err = db.CreateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	f.src = Session{Team: "team-a", Worker: "worker-1", Run: r.ID, Generation: 1}
	if err = db.AssignRunToWorkers(ctx, r.ID, releasedAt); err != nil {
		t.Fatal(err)
	}
	f.reserve(t, 0)
	if err = db.PlaceRunOnWorker(ctx, r.ID, 1, f.src.Worker, releasedAt); err != nil {
		t.Fatal(err)
	}
	f.open(t)

	older := State{
		Capture: artifact.Capture{Run: r.ID, Generation: 1, Wake: releaseWake, At: releasedAt, Live: true},
		Dirs:    []string{"home", "databases"}, Data: strings.NewReader(fallbackState),
		Size: int64(len(fallbackState)), Disk: sha256.Sum256([]byte(fallbackState)),
	}
	f.fallback = f.save(t, older)

	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := placementv1.SignStatement(key, placementv1.Statement{
		Version: placementv1.Version, Worker: f.src.Worker, Team: f.src.Team, Epoch: 2, Under: placementv1.UnderOrder, Seq: 5,
		Session: string(r.ID), Kind: "session", Class: "standard", Generation: 1,
		Shape: placementv1.Shape{CPUMillis: 1000, MemoryBytes: 1 << 30}, EndBy: signed.At(releasedAt.Add(time.Hour)),
		CreateID: "create0000000001", IssuedAt: signed.At(releasedAt), CreateBy: signed.At(releasedAt.Add(time.Minute)),
	})
	if err != nil {
		t.Fatal(err)
	}
	statement, err := placementv1.OpenStatement(doc, pub)
	if err != nil {
		t.Fatal(err)
	}
	ref := workercheck.Reference("a signed serve order")
	admitted := workercapture.Admitted{
		Statement: statement, OrderRef: ref,
		Admission: workercheck.Admission{
			Under: workercheck.UnderOrder, GrantID: ref, Epoch: statement.Epoch, Seq: statement.Seq,
			CreateID: statement.CreateID, CreatedAt: signed.At(releasedAt.Add(time.Second)),
		},
	}
	inventory := workerrelease.Inventory{
		Worker: f.src.Worker, Booted: true, Stopped: true, Wake: releaseWake,
		Disk: sha256.Sum256([]byte(releasedState)), Checkouts: []domain.RunID{r.ID},
	}
	request, err := workercapture.Capture(ctx, f.db, f.objects, admitted, workercapture.Snapshot{
		Inventory: inventory, At: releasedAt.Add(time.Hour / 2), Clean: true, Dirs: []string{"home", "databases"},
		Checkout: sha256.Sum256([]byte(releasedCheckout)), CheckoutSize: int64(len(releasedCheckout)), Readable: !c.unreadable,
	}, workercapture.Images{State: strings.NewReader(releasedState), Checkout: strings.NewReader(releasedCheckout)})
	if err != nil {
		t.Fatal(err)
	}
	bound, err := workerrelease.InventoryDigest(inventory)
	if err != nil {
		t.Fatal(err)
	}
	f.op = workerrelease.Operation{ID: "release-1", Epoch: statement.Epoch, Wake: releaseWake, InventoryDigest: bound, Request: request}
	_, err = f.kept.Deliver(ctx, f.op, inventory, func(_ context.Context, op workerrelease.Operation) (workerrelease.Confirmation, error) {
		f.sends++
		if c.lostAnswer {
			return workerrelease.Confirmation{}, errors.New("the link closed")
		}
		digest, digestErr := workerrelease.OperationDigest(op)
		return workerrelease.Confirmation{ID: op.ID, OperationDigest: digest}, digestErr
	})
	if (err != nil) != c.lostAnswer {
		t.Fatalf("deliver: %v", err)
	}
	points, err := f.db.StatePoints(ctx, r.ID)
	if err != nil || len(points) != 2 || points[1] != f.fallback {
		t.Fatalf("points after the capture = %v, %v", points, err)
	}
	f.point = points[0]
	if c.stored != nil {
		c.stored(t, f)
	}

	if err = db.BeginWorkerRelease(ctx, r.ID, 1, releasedAt); err != nil {
		t.Fatal(err)
	}
	digest, err := workerrelease.OperationDigest(f.op)
	if err != nil {
		t.Fatal(err)
	}
	record := store.WorkerReturn{Generation: 1, Worker: f.src.Worker, Operation: f.op.ID, Digest: digest, Wake: releaseWake}
	if c.record != nil {
		c.record(&record)
	}
	if c.noRecord {
		err = db.UnplaceRun(ctx, r.ID, 1, "released", releasedAt)
	} else {
		err = db.UnplaceReleasedRun(ctx, r.ID, record, releasedAt)
	}
	if err != nil {
		t.Fatal(err)
	}
	f.reserve(t, 1)
	f.dst = Released{
		Source: f.src, Controller: statement.Controller, Create: statement.CreateID,
		Operation: f.op.ID, Wake: releaseWake, Worker: "worker-2", Generation: 2, Kept: f.kept,
	}
	return f
}

// open opens the artifact folder and the kept operations from their
// files, as a new process does.
func (f *returning) open(t *testing.T) {
	t.Helper()
	var err error
	if f.objects, err = artifact.Open(f.root, f.src.Team, [32]byte{1}); err != nil {
		t.Fatal(err)
	}
	if f.kept, err = workerrelease.OpenDeliveries(f.keptDir, workerrelease.LocalDisk); err != nil {
		t.Fatal(err)
	}
	f.dst.Kept = f.kept
}

func (f *returning) reserve(t *testing.T, from int64) {
	t.Helper()
	if got, err := f.db.ReserveWorkerGeneration(t.Context(), f.src.Run, from, releasedAt); err != nil || got != from+1 {
		t.Fatalf("reserve after %d = %d, %v", from, got, err)
	}
}

// refuse is a return that must not reach the installer.
func (f *returning) refuse(t *testing.T, dst Released) {
	t.Helper()
	_ = f.refusal(t, dst)
}

// refusal is the error of a return that must not reach the installer.
func (f *returning) refusal(t *testing.T, dst Released) error {
	t.Helper()
	p, err := f.controller(t).RestoreReleased(t.Context(), dst, func(context.Context, Target, Restore) error {
		t.Error("unexpected install")
		return nil
	})
	if err == nil || p != (artifact.Point{}) {
		t.Fatalf("return = %+v, %v", p, err)
	}
	f.clean(t)
	return err
}

// install is a return that hands over exactly what the release stored.
func (f *returning) install(t *testing.T, dst Released) {
	t.Helper()
	calls := 0
	p, err := f.controller(t).RestoreReleased(t.Context(), dst, func(_ context.Context, to Target, r Restore) error {
		calls++
		if to != (Target{Source: dst.Source, Worker: dst.Worker, Generation: dst.Generation}) {
			t.Fatalf("install on %+v", to)
		}
		if r.Point != f.point || !slices.Equal(r.Dirs, []string{"home", "databases"}) {
			t.Fatalf("install of %+v, %v", r.Point, r.Dirs)
		}
		if r.Park == nil || r.Park.Checkout != f.src.Run || r.Park.Capture != f.point.Capture || r.Park.Disk != sha256.Sum256([]byte(releasedCheckout)) {
			t.Fatalf("install of park %+v", r.Park)
		}
		var want artifact.Digest
		if dst.Blocks {
			want = artifact.BlocksDigest(int64(len(releasedCheckout)), []artifact.Digest{r.Park.Disk})
		}
		if r.CheckoutBlocks != want {
			t.Fatalf("checkout blocks = %x, want %x", r.CheckoutBlocks, want)
		}
		readDisk(t, r.State, releasedState)
		readDisk(t, r.Checkout, releasedCheckout)
		return nil
	})
	if err != nil || calls != 1 || p != f.point {
		t.Fatalf("return = %+v, %v (%d calls)", p, err, calls)
	}
	f.clean(t)
}

// saved fails unless the controller still keeps all the release stored,
// and has sent the worker nothing since.
func (f *returning) saved(t *testing.T) {
	t.Helper()
	f.checkPoints(t, f.point, f.fallback)
	parks, err := f.db.SelectedParks(t.Context(), f.src.Run)
	if err != nil || len(parks) != 1 || parks[f.src.Run].Capture != f.point.Capture {
		t.Fatalf("parks = %+v, %v", parks, err)
	}
	op, _, err := f.kept.Delivered(f.op.ID)
	if err != nil || !reflect.DeepEqual(op, f.op) || f.sends != 1 {
		t.Fatalf("kept operation = %+v, %v (%d sends)", op, err, f.sends)
	}
	for _, check := range []error{f.objects.CheckState(t.Context(), f.point), f.objects.CheckState(t.Context(), f.fallback)} {
		if check != nil {
			t.Fatal(check)
		}
	}
}

func TestReleasedSessionReturnsWithWhatItsReleaseStored(t *testing.T) {
	t.Run("checkout in blocks", func(t *testing.T) {
		f := newReturning(t, releaseCase{})
		f.dst.Blocks = true
		f.install(t, f.dst)
		f.saved(t)
	})
	for _, worker := range []string{"worker-2", "worker-1"} {
		t.Run(worker, func(t *testing.T) {
			f := newReturning(t, releaseCase{})
			f.dst.Worker = worker
			// A retry stages the same disks again.
			f.install(t, f.dst)
			f.install(t, f.dst)
			f.saved(t)

			// A new process finds the same records.
			if err := f.db.Close(); err != nil {
				t.Fatal(err)
			}
			var err error
			if f.db, err = storetest.OpenDurable(filepath.Join(f.root, "server.db")); err != nil {
				t.Fatal(err)
			}
			f.open(t)
			f.install(t, f.dst)
			f.saved(t)
		})
	}
}

func TestReleasedReturnIsOfOneSandboxAndOneRelease(t *testing.T) {
	f := newReturning(t, releaseCase{})
	for _, c := range []struct {
		name   string
		change func(*Released)
	}{
		{"another team", func(d *Released) { d.Source.Team = "team-b" }},
		{"another session", func(d *Released) { d.Source.Run = "other" }},
		{"no session", func(d *Released) { d.Source.Run = "" }},
		{"another source worker", func(d *Released) { d.Source.Worker = "worker-2" }},
		{"no source worker", func(d *Released) { d.Source.Worker = "" }},
		{"no source generation", func(d *Released) { d.Source.Generation = 0 }},
		{"the returning generation", func(d *Released) { d.Source.Generation = 2 }},
		{"another controller", func(d *Released) { d.Controller = "controller-b" }},
		{"no controller", func(d *Released) { d.Controller = "" }},
		{"another create", func(d *Released) { d.Create = "create0000000002" }},
		{"no create", func(d *Released) { d.Create = "" }},
		{"an operation never kept", func(d *Released) { d.Operation = "release-2" }},
		{"no operation", func(d *Released) { d.Operation = "" }},
		{"another wake", func(d *Released) { d.Wake++ }},
		{"no wake", func(d *Released) { d.Wake = 0 }},
		{"no destination", func(d *Released) { d.Worker = "" }},
		{"the released generation", func(d *Released) { d.Generation = 1 }},
		{"a generation not reserved", func(d *Released) { d.Generation = 3 }},
		{"no record of the operations", func(d *Released) { d.Kept = nil }},
	} {
		t.Run(c.name, func(t *testing.T) {
			dst := f.dst
			c.change(&dst)
			f.refuse(t, dst)
			f.saved(t)
		})
	}
	f.install(t, f.dst)
}

func TestReleasedReturnWaitsForTheWorkersConfirmation(t *testing.T) {
	f := newReturning(t, releaseCase{lostAnswer: true})
	for range 2 {
		if err := f.refusal(t, f.dst); !errors.Is(err, workerrelease.ErrUnconfirmed) {
			t.Fatalf("a release with no answer: %v", err)
		}
	}
	if f.sends != 1 {
		t.Fatalf("the return sent the worker %d operations", f.sends-1)
	}
	f.checkPoints(t, f.point, f.fallback)

	// A confirmation kept for another operation confirms nothing of this one.
	confirmed := newReturning(t, releaseCase{})
	b, err := os.ReadFile(only(t, confirmed.keptDir, ".confirmation"))
	if err == nil {
		err = os.WriteFile(strings.TrimSuffix(only(t, f.keptDir, ".operation"), ".operation")+".confirmation", b, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err = f.refusal(t, f.dst); !errors.Is(err, workerrelease.ErrUnconfirmed) {
		t.Fatalf("another operation's confirmation: %v", err)
	}
}

func TestReleasedReturnGoesOnTheSessionsRecordedRelease(t *testing.T) {
	for _, c := range []struct {
		name    string
		release releaseCase
		given   func(*Released)
	}{
		{"no release recorded", releaseCase{noRecord: true}, nil},
		{"another operation's digest", releaseCase{record: func(r *store.WorkerReturn) { r.Digest[0] ^= 1 }}, nil},
		{"another wake recorded", releaseCase{record: func(r *store.WorkerReturn) { r.Wake++ }}, nil},
		{"another wake recorded and given", releaseCase{record: func(r *store.WorkerReturn) { r.Wake++ }}, func(d *Released) { d.Wake++ }},
		{"another operation recorded", releaseCase{record: func(r *store.WorkerReturn) { r.Operation = "release-2" }}, nil},
		{"another operation recorded and given", releaseCase{record: func(r *store.WorkerReturn) { r.Operation = "release-2" }}, func(d *Released) { d.Operation = "release-2" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newReturning(t, c.release)
			if c.given != nil {
				c.given(&f.dst)
			}
			f.refuse(t, f.dst)
			f.saved(t)
		})
	}
}

// only is the one record of kind in dir.
func only(t *testing.T, dir, kind string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "*"+kind))
	if err != nil || len(matches) != 1 {
		t.Fatalf("records of kind %s: %v, %v", kind, matches, err)
	}
	return matches[0]
}

func TestReleasedReturnNeedsTheSessionPlacingWithNothingMadeSince(t *testing.T) {
	ctx := t.Context()
	t.Run("placed again", func(t *testing.T) {
		f := newReturning(t, releaseCase{})
		if err := f.db.PlaceRunOnWorker(ctx, f.src.Run, 2, "worker-2", releasedAt); err != nil {
			t.Fatal(err)
		}
		f.refuse(t, f.dst)
		// The sandbox made at 2 is the newest: its own release is the one
		// a later return goes on.
		if err := f.db.UnplaceRun(ctx, f.src.Run, 2, "released", releasedAt); err != nil {
			t.Fatal(err)
		}
		f.reserve(t, 2)
		dst := f.dst
		dst.Generation = 3
		f.refuse(t, dst)
		f.saved(t)
	})
	t.Run("a create that made nothing", func(t *testing.T) {
		f := newReturning(t, releaseCase{})
		if err := f.db.UnplaceRun(ctx, f.src.Run, 2, "not-made", releasedAt); err != nil {
			t.Fatal(err)
		}
		f.refuse(t, f.dst)
		f.reserve(t, 2)
		f.refuse(t, f.dst)
		dst := f.dst
		dst.Generation = 3
		f.install(t, dst)
		f.saved(t)
	})
	t.Run("a session of this server", func(t *testing.T) {
		f := newTrial(t)
		kept, err := workerrelease.OpenDeliveries(t.TempDir(), workerrelease.LocalDisk)
		if err != nil {
			t.Fatal(err)
		}
		dst := Released{Source: f.src, Controller: "controller-a", Create: "create0000000001", Operation: "release-1", Wake: releaseWake, Worker: "worker-2", Generation: 4, Kept: kept}
		p, err := f.controller(t).RestoreReleased(ctx, dst, func(context.Context, Target, Restore) error {
			t.Error("unexpected install")
			return nil
		})
		if err == nil || p != (artifact.Point{}) {
			t.Fatalf("return = %+v, %v", p, err)
		}
	})
}

func TestReleasedReturnNeverFallsBack(t *testing.T) {
	ctx := t.Context()
	for name, c := range map[string]struct {
		release releaseCase
		change  func(t *testing.T, f *returning)
	}{
		"a later point": {release: releaseCase{stored: func(t *testing.T, f *returning) {
			later := artifact.Capture{Run: f.src.Run, Generation: 1, Wake: releaseWake + 1, At: releasedAt.Add(time.Hour)}
			if _, err := f.db.CaptureState(ctx, f.objects, later, []string{"home", "databases"}, strings.NewReader("a later disk")); err != nil {
				t.Fatal(err)
			}
		}}},
		"an unreadable checkout": {release: releaseCase{unreadable: true}},
		"a damaged state manifest": {change: func(t *testing.T, f *returning) {
			f.damage(t, f.point.Manifest)
		}},
		"a damaged state block": {change: func(t *testing.T, f *returning) {
			f.damage(t, f.point.Disk)
		}},
		"a damaged checkout block": {change: func(t *testing.T, f *returning) {
			f.damage(t, sha256.Sum256([]byte(releasedCheckout)))
		}},
		"a discarded checkout": {change: func(t *testing.T, f *returning) {
			parks, err := f.db.SelectedParks(ctx, f.src.Run)
			if err == nil {
				err = f.db.ForgetPark(ctx, f.src.Run, f.src.Run, parks[f.src.Run].Manifest)
			}
			if err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newReturning(t, c.release)
			if c.change != nil {
				c.change(t, f)
			}
			for range 2 {
				f.refuse(t, f.dst)
			}
			if f.sends != 1 {
				t.Fatalf("%d sends", f.sends)
			}
		})
	}
}

func TestReleasedReturnHoldsOnAnInterruptedInstall(t *testing.T) {
	f := newReturning(t, releaseCase{})
	rejected := errors.New("install interrupted")
	for _, tc := range []string{"reject", "skip state", "short checkout", "cancel"} {
		t.Run(tc, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			p, err := f.controller(t).RestoreReleased(ctx, f.dst, func(_ context.Context, _ Target, r Restore) error {
				calls++
				if tc != "skip state" {
					readDisk(t, r.State, releasedState)
				}
				if tc == "short checkout" {
					_, err := io.CopyN(io.Discard, r.Checkout, 1)
					return err
				}
				readDisk(t, r.Checkout, releasedCheckout)
				switch tc {
				case "cancel":
					cancel()
				case "reject":
					return rejected
				}
				return nil
			})
			if calls != 1 || err == nil || p != (artifact.Point{}) || tc == "reject" && !errors.Is(err, rejected) || tc == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatalf("return = %+v, %v (%d calls)", p, err, calls)
			}
			f.clean(t)
			f.saved(t)
		})
	}
	f.install(t, f.dst)
}

func TestReleasedReturnReadsItsRecordsAgainAfterTheInstall(t *testing.T) {
	ctx := t.Context()
	for name, during := range map[string]func(t *testing.T, f *returning){
		"the create was answered": func(t *testing.T, f *returning) {
			if err := f.db.PlaceRunOnWorker(ctx, f.src.Run, 2, "worker-2", releasedAt); err != nil {
				t.Fatal(err)
			}
		},
		"the checkout was discarded": func(t *testing.T, f *returning) {
			parks, err := f.db.SelectedParks(ctx, f.src.Run)
			if err == nil {
				err = f.db.ForgetPark(ctx, f.src.Run, f.src.Run, parks[f.src.Run].Manifest)
			}
			if err != nil {
				t.Fatal(err)
			}
		},
		"the confirmation was lost": func(t *testing.T, f *returning) {
			if err := os.Remove(only(t, f.keptDir, ".confirmation")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newReturning(t, releaseCase{})
			calls := 0
			p, err := f.controller(t).RestoreReleased(ctx, f.dst, func(_ context.Context, _ Target, r Restore) error {
				calls++
				readDisk(t, r.State, releasedState)
				readDisk(t, r.Checkout, releasedCheckout)
				during(t, f)
				return nil
			})
			if calls != 1 || err == nil || p != (artifact.Point{}) {
				t.Fatalf("return = %+v, %v (%d calls)", p, err, calls)
			}
			f.clean(t)
			f.checkPoints(t, f.point, f.fallback)
		})
	}
}

// A released session is not a lost one: the replacement of a lost
// worker's session still refuses it, on any worker.
func TestALostWorkersRestoreRefusesAReleasedSession(t *testing.T) {
	f := newReturning(t, releaseCase{})
	for _, worker := range []string{"worker-2", "worker-1"} {
		p, err := f.controller(t).Restore(t.Context(), Target{Source: f.src, Worker: worker, Generation: 2}, saveOf{}, func(context.Context, Target, Restore) error {
			t.Error("unexpected install")
			return nil
		})
		if err == nil || p != (artifact.Point{}) {
			t.Fatalf("restore on %s = %+v, %v", worker, p, err)
		}
	}
	f.clean(t)
	f.saved(t)
}
