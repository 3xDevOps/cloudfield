package workerrecovery

import (
	"bytes"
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
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

type trial struct {
	db            *store.DB
	objects       *artifact.Folder
	root, scratch string
	src           Session
	dst           Target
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
	src := Session{Team: "team-a", Worker: r.Machine, Run: r.ID, Generation: r.VMGeneration}
	objects, err := artifact.Open(root, src.Team, [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	return &trial{db: db, objects: objects, root: root, scratch: t.TempDir(), src: src, dst: Target{Source: src, Worker: "second", Generation: 5}}
}

func (f *trial) controller(t *testing.T) *Controller {
	t.Helper()
	c, err := New(f.src.Team, f.db, f.objects, f.scratch)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (f *trial) state(minutes int, data string) State {
	return State{
		Capture: artifact.Capture{Run: f.src.Run, Generation: f.src.Generation, Wake: 2, At: time.Unix(int64(minutes)*60, 0).UTC(), Live: true},
		Dirs:    []string{"state/z", "state/a"}, Data: strings.NewReader(data), Size: int64(len(data)), Disk: sha256.Sum256([]byte(data)),
	}
}

func (f *trial) save(t *testing.T, s State) artifact.Point {
	t.Helper()
	p, err := f.controller(t).SaveState(t.Context(), f.src, s)
	if err != nil || p.Capture != s.Capture || p.Size != s.Size || p.Disk != s.Disk {
		t.Fatalf("save = %+v, %v", p, err)
	}
	return p
}

func (f *trial) checkPoints(t *testing.T, want ...artifact.Point) {
	t.Helper()
	points, err := f.db.StatePoints(t.Context(), f.src.Run)
	if err != nil || !slices.Equal(points, want) {
		t.Fatalf("points = %v, %v, want %v", points, err, want)
	}
}

func TestRetainTwoAndRetry(t *testing.T) {
	f := newTrial(t)
	f.save(t, f.state(1, "first"))
	live := f.save(t, f.state(11, "second"))
	for i := 0; i < 2; i++ {
		s := f.state(12, "mandatory")
		s.Capture.Live = false
		s.Capture.Clean = true
		p := f.save(t, s)
		f.checkPoints(t, p, live)
	}
}

type failedRead string

func (r failedRead) Read(p []byte) (int, error) { return copy(p, r), io.ErrUnexpectedEOF }

func TestRejectStateBeforeReplacingFallback(t *testing.T) {
	f := newTrial(t)
	older := f.save(t, f.state(1, "fallback"))
	current := f.save(t, f.state(11, "current"))
	c := f.controller(t)
	for _, tc := range []struct {
		name   string
		change func(*State)
	}{
		{"short", func(s *State) { s.Size++ }},
		{"long", func(s *State) { s.Size-- }},
		{"wrong digest", func(s *State) { s.Disk[0]++ }},
		{"late error", func(s *State) { s.Data = failedRead("next") }},
		{"block error", func(s *State) {
			data := strings.Repeat("x", artifact.BlockSize)
			*s = f.state(21, data)
			s.Data = failedRead(data)
		}},
		{"wrong run", func(s *State) { s.Capture.Run = "other" }},
		{"wrong generation", func(s *State) { s.Capture.Generation++ }},
		{"old wake", func(s *State) { s.Capture.Wake-- }},
		{"no wake", func(s *State) { s.Capture.Wake = 0 }},
		{"directory escape", func(s *State) { s.Dirs = []string{"../elsewhere"} }},
		{"duplicate directory", func(s *State) { s.Dirs = []string{"a", "a"} }},
		{"missing reader", func(s *State) { s.Data = nil }},
		{"conflict", func(s *State) { s.Capture.At = current.At }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := f.state(21, "next")
			tc.change(&s)
			if p, err := c.SaveState(t.Context(), f.src, s); err == nil || p != (artifact.Point{}) {
				t.Fatalf("accepted %+v, %v", p, err)
			}
			f.checkPoints(t, current, older)
		})
	}
}

func TestPlacement(t *testing.T) {
	f := newTrial(t)
	c := f.controller(t)
	f.save(t, f.state(1, "disk"))
	for _, change := range []func(*Session){
		func(s *Session) { s.Team = "team-b" },
		func(s *Session) { s.Run = "other" },
		func(s *Session) { s.Worker = "other" },
		func(s *Session) { s.Generation-- },
	} {
		src := f.src
		change(&src)
		s := f.state(11, "new")
		s.Capture.Run, s.Capture.Generation = src.Run, src.Generation
		if _, err := c.SaveState(t.Context(), src, s); err == nil || s.Data.(*strings.Reader).Len() != 3 {
			t.Fatalf("read from %+v", src)
		}
		dst := f.dst
		dst.Source = src
		f.reject(t, dst)
	}
	for _, dst := range []Target{
		{Source: f.src, Worker: f.src.Worker, Generation: 5},
		{Source: f.src, Worker: "second", Generation: f.src.Generation},
		{Source: f.src, Generation: 5},
	} {
		f.reject(t, dst)
	}
}

func (f *trial) reject(t *testing.T, dst Target) {
	t.Helper()
	if p, err := f.controller(t).Restore(t.Context(), dst, saveOf{}, func(context.Context, Target, Restore) error {
		t.Error("unexpected install")
		return nil
	}); err == nil || p != (artifact.Point{}) {
		t.Fatalf("restore = %+v, %v", p, err)
	}
}

func (f *trial) damage(t *testing.T, id artifact.Digest) {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(f.root, "*", hex.EncodeToString(id[:])+"*"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("find block: %v, %v", matches, err)
	}
	if err = os.WriteFile(matches[0], []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
}

func (f *trial) install(t *testing.T, want artifact.Point, data, checkout string) {
	t.Helper()
	calls := 0
	p, err := f.controller(t).Restore(t.Context(), f.dst, saveOf{}, func(_ context.Context, d Target, r Restore) error {
		calls++
		if d != f.dst || r.Point != want || !slices.Equal(r.Dirs, []string{"state/z", "state/a"}) {
			t.Fatalf("install %+v, %+v", d, r)
		}
		readDisk(t, r.State, data)
		if checkout == "" {
			if r.Park != nil || r.Checkout != nil {
				t.Fatal("unexpected park")
			}
		} else {
			if r.Park == nil || r.Park.Checkout != f.src.Run || r.Park.Disk != sha256.Sum256([]byte(checkout)) {
				t.Fatalf("wrong park: %+v", r.Park)
			}
			readDisk(t, r.Checkout, checkout)
		}
		return nil
	})
	if err != nil || calls != 1 || p != want {
		t.Fatalf("restore = %+v, %v (%d calls)", p, err, calls)
	}
	f.clean(t)
}

func readDisk(t *testing.T, r io.Reader, want string) {
	t.Helper()
	if _, ok := r.(*os.File); ok || r == nil {
		t.Fatalf("unexpected stream %T", r)
	}
	got, err := io.ReadAll(r)
	if err != nil || string(got) != want {
		t.Fatalf("read %q, %v", got, err)
	}
}

func (f *trial) clean(t *testing.T) {
	t.Helper()
	files, err := os.ReadDir(f.scratch)
	if err != nil || len(files) != 0 {
		t.Fatalf("scratch: %v, %v", files, err)
	}
}

func TestNewestGoodPoint(t *testing.T) {
	f := newTrial(t)
	f.reject(t, f.dst)
	older := f.save(t, f.state(1, "fallback"))
	current := f.save(t, f.state(11, "current"))
	f.install(t, current, "current", "")
	f.damage(t, current.Disk)
	f.install(t, older, "fallback", "")
	f.damage(t, older.Manifest)
	f.reject(t, f.dst)
	f.clean(t)
	f.checkPoints(t, current, older)
}

const checkoutImage = "flattened checkout"

func (f *trial) park(t *testing.T, cap artifact.Capture, readable bool) {
	t.Helper()
	ctx := t.Context()
	p := artifact.Park{
		Point:    artifact.Point{Capture: cap, Disk: sha256.Sum256([]byte(checkoutImage)), Size: int64(len(checkoutImage))},
		Checkout: f.src.Run, Reason: "stopped", Readable: readable,
	}
	receipt, err := f.db.ParkCheckout(ctx, f.objects, p, strings.NewReader(checkoutImage))
	if err != nil {
		t.Fatal(err)
	}
	if err = f.db.SelectParks(ctx, f.src.Run, cap.Generation, cap.Wake, []domain.RunID{f.src.Run}, []artifact.Receipt{receipt}); err != nil {
		t.Fatal(err)
	}
}

func TestStoppedCheckout(t *testing.T) {
	for _, tc := range []string{"readable", "unreadable", "stale"} {
		t.Run(tc, func(t *testing.T) {
			f := newTrial(t)
			older := f.save(t, f.state(1, "fallback"))
			s := f.state(2, "stopped")
			s.Capture.Live = false
			stopped := f.save(t, s)
			f.park(t, stopped.Capture, tc != "unreadable")
			switch tc {
			case "stale":
				next := f.state(21, "later")
				next.Capture.Wake++
				if _, err := f.db.CaptureState(t.Context(), f.objects, next.Capture, next.Dirs, next.Data); err != nil {
					t.Fatal(err)
				}
			case "readable":
				if head, err := f.controller(t).PrepareGit(t.Context(), f.dst, new(gitengine.Engine), new(guest.Git)); err == nil || head != "" || !strings.Contains(err.Error(), "parked checkout") {
					t.Fatalf("prepare on park: %q, %v", head, err)
				}
				apply := func(context.Context, domain.RunID, string, string) error { t.Fatal("replayed over a park"); return nil }
				if err := f.controller(t).RestoreGit(t.Context(), f.dst, new(gitengine.Engine), new(guest.Git), apply); err == nil || !strings.Contains(err.Error(), "parked checkout") {
					t.Fatalf("replay on a park: %v", err)
				}
				f.install(t, stopped, "stopped", checkoutImage)
				f.damage(t, stopped.Manifest)
				f.install(t, older, "fallback", checkoutImage)
				f.damage(t, sha256.Sum256([]byte(checkoutImage)))
			}
			f.reject(t, f.dst)
			f.clean(t)
		})
	}
}

// saveOf is the state disk a saved checkout goes with.
type saveOf artifact.Digest

func (d saveOf) SavedState(*domain.Run) (artifact.Digest, error) { return artifact.Digest(d), nil }

// A saved checkout is restored with the state disk it was saved with, not
// with a newer one, and with no other where that one is lost.
func TestASavedCheckoutGoesWithItsOwnStateDisk(t *testing.T) {
	f := newTrial(t)
	own := f.save(t, f.state(1, "own"))
	f.save(t, f.state(11, "newer"))
	restore := func() (installed string, err error) {
		_, err = f.controller(t).Restore(t.Context(), f.dst, saveOf(own.Manifest), func(_ context.Context, _ Target, r Restore) error {
			data, readErr := io.ReadAll(r.State)
			installed = string(data)
			return readErr
		})
		return installed, err
	}
	if got, err := restore(); err != nil || got != "own" {
		t.Fatalf("restored %q, %v; want its own", got, err)
	}
	f.damage(t, own.Manifest)
	if got, err := restore(); err == nil || got != "" {
		t.Fatalf("with its own damaged: restored %q, %v; want nothing", got, err)
	}
}

// A restored disk is passed over where it has holes, and is still read to
// its end.
func TestARestoredDiskIsSentWithoutItsHoles(t *testing.T) {
	f := newTrial(t)
	data := strings.Repeat("\x00", 3*artifact.BlockSize) + "end" + strings.Repeat("\x00", 2*artifact.BlockSize)
	f.save(t, f.state(1, data))
	var skipped int
	if _, err := f.controller(t).Restore(t.Context(), f.dst, saveOf{}, func(_ context.Context, _ Target, r Restore) error {
		var wire bytes.Buffer
		counted := &skips{Reader: r.State, n: &skipped}
		if err := linkwire.SendBlocks(&wire, counted, int64(len(data)), nil); err != nil {
			return err
		}
		got, err := io.ReadAll(linkwire.NewBlocks(&wire, int64(len(data)), nil, nil))
		if err == nil && string(got) != data {
			err = errors.New("it arrived as another disk")
		}
		_, drainErr := io.Copy(io.Discard, r.State)
		return errors.Join(err, drainErr)
	}); err != nil {
		t.Fatal(err)
	}
	if skipped == 0 {
		t.Fatal("no hole was passed over")
	}
}

// skips counts the holes a disk passes over.
type skips struct {
	io.Reader
	n *int
}

func (s *skips) SkipHole(n int64) bool {
	ok := s.Reader.(linkwire.HoleSkipper).SkipHole(n)
	if ok {
		*s.n++
	}
	return ok
}

func TestInterruptedInstall(t *testing.T) {
	f := newTrial(t)
	older := f.save(t, f.state(1, "fallback"))
	s := f.state(11, "latest")
	s.Capture.Live = false
	current := f.save(t, s)
	f.park(t, current.Capture, true)
	rejected := errors.New("install interrupted")
	for _, tc := range []string{"reject", "skip state", "short checkout", "cancel"} {
		t.Run(tc, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			p, err := f.controller(t).Restore(ctx, f.dst, saveOf{}, func(_ context.Context, _ Target, r Restore) error {
				calls++
				if r.Point != current {
					t.Fatal("fell back after starting install")
				}
				extent := r.State.(io.ReaderAt)
				tail := make([]byte, 3)
				if _, err := extent.ReadAt(tail, 3); !errors.Is(err, io.ErrUnexpectedEOF) {
					t.Fatal("extent before EOF", err)
				}
				if tc != "skip state" {
					readDisk(t, r.State, "latest")
					if _, err := extent.ReadAt(tail, 3); err != nil || string(tail) != "est" {
						t.Fatal("extent after EOF", err)
					}
				}
				if tc == "short checkout" {
					_, err := io.CopyN(io.Discard, r.Checkout, 1)
					return err
				}
				readDisk(t, r.Checkout, checkoutImage)
				switch tc {
				case "cancel":
					cancel()
				case "reject":
					return rejected
				}
				return nil
			})
			if calls != 1 || err == nil || p != (artifact.Point{}) || tc == "reject" && !errors.Is(err, rejected) || tc == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatalf("restore = %+v, %v (%d calls)", p, err, calls)
			}
			f.checkPoints(t, current, older)
			f.clean(t)
		})
	}
	f.install(t, current, "latest", checkoutImage)
}

func TestLiveIntervalAndReopen(t *testing.T) {
	f := newTrial(t)
	initial := f.save(t, f.state(1, "first"))
	if p, err := f.controller(t).SaveState(t.Context(), f.src, f.state(2, "too early")); !errors.Is(err, ErrTooSoon) || p != (artifact.Point{}) {
		t.Fatalf("early = %+v, %v", p, err)
	}
	data := strings.Repeat("\x00", artifact.BlockSize) + "end"
	p := f.save(t, f.state(3, data))
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	f.db, err = storetest.OpenDurable(filepath.Join(f.root, "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Close() })
	f.objects, err = artifact.Open(f.root, f.src.Team, [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	f.checkPoints(t, p, initial)
	f.install(t, p, data, "")
}

func TestCaptureRequiresDurableWriter(t *testing.T) {
	f := newTrial(t)
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	f.db, err = storetest.Open(filepath.Join(f.root, "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Close() })
	if p, err := f.controller(t).SaveState(t.Context(), f.src, f.state(1, "data")); err == nil || p != (artifact.Point{}) {
		t.Fatalf("accepted %+v, %v", p, err)
	}
	f.checkPoints(t)
}
