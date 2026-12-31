//go:build linux

package fleetsession_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/teamend"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/workerdisks"
)

const stagedRun = "run-9"

func TestEnvironmentStage(t *testing.T) {
	pack := []byte("checkout pack")
	h := freshHeader(t, "create-a", pack)
	h.Op, h.Pack, h.Member, h.Version = linkwire.OpEnvironment, nil, "member-1", 7
	h.Base = linkwire.ImageOf(4, sha256.Sum256([]byte("base")))
	h.Program = linkwire.ImageOf(7, sha256.Sum256([]byte("program")))
	var calls atomic.Int32
	enabled := newTeamEndWith(t, nil, func(s *teamend.Stage) {
		s.Environment = func(_ context.Context, b hostvm.Binding, member string, version uint64, base, program workerdisks.Image) error {
			if b.Team != fleetsession.ReleaseTeam || b.Run != h.Run || b.Generation != h.Generation || b.Create != h.Create || member != h.Member || version != h.Version {
				return errors.New("unexpected selection")
			}
			for want, image := range map[string]workerdisks.Image{"base": base, "program": program} {
				got, err := io.ReadAll(image.Data)
				if err != nil || string(got) != want || image.Size != int64(len(want)) || image.Digest != sha256.Sum256(got) || image.File != "" || image.Blocks {
					return errors.New("unexpected environment image")
				}
			}
			if calls.Add(1) > 1 {
				return errors.New("the stored disk failed verification on retry")
			}
			return nil
		}
	})
	disabled := newTeamEnd(t, nil)
	for _, e := range []*teamEnd{disabled, enabled} {
		if err := e.b.Limit(); err != nil {
			t.Fatal(err)
		}
		e.b.Sessions().LocalReady(true)
		e.b.Residents().BindStages(filepath.Join(e.b.Dir(), "staged"), func(context.Context, hostvm.Binding) error { return nil })
		if e == enabled {
			ch := e.open(t, linkwire.StageStream)
			if err := linkwire.WriteHeader(ch, h); err != nil || answered(t, ch) != linkwire.Refused {
				t.Fatalf("environment before checkout: %v", err)
			}
		}
		if received, kept := e.fresh(t, h.Create, pack); received != linkwire.Taken || kept != linkwire.Taken {
			t.Fatalf("checkout: %s, %s", received, kept)
		}
		e.room.released(t)
	}
	other := h
	other.Create = "create-b"
	for e, ask := range map[*teamEnd]linkwire.Header{disabled: h, enabled: other} {
		ch := e.open(t, linkwire.StageStream)
		if err := linkwire.WriteHeader(ch, ask); err != nil || answered(t, ch) != linkwire.Refused {
			t.Fatalf("disabled or wrong create: %v", err)
		}
		if asked, _ := e.room.booked(); len(asked) != 1 {
			t.Fatalf("unexpected environment booking: %v", asked)
		}
	}
	for _, tc := range []struct{ data, received, kept string }{
		{"basecorrupt", linkwire.Refused, ""},
		{"baseprogram", linkwire.Taken, linkwire.Taken},
		{"baseprogram", linkwire.Taken, linkwire.Refused},
	} {
		ch := enabled.open(t, linkwire.StageStream)
		if err := linkwire.WriteHeader(ch, h); err != nil || answered(t, ch) != linkwire.Ready {
			t.Fatalf("environment admission: %v", err)
		}
		if _, held := enabled.room.booked(); held != 2*uint64(len(tc.data)) {
			t.Fatalf("booked %d bytes", held)
		}
		if _, err := io.WriteString(ch, tc.data); err != nil || answered(t, ch) != tc.received {
			t.Fatalf("environment images: %v", err)
		}
		if tc.kept != "" {
			if err := linkwire.WriteLine(ch, linkwire.Commit); err != nil || answered(t, ch) != tc.kept {
				t.Fatalf("environment commit: %v", err)
			}
		}
		enabled.room.released(t)
		if files, err := os.ReadDir(enabled.scratch); err != nil || len(files) != 0 {
			t.Fatalf("temporary images remaining: %d, %v", len(files), err)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("verified %d pairs", calls.Load())
	}
}

// freshHeader is the header of a fresh checkout of stagedRun from pack
// under create.
func freshHeader(t *testing.T, create string, pack []byte) linkwire.Header {
	t.Helper()
	sum := sha256.Sum256(pack)
	checkout, err := proto.Marshal(&hostpb.CheckoutStage{
		PackDigest: "sha256:" + hex.EncodeToString(sum[:]), Commit: "0123456789abcdef0123456789abcdef01234567",
		Branch: "work/session", BaseBranch: "main", Target: "/workspace", Uid: 1000, Gid: 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	return linkwire.Header{
		Op: linkwire.OpFresh, Run: stagedRun, Generation: 1, Create: create, Checkout: checkout,
		Pack: linkwire.ImageOf(int64(len(pack)), sum),
	}
}

// fresh asks the machine, on one stage stream, for a fresh checkout of
// stagedRun from pack under create, and returns its two answers: to the
// bytes and to the commit.
func (e *teamEnd) fresh(t *testing.T, create string, pack []byte) (received, kept string) {
	t.Helper()
	ch := e.open(t, linkwire.StageStream)
	err := linkwire.WriteHeader(ch, freshHeader(t, create, pack))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ch.Write(pack); err != nil {
		t.Fatal(err)
	}
	if received, err = linkwire.ReadLine(ch); err != nil {
		t.Fatalf("the machine's answer to a stage's bytes: %v", err)
	}
	if received != linkwire.Taken {
		return received, ""
	}
	if err = linkwire.WriteLine(ch, linkwire.Commit); err != nil {
		t.Fatal(err)
	}
	if kept, err = linkwire.ReadLine(ch); err != nil {
		t.Fatalf("the machine's answer to a stage's commit: %v", err)
	}
	return received, kept
}

// A fresh checkout asked again exactly as it was, as when its answer was
// lost, is answered as kept and makes nothing more, also once the machine
// reads what it wrote down anew. A request that differs in the bytes it
// brings or in its create is carried out, and so is the same request
// while the machine does not read that create's disks as ready.
func TestAStageStreamAskedAgainIsKeptOnce(t *testing.T) {
	e := newTeamEnd(t, nil)
	bench := e.b
	if err := bench.Limit(); err != nil {
		t.Fatal(err)
	}
	bench.Sessions().LocalReady(true)
	var ready error
	var reads int
	bind := func() {
		bench.Residents().BindStages(filepath.Join(bench.Dir(), "staged"), func(_ context.Context, b hostvm.Binding) error {
			if b.Team != fleetsession.ReleaseTeam || b.Run != stagedRun {
				t.Errorf("the disks of %s of team %s were read", b.Run, b.Team)
			}
			reads++
			return ready
		})
	}
	bind()
	pack := []byte("the pack of the session's base commit\n")
	ask := func(what, create string, bytes []byte, prepares int) {
		t.Helper()
		received, kept := e.fresh(t, create, bytes)
		if received != linkwire.Taken || kept != linkwire.Taken || len(e.disks.made()) != prepares {
			t.Fatalf("%s was answered %q then %q, with %d checkouts made, want %d", what, received, kept, len(e.disks.made()), prepares)
		}
	}

	ask("the first request", "create-a", pack, 1)
	ask("the same request, its answer lost", "create-a", pack, 1)
	if reads != 1 {
		t.Errorf("the disks were read %d times for the request asked again", reads)
	}
	bind()
	ask("the same request after the record was read anew", "create-a", pack, 1)

	ready = errors.New("the checkout disk is not ready")
	ask("the same request while its disks are not ready", "create-a", pack, 2)
	ready = nil
	ask("a request that brings other bytes", "create-a", []byte("another pack\n"), 3)
	ask("the same bytes for another create", "create-b", []byte("another pack\n"), 4)
	if got := e.disks.made()[3]; got.Create != "create-b" || got.Run != stagedRun || got.Team != fleetsession.ReleaseTeam || got.Generation != 1 {
		t.Errorf("the last checkout was made for %+v", got)
	}
}

// state asks the machine, on one stage stream, to stage disk as the state
// disk of stagedRun under create with no checkout disk, and returns its
// two answers.
func (e *teamEnd) state(t *testing.T, create string, disk []byte) (received, kept string) {
	t.Helper()
	ch := e.open(t, linkwire.StageStream)
	h := linkwire.Header{
		Op: linkwire.OpStage, Run: stagedRun, Generation: 1, Create: create,
		State: linkwire.ImageOf(int64(len(disk)), sha256.Sum256(disk)),
	}
	if err := linkwire.WriteHeader(ch, h); err != nil {
		t.Fatal(err)
	}
	if _, err := ch.Write(disk); err != nil {
		t.Fatal(err)
	}
	received, err := linkwire.ReadLine(ch)
	if err != nil {
		t.Fatalf("the machine's answer to a state disk's bytes: %v", err)
	}
	if received != linkwire.Taken {
		return received, ""
	}
	if err = linkwire.WriteLine(ch, linkwire.Commit); err != nil {
		t.Fatal(err)
	}
	if kept, err = linkwire.ReadLine(ch); err != nil {
		t.Fatalf("the machine's answer to a state disk's commit: %v", err)
	}
	return received, kept
}

// A state disk staged alone and asked again exactly as it was is answered
// as kept without being staged again, also once the machine reads what it
// wrote down anew, while the machine reads that very disk as there: the
// check is told the size and digest asked for, and that no checkout came.
// Other bytes, another create and a disk that is not there are staged. A
// fresh checkout for the same create after it is carried out, and read by
// the create's checkout as any other.
func TestAStateDiskStagedAloneAskedAgainIsKeptOnce(t *testing.T) {
	e := newTeamEnd(t, nil)
	bench := e.b
	if err := bench.Limit(); err != nil {
		t.Fatal(err)
	}
	bench.Sessions().LocalReady(true)
	disk := []byte("the session's state disk\n")
	var (
		there   error
		alone   int
		checked [sha256.Size]byte
		length  int64
	)
	bind := func() {
		bench.Residents().BindStages(filepath.Join(bench.Dir(), "staged"), func(reading context.Context, _ hostvm.Binding) error {
			size, digest, only := fleetsession.StateOnlyOf(reading)
			if !only {
				return nil
			}
			alone++
			length, checked = size, digest
			return there
		})
	}
	bind()
	ask := func(what, create string, bytes []byte, stagings int) {
		t.Helper()
		received, kept := e.state(t, create, bytes)
		if received != linkwire.Taken || kept != linkwire.Taken || e.disks.staged() != stagings {
			t.Fatalf("%s was answered %q then %q, with %d state disks staged, want %d", what, received, kept, e.disks.staged(), stagings)
		}
	}

	ask("the first request", "create-a", disk, 1)
	ask("the same request, its answer lost", "create-a", disk, 1)
	if alone != 1 || length != int64(len(disk)) || checked != sha256.Sum256(disk) {
		t.Errorf("the state disk was checked %d times, as %d bytes of %x", alone, length, checked)
	}
	bind()
	ask("the same request after the record was read anew", "create-a", disk, 1)

	there = errors.New("the state disk is not there")
	ask("the same request while its disk is not there", "create-a", disk, 2)
	there = nil
	ask("a request that brings other bytes", "create-a", []byte("another disk\n"), 3)
	ask("the same bytes for another create", "create-b", []byte("another disk\n"), 4)

	checks := alone
	if received, kept := e.fresh(t, "create-b", []byte("the pack\n")); received != linkwire.Taken || kept != linkwire.Taken || len(e.disks.made()) != 1 {
		t.Fatalf("a fresh checkout after the state disk was answered %q then %q, with %d made", received, kept, len(e.disks.made()))
	}
	if alone != checks {
		t.Errorf("a fresh checkout was checked as a state disk staged alone")
	}
}
