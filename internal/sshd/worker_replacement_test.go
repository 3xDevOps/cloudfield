//go:build linux

package sshd_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

// stagedStep is one stage stream as the worker's end took it: its header,
// the bytes that followed and whether the controller told it to keep
// them.
type stagedStep struct {
	header    linkwire.Header
	bytes     []byte
	committed bool
}

// stage is the worker's end of one stage stream.
func (b *residentBed) stage(nc ssh.NewChannel) {
	ch, reqs, err := nc.Accept()
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	defer func() { _ = ch.Close() }()
	h, err := linkwire.ReadHeader(ch)
	if err != nil {
		_ = linkwire.WriteLine(ch, linkwire.Refused)
		return
	}
	b.mu.Lock()
	full, fullAtCommit, disabled := b.noRoom, b.noRoomAtCommit, b.noStage
	b.mu.Unlock()
	if full {
		_, _ = io.ReadFull(ch, make([]byte, 1))
		_ = linkwire.WriteLine(ch, linkwire.NoRoom)
		return
	}
	step := stagedStep{header: h}
	if h.Op == linkwire.OpEnvironment {
		if disabled {
			_ = linkwire.WriteLine(ch, linkwire.Refused)
			return
		}
		if linkwire.WriteLine(ch, linkwire.Ready) != nil {
			return
		}
	}
	for i, image := range []*linkwire.Image{h.State, h.Park, h.Pack, h.Base, h.Program} {
		if image == nil {
			continue
		}
		var body io.Reader = ch
		if h.Copy {
			body, err = b.copies.dial(ch).Receive(context.Background(), h.StageImage([...]string{"state", "park", "pack", "base", "program"}[i]))
			if err != nil {
				_ = linkwire.WriteLine(ch, linkwire.Refused)
				return
			}
		} else if h.Blocks != 0 && i < 2 {
			body = linkwire.NewBlocks(ch, image.Size, nil, nil)
		}
		read := make([]byte, image.Size)
		if _, err = io.ReadFull(body, read); err != nil {
			return
		}
		step.bytes = append(step.bytes, read...)
	}
	b.mu.Lock()
	refuse := b.noStage
	b.mu.Unlock()
	answer := linkwire.Taken
	if refuse {
		answer = linkwire.Refused
	}
	if linkwire.WriteLine(ch, answer) == nil && !refuse {
		if line, lineErr := linkwire.ReadLine(ch); lineErr == nil && line == linkwire.Commit {
			if fullAtCommit {
				_ = linkwire.WriteLine(ch, linkwire.NoRoom)
				return
			}
			step.committed = true
		}
	}
	b.mu.Lock()
	b.staged = append(b.staged, step)
	b.mu.Unlock()
	if step.committed {
		_ = linkwire.WriteLine(ch, linkwire.Taken)
	}
}

// steps waits for the worker's end to have taken n stage streams.
func (b *residentBed) steps(t *testing.T, n int) []stagedStep {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
		b.mu.Lock()
		staged := append([]stagedStep(nil), b.staged...)
		b.mu.Unlock()
		if len(staged) == n {
			return staged
		}
		if time.Now().After(deadline) {
			t.Fatalf("the worker took %d stage streams, want %d", len(staged), n)
		}
	}
}

