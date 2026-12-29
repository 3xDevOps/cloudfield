//go:build linux

package sshd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"github.com/cloudfield-ai/cloudfield/internal/hosttunnel"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
)

// stageGit is the git service of a stand-in guest. It knows one checkout,
// by the machine's key, and keeps what each call brought.
type stageGit struct {
	guestpb.UnimplementedGitServer
	key string

	mu    sync.Mutex
	calls []string
}

func (g *stageGit) took(key, call string) error {
	if key != g.key {
		return status.Error(codes.NotFound, "no such checkout")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, call)
	return nil
}

func (g *stageGit) seen() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.calls)
}

func (g *stageGit) Setup(_ context.Context, req *guestpb.SetupRequest) (*guestpb.SetupReply, error) {
	c := req.GetCheckouts()[0]
	if err := g.took(c.GetKey(), "setup "+c.GetHead()); err != nil {
		return nil, err
	}
	return &guestpb.SetupReply{Resets: []*guestpb.CheckoutReset{{Key: g.key}}}, nil
}

func (g *stageGit) Stage(_ context.Context, req *guestpb.StageRequest) (*guestpb.StageReply, error) {
	if err := g.took(req.GetKey(), "stage"); err != nil {
		return nil, err
	}
	return &guestpb.StageReply{Tree: "tree-0", Head: "head-0"}, nil
}

func (g *stageGit) ApplyTree(_ context.Context, req *guestpb.ApplyTreeRequest) (*guestpb.ApplyTreeReply, error) {
	if err := g.took(req.GetKey(), "apply "+req.GetHead()+" "+req.GetTree()); err != nil {
		return nil, err
	}
	return &guestpb.ApplyTreeReply{}, nil
}

func (g *stageGit) Carry(req *guestpb.CarryRequest, out guestpb.Git_CarryServer) error {
	if err := g.took(req.GetKey(), "carry"); err != nil {
		return err
	}
	return out.Send(&guestpb.CarryReply{HeadRef: "refs/heads/work", Head: "head-0"})
}

func (g *stageGit) Install(in guestpb.Git_InstallServer) error {
	key, size := "", 0
	for first := true; ; first = false {
		chunk, err := in.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if first {
			key = chunk.GetKey()
		}
		size += len(chunk.GetData())
	}
	if err := g.took(key, fmt.Sprintf("install %d", size)); err != nil {
		return err
	}
	return in.SendAndClose(&guestpb.InstallReply{})
}

