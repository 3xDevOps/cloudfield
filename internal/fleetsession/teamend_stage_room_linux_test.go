//go:build linux

package fleetsession_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/teamend"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/workerdisks"
)

// room stands in for the machine's disk ledger: it keeps what each stage
// stream booked, and how much of that is not released. A room with free
// bytes refuses a booking that, with what is held, is over them.
type room struct {
	mu     sync.Mutex
	refuse error
	free   uint64
	asked  []uint64
	held   uint64
}

func (r *room) book(n uint64, _ string) (func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked = append(r.asked, n)
	if r.refuse != nil {
		return nil, r.refuse
	}
	if r.free != 0 && r.held+n > r.free {
		return nil, &disk.Shortage{Filesystem: "data", What: "the stage", Need: n, Free: r.free, Booked: r.held}
	}
	r.held += n
	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.held -= n
		})
	}, nil
}

func (r *room) refusing(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refuse = err
}

func (r *room) holds(free uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.free = free
}

func (r *room) booked() (asked []uint64, held uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.asked), r.held
}

// released waits for the machine to end its streams: a booking is
// released once its stream's end is served, after the last answer.
func (r *room) released(t *testing.T) {
	t.Helper()
	for range 500 {
		if _, held := r.booked(); held == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, held := r.booked()
	t.Fatalf("%d bytes stayed booked after their streams ended", held)
}

// answered is the machine's next line on ch. A machine that waits for an
// image's bytes answers none, which fails the test.
func answered(t *testing.T, ch ssh.Channel) string {
	t.Helper()
	type line struct {
		text string
		err  error
	}
	got := make(chan line, 1)
	go func() {
		text, err := linkwire.ReadLine(ch)
		got <- line{text, err}
	}()
	select {
	case l := <-got:
		if l.err != nil {
			t.Fatalf("the machine's answer was lost: %v", l.err)
		}
		return l.text
	case <-time.After(5 * time.Second):
		t.Fatal("the machine answered nothing before the stream's bytes")
		return ""
	}
}

// A stage stream is refused on its header alone, before a byte of an
// image is read, booked or written: where an image is longer than the
// disk it is of may be, where the session has a create on the machine,
// where the machine takes no new VM for the team, and where the machine
// has no room for what the stream names.
func TestAStageStreamIsRefusedBeforeItsBytes(t *testing.T) {
	e := newTeamEnd(t, nil)
	if err := e.b.Limit(); err != nil {
		t.Fatal(err)
	}
	e.b.Sessions().LocalReady(true)
	pack := []byte("the pack of the session's base commit\n")
	image := func(size int64) *linkwire.Image { return linkwire.ImageOf(size, sha256.Sum256(pack)) }
	sized := image(int64(len(pack)))
	fresh := linkwire.Header{Op: linkwire.OpFresh, Run: stagedRun, Generation: 1, Create: "create-a", Pack: sized}
	held := fresh
	held.Run, held.Generation = fleetsession.ReleaseRun, 3
	refused := func(name string, h linkwire.Header, books ...uint64) {
		t.Run(name, func(t *testing.T) {
			before, _ := e.room.booked()
			ch := e.open(t, linkwire.StageStream)
			if err := linkwire.WriteHeader(ch, h); err != nil {
				t.Fatal(err)
			}
			if got := answered(t, ch); got != linkwire.Refused {
				t.Fatalf("the header was answered %q", got)
			}
			if after, _ := e.room.booked(); !slices.Equal(after[len(before):], books) {
				t.Errorf("the stream asked for room for %d, want %d", after[len(before):], books)
			}
		})
	}

	refused("a state disk longer than a state disk", linkwire.Header{
		Op: linkwire.OpStage, Run: stagedRun, Generation: 1, Create: "create-a", State: image(linkwire.ExportMaxState + 1),
	})
	refused("a parked checkout longer than a checkout disk", linkwire.Header{
		Op: linkwire.OpStage, Run: stagedRun, Generation: 1, Create: "create-a",
		State: sized, Park: image(linkwire.ExportMaxCheckout + 1), Pack: sized,
	})
	refused("a pack longer than a checkout disk", linkwire.Header{
		Op: linkwire.OpFresh, Run: stagedRun, Generation: 1, Create: "create-a", Pack: image(linkwire.ExportMaxCheckout + 1),
	})
	refused("a session the machine has a VM of", held)
	e.b.Sessions().LocalReady(false)
	refused("a machine that takes no new VM", fresh)
	e.b.Sessions().LocalReady(true)
	e.room.refusing(errors.New("the filesystem has no room"))
	refused("a machine with no room", fresh, uint64(len(pack)))
	e.room.refusing(nil)

	if made := e.disks.made(); len(made) != 0 || e.disks.staged() != 0 {
		t.Errorf("the refused streams made %+v and staged %d state disks", made, e.disks.staged())
	}
	if left, err := os.ReadDir(e.scratch); err != nil || len(left) != 0 {
		t.Errorf("the refused streams left %d files: %v", len(left), err)
	}
	if received, kept := e.fresh(t, "create-a", pack); received != linkwire.Taken || kept != linkwire.Taken {
		t.Fatalf("the same step with room was answered %q then %q", received, kept)
	}
}

// The machine books room for all the bytes a stage stream writes before it
// reads one: a pack once, and a disk image twice, since the image is held
// as it was received while the machine's disks keep their own copy of it.
// It holds the room until the stream ends, however it ends: kept, left
// before its commit, or refused for bytes that are not the ones named. A step kept before and asked again books its bytes again and is
// answered as kept, and has its bytes read only while the machine would
// take the step anew.
func TestAStageStreamBooksItsBytesUntilItEnds(t *testing.T) {
	e := newTeamEnd(t, nil)
	if err := e.b.Limit(); err != nil {
		t.Fatal(err)
	}
	e.b.Sessions().LocalReady(true)
	e.b.Residents().BindStages(filepath.Join(e.b.Dir(), "staged"), func(context.Context, hostvm.Binding) error { return nil })
	pack, disk := []byte("the pack of the session's base commit\n"), []byte("the session's state disk\n")
	booked := func(what string, want ...uint64) {
		t.Helper()
		e.room.released(t)
		if asked, _ := e.room.booked(); !slices.Equal(asked, want) {
			t.Fatalf("after %s the machine had booked %d, want %d", what, asked, want)
		}
		if left, err := os.ReadDir(e.scratch); err != nil || len(left) != 0 {
			t.Fatalf("after %s the machine held %d received files: %v", what, len(left), err)
		}
	}

	if received, kept := e.fresh(t, "create-a", pack); received != linkwire.Taken || kept != linkwire.Taken {
		t.Fatalf("a fresh checkout was answered %q then %q", received, kept)
	}
	booked("a kept pack", uint64(len(pack)))
	if received, kept := e.fresh(t, "create-a", pack); received != linkwire.Taken || kept != linkwire.Taken || len(e.disks.made()) != 1 {
		t.Fatalf("the same checkout, its answer lost, was answered %q then %q, with %d made", received, kept, len(e.disks.made()))
	}
	booked("the same pack asked again", uint64(len(pack)), uint64(len(pack)))
	e.b.Sessions().LocalReady(false)
	again := e.open(t, linkwire.StageStream)
	if err := linkwire.WriteHeader(again, freshHeader(t, "create-a", pack)); err != nil {
		t.Fatal(err)
	}
	if got := answered(t, again); got != linkwire.Refused {
		t.Fatalf("a kept checkout asked again on a machine that takes no new VM was answered %q before its bytes", got)
	}
	e.b.Sessions().LocalReady(true)
	booked("a kept pack refused its bytes", uint64(len(pack)), uint64(len(pack)))
	if received, kept := e.state(t, "create-a", disk); received != linkwire.Taken || kept != linkwire.Taken {
		t.Fatalf("a state disk was answered %q then %q", received, kept)
	}
	booked("a kept state disk", uint64(len(pack)), uint64(len(pack)), 2*uint64(len(disk)))

	left := e.open(t, linkwire.StageStream)
	other := []byte("another state disk\n")
	h := linkwire.Header{
		Op: linkwire.OpStage, Run: stagedRun, Generation: 1, Create: "create-b",
		State: linkwire.ImageOf(int64(len(other)), sha256.Sum256(other)),
	}
	if err := linkwire.WriteHeader(left, h); err != nil {
		t.Fatal(err)
	}
	if _, err := left.Write(other); err != nil {
		t.Fatal(err)
	}
	if got := answered(t, left); got != linkwire.Taken {
		t.Fatalf("a state disk's bytes were answered %q", got)
	}
	if _, held := e.room.booked(); held != 2*uint64(len(other)) {
		t.Fatalf("%d bytes are booked while the stream waits for its commit, want %d", held, 2*len(other))
	}
	if err := left.Close(); err != nil {
		t.Fatal(err)
	}
	booked("a stream left before its commit", uint64(len(pack)), uint64(len(pack)), 2*uint64(len(disk)), 2*uint64(len(other)))

	wrong := e.open(t, linkwire.StageStream)
	h.State = linkwire.ImageOf(int64(len(other)), sha256.Sum256(disk))
	if err := linkwire.WriteHeader(wrong, h); err != nil {
		t.Fatal(err)
	}
	if _, err := wrong.Write(other); err != nil {
		t.Fatal(err)
	}
	if got := answered(t, wrong); got != linkwire.Refused {
		t.Fatalf("bytes that are not of their digest were answered %q", got)
	}
	booked("bytes that are not of their digest", uint64(len(pack)), uint64(len(pack)), 2*uint64(len(disk)), 2*uint64(len(other)), 2*uint64(len(other)))
	if e.disks.staged() != 1 {
		t.Errorf("%d state disks were staged, want the one that was kept", e.disks.staged())
	}
}

// A machine whose stage end books no room refuses a stream that brings
// bytes on its header, and makes nothing.
func TestAStageStreamIsRefusedWhereTheMachineBooksNoRoom(t *testing.T) {
	e := newTeamEndWith(t, nil, func(s *teamend.Stage) { s.Room = nil })
	if err := e.b.Limit(); err != nil {
		t.Fatal(err)
	}
	e.b.Sessions().LocalReady(true)
	ch := e.open(t, linkwire.StageStream)
	if err := linkwire.WriteHeader(ch, freshHeader(t, "create-a", []byte("the pack\n"))); err != nil {
		t.Fatal(err)
	}
	if got := answered(t, ch); got != linkwire.Refused {
		t.Fatalf("the header was answered %q", got)
	}
	if made := e.disks.made(); len(made) != 0 {
		t.Errorf("the refused stream made %+v", made)
	}
}

// A machine with room for one copy of a state disk refuses it on its
// header: the disk is on the filesystem twice while it is kept. With room
// for both it is kept, and the room is released either way.
func TestAStateDiskIsRefusedWhereOnlyOneCopyFits(t *testing.T) {
	e := newTeamEnd(t, nil)
	if err := e.b.Limit(); err != nil {
		t.Fatal(err)
	}
	e.b.Sessions().LocalReady(true)
	disk := []byte("the session's state disk\n")
	size := uint64(len(disk))
	h := linkwire.Header{
		Op: linkwire.OpStage, Run: stagedRun, Generation: 1, Create: "create-a",
		State: linkwire.ImageOf(int64(len(disk)), sha256.Sum256(disk)),
	}

	e.room.holds(2*size - 1)
	ch := e.open(t, linkwire.StageStream)
	if err := linkwire.WriteHeader(ch, h); err != nil {
		t.Fatal(err)
	}
	if got := answered(t, ch); got != linkwire.Refused {
		t.Fatalf("a state disk with room for one copy was answered %q", got)
	}
	if asked, held := e.room.booked(); !slices.Equal(asked, []uint64{2 * size}) || held != 0 || e.disks.staged() != 0 {
		t.Fatalf("the refused disk asked for %d, left %d booked and staged %d", asked, held, e.disks.staged())
	}

	e.room.holds(2 * size)
	if received, kept := e.state(t, "create-a", disk); received != linkwire.Taken || kept != linkwire.Taken || e.disks.staged() != 1 {
		t.Fatalf("a state disk with room for both copies was answered %q then %q, with %d staged", received, kept, e.disks.staged())
	}
	e.room.released(t)
	if asked, _ := e.room.booked(); !slices.Equal(asked, []uint64{2 * size, 2 * size}) {
		t.Fatalf("the machine booked %d", asked)
	}
}

// A checkout that comes in blocks books room for what it holds and not for
// its length, a step at a time: what is on the disk already is booked for
// the copy alone. Where that runs short the machine says so, with nothing
// kept and all of its room given back. One that is not of its blocks is
// refused, and a whole one is given away as the file it was received in.
func TestACheckoutInBlocksBooksWhatItHolds(t *testing.T) {
	const step = 256 << 20
	const holds, size = step + artifact.BlockSize, 128 << 30
	full := bytes.Repeat([]byte{1}, artifact.BlockSize)
	disk := filepath.Join(t.TempDir(), "disk")
	f, err := os.Create(disk)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	for at := int64(0); at < holds; at += artifact.BlockSize {
		if _, err = f.WriteAt(full, 2*at); err != nil {
			t.Fatal(err)
		}
	}
	if err = f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	blocks, err := artifact.FileBlocks(t.Context(), f)
	if err != nil {
		t.Fatal(err)
	}
	e := newTeamEndWith(t, nil, func(s *teamend.Stage) { s.Blocks = true })
	if err = e.b.Limit(); err != nil {
		t.Fatal(err)
	}
	e.b.Sessions().LocalReady(true)
	e.b.Residents().BindStages(filepath.Join(e.b.Dir(), "staged"), func(context.Context, hostvm.Binding) error { return nil })
	pack, state := []byte("the pack of the session's base commit\n"), []byte("the session's state disk\n")
	h := freshHeader(t, "create-a", pack)
	h.Op, h.Dirs, h.Blocks = linkwire.OpStage, []string{"var/lib/state"}, artifact.BlockSize
	h.State = linkwire.ImageOf(int64(len(state)), sha256.Sum256(state))
	send := func(named artifact.Digest) (ssh.Channel, string) {
		t.Helper()
		h.Park = linkwire.ImageOf(size, named)
		ch := e.open(t, linkwire.StageStream)
		if writeErr := linkwire.WriteHeader(ch, h); writeErr != nil {
			t.Fatal(writeErr)
		}
		// A machine out of room reads no further.
		_ = linkwire.SendBlocks(ch, bytes.NewReader(state), int64(len(state)), nil)
		_ = linkwire.SendBlocks(ch, io.NewSectionReader(f, 0, size), size, nil)
		_, _ = ch.Write(pack)
		line, readErr := linkwire.ReadLine(ch)
		if readErr != nil {
			t.Fatal(readErr)
		}
		return ch, line
	}
	nothing := func(what string) {
		t.Helper()
		e.room.released(t)
		if left, readErr := os.ReadDir(e.scratch); readErr != nil || len(left) != 0 || e.disks.staged() != 0 {
			t.Fatalf("%s left %d files and staged %d: %v", what, len(left), e.disks.staged(), readErr)
		}
	}

	room := uint64(3*step + len(pack))
	e.room.holds(room - 1)
	if _, got := send(blocks); got != linkwire.NoRoom {
		t.Fatalf("a checkout that does not fit was answered %q", got)
	}
	nothing("a checkout that does not fit")
	e.room.holds(room)
	if _, got := send(artifact.Digest{1}); got != linkwire.Refused {
		t.Fatalf("a checkout of other blocks was answered %q", got)
	}
	nothing("a checkout of other blocks")

	ch, got := send(blocks)
	if _, held := e.room.booked(); got != linkwire.Taken || held != room {
		t.Fatalf("a checkout of %d bytes that holds %d was answered %q with %d booked", size, holds, got, held)
	}
	if err = linkwire.WriteLine(ch, linkwire.Commit); err != nil {
		t.Fatal(err)
	}
	if kept := answered(t, ch); kept != linkwire.Taken {
		t.Fatalf("the commit was answered %q", kept)
	}
	if c := e.disks.checkout; c.File == "" || !c.Blocks || c.Digest != blocks || c.Size != size {
		t.Fatalf("the checkout was staged as %+v", c)
	}
	e.room.released(t)
}

type restoringDisks struct {
	*workerdisks.Provider
	store *vmimage.Store
	path  string
}

func (d restoringDisks) StageCheckout(ctx context.Context, _ hostvm.Binding, image workerdisks.Image) error {
	_, err := d.store.RestoreCheckoutDisk(ctx, image.File, artifact.BlocksName(image.Digest), d.path)
	return err
}

func TestAStageSharesRoomWithTheCheckoutStore(t *testing.T) {
	for _, interrupted := range []bool{false, true} {
		name := "first commit"
		if interrupted {
			name = "retry after restart"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			pack, state := []byte("base pack"), []byte("saved state")
			raw := bytes.Repeat([]byte{1}, artifact.BlockSize)
			const total = 100 << 30
			free := disk.LinesFor(total, 0, 0).Growth + 2*(256<<20) + uint64(len(pack))
			ledger := disk.NewLedger(func() (disk.Usage, error) {
				return disk.Usage{TotalBytes: total, FreeBytes: free}, nil
			}, 0, 0)
			store, err := vmimage.OpenConfigs(dir, ledger)
			if err != nil {
				t.Fatal(err)
			}
			open := func() *workerdisks.Provider {
				return workerdisks.New(dir, store, "var/lib/state", "/var/lib/state")
			}
			h := freshHeader(t, "create-a", pack)
			h.Op, h.Dirs, h.Blocks = linkwire.OpStage, []string{"var/lib/state"}, artifact.BlockSize
			h.State = linkwire.ImageOf(int64(len(state)), sha256.Sum256(state))
			h.Park = linkwire.ImageOf(artifact.BlockSize, artifact.BlocksDigest(artifact.BlockSize, []artifact.Digest{sha256.Sum256(raw)}))
			provider := open()
			if interrupted {
				b := hostvm.Binding{Team: fleetsession.ReleaseTeam, Run: h.Run, Generation: h.Generation, Create: h.Create, Checkout: &hostpb.CheckoutStage{}}
				if err = proto.Unmarshal(h.Checkout, b.Checkout); err != nil {
					t.Fatal(err)
				}
				image := workerdisks.Image{Data: bytes.NewReader(state), Size: h.State.Size, Digest: sha256.Sum256(state)}
				if err = provider.StageState(t.Context(), b, h.Dirs, image); err != nil {
					t.Fatal(err)
				}
				if err = provider.Close(); err != nil {
					t.Fatal(err)
				}
				provider = open()
				image.Data = bytes.NewReader(state)
				image.File = filepath.Join(dir, "retry")
				if err = os.WriteFile(image.File, state, 0o600); err != nil {
					t.Fatal(err)
				}
				other := b
				other.Create = "create-b"
				if err = provider.StageState(t.Context(), other, h.Dirs, image); err == nil {
					t.Fatal("another create took the staged disk")
				}
				image.Digest = sha256.Sum256([]byte("other state"))
				if err = provider.StageState(t.Context(), b, h.Dirs, image); err == nil {
					t.Fatal("a retry with different state was accepted")
				}
			}
			t.Cleanup(func() { _ = provider.Close() })
			e := newTeamEndWith(t, nil, func(s *teamend.Stage) {
				s.Blocks = true
				s.Room = func(n uint64, what string) (func(), error) { return ledger.Book(disk.Growth, n, what) }
				s.Disks = restoringDisks{provider, store, filepath.Join(dir, "disk.qcow2")}
			})
			if err = e.b.Limit(); err != nil {
				t.Fatal(err)
			}
			e.b.Sessions().LocalReady(true)
			e.b.Residents().BindStages(filepath.Join(e.b.Dir(), "staged"), func(context.Context, hostvm.Binding) error { return nil })
			ch := e.open(t, linkwire.StageStream)
			if err = linkwire.WriteHeader(ch, h); err != nil {
				t.Fatal(err)
			}
			for _, data := range [][]byte{state, raw} {
				if err = linkwire.SendBlocks(ch, bytes.NewReader(data), int64(len(data)), nil); err != nil {
					t.Fatal(err)
				}
			}
			if _, err = ch.Write(pack); err != nil {
				t.Fatal(err)
			}
			if got := answered(t, ch); got != linkwire.Taken {
				t.Fatalf("receipt = %q", got)
			}
			if err = linkwire.WriteLine(ch, linkwire.Commit); err != nil {
				t.Fatal(err)
			}
			if got := answered(t, ch); got != linkwire.Taken {
				t.Fatalf("commit = %q", got)
			}
		})
	}
}
