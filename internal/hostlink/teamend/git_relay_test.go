//go:build linux

package teamend

import (
	"bytes"
	"context"
	"errors"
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
)

const (
	relayRun = "run-a1"
	relayKey = "tlocal-run-a1"
)

// relayGuest is the git service of a stand-in guest. It knows one
// checkout, by the machine's key, and keeps the name of each call that
// reached it.
type relayGuest struct {
	guestpb.UnimplementedGitServer

	mu    sync.Mutex
	calls []string

	// fail, when set, is what Head answers.
	fail error

	// held is the context of a Flush or a Watch the guest holds open, and
	// acks what a Watch was acknowledged with.
	held chan context.Context
	acks chan *guestpb.WatchAck
}

func (g *relayGuest) took(key, call string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, call)
	if key != relayKey {
		return status.Errorf(codes.NotFound, "no checkout %q", key)
	}
	return nil
}

func (g *relayGuest) failWith(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fail = err
}

func (g *relayGuest) seen() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.calls)
}

func (g *relayGuest) Setup(_ context.Context, req *guestpb.SetupRequest) (*guestpb.SetupReply, error) {
	if err := g.took(req.GetCheckouts()[0].GetKey(), "setup"); err != nil {
		return nil, err
	}
	return &guestpb.SetupReply{Resets: []*guestpb.CheckoutReset{{Key: relayKey, Removed: []string{"core.hooksPath"}, Notes: []string{"moved to /git/" + relayKey + "/hooks.old"}}}}, nil
}

func (g *relayGuest) Switch(_ context.Context, req *guestpb.SwitchRequest) (*guestpb.SwitchReply, error) {
	return &guestpb.SwitchReply{}, g.took(req.GetCheckout().GetKey(), "switch")
}

func (g *relayGuest) Head(_ context.Context, req *guestpb.HeadRequest) (*guestpb.HeadReply, error) {
	if err := g.took(req.GetKey(), "head"); err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.fail != nil {
		return nil, g.fail
	}
	return &guestpb.HeadReply{Commit: "head-0"}, nil
}

func (g *relayGuest) Observe(_ context.Context, req *guestpb.ObserveRequest) (*guestpb.ObserveReply, error) {
	return &guestpb.ObserveReply{Head: "head-0", Clean: true}, g.took(req.GetKey(), "observe")
}

func (g *relayGuest) Stage(_ context.Context, req *guestpb.StageRequest) (*guestpb.StageReply, error) {
	return &guestpb.StageReply{Tree: "tree-0", Head: "head-0", StagedError: "read /git/" + relayKey + "/index: conflicts"}, g.took(req.GetKey(), "stage")
}

func (g *relayGuest) ApplyTree(_ context.Context, req *guestpb.ApplyTreeRequest) (*guestpb.ApplyTreeReply, error) {
	return &guestpb.ApplyTreeReply{}, g.took(req.GetKey(), "apply")
}

func (g *relayGuest) RestoreTree(_ context.Context, req *guestpb.RestoreTreeRequest) (*guestpb.RestoreTreeReply, error) {
	if err := g.took(req.GetKey(), "restore"); err != nil {
		return nil, err
	}
	if !req.GetPlan() {
		return nil, guest.GitStatus(&guest.GitError{Reason: guest.ReasonRestoreRefused, Message: "no room in /git/" + relayKey})
	}
	return &guestpb.RestoreTreeReply{Before: req.GetFrom(), After: req.GetTo()}, nil
}

func (g *relayGuest) Tree(_ context.Context, req *guestpb.TreeRequest) (*guestpb.TreeReply, error) {
	return &guestpb.TreeReply{Entries: []*guestpb.TreeEntry{{Name: relayKey + ".txt", Kind: "file", Size: 5}}}, g.took(req.GetKey(), "tree "+req.GetDir())
}

func (g *relayGuest) Uncarried(_ context.Context, req *guestpb.UncarriedRequest) (*guestpb.UncarriedReply, error) {
	return &guestpb.UncarriedReply{}, g.took(req.GetKey(), "uncarried")
}

func (g *relayGuest) CopyList(_ context.Context, req *guestpb.CopyListRequest) (*guestpb.CopyListReply, error) {
	return &guestpb.CopyListReply{Clones: true, Copies: []*guestpb.Copy{{Name: "a", Path: "/work-copies/a", Broken: "read /disks/" + relayKey + "/copies/a: permission denied"}}}, g.took(req.GetKey(), "copy list")
}

