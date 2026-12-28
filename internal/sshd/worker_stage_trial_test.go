//go:build linux

package sshd_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hoststage"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/sharedhost"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
	"github.com/cloudfield-ai/cloudfield/internal/workerdisks"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
	fleetv1 "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// stageTrial is one worker linked to a controller's server, with the
// evidence that admits its connection. Typed synthetic evidence stands in
// for the signed view and its reader, as in the admission test.
type stageTrial struct {
	env       *sshd.AdmissionEnv
	host      domain.HostID
	links     *workeradmission.Links[stageConn]
	reader    *workeradmission.Reader
	scope     workeradmission.Scope
	row       workeradmission.Entry
	presented workeradmission.Presented
	end       *stageEnd
	provider  *stageProvider
	// data is the worker's data directory.
	data     string
	revision uint64
}

const (
	stageTeam   = teamkey.Key("taaaaaaaaaaaa")
	stageName   = "var/lib/state"
	stageTarget = "/var/lib/state"
	stageCreate = "create-5"
)

func newStageTrial(t *testing.T) *stageTrial {
	t.Helper()
	env := sshd.NewAdmissionEnv(t)
	dir := t.TempDir()
	joined, err := hostlink.Join(t.Context(), dir, env.Addr(), env.JoinCode(t), "", false)
	if err != nil || joined.HelloErr != nil {
		t.Fatalf("join = %v, hello %v", err, joined.HelloErr)
	}
	host, pinned := env.TurnOn(t)
	s := &stageTrial{env: env, host: host, data: t.TempDir()}
	staged, err := sharedhost.StageDir(s.data, stageTeam)
	if err != nil {
		t.Fatal(err)
	}
	packs := &hoststage.Stager{Dir: staged, MinFree: -1}
	s.provider = &stageProvider{
		Provider: workerdisks.New(s.data, nil, stageName, stageTarget), packs: packs,
		checkouts: map[string][]byte{}, bound: map[string]hostvm.Binding{},
	}
	t.Cleanup(func() { _ = s.provider.Close() })
	s.end = &stageEnd{
		team: stageTeam, disks: s.provider, packs: packs, scratch: t.TempDir(),
		vms: &stageVMs{vms: map[string]*stageVM{}}, guests: map[string]guestpb.GitClient{},
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- hostlink.Serve(ctx, dir, 0, hostlink.ServeOptions{Calls: s.end, Tunnel: s.end}) }()
	t.Cleanup(func() {
		cancel()
		if serveErr := <-served; serveErr != nil {
			t.Errorf("serve: %v", serveErr)
		}
	})

	identity := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	now := time.Now()
	s.scope = workeradmission.Scope{
		Operator: "op", Cell: "cell-1", Team: stageTeam.String(),
		ControllerKey: placementv1.ControllerName(ed25519Key(t, env.HostKey())), Epoch: 3,
	}
	s.row = workeradmission.Entry{Worker: "w1", Action: workeradmission.Assign, OrderEpoch: 3, OrderSeq: 1, OrderRef: strings.Repeat("ab", 32)}
	s.reader, err = workeradmission.New(workeradmission.Config{
		Scope: s.scope, Reader: "reader-1", Store: &memory{}, Rand: rand.Reader, RequestTimeout: time.Minute,
		Now: time.Now, Denied: func(string) bool { return false },
	})
	if err != nil {
		t.Fatal(err)
	}
	s.links, err = workeradmission.NewLinks[stageConn](workeradmission.LinksConfig{
		Reader:   s.reader,
		Identity: func(time.Time) []ed25519.PublicKey { return []ed25519.PublicKey{identity.Public().(ed25519.PublicKey)} },
		Controller: func(time.Time) (workeradmission.Scope, workeradmission.Validity, error) {
			return s.scope, workeradmission.Validity{NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour)}, nil
		},
		Held: func() bool { return false },
		Now:  time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(fleetv1.MachineCertificate{
		Version: fleetv1.Version, Operator: s.scope.Operator, CellID: s.scope.Cell, WorkerID: s.row.Worker,
		PublicKey: placementv1.ControllerName(ed25519Key(t, pinned)), Classes: []string{},
		IssuedAt: signed.At(now.Add(-time.Hour)), NotAfter: signed.At(now.Add(time.Hour)),
	})
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := signed.Seal(identity, signed.MachineCertificate, payload)
	if err != nil {
		t.Fatal(err)
	}
	s.presented = workeradmission.Presented{
		PeerKey: ed25519Key(t, pinned), MachineCertificate: certificate,
		OrderAction: s.row.Action, OrderRef: s.row.OrderRef, OrderEpoch: s.row.OrderEpoch, OrderSeq: s.row.OrderSeq,
	}
	return s
}

// view installs a current view of rows and has Links review its links.
func (s *stageTrial) view(t *testing.T, rows ...workeradmission.Entry) {
	t.Helper()
	s.revision++
	req, err := s.reader.Begin(fmt.Sprintf("channel-%d", s.revision))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	view := &workeradmission.View{
		Scope: s.scope, Head: workeradmission.Head{Revision: s.revision, Issuance: s.revision, Digest: [32]byte{byte(s.revision)}},
		IssuedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Hour), Complete: true, Workers: rows,
	}
	err = s.reader.Apply(workeradmission.Response{
		Channel: req.Channel, Peer: "reader-1", Nonce: req.Nonce, Scope: s.scope, Kind: workeradmission.Current, Head: view.Head, View: view,
	})
	s.links.Review()
	if err != nil {
		t.Fatal(err)
	}
}

