package workercapture

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

const (
	worker     = "worker-1"
	generation = 3
)

// input is one call's arguments, so a case changes its own copy.
type input struct {
	admitted Admitted
	snapshot Snapshot
	images   Images
}

// fixture is a controller's durable database and artifact folder holding
// one session on a worker, and what a stopped sandbox of it would send.
type fixture struct {
	dir             string
	db              *store.DB
	objects         *artifact.Folder
	run             domain.RunID
	admitted        Admitted
	snapshot        Snapshot
	state, checkout []byte
}

func newFixture(t *testing.T, open func(string) (*store.DB, error), machine string) *fixture {
	t.Helper()
	ctx := t.Context()
	f := &fixture{dir: t.TempDir()}
	f.reopen(t, open)
	t.Cleanup(func() { _ = f.db.Close() })

	ws := &domain.Workspace{Name: "workspace", BaseBranch: "main"}
	if err := f.db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	member := &domain.Member{
		DisplayName: "Member", PublicKey: string(bytes.TrimSpace(ssh.MarshalAuthorizedKey(sshPub))),
		Color: "#e6194b", Role: domain.RoleCollaborator,
	}
	if err = f.db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	r := &domain.Run{
		WorkspaceID: ws.ID, MemberID: member.ID, Task: "capture", Harness: "fake", Mode: domain.LaunchTUI,
		Status: domain.RunRunning, Machine: machine, VMGeneration: generation,
	}
	if err = f.db.CreateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	f.run = r.ID

	issued := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	doc, err := placementv1.SignStatement(key, placementv1.Statement{
		Version: placementv1.Version, Worker: worker, Team: "team-a", Epoch: 2, Under: placementv1.UnderOrder, Seq: 5,
		Session: string(r.ID), Kind: "session", Class: "standard", Generation: generation,
		Shape: placementv1.Shape{CPUMillis: 1000, MemoryBytes: 1 << 30}, EndBy: signed.At(issued.Add(time.Hour)),
		CreateID: "create0000000001", IssuedAt: signed.At(issued), CreateBy: signed.At(issued.Add(time.Minute)),
	})
	if err != nil {
		t.Fatal(err)
	}
	statement, err := placementv1.OpenStatement(doc, pub)
	if err != nil {
		t.Fatal(err)
	}
	ref := workercheck.Reference("a signed serve order")
	f.admitted = Admitted{
		Statement: statement, OrderRef: ref,
		Admission: workercheck.Admission{
			Under: workercheck.UnderOrder, GrantID: ref, Epoch: statement.Epoch, Seq: statement.Seq,
			CreateID: statement.CreateID, CreatedAt: signed.At(issued.Add(time.Second)),
		},
	}

	// The state disk ends in a short second block.
	f.state = bytes.Repeat([]byte("state disk of the session\n"), artifact.BlockSize/26+40)
	f.checkout = bytes.Repeat([]byte("flattened checkout\n"), 4096)
	f.snapshot = Snapshot{
		Inventory: workerrelease.Inventory{
			Worker: worker, Booted: true, Stopped: true, Wake: 7,
			Disk: sha256.Sum256(f.state), Checkouts: []domain.RunID{r.ID},
		},
		At: issued.Add(time.Hour / 2), Clean: true, Dirs: []string{"home", "databases"},
		Checkout: sha256.Sum256(f.checkout), CheckoutSize: int64(len(f.checkout)), Readable: true,
	}
	return f
}

