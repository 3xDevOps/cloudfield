//go:build linux

package sshd_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

// A new session's first checkout goes out on the link the admission gate
// gives for exactly its order: the header names its session, generation
// and create with the checkout of its create's spec, and the pack follows
// under that checkout's digest. The same step again sends the same bytes,
// a discard sends none, and a step the worker refuses, one whose check
// fails and one whose pack is not of its size are not kept. A binding the
// worker would refuse opens no stream.
func TestAFirstCheckoutIsStagedOnItsWorkersAdmittedLink(t *testing.T) {
	t.Parallel()
	b, _ := newResidentBed(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	pack := bytes.Repeat([]byte("the pack of the base commit\n"), 400)
	path, size, digest, err := sshd.SpoolPack(t.TempDir(), func(w io.Writer) error {
		_, writeErr := w.Write(pack)
		return writeErr
	})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(pack)
	if size != int64(len(pack)) || digest != "sha256:"+hex.EncodeToString(sum[:]) {
		t.Fatalf("the spooled pack is %d bytes of %s", size, digest)
	}
	checkout := &hostpb.CheckoutStage{
		PackDigest: digest, Commit: strings.Repeat("c", 40), Branch: "cloudfield/run-1", BaseBranch: "main",
		Target: "/workspace/app", Uid: 1000, Gid: 1000,
	}
	checks, failAt := 0, 0
	first := sshd.FirstCheckout{
		Links: b.links, Scope: b.scope, Order: b.row, Run: "run-1", Generation: 1, Create: "create-1",
		Checkout: checkout, PackSize: size,
		Pack: func() (io.ReadCloser, error) { return os.Open(path) },
		Check: func(context.Context) error {
			if checks++; failAt != 0 && checks >= failAt {
				return errors.New("the worker is not reserved now")
			}
			return nil
		},
	}

	if err = first.Send(ctx); err != nil {
		t.Fatal(err)
	}
	if err = first.Send(ctx); err != nil {
		t.Fatalf("the same checkout again = %v", err)
	}
	retry := first
	retry.Pack = nil // The previous discard dropped the pack before the placement changed.
	if err = retry.Discard(ctx); err != nil {
		t.Fatal(err)
	}
	staged := b.steps(t, 3)
	for _, sent := range staged[:2] {
		h := sent.header
		var named hostpb.CheckoutStage
		if err = proto.Unmarshal(h.Checkout, &named); err != nil || !proto.Equal(&named, checkout) {
			t.Fatalf("the header's checkout is %v, %v", &named, err)
		}
		if h.Op != linkwire.OpFresh || h.Run != "run-1" || h.Generation != 1 || h.Create != "create-1" || h.State != nil || h.Park != nil || len(h.Dirs) != 0 ||
			h.Pack == nil || h.Pack.Size != size || "sha256:"+h.Pack.Digest != digest {
			t.Fatalf("the first checkout's header is %+v", h)
		}
		if !bytes.Equal(sent.bytes, pack) || !sent.committed {
			t.Fatalf("the first checkout brought %d bytes, committed %v", len(sent.bytes), sent.committed)
		}
	}
	if d := staged[2]; d.header.Op != linkwire.OpDiscard || d.header.Run != "run-1" || d.header.Generation != 1 || d.header.Create != "create-1" ||
		d.header.Pack != nil || len(d.bytes) != 0 || !d.committed {
		t.Fatalf("the discard: %+v, %d bytes, committed %v", d.header, len(d.bytes), d.committed)
	}
	if checks != 6 {
		t.Fatalf("three steps asked the check %d times, want twice each", checks)
	}

	b.mu.Lock()
	b.noStage = true
	b.mu.Unlock()
	if err = first.Send(ctx); err == nil {
		t.Fatal("a checkout the worker refused was taken")
	}
	b.mu.Lock()
	b.noStage = false
	b.mu.Unlock()
	failAt = checks + 2
	if err = first.Send(ctx); err == nil || !strings.Contains(err.Error(), "not reserved now") {
		t.Fatalf("a checkout whose check failed before the commit = %v", err)
	}
	failAt = 0
	short := first
	short.PackSize = size - 1
	if err = short.Send(ctx); err == nil {
		t.Fatal("a pack longer than its size was taken")
	}
	if staged = b.steps(t, 6); staged[3].committed || staged[4].committed || staged[5].committed {
		t.Fatalf("a refused step, one whose check failed and one of another size were kept: %v, %v, %v", staged[3].committed, staged[4].committed, staged[5].committed)
	}

	failAt = checks + 1
	if err = first.Send(ctx); err == nil || !strings.Contains(err.Error(), "not reserved now") {
		t.Fatalf("a checkout whose check failed at once = %v", err)
	}
	failAt = 0
	with := func(change func(*sshd.FirstCheckout, *hostpb.CheckoutStage)) sshd.FirstCheckout {
		other, named := first, proto.Clone(checkout).(*hostpb.CheckoutStage)
		other.Checkout = named
		change(&other, named)
		return other
	}
	for name, other := range map[string]sshd.FirstCheckout{
		"no create":            with(func(f *sshd.FirstCheckout, _ *hostpb.CheckoutStage) { f.Create = "" }),
		"no generation":        with(func(f *sshd.FirstCheckout, _ *hostpb.CheckoutStage) { f.Generation = 0 }),
		"no session":           with(func(f *sshd.FirstCheckout, _ *hostpb.CheckoutStage) { f.Run = "" }),
		"no worker":            with(func(f *sshd.FirstCheckout, _ *hostpb.CheckoutStage) { f.Order.Worker = "" }),
		"no checkout":          with(func(f *sshd.FirstCheckout, _ *hostpb.CheckoutStage) { f.Checkout = nil }),
		"no base branch":       with(func(_ *sshd.FirstCheckout, c *hostpb.CheckoutStage) { c.BaseBranch = "" }),
		"its base as branch":   with(func(_ *sshd.FirstCheckout, c *hostpb.CheckoutStage) { c.Branch = c.BaseBranch }),
		"a relative target":    with(func(_ *sshd.FirstCheckout, c *hostpb.CheckoutStage) { c.Target = "workspace/app" }),
		"a bare digest":        with(func(_ *sshd.FirstCheckout, c *hostpb.CheckoutStage) { c.PackDigest = hex.EncodeToString(sum[:]) }),
		"a short digest":       with(func(_ *sshd.FirstCheckout, c *hostpb.CheckoutStage) { c.PackDigest = "sha256:abcd" }),
		"a pack of no bytes":   with(func(f *sshd.FirstCheckout, _ *hostpb.CheckoutStage) { f.PackSize = 0 }),
		"another order's link": with(func(f *sshd.FirstCheckout, _ *hostpb.CheckoutStage) { f.Order.OrderSeq++ }),
	} {
		if err = other.Send(ctx); err == nil {
			t.Errorf("a first checkout with %s went out", name)
		}
	}
	if err = with(func(f *sshd.FirstCheckout, _ *hostpb.CheckoutStage) { f.Create = "" }).Discard(ctx); err == nil {
		t.Error("a discard that names no create went out")
	}
	// Nothing above opened a stream: the worker took six and no more.
	if err = first.Discard(ctx); err != nil {
		t.Fatal(err)
	}
	if staged = b.steps(t, 7); staged[6].header.Op != linkwire.OpDiscard || !staged[6].committed {
		t.Fatalf("the last step: %+v, committed %v", staged[6].header, staged[6].committed)
	}
}

// A session that returns after its release has its saved state and its
// parked checkout staged under the binding of its new create, with the
// pack of the checkout's base commit, in that order. Saved disks without
// a parked checkout, with another session's, or of other state
// directories open no stream. To a machine joined to this server the same
// disks go in blocks, and to any other whole.
func TestSavedDisksAreStagedForAReturningSession(t *testing.T) {
	t.Parallel()
	b, _ := newResidentBed(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	pack := []byte("the pack of the base commit")
	sum := sha256.Sum256(pack)
	checkout := &hostpb.CheckoutStage{
		PackDigest: "sha256:" + hex.EncodeToString(sum[:]), Commit: strings.Repeat("c", 40), Branch: "cloudfield/run-1", BaseBranch: "main",
		Target: "/workspace/app", Uid: 1000, Gid: 1000,
	}
	returning := sshd.FirstCheckout{
		Links: b.links, Scope: b.scope, Order: b.row, Run: "run-1", Generation: 3, Create: "create-3",
		Checkout: checkout, PackSize: int64(len(pack)),
		Pack:  func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(pack)), nil },
		Check: func(context.Context) error { return nil },
	}
	dirs := []string{"var/lib/state"}
	state, park := bytes.Repeat([]byte("state\n"), 300), bytes.Repeat([]byte("park\n"), 500)
	saved := func() (workerrecovery.Restore, *bytes.Reader, *bytes.Reader) {
		stateData, parkData := bytes.NewReader(state), bytes.NewReader(park)
		return workerrecovery.Restore{
			Point: artifact.Point{Size: int64(len(state)), Disk: sha256.Sum256(state)},
			Dirs:  dirs, State: stateData,
			Park:     &artifact.Park{Point: artifact.Point{Size: int64(len(park)), Disk: sha256.Sum256(park)}, Checkout: "run-1"},
			Checkout: parkData,
		}, stateData, parkData
	}

	disks, stateData, parkData := saved()
	if err := returning.StageSaved(ctx, dirs, disks); err != nil {
		t.Fatal(err)
	}
	if stateData.Len() != 0 || parkData.Len() != 0 {
		t.Fatalf("the stage left %d bytes of state and %d of the checkout unread", stateData.Len(), parkData.Len())
	}
	staged := b.steps(t, 1)
	h := staged[0].header
	var named hostpb.CheckoutStage
	if err := proto.Unmarshal(h.Checkout, &named); err != nil || !proto.Equal(&named, checkout) {
		t.Fatalf("the header's checkout is %v, %v", &named, err)
	}
	stateSum, parkSum := sha256.Sum256(state), sha256.Sum256(park)
	if h.Op != linkwire.OpStage || h.Run != "run-1" || h.Generation != 3 || h.Create != "create-3" || !slices.Equal(h.Dirs, dirs) ||
		h.State == nil || h.State.Size != int64(len(state)) || h.State.Digest != hex.EncodeToString(stateSum[:]) ||
		h.Park == nil || h.Park.Size != int64(len(park)) || h.Park.Digest != hex.EncodeToString(parkSum[:]) ||
		h.Pack == nil || h.Pack.Size != int64(len(pack)) || h.Pack.Digest != hex.EncodeToString(sum[:]) {
		t.Fatalf("the saved disks' header is %+v", h)
	}
	want := slices.Concat(state, park, pack)
	if !bytes.Equal(staged[0].bytes, want) || !staged[0].committed || h.Blocks != 0 {
		t.Fatalf("the saved disks brought %d bytes in blocks of %d, committed %v", len(staged[0].bytes), h.Blocks, staged[0].committed)
	}
	joined := returning
	joined.Blocks = true
	disks, stateData, parkData = saved()
	if err := joined.StageSaved(ctx, dirs, disks); err == nil {
		t.Fatal("a checkout with no digest of its blocks went out in blocks")
	}
	disks.CheckoutBlocks = artifact.Digest{9}
	if err := joined.StageSaved(ctx, dirs, disks); err != nil || stateData.Len() != 0 || parkData.Len() != 0 {
		t.Fatalf("the stage in blocks = %v, with %d bytes of state and %d of the checkout unread", err, stateData.Len(), parkData.Len())
	}
	if s := b.steps(t, 2)[1]; !bytes.Equal(s.bytes, want) || !s.committed || s.header.Blocks != artifact.BlockSize || s.header.Park.Digest != hex.EncodeToString(disks.CheckoutBlocks[:]) {
		t.Fatalf("the saved disks brought %d bytes in blocks of %d, committed %v", len(s.bytes), s.header.Blocks, s.committed)
	}

	for name, change := range map[string]func(*workerrecovery.Restore) []string{
		"no parked checkout": func(r *workerrecovery.Restore) []string {
			r.Park, r.Checkout = nil, nil
			return dirs
		},
		"no state": func(r *workerrecovery.Restore) []string {
			r.State = nil
			return dirs
		},
		"another session's checkout": func(r *workerrecovery.Restore) []string {
			r.Park.Checkout = "run-2"
			return dirs
		},
		"other state directories": func(*workerrecovery.Restore) []string { return []string{"var/lib/other"} },
	} {
		other, _, _ := saved()
		if err := returning.StageSaved(ctx, change(&other), other); err == nil {
			t.Errorf("saved disks with %s went out", name)
		}
	}
	// Nothing above opened a stream: the worker took two and no more.
	if err := returning.Discard(ctx); err != nil {
		t.Fatal(err)
	}
	if staged = b.steps(t, 3); staged[2].header.Op != linkwire.OpDiscard || staged[2].header.Create != "create-3" || !staged[2].committed {
		t.Fatalf("the last step: %+v, committed %v", staged[2].header, staged[2].committed)
	}
}