func (g *relayGuest) Cut(_ context.Context, req *guestpb.CutRequest) (*guestpb.CutReply, error) {
	return &guestpb.CutReply{}, g.took(req.GetKey(), "cut")
}

func (g *relayGuest) Park(_ context.Context, req *guestpb.ParkRequest) (*guestpb.ParkReply, error) {
	return &guestpb.ParkReply{}, g.took(req.GetKey(), "park")
}

// Flush answers once its call ends, as a flush that waits for a watch.
func (g *relayGuest) Flush(ctx context.Context, req *guestpb.FlushRequest) (*guestpb.FlushReply, error) {
	if err := g.took(req.GetKey(), "flush"); err != nil {
		return nil, err
	}
	g.held <- ctx
	<-ctx.Done()
	return nil, status.FromContextError(ctx.Err()).Err()
}

func (g *relayGuest) Objects(req *guestpb.ObjectsRequest, out grpc.ServerStreamingServer[guestpb.Chunk]) error {
	if err := g.took(req.GetKey(), "objects "+strings.Join(req.GetWants(), ",")); err != nil {
		return err
	}
	for _, part := range []string{"pack-", "bytes"} {
		if err := out.Send(&guestpb.Chunk{Data: []byte(part)}); err != nil {
			return err
		}
	}
	return nil
}

func (g *relayGuest) ReadFile(req *guestpb.ReadFileRequest, out grpc.ServerStreamingServer[guestpb.FileChunk]) error {
	if err := g.took(req.GetKey(), "read "+req.GetPath()); err != nil {
		return err
	}
	data := []byte("key " + relayKey)
	return out.Send(&guestpb.FileChunk{Data: data, Size: int64(len(data))})
}

func (g *relayGuest) Carry(req *guestpb.CarryRequest, out grpc.ServerStreamingServer[guestpb.CarryReply]) error {
	if err := g.took(req.GetKey(), "carry"); err != nil {
		return err
	}
	return out.Send(&guestpb.CarryReply{HeadRef: "refs/heads/work", Head: "head-0"})
}

func (g *relayGuest) Install(in grpc.ClientStreamingServer[guestpb.InstallChunk, guestpb.InstallReply]) error {
	key, data := "", ""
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
		data += string(chunk.GetData())
	}
	if err := g.took(key, "install "+data); err != nil {
		return err
	}
	return in.SendAndClose(&guestpb.InstallReply{})
}

func (g *relayGuest) WriteFile(in grpc.ClientStreamingServer[guestpb.WriteFileChunk, guestpb.WriteFileReply]) error {
	key, path, data := "", "", ""
	for first := true; ; first = false {
		chunk, err := in.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if first {
			key, path = chunk.GetKey(), chunk.GetPath()
		}
		data += string(chunk.GetData())
	}
	if err := g.took(key, "write "+path+" "+data); err != nil {
		return err
	}
	return in.SendAndClose(&guestpb.WriteFileReply{})
}

// Counted renders a patch after one held query, whose answer it puts in
// the patch.
func (g *relayGuest) Counted(stream grpc.BidiStreamingServer[guestpb.CountedIn, guestpb.CountedOut]) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	if err = g.took(first.GetCall().GetPatch().GetKey(), "counted patch"); err != nil {
		return err
	}
	if err = stream.Send(&guestpb.CountedOut{Kind: &guestpb.CountedOut_Query{Query: &guestpb.HeldQuery{Ids: []string{"blob-1", "blob-2"}, Start: true}}}); err != nil {
		return err
	}
	in, err := stream.Recv()
	if err != nil {
		return err
	}
	text := "lacks " + strings.Join(in.GetAnswer().GetMissing(), ",")
	return stream.Send(&guestpb.CountedOut{Kind: &guestpb.CountedOut_Patch{Patch: &guestpb.PatchReply{Base: "base-0", Text: text}}})
}

// Sync answers every chunk with its own bytes.
func (g *relayGuest) Sync(stream grpc.BidiStreamingServer[guestpb.SyncChunk, guestpb.SyncChunk]) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	if err = g.took(first.GetKey(), "sync"); err != nil {
		return err
	}
	for {
		chunk, recvErr := stream.Recv()
		if errors.Is(recvErr, io.EOF) {
			return nil
		}
		if recvErr != nil {
			return recvErr
		}
		if err = stream.Send(&guestpb.SyncChunk{Data: chunk.GetData()}); err != nil {
			return err
		}
	}
}