// reopen closes the database, if open, and opens it and the folder again
// from the files in f.dir.
func (f *fixture) reopen(t *testing.T, open func(string) (*store.DB, error)) {
	t.Helper()
	if f.db != nil {
		if err := f.db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	if f.db, err = open(filepath.Join(f.dir, "server.db")); err != nil {
		t.Fatal(err)
	}
	if f.objects, err = artifact.OpenLocal(f.dir); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) input() input {
	return input{
		admitted: f.admitted, snapshot: f.snapshot,
		images: Images{State: bytes.NewReader(f.state), Checkout: bytes.NewReader(f.checkout)},
	}
}

func (f *fixture) capture(t *testing.T, in input) (workerrelease.Request, error) {
	t.Helper()
	return Capture(t.Context(), f.db, f.objects, in.admitted, in.snapshot, in.images)
}

// record is the journal entry a worker keeps for what f.admitted created.
func (f *fixture) record() workercheck.VMRecord {
	s := f.admitted.Statement
	return workercheck.VMRecord{
		Team: s.Team, Session: s.Session, Controller: s.Controller, Kind: s.Kind, Class: s.Class,
		Generation: s.Generation, Grant: s.CreateID, Admission: f.admitted.Admission,
	}
}

// stored is how many recovery points f's session has and whether it has
// a parked checkout.
func (f *fixture) stored(t *testing.T) (int, bool) {
	t.Helper()
	points, err := f.db.StatePoints(t.Context(), f.run)
	if err != nil {
		t.Fatal(err)
	}
	parked, err := f.db.HasParkedCheckouts(t.Context(), f.run)
	if err != nil {
		t.Fatal(err)
	}
	return len(points), parked
}

func refused(t *testing.T, what string, request workerrelease.Request, err error) {
	t.Helper()
	if err == nil || !reflect.DeepEqual(request, workerrelease.Request{}) {
		t.Errorf("%s: request %+v, error %v", what, request, err)
	}
}

func TestCaptureStoresAStoppedSandbox(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t, storetest.OpenDurable, worker)
	request, err := f.capture(t, f.input())
	if err != nil {
		t.Fatal(err)
	}
	s := f.admitted.Statement
	if request.Worker != worker || request.Team != s.Team || request.Controller != s.Controller ||
		request.CreateID != s.CreateID || request.Run != f.run || request.Generation != generation ||
		request.Admission != f.admitted.Admission {
		t.Fatalf("request %+v is not of the admitted create", request)
	}
	if err = workerrelease.Verify(f.record(), request, f.snapshot.Inventory); err != nil {
		t.Fatalf("the worker's check refuses the request: %v", err)
	}
	if len(request.Receipts) != 2 || request.Receipts[0].Kind != "state" || request.Receipts[1].Kind != "park" {
		t.Fatalf("receipts %+v", request.Receipts)
	}
	state, park := request.Receipts[0], request.Receipts[1]
	if park.Checkout != f.run || !park.At.Equal(f.snapshot.At) || !state.At.Equal(f.snapshot.At) {
		t.Fatalf("receipts %+v", request.Receipts)
	}

	f.reopen(t, storetest.OpenDurable)
	points, err := f.db.StatePoints(ctx, f.run)
	if err != nil || len(points) != 1 || points[0].Manifest != state.Manifest || points[0].Wake != 7 || points[0].Live {
		t.Fatalf("recovery points after reopening: %+v, %v", points, err)
	}
	restored := filepath.Join(t.TempDir(), "state")
	if err = f.objects.RestoreState(ctx, points[0], restored); err != nil {
		t.Fatal(err)
	}
	if disk, readErr := os.ReadFile(filepath.Join(restored, "disk.img")); readErr != nil || !bytes.Equal(disk, f.state) {
		t.Fatalf("restored state disk differs: %v", readErr)
	}
	raw, err := os.ReadFile(filepath.Join(restored, "dirs.json"))
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	if err = json.Unmarshal(raw, &dirs); err != nil || !slices.Equal(dirs, f.snapshot.Dirs) {
		t.Fatalf("restored directories %v, %v", dirs, err)
	}
	selected, err := f.db.SelectedParks(ctx, f.run)
	if err != nil || len(selected) != 1 || selected[f.run].Manifest != park.Manifest || !selected[f.run].Readable {
		t.Fatalf("selected checkouts after reopening: %+v, %v", selected, err)
	}
	export, err := f.objects.ExportPark(ctx, selected[f.run])
	if err != nil {
		t.Fatal(err)
	}
	image, err := io.ReadAll(export)
	if err = errors.Join(err, export.Close()); err != nil || !bytes.Equal(image, f.checkout) {
		t.Fatalf("exported checkout differs: %v", err)
	}

	again, err := f.capture(t, f.input())
	if err != nil || !reflect.DeepEqual(again, request) {
		t.Fatalf("retry after reopening: %+v, %v", again, err)
	}
	if n, parked := f.stored(t); n != 1 || !parked {
		t.Fatalf("after the retry: %d recovery points, parked %v", n, parked)
	}
}