// admit opens the link of the host's connection other than not, and
// returns that connection.
func (s *stageTrial) admit(t *testing.T, not *sshd.Greeted) *sshd.Greeted {
	t.Helper()
	on := greeted(t, s.env, s.host, not)
	if _, err := s.links.Open(s.presented, stageConn{on}, on.Abort); err != nil {
		t.Fatal(err)
	}
	return on
}

// withdrawn is the row of the trial's worker once its order is withdrawn
// with what it holds still covered.
func (s *stageTrial) withdrawn() workeradmission.Entry {
	return workeradmission.Entry{
		Worker: s.row.Worker, Action: workeradmission.Withdraw, OrderEpoch: s.row.OrderEpoch, OrderSeq: s.row.OrderSeq + 1,
		OrderRef: strings.Repeat("cd", 32), ResidentOnly: true,
	}
}

// stageChecks counts how often a step asked for the source's fence and
// the destination's reservation, and answers fail from the call numbered
// failFrom on.
type stageChecks struct {
	mu       sync.Mutex
	asked    int
	failFrom int
}

var errStageNotReserved = errors.New("the destination is not reserved for the session now")

func (c *stageChecks) check(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked++
	if c.failFrom != 0 && c.asked >= c.failFrom {
		return errStageNotReserved
	}
	return nil
}

func (c *stageChecks) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.asked
}

var stageDst = workerrecovery.Target{
	Source: workerrecovery.Session{Team: stageTeam.String(), Worker: "w0", Run: "run-1", Generation: 4},
	Worker: "w1", Generation: 5,
}

func (s *stageTrial) worker(checks *stageChecks) *stageWorker {
	pack := []byte("the pack of the session's base commit")
	sum := sha256.Sum256(pack)
	return &stageWorker{
		links: s.links, scope: s.scope, order: s.row, dst: stageDst, create: stageCreate,
		checkout: &hostpb.CheckoutStage{
			PackDigest: "sha256:" + hex.EncodeToString(sum[:]), Commit: strings.Repeat("c", 40),
			Branch: "work", BaseBranch: "main", Target: "/workspace", Uid: 1000, Gid: 1000,
		},
		dirs: []string{stageName}, pack: pack, check: checks.check,
	}
}

// stageRestore is a recovery's state image of data, as the controller
// read it from its own records.
func stageRestore(data []byte) workerrecovery.Restore {
	return workerrecovery.Restore{
		Point: artifact.Point{
			Capture:  artifact.Capture{Run: stageDst.Source.Run, Generation: stageDst.Source.Generation, Wake: 2, At: time.Unix(1_800_000_000, 0).UTC()},
			Manifest: artifact.Digest{1}, Size: int64(len(data)), Disk: sha256.Sum256(data),
		},
		Dirs: []string{stageName}, State: bytes.NewReader(data),
	}
}

// staged is the state disk the worker keeps for the replacement, and nil
// where it keeps none. Any other state disk under its data directory
// fails the test.
func (s *stageTrial) staged(t *testing.T) []byte {
	t.Helper()
	own := filepath.Join(s.data, "teams", stageTeam.String(), "disks", "state", string(stageDst.Source.Run), "5", "disk.img")
	var kept []byte
	err := filepath.WalkDir(s.data, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path)))) != "state" {
			return err
		}
		if path != own {
			t.Errorf("the worker keeps %s, which is not the replacement's state disk", path)
			return nil
		}
		kept, err = os.ReadFile(path)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return kept
}

// nothingHeld waits until the worker's end holds no received image of
// its own: it lets go of them as its stream ends.
func (s *stageTrial) nothingHeld(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		entries, err := os.ReadDir(s.end.scratch)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the worker's end still holds %d received images", len(entries))
		}
	}
}