// relayNotCurrent is the diff of a failed snapshot whose words name key.
// One file of the checkout holds the machine's key in its own name.
func relayNotCurrent(key string) []byte {
	return []byte(`{"files":[{"path":"notes/` + relayKey + `.md"}],"not_current":{"error":"session ` + key + ` has no snapshot","since":"2026-01-02T03:04:05Z"}}`)
}

// Watch sends a failed snapshot's diff and a head, each once the one
// before it is acknowledged, and then holds the watch open.
func (g *relayGuest) Watch(stream grpc.BidiStreamingServer[guestpb.WatchAck, guestpb.WatchEvent]) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	if err = g.took(first.GetKey(), "watch"); err != nil {
		return err
	}
	events := []*guestpb.WatchEvent{
		{Seq: 1, Kind: &guestpb.WatchEvent_Diff{Diff: relayNotCurrent(relayKey)}},
		{Seq: 2, Kind: &guestpb.WatchEvent_Head{Head: "head-1"}},
	}
	for _, ev := range events {
		if err = stream.Send(ev); err != nil {
			return err
		}
		ack, recvErr := stream.Recv()
		if recvErr != nil {
			return recvErr
		}
		g.acks <- ack
	}
	g.held <- stream.Context()
	<-stream.Context().Done()
	return status.FromContextError(stream.Context().Err()).Err()
}

// relayListen listens on a socket of its own. A socket's path is short:
// the test's own directory may not be.
func relayListen(t *testing.T) net.Listener {
	t.Helper()
	dir, err := os.MkdirTemp("", "gr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	lis, err := net.Listen("unix", filepath.Join(dir, "git.sock"))
	if err != nil {
		t.Fatal(err)
	}
	return lis
}

// relayed starts a stand-in guest and the relay of session relayRun in
// front of it, and returns the guest with a connection to the relay: the
// controller's end.
func relayed(t *testing.T) (*relayGuest, *grpc.ClientConn) {
	t.Helper()
	g := &relayGuest{held: make(chan context.Context, 1), acks: make(chan *guestpb.WatchAck, 2)}
	guestLis := relayListen(t)
	guestSrv := grpc.NewServer()
	guestpb.RegisterGitServer(guestSrv, g)
	go func() { _ = guestSrv.Serve(guestLis) }()
	t.Cleanup(guestSrv.Stop)
	guestConn, err := grpc.NewClient("unix://"+guestLis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guestConn.Close() })

	relayLis := relayListen(t)
	relaySrv := grpc.NewServer()
	guestpb.RegisterGitServer(relaySrv, Relay(relayRun, relayKey, guestpb.NewGitClient(guestConn)))
	go func() { _ = relaySrv.Serve(relayLis) }()
	t.Cleanup(relaySrv.Stop)
	relayConn, err := grpc.NewClient("unix://"+relayLis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = relayConn.Close() })
	return g, relayConn
}

// relayedGit is relayed with the controller's own client of a VM's git
// service at the relay.
func relayedGit(t *testing.T) (*relayGuest, *guest.Git) {
	t.Helper()
	g, conn := relayed(t)
	git, err := guest.NewGit(func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", strings.TrimPrefix(conn.Target(), "unix://"))
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = git.Close() })
	return g, git
}

func relayContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestRelayCarriesASessionsCalls(t *testing.T) {
	g, git := relayedGit(t)
	ctx := relayContext(t)

	resets, err := git.Setup(ctx, []guest.Checkout{{Key: relayRun, Workspace: "ws", Branch: "work", Settings: "[core]\n"}})
	if err != nil {
		t.Fatal(err)
	}
	if reset, ok := resets[relayRun]; !ok || len(resets) != 1 || !slices.Equal(reset.Notes, []string{"moved to /git/" + relayRun + "/hooks.old"}) || !slices.Equal(reset.Removed, []string{"core.hooksPath"}) {
		t.Fatalf("resets = %+v, want the session's own, in its ID", resets)
	}
	if head, headErr := git.Head(ctx, relayRun); headErr != nil || head != "head-0" {
		t.Fatalf("head = %q, %v", head, headErr)
	}
	if head, clean, observeErr := git.Observe(ctx, relayRun); observeErr != nil || head != "head-0" || !clean {
		t.Fatalf("observe = %q, %v, %v", head, clean, observeErr)
	}
	staged, err := git.StageCommit(ctx, relayRun)
	if err != nil || staged.Tree != "tree-0" || staged.IndexError != "read /git/"+relayRun+"/index: conflicts" {
		t.Fatalf("stage = %+v, %v", staged, err)
	}
	if before, after, planErr := git.RestoreTree(ctx, relayRun, "tree-1", "tree-0", true); planErr != nil || before != "tree-1" || after != "tree-0" {
		t.Fatalf("plan = %q, %q, %v", before, after, planErr)
	}
	var refused *guest.GitError
	if _, _, err = git.RestoreTree(ctx, relayRun, "tree-1", "tree-0", false); !errors.As(err, &refused) || refused.Reason != guest.ReasonRestoreRefused || refused.Message != "no room in /git/"+relayRun {
		t.Fatalf("restore = %v, want the guest's refusal in the session's ID", err)
	}
	// A name of the checkout's own is content, whatever it holds.
	entries, err := git.Tree(ctx, relayRun, "notes")
	if err != nil || len(entries) != 1 || entries[0].Name != relayKey+".txt" {
		t.Fatalf("tree = %+v, %v", entries, err)
	}
	content, truncated, size, err := git.ReadFile(ctx, relayRun, "a.txt", 64)
	if err != nil || string(content) != "key "+relayKey || truncated || size != int64(len(content)) {
		t.Fatalf("read = %q, %v, %d, %v", content, truncated, size, err)
	}
	if err = git.WriteFile(ctx, relayRun, "b.txt", []byte("written"), ""); err != nil {
		t.Fatal(err)
	}
	var pack bytes.Buffer
	if err = git.Objects(ctx, relayRun, []string{"want-1"}, nil, &pack, 1<<10); err != nil || pack.String() != "pack-bytes" {
		t.Fatalf("objects = %q, %v", pack.String(), err)
	}
	if err = git.Install(ctx, relayRun, []guest.RefUpdate{{Ref: "refs/heads/work", New: "head-1"}}, "install", "", strings.NewReader("a pack")); err != nil {
		t.Fatal(err)
	}
	listing, err := git.Carry(ctx, relayRun)
	if err != nil || listing.HeadRef != "refs/heads/work" || listing.Head != "head-0" {
		t.Fatalf("carry = %+v, %v", listing, err)
	}
	var asked []string
	patch, err := git.CountedPatch(ctx, relayRun, "", 1<<10, func(_ context.Context, ids []string) ([]string, error) {
		asked = ids
		return ids[1:], nil
	})
	if err != nil || patch.Text != "lacks blob-2" || patch.Base != "base-0" || !slices.Equal(asked, []string{"blob-1", "blob-2"}) {
		t.Fatalf("counted patch = %+v, %v, asked %v", patch, err, asked)
	}
	overlay, err := git.Sync(ctx, relayRun)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = overlay.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	echo := make([]byte, 4)
	if _, err = io.ReadFull(overlay, echo); err != nil || string(echo) != "ping" {
		t.Fatalf("sync = %q, %v", echo, err)
	}
	_ = overlay.Close()
	clones, copies, err := git.ListCopies(ctx, relayRun, false)
	if err != nil || !clones || len(copies) != 1 || copies[0].Path != "/work-copies/a" || copies[0].Broken != "read /disks/"+relayRun+"/copies/a: permission denied" {
		t.Fatalf("copies = %v, %+v, %v", clones, copies, err)
	}

	want := []string{"setup", "head", "observe", "stage", "restore", "restore", "tree notes", "read a.txt", "write b.txt written", "objects want-1", "install a pack", "carry", "counted patch", "sync", "copy list"}
	if got := g.seen(); !slices.Equal(got, want) {
		t.Fatalf("the guest took %q, want %q", got, want)
	}
}