func TestCaptureRefusesWhatIsNotTheAdmittedStoppedSandbox(t *testing.T) {
	f := newFixture(t, storetest.OpenDurable, worker)
	cases := map[string]func(*input){
		"a create under a lease": func(in *input) {
			in.admitted.Statement.Under, in.admitted.Admission.Under = placementv1.UnderLease, workercheck.UnderLease
		},
		"an admission under a lease": func(in *input) {
			in.admitted.Admission.Under = workercheck.UnderLease
			in.admitted.Admission.GrantID, in.admitted.Admission.LeaseID = "", in.admitted.OrderRef
		},
		"no order reference": func(in *input) { in.admitted.OrderRef, in.admitted.Admission.GrantID = "", "" },
		"another order":      func(in *input) { in.admitted.OrderRef = workercheck.Reference("another order") },
		"another create":     func(in *input) { in.admitted.Admission.CreateID = "create0000000002" },
		"another epoch":      func(in *input) { in.admitted.Admission.Epoch++ },
		"another seq":        func(in *input) { in.admitted.Admission.Seq++ },
		"no admission time":  func(in *input) { in.admitted.Admission.CreatedAt = signed.Time{} },
		"no create id": func(in *input) {
			in.admitted.Statement.CreateID, in.admitted.Admission.CreateID = "", ""
		},
		"another worker's inventory": func(in *input) { in.snapshot.Inventory.Worker = "worker-2" },
		"a statement for another worker": func(in *input) {
			in.admitted.Statement.Worker, in.snapshot.Inventory.Worker = "worker-2", "worker-2"
		},
		"another generation": func(in *input) { in.admitted.Statement.Generation++ },
		"an unknown session": func(in *input) {
			in.admitted.Statement.Session = "run-unknown"
			in.snapshot.Inventory.Checkouts = []domain.RunID{"run-unknown"}
		},
		"never booted":  func(in *input) { in.snapshot.Inventory.Booted = false },
		"not stopped":   func(in *input) { in.snapshot.Inventory.Stopped = false },
		"no wake":       func(in *input) { in.snapshot.Inventory.Wake = 0 },
		"no state disk": func(in *input) { in.snapshot.Inventory.Disk = artifact.Digest{} },
		"no checkout":   func(in *input) { in.snapshot.Inventory.Checkouts = nil },
		"another checkout": func(in *input) {
			in.snapshot.Inventory.Checkouts = []domain.RunID{f.run + "-r1"}
		},
		"a second checkout": func(in *input) {
			in.snapshot.Inventory.Checkouts = []domain.RunID{f.run, f.run + "-r1"}
		},
		"no capture time":      func(in *input) { in.snapshot.At = time.Time{} },
		"no state directories": func(in *input) { in.snapshot.Dirs = nil },
		"no checkout digest":   func(in *input) { in.snapshot.Checkout = artifact.Digest{} },
		"no checkout size":     func(in *input) { in.snapshot.CheckoutSize = 0 },
		"no state image":       func(in *input) { in.images.State = nil },
		"no checkout image":    func(in *input) { in.images.Checkout = nil },
	}
	for name, change := range cases {
		in := f.input()
		change(&in)
		request, err := f.capture(t, in)
		refused(t, name, request, err)
	}
	if points, parked := f.stored(t); points != 0 || parked {
		t.Fatalf("a refusal stored %d recovery points, parked %v", points, parked)
	}
	if _, err := f.capture(t, f.input()); err != nil {
		t.Fatalf("the unchanged input: %v", err)
	}
}

func TestCaptureRefusesASessionOnThisServer(t *testing.T) {
	f := newFixture(t, storetest.OpenDurable, "")
	request, err := f.capture(t, f.input())
	refused(t, "a session with no machine", request, err)
	if points, parked := f.stored(t); points != 0 || parked {
		t.Fatalf("stored %d recovery points, parked %v", points, parked)
	}
}