// A replacement's disks go out on the link the admission gate gives for
// exactly its order: the header names its session, generation and create
// and no team, the images follow in their order, and the worker is told
// to keep them only while the replacement's own check still holds. Its
// create and first boot go through what the controller gave it to send
// them with. A step for another replacement, one the worker refuses and
// one whose check fails after the bytes arrived are not kept.
func TestAReplacementStagesOnItsDestinationsAdmittedLink(t *testing.T) {
	t.Parallel()
	b, _ := newResidentBed(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	dst := workerrecovery.Target{
		Source: workerrecovery.Session{Team: b.scope.Team, Worker: "w0", Run: "run-1", Generation: 1}, Worker: b.row.Worker, Generation: 2,
	}
	checkout := &hostpb.CheckoutStage{Commit: strings.Repeat("c", 40), Branch: "cloudfield/run-1", BaseBranch: "main"}
	pack := []byte("the pack of the base commit")
	var checks, sent []string
	failAt := 0
	send := func(call string) func(context.Context) (*hostpb.CallReply, error) {
		return func(callCtx context.Context) (*hostpb.CallReply, error) {
			sent = append(sent, call)
			link, err := b.links.ForCreate(b.scope, b.row)
			if err != nil {
				return nil, err
			}
			return link.Conn.Call(callCtx, &hostpb.CallRequest{OpId: call})
		}
	}
	worker, err := sshd.Replacement{
		Links: b.links, Scope: b.scope, Order: b.row, Dst: dst, Create: "create-2",
		SendCreate: send("create-2"), SendFirstBoot: send("boot-2"),
		Checkout: checkout, Dirs: []string{"var/lib/state"}, Pack: pack,
		Check: func(context.Context) error {
			checks = append(checks, "check")
			if failAt != 0 && len(checks) >= failAt {
				return errors.New("the destination is not reserved now")
			}
			return nil
		},
	}.Worker()
	if err != nil {
		t.Fatal(err)
	}

	state, park := bytes.Repeat([]byte("state\n"), 300), bytes.Repeat([]byte("park\n"), 500)
	restore := func() workerrecovery.Restore {
		return workerrecovery.Restore{
			Point: artifact.Point{Size: int64(len(state)), Disk: sha256.Sum256(state)},
			Dirs:  []string{"var/lib/state"}, State: bytes.NewReader(state),
			Park:     &artifact.Park{Point: artifact.Point{Size: int64(len(park)), Disk: sha256.Sum256(park)}, Checkout: "run-1"},
			Checkout: bytes.NewReader(park),
		}
	}
	if err = worker.Stage(ctx, dst, restore()); err != nil {
		t.Fatal(err)
	}
	if err = worker.Fresh(ctx, dst); err != nil {
		t.Fatal(err)
	}
	if err = worker.Discard(ctx, dst); err != nil {
		t.Fatal(err)
	}
	staged := b.steps(t, 3)
	h := staged[0].header
	var named hostpb.CheckoutStage
	if err = proto.Unmarshal(h.Checkout, &named); err != nil || !proto.Equal(&named, checkout) {
		t.Fatalf("the header's checkout is %v, %v", &named, err)
	}
	if h.Op != linkwire.OpStage || h.Run != "run-1" || h.Generation != 2 || h.Create != "create-2" || strings.Join(h.Dirs, " ") != "var/lib/state" ||
		h.State.Size != int64(len(state)) || h.Park.Size != int64(len(park)) || h.Pack.Size != int64(len(pack)) {
		t.Fatalf("the stage's header is %+v", h)
	}
	if want := append(append(append([]byte(nil), state...), park...), pack...); !bytes.Equal(staged[0].bytes, want) || !staged[0].committed {
		t.Fatalf("the stage brought %d bytes, committed %v", len(staged[0].bytes), staged[0].committed)
	}
	if f := staged[1]; f.header.Op != linkwire.OpFresh || f.header.State != nil || !bytes.Equal(f.bytes, pack) || !f.committed {
		t.Fatalf("the fresh checkout: %+v, %d bytes, committed %v", f.header, len(f.bytes), f.committed)
	}
	if d := staged[2]; d.header.Op != linkwire.OpDiscard || len(d.bytes) != 0 || !d.committed || d.header.Create != "create-2" {
		t.Fatalf("the discard: %+v, committed %v", d.header, d.committed)
	}
	if len(checks) != 6 {
		t.Fatalf("three steps asked the replacement's check %d times, want twice each", len(checks))
	}

	other := dst
	other.Generation = 3
	if err = worker.Stage(ctx, other, restore()); err == nil {
		t.Fatal("a stage for another replacement went out")
	}
	b.mu.Lock()
	b.noStage = true
	b.mu.Unlock()
	if err = worker.Stage(ctx, dst, restore()); err == nil {
		t.Fatal("a stage the worker refused was taken")
	}
	b.mu.Lock()
	b.noStage = false
	b.mu.Unlock()
	failAt = len(checks) + 2
	if err = worker.Stage(ctx, dst, restore()); err == nil || !strings.Contains(err.Error(), "not reserved now") {
		t.Fatalf("a stage whose check failed before the commit = %v", err)
	}
	failAt = 0
	if staged = b.steps(t, 5); staged[3].committed || staged[4].committed {
		t.Fatalf("a refused step and one whose check failed were kept: %v, %v", staged[3].committed, staged[4].committed)
	}

	guest, err := worker.Guest(ctx, dst)
	if err != nil {
		t.Fatal(err)
	}
	if err = guest.Close(); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	calls := strings.Join(b.calls, " ")
	b.mu.Unlock()
	if strings.Join(sent, " ") != "create-2 boot-2" || calls != "create-2 boot-2" {
		t.Fatalf("the replacement sent %q and the worker took %q", sent, calls)
	}

	// A VM that is made and not started: the create alone, under the
	// same checks, and nothing for another replacement.
	asked := len(checks)
	if err = worker.Make(ctx, dst); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	calls = strings.Join(b.calls, " ")
	b.mu.Unlock()
	if strings.Join(sent, " ") != "create-2 boot-2 create-2" || calls != "create-2 boot-2 create-2" || len(checks) != asked+2 {
		t.Fatalf("Make sent %q, the worker took %q, after %d checks; want the create alone, checked before and after", sent, calls, len(checks)-asked)
	}
	if err = worker.Make(ctx, other); err == nil || len(sent) != 3 {
		t.Fatalf("Make for another replacement = %v, after %d calls", err, len(sent))
	}
	failAt = len(checks) + 1
	if err = worker.Make(ctx, dst); err == nil || len(sent) != 3 {
		t.Fatalf("Make with the destination no longer reserved = %v, after %d calls", err, len(sent))
	}
}