// A joined machine that runs out of disk while saved disks arrive says so
// and reads no further, and the person is told that and not how the stream
// broke. Disks that cannot be read here are told as that.
func TestAMachineOutOfDiskIsNamedToTheReturningSession(t *testing.T) {
	t.Parallel()
	b, _ := newResidentBed(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// No smaller packed, and longer than the stream takes with no reader.
	state := make([]byte, 4*artifact.BlockSize)
	_, _ = rand.NewChaCha8([32]byte{1}).Read(state)
	sum := sha256.Sum256(state)
	returning := sshd.FirstCheckout{
		Links: b.links, Scope: b.scope, Order: b.row, Run: "run-1", Generation: 3, Create: "create-3",
		Checkout: &hostpb.CheckoutStage{PackDigest: "sha256:" + hex.EncodeToString(sum[:]), Commit: strings.Repeat("c", 40), Branch: "cloudfield/run-1", BaseBranch: "main", Target: "/workspace/app"}, PackSize: 1,
		Pack:   func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("p")), nil },
		Check:  func(context.Context) error { return nil },
		Blocks: true,
	}
	send := func(data io.Reader) error {
		point := artifact.Point{Size: int64(len(state)), Disk: sum}
		return returning.StageSaved(ctx, nil, workerrecovery.Restore{
			Point: point, State: data, Park: &artifact.Park{Point: point, Checkout: "run-1"}, Checkout: bytes.NewReader(state), CheckoutBlocks: sum,
		})
	}
	if err := send(bytes.NewReader(state[:artifact.BlockSize])); err == nil || !errors.Is(err, io.EOF) {
		t.Fatalf("a state disk that ends early = %v", err)
	}
	b.mu.Lock()
	b.noRoom = true
	b.mu.Unlock()
	want := "machine " + b.row.Worker + " has not enough free disk for the files of session run-1"
	if err := send(bytes.NewReader(state)); err == nil || err.Error() != want {
		t.Fatalf("a machine out of disk = %v, want %q", err, want)
	}
	b.mu.Lock()
	b.noRoom, b.noRoomAtCommit = false, true
	b.mu.Unlock()
	state = []byte("the saved state")
	sum = sha256.Sum256(state)
	if err := send(bytes.NewReader(state)); err == nil || err.Error() != want {
		t.Fatalf("a machine out of disk at commit = %v, want %q", err, want)
	}
}