func TestRelayWatchNamesTheSessionAndPassesAcknowledgements(t *testing.T) {
	g, git := relayedGit(t)
	ctx, cancel := context.WithCancel(relayContext(t))
	defer cancel()

	watch, err := git.Watch(ctx, relayRun)
	if err != nil {
		t.Fatal(err)
	}
	diff, err := watch.Next()
	if err != nil {
		t.Fatal(err)
	}
	if diff.Seq != 1 || !bytes.Equal(diff.Diff, relayNotCurrent(relayRun)) {
		t.Fatalf("diff %d = %s, want the guest's words in the session's ID and its file as it is", diff.Seq, diff.Diff)
	}
	if err = watch.Ack(diff.Seq, errors.New("not published"), guest.ReasonSnapshotStorageLimit); err != nil {
		t.Fatal(err)
	}
	if ack := <-g.acks; ack.GetSeq() != 1 || ack.GetError() != "not published" || ack.GetReason() != string(guest.ReasonSnapshotStorageLimit) || ack.GetKey() != "" {
		t.Fatalf("the guest read the refusal as %v", ack)
	}
	head, err := watch.Next()
	if err != nil || head.Seq != 2 || head.Head != "head-1" {
		t.Fatalf("head = %+v, %v", head, err)
	}
	if err = watch.Ack(head.Seq, nil, ""); err != nil {
		t.Fatal(err)
	}
	if ack := <-g.acks; ack.GetSeq() != 2 || ack.GetError() != "" {
		t.Fatalf("the guest read the acknowledgement as %v", ack)
	}

	held := <-g.held
	cancel()
	select {
	case <-held.Done():
	case <-time.After(30 * time.Second):
		t.Fatal("the guest's watch outlived the controller's")
	}
	if _, err = watch.Next(); status.Code(err) != codes.Canceled {
		t.Fatalf("the ended watch answered %v", err)
	}
}

func TestRelayRefusesEveryKeyButTheSessions(t *testing.T) {
	g, conn := relayed(t)
	api := guestpb.NewGitClient(conn)
	ctx := relayContext(t)
	for _, key := range []string{relayKey, "run-b2", "tlocal-run-b2", ""} {
		calls := map[string]func() error{
			"setup": func() error {
				_, err := api.Setup(ctx, &guestpb.SetupRequest{Checkouts: []*guestpb.Checkout{{Key: key}}})
				return err
			},
			"head": func() error {
				_, err := api.Head(ctx, &guestpb.HeadRequest{Key: key})
				return err
			},
			"apply": func() error {
				_, err := api.ApplyTree(ctx, &guestpb.ApplyTreeRequest{Key: key})
				return err
			},
			"restore": func() error {
				_, err := api.RestoreTree(ctx, &guestpb.RestoreTreeRequest{Key: key})
				return err
			},
			"uncarried": func() error {
				_, err := api.Uncarried(ctx, &guestpb.UncarriedRequest{Key: key})
				return err
			},
			"copy list": func() error {
				_, err := api.CopyList(ctx, &guestpb.CopyListRequest{Key: key})
				return err
			},
			"objects": func() error {
				stream, err := api.Objects(ctx, &guestpb.ObjectsRequest{Key: key})
				if err == nil {
					_, err = stream.Recv()
				}
				return err
			},
			"install": func() error {
				stream, err := api.Install(ctx)
				if err != nil {
					return err
				}
				_ = stream.Send(&guestpb.InstallChunk{Key: key})
				_, err = stream.CloseAndRecv()
				return err
			},
			"watch": func() error {
				stream, err := api.Watch(ctx)
				if err != nil {
					return err
				}
				_ = stream.Send(&guestpb.WatchAck{Key: key})
				_, err = stream.Recv()
				return err
			},
			"counted": func() error {
				stream, err := api.Counted(ctx)
				if err != nil {
					return err
				}
				_ = stream.Send(&guestpb.CountedIn{Kind: &guestpb.CountedIn_Call{Call: &guestpb.CountedCall{Call: &guestpb.CountedCall_Objects{Objects: &guestpb.ObjectsRequest{Key: key}}}}})
				_, err = stream.Recv()
				return err
			},
			"sync": func() error {
				stream, err := api.Sync(ctx)
				if err != nil {
					return err
				}
				_ = stream.Send(&guestpb.SyncChunk{Key: key})
				_, err = stream.Recv()
				return err
			},
		}
		for name, call := range calls {
			if err := call(); status.Code(err) != codes.NotFound || status.Convert(err).Message() != "no such checkout" {
				t.Errorf("%s of %q answered %v, want the refusal of an unknown checkout", name, key, err)
			}
		}
	}
	if got := g.seen(); len(got) != 0 {
		t.Fatalf("the guest took %q for keys that are not the session's", got)
	}
}

