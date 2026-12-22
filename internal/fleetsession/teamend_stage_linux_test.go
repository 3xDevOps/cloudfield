//go:build linux

package fleetsession_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/3xDevOps/cloudfield/internal/fleetsession"
	"github.com/3xDevOps/cloudfield/internal/hostlink/linkwire"
	"github.com/3xDevOps/cloudfield/internal/hostlink/teamend"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/hoststage"
	"github.com/3xDevOps/cloudfield/internal/hostvm"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workerdisks"
)

// stagedDisks is a machine's disks as a stage end keeps them: it counts
// the checkouts it was asked to make and makes none.
type stagedDisks struct {
	mu       sync.Mutex
	prepared []hostvm.Binding
}

func (d *stagedDisks) StageState(context.Context, hostvm.Binding, []string, workerdisks.Image) error {
	return errors.New("no state is staged here")
}

func (d *stagedDisks) StageCheckout(context.Context, hostvm.Binding, workerdisks.Image) error {
	return errors.New("no checkout is staged here")
}

func (d *stagedDisks) Prepare(_ context.Context, b hostvm.Binding) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.prepared = append(d.prepared, b)
	return nil
}

func (d *stagedDisks) Discard(context.Context, hostvm.Binding) error { return nil }

func (d *stagedDisks) Held(teamkey.Key, string, int64) (workerdisks.Held, error) {
	return workerdisks.Held{}, errors.New("no disks are held here")
}

func (d *stagedDisks) prepares() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.prepared)
}

const stagedRun = "run-9"

// fresh asks the machine, on one stage stream, for a fresh checkout of
// stagedRun from pack under create, and returns its two answers: to the
// bytes and to the commit.
func (e *teamEnd) fresh(t *testing.T, create string, pack []byte) (received, kept string) {
	t.Helper()
	sum := sha256.Sum256(pack)
	checkout, err := proto.Marshal(&hostpb.CheckoutStage{
		PackDigest: "sha256:" + hex.EncodeToString(sum[:]), Commit: "0123456789abcdef0123456789abcdef01234567",
		Branch: "work/session", BaseBranch: "main", Target: "/workspace", Uid: 1000, Gid: 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	ch := e.open(t, linkwire.StageStream)
	h := linkwire.Header{
		Op: linkwire.OpFresh, Run: stagedRun, Generation: 1, Create: create, Checkout: checkout,
		Pack: linkwire.ImageOf(int64(len(pack)), sum),
	}
	if err = linkwire.WriteHeader(ch, h); err != nil {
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
	disks := &stagedDisks{}
	var ready error
	var reads int
	var bench *fleetsession.ReleaseBench
	bind := func() {
		bench.Residents().BindStages(filepath.Join(bench.Dir(), "staged"), func(_ context.Context, b hostvm.Binding) error {
			if b.Team != fleetsession.ReleaseTeam || b.Run != stagedRun {
				t.Errorf("the disks of %s of team %s were read", b.Run, b.Team)
			}
			reads++
			return ready
		})
	}
	e := newTeamEndWith(t, nil, func(b *fleetsession.ReleaseBench) *teamend.Stage {
		bench = b
		b.TakeNew(t)
		return &teamend.Stage{
			Sessions: b.Sessions(), Disks: disks, Scratch: t.TempDir(), Turn: b.Residents().Staged,
			Packs: func(teamkey.Key) (*hoststage.Stager, error) {
				return &hoststage.Stager{Dir: filepath.Join(b.Dir(), "packs"), MinFree: -1}, nil
			},
		}
	})
	bind()
	pack := []byte("the pack of the session's base commit\n")
	ask := func(what, create string, bytes []byte, prepares int) {
		t.Helper()
		received, kept := e.fresh(t, create, bytes)
		if received != linkwire.Taken || kept != linkwire.Taken || disks.prepares() != prepares {
			t.Fatalf("%s was answered %q then %q, with %d checkouts made, want %d", what, received, kept, disks.prepares(), prepares)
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
	if got := disks.prepared[3]; got.Create != "create-b" || got.Run != stagedRun || got.Team != fleetsession.ReleaseTeam || got.Generation != 1 {
		t.Errorf("the last checkout was made for %+v", got)
	}
}