// A spooled pack is a private file of exactly what was written, named by
// the digest of those bytes, and a write that fails leaves no file.
func TestSpoolPackKeepsExactlyWhatWasWritten(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path, size, digest, err := sshd.SpoolPack(dir, func(w io.Writer) error {
		for _, part := range []string{"one ", "pack"} {
			if _, writeErr := io.WriteString(w, part); writeErr != nil {
				return writeErr
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("one pack"))
	kept, err := os.ReadFile(path)
	if err != nil || string(kept) != "one pack" || size != 8 || digest != "sha256:"+hex.EncodeToString(sum[:]) {
		t.Fatalf("the spool kept %q, %d bytes, %s, %v", kept, size, digest, err)
	}
	if info, statErr := os.Stat(path); statErr != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the spooled pack's mode: %v, %v", info, statErr)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}

	failed := errors.New("the repository has no such commit")
	if _, _, _, err = sshd.SpoolPack(dir, func(w io.Writer) error {
		_, _ = io.WriteString(w, "half a pa")
		return failed
	}); !errors.Is(err, failed) {
		t.Fatalf("a failed write = %v", err)
	}
	if left, readErr := os.ReadDir(dir); readErr != nil || len(left) != 0 {
		t.Fatalf("a failed write left %v, %v", left, readErr)
	}
}