// guestOf starts the stand-in guest of the machine's key physical and
// has the worker's end start it in that key's VM.
func (s *stageTrial) guestOf(t *testing.T, physical string) *stageGit {
	t.Helper()
	// A socket's path is short: the test's own directory may not be.
	dir, err := os.MkdirTemp("", "sg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	lis, err := net.Listen("unix", filepath.Join(dir, "git.sock"))
	if err != nil {
		t.Fatal(err)
	}
	g := &stageGit{key: physical}
	srv := grpc.NewServer()
	guestpb.RegisterGitServer(srv, g)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient("unix://"+lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	s.end.guests[physical] = guestpb.NewGitClient(conn)
	return g
}

// stageStreamTaken opens a guest stream for run at generation and port on
// the connection on, and reports whether the worker's end took it.
func stageStreamTaken(t *testing.T, on *sshd.Greeted, run string, generation int64, port uint32) bool {
	t.Helper()
	target, err := json.Marshal(hosttunnel.Target{RunID: run, Generation: generation, Port: port})
	if err != nil {
		t.Fatal(err)
	}
	ch, err := on.OpenGuest(target)
	if err != nil {
		return false
	}
	_ = ch.Close()
	return true
}

// The held VM of a replacement answers the controller's recovery on the
// admitted connection for the session's own ID, which only the worker's
// end turns into the machine's key: the calls a recovery makes and no
// other, for the generation its disks are bound to and no other, and
// never another team's session of the same ID.
func TestStageGuestAnswersForItsOwnSessionOnly(t *testing.T) {
	t.Parallel()
	s := newStageTrial(t)
	ctx := t.Context()
	w := s.worker(&stageChecks{})
	s.view(t, s.row)
	on := s.admit(t, nil)
	run := string(stageDst.Source.Run)
	physical := stageTeam.String() + "-" + run
	mine := s.guestOf(t, physical)
	// Another team has a session of the same ID on this machine, booted.
	const theirKey = "tbbbbbbbbbbbb-run-1"
	theirs := s.guestOf(t, theirKey)
	s.end.vms.vms[theirKey] = &stageVM{generation: stageDst.Generation, create: stageCreate, booted: true, git: s.end.guests[theirKey]}
	within := func() context.Context {
		bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
		t.Cleanup(cancel)
		return bounded
	}

	// With no disks bound for the create there is no VM to make, and no
	// stream reaches one.
	if _, err := w.Guest(ctx, stageDst); err == nil {
		t.Fatal("a VM was made for a create with no disks bound")
	}
	if stageStreamTaken(t, on, run, stageDst.Generation, guest.GitPort) {
		t.Fatal("a stream reached a session with no disks bound")
	}
	state := []byte("the session's state")
	if err := errors.Join(w.Stage(ctx, stageDst, stageRestore(state)), w.Fresh(ctx, stageDst)); err != nil {
		t.Fatal(err)
	}
	if stageStreamTaken(t, on, run, stageDst.Generation, guest.GitPort) {
		t.Fatal("a stream reached a VM that was not made")
	}

	held, err := w.Guest(ctx, stageDst)
	if err != nil {
		t.Fatal(err)
	}
	stage, err := held.Git().StageCommit(within(), run)
	if err != nil || stage.Head != "head-0" || stage.Tree != "tree-0" {
		t.Fatalf("stage through the relay = %+v, %v", stage, err)
	}
	if err = held.Setup(within(), "head-1"); err != nil {
		t.Fatal(err)
	}
	if err = held.Git().Install(within(), run, nil, "", "", strings.NewReader("pack bytes")); err != nil {
		t.Fatal(err)
	}
	if listing, carryErr := held.Git().Carry(within(), run); carryErr != nil || listing.Head != "head-0" {
		t.Fatalf("carry through the relay = %+v, %v", listing, carryErr)
	}
	if err = held.Apply(within(), stageDst.Source.Run, "head-1", "tree-1"); err != nil {
		t.Fatal(err)
	}
	want := []string{"stage", "setup head-1", "install 10", "carry", "apply head-1 tree-1"}
	if got := mine.seen(); !slices.Equal(got, want) {
		t.Fatalf("the guest took %q under its own key, want %q", got, want)
	}

	// The machine's own key, another session's ID and a call the relay
	// does not carry are refused, and none reaches a guest.
	if _, err = held.Git().StageCommit(within(), physical); err == nil {
		t.Fatal("the machine's key was taken from the controller")
	}
	if _, err = held.Git().StageCommit(within(), "run-2"); err == nil {
		t.Fatal("another session's ID was taken")
	}
	if err = held.Apply(within(), "run-2", "head-1", "tree-1"); err == nil {
		t.Fatal("files were applied for another session")
	}
	if err = held.Git().Cut(within(), guest.HelperRef{}, run); status.Code(err) != codes.Unimplemented {
		t.Fatalf("a call the relay does not carry = %v", err)
	}
	// Another generation, another port and a session the team has not
	// here get no stream.
	for name, taken := range map[string]bool{
		"another generation": stageStreamTaken(t, on, run, stageDst.Generation+1, guest.GitPort),
		"the helper's port":  stageStreamTaken(t, on, run, stageDst.Generation, guest.APIPort),
		"an unknown session": stageStreamTaken(t, on, "run-9", stageDst.Generation, guest.GitPort),
	} {
		if taken {
			t.Errorf("a stream for %s was taken", name)
		}
	}
	if got := mine.seen(); !slices.Equal(got, want) {
		t.Fatalf("a refused call reached the guest: %q", got)
	}
	if got := theirs.seen(); len(got) != 0 {
		t.Fatalf("another team's session of the same ID took %q", got)
	}

	// The service ends with the connection it was reached on. The
	// host's next connection reaches the VM once it is admitted itself.
	on.Abort()
	cut, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, err = held.Git().StageCommit(cut, run); err == nil {
		t.Fatal("the held VM answered after its connection ended")
	}
	_ = held.Close()
	next := s.admit(t, on)
	again, err := w.Guest(ctx, stageDst)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = again.Git().StageCommit(within(), run); err != nil {
		t.Fatal(err)
	}
	_ = again.Close()
	if got := mine.seen(); !slices.Equal(got, append(want, "stage")) {
		t.Fatalf("after the new connection the guest took %q", got)
	}

	// A discard removes the VM with its disks.
	if err = w.Discard(ctx, stageDst); err != nil {
		t.Fatal(err)
	}
	if stageStreamTaken(t, next, run, stageDst.Generation, guest.GitPort) {
		t.Fatal("a stream reached the VM of a discarded replacement")
	}
	if kept := s.staged(t); kept != nil {
		t.Fatalf("after the discard the worker keeps %d bytes of state", len(kept))
	}
	if got := theirs.seen(); len(got) != 0 {
		t.Fatalf("another team's session of the same ID took %q", got)
	}
}
