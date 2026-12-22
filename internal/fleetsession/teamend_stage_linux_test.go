//go:build linux

package fleetsession_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/3xDevOps/cloudfield/internal/fleetsession"
	"github.com/3xDevOps/cloudfield/internal/hostlink/linkwire"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/hostvm"
)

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