// gated reads data and waits, before its second half, until released.
type gated struct {
	data    *bytes.Reader
	half    int64
	reached chan struct{}
	release chan struct{}
	once    sync.Once
}

func newGated(data []byte) *gated {
	return &gated{data: bytes.NewReader(data), half: int64(len(data) / 2), reached: make(chan struct{}), release: make(chan struct{})}
}

func (g *gated) Read(p []byte) (int, error) {
	if before := g.half - (g.data.Size() - int64(g.data.Len())); before > 0 {
		p = p[:min(int64(len(p)), before)]
	} else {
		g.once.Do(func() { close(g.reached) })
		<-g.release
	}
	return g.data.Read(p)
}

// A replacement's disks reach a destination that holds nothing of the
// team on the link admitted for its current assignment, and are kept
// only whole, under the name the session was made with, while the
// source's fence and the destination's reservation hold.
func TestStageOnAnAdmittedLinkToAnEmptyDestination(t *testing.T) {
	t.Parallel()
	s := newStageTrial(t)
	ctx := t.Context()
	state := bytes.Repeat([]byte("the session's state "), 4096)
	checks := &stageChecks{}
	w := s.worker(checks)

	// Linked and greeted, with no admitted link: no stream is opened.
	if err := w.Stage(ctx, stageDst, stageRestore(state)); !errors.Is(err, workeradmission.ErrNoLink) {
		t.Fatalf("a stage before any admission = %v", err)
	}
	s.view(t, s.row)
	s.admit(t, nil)

	// Another replacement than the link is bound to, and a state image
	// of other directories than the session's, are refused here.
	other := stageDst
	other.Generation++
	if err := w.Stage(ctx, other, stageRestore(state)); err == nil {
		t.Fatal("a stage of another generation went out on the link")
	}
	renamed := stageRestore(state)
	renamed.Dirs = []string{"home"}
	if err := w.Stage(ctx, stageDst, renamed); err == nil {
		t.Fatal("a state image of another directory went out")
	}
	absent := stageRestore(state)
	absent.Dirs = nil
	if err := w.Stage(ctx, stageDst, absent); err == nil {
		t.Fatal("a state image of no directory went out")
	}
	if streams, _ := s.end.seen(); streams != 0 {
		t.Fatalf("%d streams reached the worker before a stage that may go out", streams)
	}

	// A controller that made the session with another name than the
	// worker's own is refused by the worker, which keeps nothing.
	misnamed := s.worker(checks)
	misnamed.dirs = renamed.Dirs
	if err := misnamed.Stage(ctx, stageDst, renamed); err == nil {
		t.Fatal("the worker kept a state image under a name that is not its own")
	}
	// Bytes that are not the image's are refused before the commit.
	changed := stageRestore(state)
	changed.State = bytes.NewReader(bytes.Repeat([]byte("another session's st "), 4096))
	if err := w.Stage(ctx, stageDst, changed); err == nil {
		t.Fatal("the worker took bytes of another digest")
	}
	// A reservation lost while the bytes went leaves them unkept.
	lost := &stageChecks{failFrom: 2}
	if err := s.worker(lost).Stage(ctx, stageDst, stageRestore(state)); !errors.Is(err, errStageNotReserved) {
		t.Fatalf("a stage whose reservation ended = %v", err)
	}
	if kept := s.staged(t); kept != nil {
		t.Fatalf("the worker keeps %d bytes of a refused stage", len(kept))
	}
	s.nothingHeld(t)

	before := checks.count()
	if err := w.Stage(ctx, stageDst, stageRestore(state)); err != nil {
		t.Fatal(err)
	}
	if asked := checks.count() - before; asked != 2 {
		t.Fatalf("the fence and the reservation were asked %d times in one stage, want before it and before its commit", asked)
	}
	if kept := s.staged(t); !bytes.Equal(kept, state) {
		t.Fatalf("the worker keeps %d bytes of state, want the %d sent", len(kept), len(state))
	}
	// A second image never takes the place of the first.
	if err := w.Stage(ctx, stageDst, stageRestore([]byte("a later state"))); err == nil {
		t.Fatal("a second state image was kept")
	}
	if kept := s.staged(t); !bytes.Equal(kept, state) {
		t.Fatal("a refused second stage changed the staged state")
	}

	// With no parked checkout the base pack is staged for the team and
	// the checkout made from it.
	if err := w.Fresh(ctx, stageDst); err != nil {
		t.Fatal(err)
	}
	pack, err := os.ReadFile(s.end.packs.PackPath(w.checkout.GetCommit()))
	if err != nil || !bytes.Equal(pack, w.pack) {
		t.Fatalf("the staged pack: %d bytes, %v", len(pack), err)
	}
	if prepared := s.provider.preparedFor(); !slices.Equal(prepared, []string{stageCreate}) {
		t.Fatalf("checkouts were prepared for %q", prepared)
	}

	if err = w.Discard(ctx, stageDst); err != nil {
		t.Fatal(err)
	}
	if kept := s.staged(t); kept != nil {
		t.Fatalf("after the discard the worker keeps %d bytes of state", len(kept))
	}

	// A parked checkout goes with the state, whole, and a checkout that
	// is not the session's own does not go at all.
	checkout := bytes.Repeat([]byte("the parked checkout "), 4096)
	parked := stageRestore(state)
	parked.Park = &artifact.Park{Point: parked.Point, Checkout: "run-2", Readable: true}
	parked.Park.Size, parked.Park.Disk = int64(len(checkout)), sha256.Sum256(checkout)
	parked.Checkout = bytes.NewReader(checkout)
	if err = w.Stage(ctx, stageDst, parked); err == nil {
		t.Fatal("another session's parked checkout went out")
	}
	parked.Park.Checkout, parked.State, parked.Checkout = stageDst.Source.Run, bytes.NewReader(state), bytes.NewReader(checkout)
	if err = w.Stage(ctx, stageDst, parked); err != nil {
		t.Fatal(err)
	}
	if kept := s.staged(t); !bytes.Equal(kept, state) || !bytes.Equal(s.provider.checkout(), checkout) {
		t.Fatalf("the worker keeps %d bytes of state and %d of the checkout", len(kept), len(s.provider.checkout()))
	}
	if err = w.Discard(ctx, stageDst); err != nil {
		t.Fatal(err)
	}
	if kept := s.staged(t); kept != nil || s.provider.checkout() != nil {
		t.Fatal("the discard left a staged disk")
	}
	s.nothingHeld(t)
	if _, refused := s.end.seen(); len(refused) != 3 {
		t.Fatalf("the worker refused %d steps, want the misnamed, the changed and the second: %v", len(refused), refused)
	}
}