func TestCaptureRefusesBytesThatAreNotTheInventory(t *testing.T) {
	f := newFixture(t, storetest.OpenDurable, worker)
	changed := bytes.Clone(f.state)
	changed[len(changed)-1] ^= 1
	for name, state := range map[string][]byte{
		"a changed state disk": changed,
		"a short state disk":   f.state[:artifact.BlockSize],
		"a long state disk":    append(bytes.Clone(f.state), 0),
	} {
		in := f.input()
		in.images.State = bytes.NewReader(state)
		request, err := f.capture(t, in)
		refused(t, name, request, err)
	}
	// A recovery point of other bytes would be what the session reopens from.
	if points, parked := f.stored(t); points != 0 || parked {
		t.Fatalf("a refused state disk stored %d recovery points, parked %v", points, parked)
	}

	in := f.input()
	in.images.Checkout = bytes.NewReader(f.checkout[1:])
	request, err := f.capture(t, in)
	refused(t, "a changed checkout", request, err)
	if _, parked := f.stored(t); parked {
		t.Fatal("a refused checkout was parked")
	}

	request, err = f.capture(t, f.input())
	if err != nil {
		t.Fatalf("the right bytes after a refusal: %v", err)
	}
	if err = workerrelease.Verify(f.record(), request, f.snapshot.Inventory); err != nil {
		t.Fatal(err)
	}

	// The same capture time names one disk: a retry never replaces it.
	in = f.input()
	in.images.State = bytes.NewReader(changed)
	in.snapshot.Inventory.Disk = sha256.Sum256(changed)
	request, err = f.capture(t, in)
	refused(t, "another state disk at the same capture time", request, err)
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("another state disk at the same capture time: %v", err)
	}
}

func TestCaptureRefusesWithoutADurableCommit(t *testing.T) {
	f := newFixture(t, storetest.Open, worker)
	request, err := f.capture(t, f.input())
	refused(t, "a database that does not sync its commits", request, err)
	if points, parked := f.stored(t); points != 0 || parked {
		t.Fatalf("stored %d recovery points, parked %v", points, parked)
	}
}

func TestCaptureRefusesAReplacedSandbox(t *testing.T) {
	f := newFixture(t, storetest.OpenDurable, worker)
	if _, err := f.db.BumpVMGeneration(t.Context(), f.run, generation); err != nil {
		t.Fatal(err)
	}
	request, err := f.capture(t, f.input())
	refused(t, "a session whose sandbox was created anew", request, err)
	if points, parked := f.stored(t); points != 0 || parked {
		t.Fatalf("stored %d recovery points, parked %v", points, parked)
	}
}

// reads is a state image that arrives as these reads, then ends.
type reads []struct {
	data []byte
	err  error
}

func (r *reads) Read(p []byte) (int, error) {
	if len(*r) == 0 {
		return 0, io.EOF
	}
	next := &(*r)[0]
	n := copy(p, next.data)
	if next.data = next.data[n:]; len(next.data) > 0 {
		return n, nil
	}
	err := next.err
	*r = (*r)[1:]
	return n, err
}

func TestCaptureRefusesAStateImageThatStopsWithAnError(t *testing.T) {
	stopped := errors.New("the link closed")
	for name, c := range map[string]struct {
		state func(image []byte) *reads
		cause error
	}{
		"after a short read": {
			state: func(image []byte) *reads {
				return &reads{{data: image[:1024]}, {err: io.ErrUnexpectedEOF}}
			},
			cause: io.ErrUnexpectedEOF,
		},
		"with a read that fills a block": {
			state: func(image []byte) *reads {
				return &reads{{data: image[:artifact.BlockSize], err: stopped}, {data: image[artifact.BlockSize:]}}
			},
			cause: stopped,
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, storetest.OpenDurable, worker)
			in := f.input()
			in.images.State = c.state(f.state)
			request, err := f.capture(t, in)
			refused(t, name, request, err)
			if !errors.Is(err, c.cause) {
				t.Errorf("the error does not carry the read's own: %v", err)
			}
			if points, parked := f.stored(t); points != 0 || parked {
				t.Fatalf("stored %d recovery points, parked %v", points, parked)
			}
			if selected, selErr := f.db.SelectedParks(t.Context(), f.run); selErr != nil || len(selected) != 0 {
				t.Fatalf("selected checkouts: %+v, %v", selected, selErr)
			}

			request, err = f.capture(t, f.input())
			if err != nil {
				t.Fatalf("the whole image at the same capture time: %v", err)
			}
			if err = workerrelease.Verify(f.record(), request, f.snapshot.Inventory); err != nil {
				t.Fatal(err)
			}
			if points, parked := f.stored(t); points != 1 || !parked {
				t.Fatalf("after the whole image: %d recovery points, parked %v", points, parked)
			}
		})
	}
}