func TestRelayRefusesALaterMessageThatNamesACheckout(t *testing.T) {
	g, conn := relayed(t)
	api := guestpb.NewGitClient(conn)
	ctx := relayContext(t)

	watch, err := api.Watch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = watch.Send(&guestpb.WatchAck{Key: relayRun, Counts: true}); err != nil {
		t.Fatal(err)
	}
	if _, err = watch.Recv(); err != nil {
		t.Fatal(err)
	}
	if err = watch.Send(&guestpb.WatchAck{Key: relayRun, Seq: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err = watch.Recv(); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a second naming acknowledgement answered %v", err)
	}
	select {
	case ack := <-g.acks:
		t.Fatalf("the guest read %v", ack)
	default:
	}

	counted, err := api.Counted(ctx)
	if err != nil {
		t.Fatal(err)
	}
	call := &guestpb.CountedIn{Kind: &guestpb.CountedIn_Call{Call: &guestpb.CountedCall{Call: &guestpb.CountedCall_Patch{Patch: &guestpb.PatchRequest{Key: relayRun}}}}}
	if err = counted.Send(call); err != nil {
		t.Fatal(err)
	}
	if _, err = counted.Recv(); err != nil {
		t.Fatal(err)
	}
	if err = counted.Send(call); err != nil {
		t.Fatal(err)
	}
	if _, err = counted.Recv(); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a second counted call on one stream answered %v", err)
	}

	install, err := api.Install(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_ = install.Send(&guestpb.InstallChunk{Key: relayRun})
	_ = install.Send(&guestpb.InstallChunk{Key: relayRun})
	if _, err = install.CloseAndRecv(); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a second naming chunk answered %v", err)
	}
	if got := g.seen(); !slices.Equal(got, []string{"watch", "counted patch"}) {
		t.Fatalf("the guest took %q", got)
	}
}

func TestRelayKeepsTheGuestsFailure(t *testing.T) {
	g, git := relayedGit(t)
	ctx := relayContext(t)

	g.failWith(guest.GitStatus(&guest.GitError{Reason: guest.ReasonSnapshotTreeMissing, Message: "session " + relayKey + " holds no such tree"}))
	_, err := git.Head(ctx, relayRun)
	var failure *guest.GitError
	if !errors.As(err, &failure) || failure.Reason != guest.ReasonSnapshotTreeMissing || failure.Message != "session "+relayRun+" holds no such tree" {
		t.Fatalf("head answered %v, want the guest's reason in the session's ID", err)
	}

	g.failWith(guest.GitStatus(&guest.GitError{Reason: guest.GitReason("held-by-" + relayKey), Message: "held"}))
	if _, err = git.Head(ctx, relayRun); !errors.As(err, &failure) || failure.Reason != guest.GitReason("held-by-"+relayRun) || failure.Message != "held" {
		t.Fatalf("head answered %v, want the reason in the session's ID", err)
	}

	g.failWith(status.Error(codes.ResourceExhausted, "the checkout is full"))
	if _, err = git.Head(ctx, relayRun); status.Code(errors.Unwrap(err)) != codes.ResourceExhausted || !strings.Contains(err.Error(), "the checkout is full") {
		t.Fatalf("head answered %v, want the guest's own status", err)
	}
}

func TestRelayEndsTheGuestsCallWithTheControllers(t *testing.T) {
	g, git := relayedGit(t)
	ctx, cancel := context.WithCancel(relayContext(t))
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- git.Flush(ctx, relayRun) }()
	held := <-g.held
	cancel()
	select {
	case <-held.Done():
	case <-time.After(30 * time.Second):
		t.Fatal("the guest's flush outlived the controller's")
	}
	if err := <-done; status.Code(errors.Unwrap(err)) != codes.Canceled {
		t.Fatalf("the cancelled flush answered %v", err)
	}
}

func TestRelayLeavesHelperTreesAndSpareClaimsUnimplemented(t *testing.T) {
	g, conn := relayed(t)
	api := guestpb.NewGitClient(conn)
	ctx := relayContext(t)
	for _, key := range []string{relayRun, relayKey, "run-helper"} {
		if _, err := api.Cut(ctx, &guestpb.CutRequest{Key: key}); status.Code(err) != codes.Unimplemented {
			t.Errorf("cut of %q answered %v", key, err)
		}
		if _, err := api.Park(ctx, &guestpb.ParkRequest{Key: key}); status.Code(err) != codes.Unimplemented {
			t.Errorf("park of %q answered %v", key, err)
		}
		if _, err := api.Switch(ctx, &guestpb.SwitchRequest{Checkout: &guestpb.Checkout{Key: key}}); status.Code(err) != codes.Unimplemented {
			t.Errorf("switch of %q answered %v", key, err)
		}
	}
	if got := g.seen(); len(got) != 0 {
		t.Fatalf("the guest took %q", got)
	}
}