// A session whose checkout was parked is restored by its stage alone, also
// as the first step to reach a destination that holds nothing of the team:
// the pack of the checkout's base commit goes with the parked image, since
// the worker makes no checkout without it, and no checkout is made anew.
func TestStageAParkedCheckoutFirstOnAnEmptyDestination(t *testing.T) {
	t.Parallel()
	s := newStageTrial(t)
	ctx := t.Context()
	w := s.worker(&stageChecks{})
	s.view(t, s.row)
	s.admit(t, nil)
	staged := s.end.packs.PackPath(w.checkout.GetCommit())
	if _, err := os.Lstat(staged); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the destination's staged pack before any step: %v", err)
	}

	state := bytes.Repeat([]byte("the session's state "), 4096)
	checkout := bytes.Repeat([]byte("the parked checkout "), 4096)
	parked := stageRestore(state)
	parked.Park = &artifact.Park{Point: parked.Point, Checkout: stageDst.Source.Run, Readable: true}
	parked.Park.Size, parked.Park.Disk = int64(len(checkout)), sha256.Sum256(checkout)
	parked.Checkout = bytes.NewReader(checkout)
	if err := w.Stage(ctx, stageDst, parked); err != nil {
		_, refused := s.end.seen()
		t.Fatalf("a parked checkout staged first: %v, the worker refused %v", err, refused)
	}
	if kept := s.staged(t); !bytes.Equal(kept, state) || !bytes.Equal(s.provider.checkout(), checkout) {
		t.Fatalf("the worker keeps %d bytes of state and %d of the checkout", len(kept), len(s.provider.checkout()))
	}
	if pack, err := os.ReadFile(staged); err != nil || !bytes.Equal(pack, w.pack) {
		t.Fatalf("the staged pack: %d bytes, %v", len(pack), err)
	}
	held, err := s.provider.Held(stageTeam, string(stageDst.Source.Run), stageDst.Generation)
	if err != nil || held.Create != stageCreate {
		t.Fatalf("after the stage the session's disks are held as %+v, %v", held, err)
	}
	if prepared := s.provider.preparedFor(); len(prepared) != 0 {
		t.Fatalf("checkouts were made anew for %q", prepared)
	}
	s.end.vms.mu.Lock()
	made := len(s.end.vms.vms)
	s.end.vms.mu.Unlock()
	if made != 0 {
		t.Fatalf("%d VMs were made for a parked checkout, which takes no git work", made)
	}
	if _, refused := s.end.seen(); len(refused) != 0 {
		t.Fatalf("the worker refused %v", refused)
	}

	if err = w.Discard(ctx, stageDst); err != nil {
		t.Fatal(err)
	}
	if kept := s.staged(t); kept != nil || s.provider.checkout() != nil {
		t.Fatal("the discard left a staged disk")
	}
}

// A transfer ends with the connection it began on: what the worker took
// of it is kept nowhere, and the host's next connection carries a stage
// only once it is admitted itself.
func TestStageEndsWithTheConnectionItBeganOn(t *testing.T) {
	t.Parallel()
	s := newStageTrial(t)
	ctx := t.Context()
	state := bytes.Repeat([]byte("the session's state "), 4096)
	w := s.worker(&stageChecks{})
	s.view(t, s.row)
	first := s.admit(t, nil)

	cut := stageRestore(state)
	body := newGated(state)
	cut.State = body
	staged := make(chan error, 1)
	go func() { staged <- w.Stage(ctx, stageDst, cut) }()
	<-body.reached
	first.Abort()
	second := greeted(t, s.env, s.host, first)
	close(body.release)
	if err := <-staged; err == nil {
		t.Fatal("a stage went on after its connection ended")
	}
	s.nothingHeld(t)
	if kept := s.staged(t); kept != nil {
		t.Fatalf("the worker keeps %d bytes of a transfer that was cut", len(kept))
	}

	// The link admitted on the earlier connection carries nothing to the
	// host's new one, a discard included.
	if err := w.Stage(ctx, stageDst, stageRestore(state)); !errors.Is(err, sshd.ErrHostNotLinked) {
		t.Fatalf("a stage on the link of an earlier connection = %v", err)
	}
	if err := w.Discard(ctx, stageDst); !errors.Is(err, sshd.ErrHostNotLinked) {
		t.Fatalf("a discard on the link of an earlier connection = %v", err)
	}
	if on := s.admit(t, first); !on.Same(second) {
		t.Fatal("the host linked a third time")
	}
	if err := w.Stage(ctx, stageDst, stageRestore(state)); err != nil {
		t.Fatal(err)
	}
	if kept := s.staged(t); !bytes.Equal(kept, state) {
		t.Fatalf("after the stage on the new connection the worker keeps %d bytes", len(kept))
	}
}

// A destination whose order is withdrawn while a stage is under way keeps
// none of it, and what was staged before a withdrawal stays as it is
// until a discard passes the same checks again.
func TestStageStopsAtAWithdrawal(t *testing.T) {
	t.Parallel()
	s := newStageTrial(t)
	ctx := t.Context()
	state := bytes.Repeat([]byte("the session's state "), 4096)
	w := s.worker(&stageChecks{})
	s.view(t, s.row)
	on := s.admit(t, nil)

	during := stageRestore(state)
	body := newGated(state)
	during.State = body
	staged := make(chan error, 1)
	go func() { staged <- w.Stage(ctx, stageDst, during) }()
	<-body.reached
	s.view(t, s.withdrawn())
	close(body.release)
	if err := <-staged; !errors.Is(err, workeradmission.ErrOrderMismatch) {
		t.Fatalf("a stage whose order was withdrawn under way = %v", err)
	}
	s.nothingHeld(t)
	if kept := s.staged(t); kept != nil {
		t.Fatalf("the worker keeps %d bytes staged under a withdrawn order", len(kept))
	}
	if !on.Current() {
		t.Fatal("the withdrawal ended the connection, which what the worker holds still needs")
	}
	if err := w.Stage(ctx, stageDst, stageRestore(state)); !errors.Is(err, workeradmission.ErrOrderMismatch) {
		t.Fatalf("a stage under a withdrawn order = %v", err)
	}

	s.view(t, s.row)
	if err := w.Stage(ctx, stageDst, stageRestore(state)); err != nil {
		t.Fatal(err)
	}
	s.view(t, s.withdrawn())
	if err := w.Discard(ctx, stageDst); !errors.Is(err, workeradmission.ErrOrderMismatch) {
		t.Fatalf("a discard under a withdrawn order = %v", err)
	}
	if kept := s.staged(t); !bytes.Equal(kept, state) {
		t.Fatalf("a refused discard left %d bytes of the staged state", len(kept))
	}
	s.view(t, s.row)
	if err := w.Discard(ctx, stageDst); err != nil {
		t.Fatal(err)
	}
	if kept := s.staged(t); kept != nil {
		t.Fatalf("after the discard the worker keeps %d bytes of state", len(kept))
	}
}
