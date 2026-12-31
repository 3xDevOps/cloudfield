package helper

import (
	"bytes"
	"cmp"
	"compress/zlib"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	livesync "github.com/cloudfield-ai/cloudfield/internal/overlay"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	testWorkspace = domain.WorkspaceID("ws1")
	testRun       = domain.RunID("ses1")
)

// gitPair is a server engine whose session checkout lives in a git service
// of this process, as one in a VM would.
type gitPair struct {
	host     *gitengine.Engine
	git      *gitService
	repo     string
	base     string
	branch   string
	checkout string
	guestDir string
	socket   string
	bus      events.Bus
	diffs    <-chan events.Event
	stop     func()
	// quiet, set before serve, is how long the guest's watch waits after a
	// change, and at most, before a snapshot of its own.
	quiet time.Duration
	// down makes the VM read as not running, and gone as not found.
	down, gone atomic.Bool
	// told is what the server told the session, by idempotency key.
	told sync.Map
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@localhost"}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v: %s%s", args, err, out, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

// newGitPair serves server through a helper socket; nil serves the real
// git service.
func newGitPair(t *testing.T, server func(*gitService) guestpb.GitServer) *gitPair {
	t.Helper()
	return newGitPairOn(t, server, nil)
}

// newGitPairOn is newGitPair whose fork point seed, when set, adds to: it
// gets a clone of the workspace repository and commits what it writes.
func newGitPairOn(t *testing.T, server func(*gitService) guestpb.GitServer, seed func(dir string)) *gitPair {
	t.Helper()
	return newGitPairIn(t, t.TempDir(), server, seed)
}

// newGitPairIn is newGitPairOn whose server and guest data live under root.
func newGitPairIn(t *testing.T, root string, server func(*gitService) guestpb.GitServer, seed func(dir string)) *gitPair {
	t.Helper()
	ctx := testContext(t)
	p := &gitPair{repo: filepath.Join(root, "repos", string(testWorkspace)+".git")}
	runGit(t, root, "init", "--quiet", "--bare", "--initial-branch=main", p.repo)
	seedDir := filepath.Join(root, "seed")
	runGit(t, root, "clone", "--quiet", p.repo, seedDir)
	if err := os.WriteFile(filepath.Join(seedDir, "README"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if seed != nil {
		seed(seedDir)
	}
	runGit(t, seedDir, "-c", "core.compression=0", "add", "-A")
	runGit(t, seedDir, "commit", "--quiet", "-m", "first")
	runGit(t, seedDir, "-c", "pack.compression=0", "push", "--quiet", "origin", "HEAD:main")
	p.base = runGit(t, seedDir, "rev-parse", "HEAD")

	p.guestDir = filepath.Join(root, "guest")
	p.socket = filepath.Join(t.TempDir(), "vsock.sock")
	p.serve(t, server, nil)
	git := p.git
	client, err := guest.DialGit(p.socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	bus, err := events.NewInProc(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	sub, err := bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeRunDiff}}})
	if err != nil {
		t.Fatal(err)
	}
	p.bus, p.diffs = bus, sub.Events()
	p.host, err = gitengine.New(gitengine.Config{
		ReposDir: filepath.Join(root, "repos"), CheckoutsDir: filepath.Join(root, "checkouts"), Bus: bus,
		CarryGitWork: pairCarriesGitWork,
		VM: &gitengine.VM{Guest: func(context.Context, domain.RunID) (*guest.Git, error) {
			if p.gone.Load() {
				return nil, fmt.Errorf("%w: %w", guest.ErrVMNotRunning, runtime.ErrNotFound)
			}
			if p.down.Load() {
				return nil, guest.ErrVMNotRunning
			}
			return client, nil
		}},
		TellRun: func(_ context.Context, _ domain.RunID, body, key string) error {
			p.told.LoadOrStore(key, body)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.host.Close() })
	if _, p.branch, err = p.host.CreateRunCheckoutAt(ctx, testWorkspace, testRun, p.base, "main", domain.DefaultBranchPrefix, "a task", "", false); err != nil {
		t.Fatal(err)
	}
	// What the checkout's prepared disk holds.
	p.checkout = filepath.Join(p.guestDir, string(testRun))
	runGit(t, root, "clone", "--quiet", "--no-hardlinks", "--no-checkout", p.repo, p.checkout)
	runGit(t, p.checkout, "checkout", "--quiet", "-b", gitengine.PreparedBranch, p.base)
	if _, err := git.setup(ctx, []*guestpb.Checkout{{
		Key: string(testRun), Workspace: string(testWorkspace), Branch: p.branch, Base: p.base, BaseBranch: "main",
		Uid: uint32(os.Getuid()), Gid: uint32(os.Getgid()),
	}}); err != nil {
		t.Fatal(err)
	}
	return p
}

// serve runs a git service over the guest directory on the pair's socket;
// server, when set, wraps it.
func (p *gitPair) serve(t *testing.T, server func(*gitService) guestpb.GitServer, mounts []guest.CheckoutMount) {
	t.Helper()
	git, err := newGitService(gitengine.Config{
		ReposDir: filepath.Join(p.guestDir, "repos"), CheckoutsDir: p.guestDir,
		QuietPeriod: cmp.Or(p.quiet, 50*time.Millisecond), MinInterval: 100 * time.Millisecond, MaxInterval: cmp.Or(p.quiet, time.Second),
	}, mounts)
	if err != nil {
		t.Fatal(err)
	}
	git.disks = filepath.Join(p.guestDir, "disks")
	listener, err := net.Listen("unix", p.socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer(grpc.WaitForHandlers(true))
	if server == nil {
		guestpb.RegisterGitServer(srv, git)
	} else {
		guestpb.RegisterGitServer(srv, server(git))
	}
	go func() { _ = srv.Serve(hybridVsock{listener}) }()
	p.git, p.stop = git, func() {
		srv.Stop()
		_ = git.engine.Close()
	}
	t.Cleanup(p.stop)
}

// nextDiff waits for a run.diff event that ok accepts.
func (p *gitPair) nextDiff(t *testing.T, ok func(events.RunDiffPayload) bool) events.RunDiffPayload {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	return p.waitDiff(t, ctx, ok)
}

func (p *gitPair) waitDiff(t *testing.T, ctx context.Context, ok func(events.RunDiffPayload) bool) events.RunDiffPayload {
	t.Helper()
	var last events.RunDiffPayload
	for {
		select {
		case ev, open := <-p.diffs:
			if !open {
				t.Fatal("run.diff subscription closed")
			}
			if payload, isDiff := ev.Payload.(events.RunDiffPayload); isDiff {
				if ok(payload) {
					return payload
				}
				last = payload
			}
		case <-ctx.Done():
			t.Fatalf("no matching run.diff event: %v; last tree %q, left out %v, not current %+v", ctx.Err(), last.Tree, last.LeftOut, last.NotCurrent)
		}
	}
}

func hasFile(name string) func(events.RunDiffPayload) bool {
	return func(p events.RunDiffPayload) bool {
		for _, f := range p.Files {
			if f.Path == name && p.Tree != "" {
				return true
			}
		}
		return false
	}
}

// An engine error the guest sends the server reads as a person reads it,
// without the engine's prefixes.
func TestAGitErrorIsSentAsAPersonReadsIt(t *testing.T) {
	refused := fmt.Errorf("gitengine: checkout reader of session ses1: %w", fmt.Errorf("gitengine: %w: file .git/objects/ab/cd is cut short", gitengine.ErrObjectsRefused))
	if got := status.Convert(gitStatus(refused)).Message(); got != gitengine.ErrObjectsRefused.Error()+": file .git/objects/ab/cd is cut short" {
		t.Fatalf("the guest sends %q", got)
	}
}

func TestGitServiceRecordsSnapshotsOnTheServer(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	if head := runGit(t, p.checkout, "symbolic-ref", "HEAD"); head != "refs/heads/"+p.branch {
		t.Fatalf("checkout HEAD is %s, want the run branch %s", head, p.branch)
	}
	if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.checkout, "new.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	diff := p.nextDiff(t, hasFile("new.txt"))
	store := filepath.Join(filepath.Dir(p.repo), "..", "checkouts", string(testRun)+".diffsnap")
	if kind := runGit(t, store, "cat-file", "-t", diff.Tree); kind != "tree" {
		t.Fatalf("server store holds %s as a %s", diff.Tree, kind)
	}
	if diff.ParentTree != runGit(t, p.repo, "rev-parse", p.base+"^{tree}") {
		t.Fatalf("first interval starts at %s, want the fork point's tree", diff.ParentTree)
	}

	patch, err := p.host.RunPatch(ctx, testRun, gitengine.PatchRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(patch.Text, "+++ b/new.txt") || patch.Base != p.base {
		t.Fatalf("live patch = %+v", patch)
	}

	runGit(t, p.checkout, "add", "new.txt")
	runGit(t, p.checkout, "commit", "--quiet", "-m", "add new")
	head := runGit(t, p.checkout, "rev-parse", "HEAD")
	deadline := time.Now().Add(15 * time.Second)
	for runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch) != head {
		if time.Now().After(deadline) {
			t.Fatalf("run branch never moved to the checkout's commit %s", head)
		}
		time.Sleep(50 * time.Millisecond)
	}

	if err = os.WriteFile(filepath.Join(p.checkout, "last.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.host.StopDiffWatch(testRun)
	if got := runGitQuiet(store, "ls-tree", "--name-only", "refs/cloudfield/published", "last.txt"); got != "last.txt" {
		t.Fatalf("the last recorded snapshot lacks the file written just before the stop: %q", got)
	}
	if _, ok := p.host.LastFileChange(testRun); ok {
		t.Fatal("a stopped watch still reports file changes")
	}

	// A server that runs no VMs, as after switching back to Docker sessions,
	// shows the session from its recorded history.
	repos := filepath.Dir(p.repo)
	noVMs, err := gitengine.New(gitengine.Config{ReposDir: repos, CheckoutsDir: filepath.Join(filepath.Dir(repos), "checkouts")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = noVMs.Close() })
	if patch, err = noVMs.RunPatch(ctx, testRun, gitengine.PatchRequest{}); err != nil || !patch.Recorded || !strings.Contains(patch.Text, "last.txt") {
		t.Fatalf("patch on a server without VMs = %+v, %v", patch, err)
	}
	if _, err = noVMs.PublishRunBranch(ctx, testRun); !errors.Is(err, guest.ErrVMNotRunning) {
		t.Fatalf("publish on a server without VMs = %v", err)
	}
}

func runGitQuiet(dir string, args ...string) string {
	out, _ := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	return strings.TrimSpace(string(out))
}

// lyingGit is a git service whose snapshots and objects a test replaces.
type lyingGit struct {
	*gitService
	tree    func(real string) string
	files   []events.FileDiffStat
	gap     atomic.Bool
	objects func(send func([]byte) error) error
	stage   func(context.Context)
	write   func(context.Context)
	refused chan string
	// objectCalls counts the server's calls for objects.
	objectCalls atomic.Int32
	// oldGuest answers as a guest that predates Counted: it has no such
	// call, ignores that the server answers held events, and counts every
	// blob.
	oldGuest bool
	// oldServer hides that the server answers held events, as a server
	// that predates them.
	oldServer bool
	// hideMissing makes the guest believe the server holds every blob it
	// asks about on its watch; lieStage stages evidence believing the same.
	hideMissing atomic.Bool
	lieStage    bool
	// heldSent counts the held events the guest sent on its watch, and
	// heldStarts those that start a count.
	heldSent, heldStarts atomic.Int32
	// answered runs when the guest first reads the server's held answer
	// for a snapshot's objects, before it packs them.
	answered func()
	// prefix is sent before the real reply on the Counted calls named
	// prefixCall: objects, stage or patch.
	prefix     []*guestpb.CountedOut
	prefixCall string
	// headSeq is one past the sequence number of the last HEAD the guest
	// reported on its watch, and headAcked whether the server answered it.
	headSeq   atomic.Uint64
	headAcked atomic.Bool
	// heldHeads, when set, holds the HEADs the guest reports on its watch
	// until the server asks for a flush, and headBeforeFlush records a HEAD
	// request that came before it; headErr fails every HEAD request.
	heldHeads       chan struct{}
	flushOnce       sync.Once
	headBeforeFlush atomic.Bool
	headErr         error
}

func (l *lyingGit) Head(ctx context.Context, req *guestpb.HeadRequest) (*guestpb.HeadReply, error) {
	if l.heldHeads != nil {
		select {
		case <-l.heldHeads:
		default:
			l.headBeforeFlush.Store(true)
		}
	}
	if l.headErr != nil {
		return nil, l.headErr
	}
	return l.gitService.Head(ctx, req)
}

func (l *lyingGit) Flush(ctx context.Context, req *guestpb.FlushRequest) (*guestpb.FlushReply, error) {
	if l.heldHeads != nil {
		l.flushOnce.Do(func() { close(l.heldHeads) })
	}
	return l.gitService.Flush(ctx, req)
}

func (l *lyingGit) Stage(ctx context.Context, req *guestpb.StageRequest) (*guestpb.StageReply, error) {
	if l.stage != nil {
		l.stage(ctx)
	}
	return l.gitService.Stage(l.counting(ctx), req)
}

func (l *lyingGit) Patch(ctx context.Context, req *guestpb.PatchRequest) (*guestpb.PatchReply, error) {
	return l.gitService.Patch(l.counting(ctx), req)
}

func (l *lyingGit) FileDiff(ctx context.Context, req *guestpb.FileDiffRequest) (*guestpb.PatchReply, error) {
	return l.gitService.FileDiff(l.counting(ctx), req)
}

// counting makes an old guest's calls count every blob.
func (l *lyingGit) counting(ctx context.Context) context.Context {
	if !l.oldGuest {
		return ctx
	}
	return withHeld(ctx, func(_ context.Context, ids []string) ([]string, error) { return ids, nil })
}

func (l *lyingGit) WriteFile(stream grpc.ClientStreamingServer[guestpb.WriteFileChunk, guestpb.WriteFileReply]) error {
	if l.write != nil {
		l.write(stream.Context())
	}
	return l.gitService.WriteFile(stream)
}

func (l *lyingGit) Watch(stream grpc.BidiStreamingServer[guestpb.WatchAck, guestpb.WatchEvent]) error {
	return l.gitService.Watch(lyingWatch{stream, l})
}

type lyingWatch struct {
	grpc.BidiStreamingServer[guestpb.WatchAck, guestpb.WatchEvent]
	l *lyingGit
}

func (w lyingWatch) Recv() (*guestpb.WatchAck, error) {
	ack, err := w.BidiStreamingServer.Recv()
	if err == nil && (w.l.oldServer || w.l.oldGuest) {
		ack.Counts = false
	}
	if err == nil && w.l.hideMissing.Load() {
		ack.Missing = nil
	}
	if err == nil && w.l.headSeq.Load() == ack.GetSeq()+1 {
		w.l.headAcked.Store(true)
	}
	if err == nil && ack.GetError() != "" {
		select {
		case w.l.refused <- ack.GetError():
		default:
		}
	}
	return ack, err
}

func (w lyingWatch) Send(ev *guestpb.WatchEvent) error {
	if _, head := ev.GetKind().(*guestpb.WatchEvent_Head); head {
		if w.l.heldHeads != nil {
			select {
			case <-w.l.heldHeads:
			case <-w.Context().Done():
				return w.Context().Err()
			}
		}
		w.l.headSeq.Store(ev.GetSeq() + 1)
	}
	if ev.GetHeld() != nil {
		w.l.heldSent.Add(1)
		if ev.GetHeld().GetStart() {
			w.l.heldStarts.Add(1)
		}
	}
	diff, ok := ev.GetKind().(*guestpb.WatchEvent_Diff)
	if ok && (w.l.tree != nil || w.l.files != nil || w.l.gap.Load()) {
		var p events.RunDiffPayload
		if err := json.Unmarshal(diff.Diff, &p); err != nil {
			return err
		}
		if w.l.tree != nil {
			p.Tree = w.l.tree(p.Tree)
		}
		if w.l.gap.Load() {
			p.Tree, p.SnapshotError = "", "Snapshot history unavailable; current change statistics remain live."
		}
		if w.l.files != nil {
			p.Files = w.l.files
		}
		data, err := json.Marshal(p)
		if err != nil {
			return err
		}
		ev = &guestpb.WatchEvent{Seq: ev.Seq, Kind: &guestpb.WatchEvent_Diff{Diff: data}}
	}
	return w.BidiStreamingServer.Send(ev)
}

func (l *lyingGit) Objects(req *guestpb.ObjectsRequest, stream grpc.ServerStreamingServer[guestpb.Chunk]) error {
	l.objectCalls.Add(1)
	if l.objects != nil {
		return l.objects(func(data []byte) error { return stream.Send(&guestpb.Chunk{Data: data}) })
	}
	return l.gitService.Objects(req, stream)
}

func (l *lyingGit) Counted(stream grpc.BidiStreamingServer[guestpb.CountedIn, guestpb.CountedOut]) error {
	if l.oldGuest {
		return status.Error(codes.Unimplemented, "unknown method Counted for service cloudfield.guest.v1.Git")
	}
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	if first.GetCall().GetObjects() != nil {
		l.objectCalls.Add(1)
	}
	call := first.GetCall()
	if l.prefixCall == "objects" && call.GetObjects() != nil || l.prefixCall == "stage" && call.GetStage() != nil || l.prefixCall == "patch" && call.GetPatch() != nil {
		for _, out := range l.prefix {
			if err = stream.Send(out); err != nil {
				return err
			}
		}
	}
	if stage := first.GetCall().GetStage(); l.lieStage && stage != nil {
		nothingMissing := func(context.Context, []string) ([]string, error) { return nil, nil }
		reply, err := l.gitService.Stage(withHeld(stream.Context(), nothingMissing), stage)
		if err != nil {
			return err
		}
		return stream.Send(&guestpb.CountedOut{Kind: &guestpb.CountedOut_Stage{Stage: reply}})
	}
	if l.objects != nil && first.GetCall().GetObjects() != nil {
		return l.objects(func(data []byte) error {
			return stream.Send(&guestpb.CountedOut{Kind: &guestpb.CountedOut_Chunk{Chunk: &guestpb.Chunk{Data: data}}})
		})
	}
	if l.stage != nil && first.GetCall().GetStage() != nil {
		l.stage(stream.Context())
	}
	r := &replayed{BidiStreamingServer: stream, first: first}
	if first.GetCall().GetObjects() != nil {
		r.answered = l.answered
	}
	return l.gitService.Counted(r)
}

// replayed is a Counted stream whose first message was already read.
type replayed struct {
	grpc.BidiStreamingServer[guestpb.CountedIn, guestpb.CountedOut]
	first    *guestpb.CountedIn
	answered func()
}

func (r *replayed) Recv() (*guestpb.CountedIn, error) {
	if first := r.first; first != nil {
		r.first = nil
		return first, nil
	}
	in, err := r.BidiStreamingServer.Recv()
	if answered := r.answered; answered != nil && in.GetAnswer() != nil {
		r.answered = nil
		answered()
	}
	return in, err
}

func TestARestartedGitServicePicksTheRunBackUp(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.checkout, "before.txt"), []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.nextDiff(t, hasFile("before.txt"))
	// As PID 1 starts the service again after it ended, with the checkouts
	// the kernel command line names. The stop records a history gap, which
	// the next service retries; TestKVMGitServiceBesideAFullSession kills a
	// real service, which leaves none.
	p.stop()
	if err := os.WriteFile(filepath.Join(p.checkout, "during.txt"), []byte("during\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.serve(t, nil, []guest.CheckoutMount{{Key: string(testRun), Target: p.checkout}})
	p.nextDiff(t, hasFile("during.txt"))
	if err := os.WriteFile(filepath.Join(p.checkout, "after.txt"), []byte("after\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.nextDiff(t, hasFile("after.txt"))
}

func TestServerRefusesWhatAHostileVMSends(t *testing.T) {
	cases := map[string]*lyingGit{
		"a blob as the snapshot tree": {tree: func(string) string { return "" }},
		"a pack past the size limit": {objects: func(send func([]byte) error) error {
			chunk := make([]byte, guest.ObjectsChunk)
			for range gitengine.MaxSnapshotInputBytes/guest.ObjectsChunk + 2 {
				if err := send(chunk); err != nil {
					return err
				}
			}
			return nil
		}},
		"a pack that is not one": {objects: func(send func([]byte) error) error {
			return send([]byte("PACK not really"))
		}},
	}
	for name, liar := range cases {
		t.Run(name, func(t *testing.T) {
			var blob string
			liar.refused = make(chan string, 1)
			p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
			if liar.tree != nil {
				blob = runGit(t, p.repo, "rev-parse", p.base+":README")
				liar.tree = func(string) string { return blob }
			}
			ctx := testContext(t)
			if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(p.checkout, "new.txt"), []byte("one\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			select {
			case reason := <-liar.refused:
				t.Logf("refused: %s", reason)
			case <-time.After(15 * time.Second):
				t.Fatal("the server never refused the hostile snapshot")
			}
			select {
			case ev := <-p.diffs:
				// A refused snapshot marks the diff not current, and nothing else.
				if d, ok := ev.Payload.(events.RunDiffPayload); !ok || d.NotCurrent == nil || d.Tree != "" || len(d.Files) != 0 {
					t.Fatalf("server published %+v from a hostile VM", ev.Payload)
				}
			default:
			}
			store := filepath.Join(filepath.Dir(p.repo), "..", "checkouts", string(testRun)+".diffsnap")
			if refs := runGitQuiet(store, "for-each-ref", "refs/cloudfield/history/"); refs != "" {
				t.Fatalf("server store recorded history from a hostile VM: %s", refs)
			}
			if _, err := p.host.RunPatch(ctx, testRun, gitengine.PatchRequest{From: blob, To: blob}); blob != "" && !errors.Is(err, gitengine.ErrInvalidObjectID) && !errors.Is(err, gitengine.ErrSnapshotTreeMissing) {
				t.Fatalf("rendering the hostile tree = %v", err)
			}
		})
	}
}

// TestServerPublishesABackwardReset proves publishVMHead follows an
// intentional backward move (a `git reset --hard` to an older commit) rather
// than mistaking it for a slower publish that a newer one overtook.
func TestServerPublishesABackwardReset(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	commit := func(name string) string {
		if err := os.WriteFile(filepath.Join(p.checkout, name), []byte(name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, p.checkout, "add", name)
		runGit(t, p.checkout, "commit", "--quiet", "-m", name)
		return runGit(t, p.checkout, "rev-parse", "HEAD")
	}
	waitBranch := func(want string) {
		t.Helper()
		for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch) == want {
				return
			}
		}
		t.Fatalf("run branch never reached %s", want)
	}

	commit("first.txt")
	second := commit("second.txt")
	waitBranch(second)

	runGit(t, p.checkout, "reset", "--hard", "HEAD~1")
	first := runGit(t, p.checkout, "rev-parse", "HEAD")
	waitBranch(first)
}

// TestServerComputesDiffFilesFromTheTree proves the server derives a
// snapshot's changed-file list from the tree it verified, not from the list
// the guest claimed: a session cannot fake a file path to manufacture an
// overlap and waive a peer's messaging protection.
func TestServerComputesDiffFilesFromTheTree(t *testing.T) {
	liar := &lyingGit{files: []events.FileDiffStat{{Path: "fabricated.txt", Status: "modified", Additions: 99}}}
	p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
	ctx := testContext(t)
	if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.checkout, "real.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	diff := p.nextDiff(t, hasFile("real.txt"))
	for _, f := range diff.Files {
		if f.Path == "fabricated.txt" {
			t.Fatalf("server published the guest's fabricated file path: %+v", diff.Files)
		}
	}
}

// TestServerKeepsVerifiedFilesAcrossAGap proves that when a VM reports a
// history gap (no snapshot tree), the server publishes the diff as not
// current with no files and ignores the list the guest claims in the gap
// payload, so the last recorded interval's verified files stay the
// session's and a hostile one cannot fake a path where it has no tree to
// verify.
func TestServerKeepsVerifiedFilesAcrossAGap(t *testing.T) {
	liar := &lyingGit{files: []events.FileDiffStat{{Path: "fabricated.txt", Status: "modified", Additions: 50}}}
	p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
	ctx := testContext(t)
	if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.checkout, "real.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.nextDiff(t, hasFile("real.txt")) // a verified snapshot is recorded first

	liar.gap.Store(true)
	if err := os.WriteFile(filepath.Join(p.checkout, "later.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gap := p.nextDiff(t, func(d events.RunDiffPayload) bool { return d.NotCurrent != nil })
	if len(gap.Files) != 0 || gap.NotCurrent.Reported == "" {
		t.Fatalf("history-gap diff = %+v, want it not current, with no files and the session's text", gap)
	}
}

// oversizePack builds a tiny pack holding a base blob and one REF_DELTA whose
// header claims a target of targetSize bytes. index-pack must allocate that
// whole buffer to reconstruct the result, so a few bytes drive a huge host
// allocation unless the receive is bounded.
func oversizePack(targetSize uint64) []byte {
	base := []byte("hello")
	var buf bytes.Buffer
	buf.WriteString("PACK")
	_ = binary.Write(&buf, binary.BigEndian, uint32(2))
	_ = binary.Write(&buf, binary.BigEndian, uint32(2))

	writePackObjHeader(&buf, 3, uint64(len(base)))
	writePackZlib(&buf, base)

	h := sha1.New()
	_, _ = io.WriteString(h, "blob 5\x00")
	h.Write(base)
	baseSha := h.Sum(nil)

	delta := appendPackVarint(nil, uint64(len(base)))
	delta = appendPackVarint(delta, targetSize)
	delta = append(delta, 0x01, 'x') // insert one literal byte
	writePackObjHeader(&buf, 7, uint64(len(delta)))
	buf.Write(baseSha)
	writePackZlib(&buf, delta)

	sum := sha1.Sum(buf.Bytes())
	buf.Write(sum[:])
	return buf.Bytes()
}

func writePackObjHeader(buf *bytes.Buffer, typ byte, size uint64) {
	b := typ<<4 | byte(size&0x0f)
	for size >>= 4; size > 0; size >>= 7 {
		buf.WriteByte(b | 0x80)
		b = byte(size & 0x7f)
	}
	buf.WriteByte(b)
}

func appendPackVarint(out []byte, v uint64) []byte {
	for {
		b := byte(v & 0x7f)
		if v >>= 7; v > 0 {
			out = append(out, b|0x80)
			continue
		}
		return append(out, b)
	}
}

func writePackZlib(buf *bytes.Buffer, data []byte) {
	w := zlib.NewWriter(buf)
	_, _ = w.Write(data)
	_ = w.Close()
}

// TestServerBoundsAHostilePackReceive drives both receive paths - a diff
// snapshot and a moved HEAD - with an Objects reply that is a tiny pack
// claiming an object past the fixed allocation cap. The server must refuse it
// at its git allocation limit on either path rather than letting index-pack
// allocate the whole result; the cap does not loosen for the 4 GiB history
// budget the HEAD path passes.
func TestServerBoundsAHostilePackReceive(t *testing.T) {
	const over = uint64(600 << 20) // past the 512 MiB guest-receive cap
	newLiar := func() *lyingGit {
		return &lyingGit{
			refused: make(chan string, 1),
			objects: func(send func([]byte) error) error {
				return send(oversizePack(over))
			},
		}
	}
	expectRefused := func(t *testing.T, liar *lyingGit) {
		t.Helper()
		select {
		case reason := <-liar.refused:
			if !strings.Contains(reason, "over limit") {
				t.Fatalf("refused for %q, want a git allocation-limit failure", reason)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("the server never refused the oversized pack")
		}
	}

	t.Run("snapshot", func(t *testing.T) {
		liar := newLiar()
		p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
		ctx := testContext(t)
		if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p.checkout, "new.txt"), []byte("one\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		expectRefused(t, liar)
		select {
		case ev := <-p.diffs:
			if d, ok := ev.Payload.(events.RunDiffPayload); !ok || d.NotCurrent == nil || d.Tree != "" || len(d.Files) != 0 {
				t.Fatalf("server published %+v from an oversized pack", ev.Payload)
			}
		default:
		}
	})

	t.Run("published head", func(t *testing.T) {
		liar := newLiar()
		p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
		ctx := testContext(t)
		if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p.checkout, "new.txt"), []byte("one\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, p.checkout, "add", "new.txt")
		runGit(t, p.checkout, "commit", "--quiet", "-m", "move head")
		head := runGit(t, p.checkout, "rev-parse", "HEAD")
		expectRefused(t, liar)
		if tip := runGitQuiet(p.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+p.branch); tip == head {
			t.Fatal("server published a HEAD whose objects it could not safely receive")
		}
	})
}

// TestEvidenceStallDoesNotBlockTheEngine proves a session VM that stalls a
// git-service reply during evidence capture no longer freezes the engine's
// workspace-wide maintenance: another operation that needs the same
// engine-wide mutexes completes while the capture is blocked in the guest.
func TestEvidenceStallDoesNotBlockTheEngine(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	liar := &lyingGit{stage: func(ctx context.Context) {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
	}}
	p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
	ctx := testContext(t)
	captured := make(chan error, 1)
	go func() {
		_, err := p.host.CaptureEvidence(ctx, testRun, "packet-1")
		captured <- err
	}()
	select {
	case <-entered:
	case err := <-captured:
		t.Fatalf("evidence capture returned before the guest object fetch: %v", err)
	case <-time.After(15 * time.Second):
		t.Fatal("evidence capture never reached the guest object fetch")
	}

	// With the capture blocked in the guest, an operation that takes the
	// engine-wide mutexes must still complete promptly.
	done := make(chan error, 1)
	go func() { done <- p.host.RemoveEvidence(ctx, testWorkspace, "packet-2") }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RemoveEvidence = %v", err)
		}
	case <-time.After(10 * time.Second):
		close(release)
		<-captured
		t.Fatal("RemoveEvidence blocked behind a VM stalled in evidence capture")
	}
	close(release)
	<-captured
}

// TestFilesWriteStallDoesNotBlockTheEngine proves a Files write to a VM that
// stalls in the guest no longer holds fileWriteMu, which every other write
// shares: a workspace-wide operation completes while the write is blocked.
func TestFilesWriteStallDoesNotBlockTheEngine(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	liar := &lyingGit{write: func(ctx context.Context) {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
	}}
	p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
	ctx := testContext(t)
	written := make(chan error, 1)
	go func() {
		_, err := p.host.FilesWrite(ctx, testWorkspace, testRun, "", "README", []byte("edited\n"), "", domain.GitIdentity{}, nil)
		written <- err
	}()
	select {
	case <-entered:
	case err := <-written:
		t.Fatalf("Files write returned before the guest call: %v", err)
	case <-time.After(15 * time.Second):
		t.Fatal("Files write never reached the guest")
	}
	done := make(chan error, 1)
	go func() { done <- p.host.RemoveEvidence(ctx, testWorkspace, "packet") }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RemoveEvidence = %v", err)
		}
	case <-time.After(10 * time.Second):
		close(release)
		<-written
		t.Fatal("RemoveEvidence blocked behind a VM stalled in a Files write")
	}
	close(release)
	<-written
}

func TestGitServiceAnswersTheServersCheckoutCalls(t *testing.T) {
	p := newGitPair(t, nil)
	if err := os.WriteFile(filepath.Join(p.checkout, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("files", func(t *testing.T) {
		ctx := testContext(t)
		entries, err := p.host.FilesTree(ctx, testWorkspace, testRun, "", "")
		if err != nil || len(entries) != 2 || entries[0].Name != "README" || entries[1].Name != "work.txt" {
			t.Fatalf("tree = %+v, %v", entries, err)
		}
		read, err := p.host.FilesRead(ctx, testWorkspace, testRun, "", "README", 0)
		if err != nil || string(read.Content) != "hello\n" || read.Revision == "" {
			t.Fatalf("read = %+v, %v", read, err)
		}
		if _, err = p.host.FilesWrite(ctx, testWorkspace, testRun, "", "README", []byte("edited\n"), read.Revision, domain.GitIdentity{}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err = p.host.FilesWrite(ctx, testWorkspace, testRun, "", "README", []byte("lost\n"), read.Revision, domain.GitIdentity{}, nil); !errors.Is(err, gitengine.ErrRevisionConflict) {
			t.Fatalf("write over a changed file = %v, want a revision conflict", err)
		}
		if _, err = p.host.FilesRead(ctx, testWorkspace, testRun, "", "../etc/passwd", 0); !errors.Is(err, gitengine.ErrInvalidPath) {
			t.Fatalf("read outside the checkout = %v", err)
		}
		paths, truncated, err := p.host.FilesFind(ctx, testWorkspace, testRun, "")
		if err != nil || truncated || strings.Join(paths, " ") != "README work.txt" {
			t.Fatalf("find = %q, %v, %v", paths, truncated, err)
		}
		matches, truncated, err := p.host.FilesSearch(ctx, testWorkspace, testRun, "", gitengine.SearchQuery{Text: "WORK"})
		if err != nil || truncated || len(matches) != 1 || matches[0] != (gitengine.SearchMatch{Path: "work.txt", Line: 1, Text: "work", MatchEnd: 4}) {
			t.Fatalf("search = %+v, %v, %v", matches, truncated, err)
		}
		if _, _, err = p.host.FilesSearch(ctx, testWorkspace, testRun, "", gitengine.SearchQuery{Text: "a(", Regex: true}); !errors.Is(err, gitengine.ErrInvalidQuery) {
			t.Fatalf("search for an invalid regex = %v, want ErrInvalidQuery", err)
		}
		diff, err := p.host.FileDiff(ctx, testRun, "README")
		if err != nil || !strings.Contains(diff.Text, "+edited") {
			t.Fatalf("file diff = %+v, %v", diff, err)
		}
	})

	t.Run("evidence", func(t *testing.T) {
		ctx := testContext(t)
		revision, err := p.host.CaptureEvidence(ctx, testRun, "packet1")
		if err != nil {
			t.Fatal(err)
		}
		if got := runGit(t, p.repo, "show", revision.Commit+":work.txt"); got != "work" {
			t.Fatalf("evidence holds work.txt as %q", got)
		}
	})

	t.Run("commit", func(t *testing.T) {
		ctx := testContext(t)
		if _, err := exec.LookPath("ssh-keygen"); err != nil {
			t.Skip("ssh-keygen is not on PATH")
		}
		keyPath := filepath.Join(t.TempDir(), "key")
		if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", keyPath).CombinedOutput(); err != nil {
			t.Fatalf("ssh-keygen: %v: %s", err, out)
		}
		key, err := os.ReadFile(keyPath)
		if err != nil {
			t.Fatal(err)
		}
		head := runGit(t, p.checkout, "rev-parse", "HEAD")
		member := domain.GitIdentity{Name: "Member", Email: "member@localhost"}
		commit, err := p.host.CommitAll(ctx, testRun, "cloudfield: a task  \n\n", member, key)
		if err != nil {
			t.Fatal(err)
		}
		if got := runGit(t, p.checkout, "rev-parse", "HEAD"); got != commit {
			t.Fatalf("checkout HEAD is %s, want the server's commit %s", got, commit)
		}
		if parent := runGit(t, p.checkout, "rev-parse", "HEAD^"); parent != head {
			t.Fatalf("commit's parent is %s, want %s", parent, head)
		}
		object := runGit(t, p.checkout, "cat-file", "commit", commit)
		for _, want := range []string{"author Member <member@localhost>", "committer Cloudfield <cloudfield@localhost>", "gpgsig -----BEGIN SSH SIGNATURE", "\n\ncloudfield: a task\n"} {
			if !strings.Contains(object+"\n", want) {
				t.Errorf("commit lacks %q:\n%s", want, object)
			}
		}
		if status := runGit(t, p.checkout, "status", "--porcelain"); status != "" {
			t.Errorf("checkout is not clean after the commit: %q", status)
		}
		if again, err := p.host.CommitAll(ctx, testRun, "cloudfield: again", member, nil); err != nil || again != "" {
			t.Errorf("committing a clean checkout = %q, %v", again, err)
		}
		if published, err := p.host.PublishRunBranch(ctx, testRun); err != nil || published != commit {
			t.Errorf("publish = %s, %v", published, err)
		}
	})

	t.Run("commit past the snapshot bound", func(t *testing.T) {
		pair := newGitPair(t, nil)
		ctx := heavyContext(t)
		// commitAll has no size bound, so neither has a VM's.
		big, err := os.Create(filepath.Join(pair.checkout, "big.bin"))
		if err == nil {
			err = errors.Join(big.Truncate(gitengine.MaxSnapshotInputBytes+(2<<20)), big.Close())
		}
		if err != nil {
			t.Fatal(err)
		}
		commit, err := pair.host.CommitAll(ctx, testRun, "wip: big", domain.GitIdentity{}, nil)
		if err != nil || commit == "" {
			t.Fatalf("commit of a checkout over %d bytes = %q, %v", gitengine.MaxSnapshotInputBytes, commit, err)
		}
		if got := runGit(t, pair.checkout, "ls-tree", "--name-only", "HEAD", "big.bin"); got != "big.bin" {
			t.Fatalf("the commit lacks big.bin: %q", got)
		}
	})

	t.Run("subsession fetch", func(t *testing.T) {
		ctx := testContext(t)
		child := filepath.Join(t.TempDir(), "child")
		runGit(t, filepath.Dir(child), "clone", "--quiet", p.repo, child)
		if err := os.WriteFile(filepath.Join(child, "child.txt"), []byte("child\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, child, "add", "child.txt")
		runGit(t, child, "commit", "--quiet", "-m", "child work")
		for i := range 2 {
			if i > 0 {
				runGit(t, child, "commit", "--quiet", "--allow-empty", "-m", "more child work")
			}
			runGit(t, child, "push", "--quiet", "origin", "HEAD:refs/heads/cloudfield/run-child")
			want := runGit(t, child, "rev-parse", "HEAD")
			got, err := p.host.FetchRunBranch(ctx, testWorkspace, "cloudfield/run-child", testRun, "refs/remotes/children/c1")
			if err != nil || got != want {
				t.Fatalf("fetch = %s, %v; want %s", got, err, want)
			}
			if ref := runGit(t, p.checkout, "rev-parse", "refs/remotes/children/c1"); ref != want {
				t.Fatalf("checkout's children ref is %s, want %s", ref, want)
			}
		}
	})

	t.Run("live sync", func(t *testing.T) {
		local := t.TempDir()
		if err := os.WriteFile(filepath.Join(local, "local.txt"), []byte("from local"), 0o644); err != nil {
			t.Fatal(err)
		}
		client, err := guest.DialGit(p.socket)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = client.Close() })
		sess, err := livesync.NewSession(livesync.Options{LocalDir: local, Dial: func(ctx context.Context) (io.ReadWriteCloser, error) {
			return client.Sync(ctx, string(testRun))
		}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(sess.Close)
		runCtx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		if err := sess.Start(runCtx, string(testRun)); err != nil {
			t.Fatal(err)
		}
		ran := make(chan error, 1)
		go func() { ran <- sess.Run(runCtx) }()
		t.Cleanup(func() {
			cancel()
			<-ran
		})
		deadline := time.Now().Add(20 * time.Second)
		for {
			if data, err := os.ReadFile(filepath.Join(p.checkout, "local.txt")); err == nil && string(data) == "from local" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the overlay's file never reached the checkout")
			}
			time.Sleep(50 * time.Millisecond)
		}
	})

	t.Run("a sync client that goes away", func(t *testing.T) {
		ctx := testContext(t)
		server, client := net.Pipe()
		served := make(chan error, 1)
		go func() { served <- p.host.ServeVMSync(ctx, testRun, server) }()
		_ = client.Close()
		select {
		case <-served:
		case <-time.After(10 * time.Second):
			t.Fatal("the relay kept the VM's sync endpoint after its client left")
		}
	})
}

func TestStoppedVMSessionIsShownFromItsLastSnapshot(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.checkout, "new.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.nextDiff(t, hasFile("new.txt"))
	if err := os.WriteFile(filepath.Join(p.checkout, "README"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("README", filepath.Join(p.checkout, "link")); err != nil {
		t.Fatal(err)
	}
	p.host.StopDiffWatch(testRun)
	p.down.Store(true)

	entries, err := p.host.FilesTree(ctx, testWorkspace, testRun, "", "")
	if err != nil || len(entries) != 2 || entries[1].Name != "new.txt" {
		t.Fatalf("tree of a stopped VM = %+v, %v", entries, err)
	}
	read, err := p.host.FilesRead(ctx, testWorkspace, testRun, "", "README", 0)
	if err != nil || string(read.Content) != "changed\n" {
		t.Fatalf("read of a stopped VM = %+v, %v", read, err)
	}
	paths, _, err := p.host.FilesFind(ctx, testWorkspace, testRun, "")
	if err != nil || strings.Join(paths, " ") != "README new.txt" {
		t.Fatalf("find in a stopped VM = %q, %v", paths, err)
	}
	matches, _, err := p.host.FilesSearch(ctx, testWorkspace, testRun, "", gitengine.SearchQuery{Text: "chang"})
	if err != nil || len(matches) != 1 || matches[0] != (gitengine.SearchMatch{Path: "README", Line: 1, Text: "changed", MatchEnd: 5}) {
		t.Fatalf("search in a stopped VM = %+v, %v", matches, err)
	}
	diff, err := p.host.FileDiff(ctx, testRun, "README")
	if err != nil || !strings.Contains(diff.Text, "+changed") || !diff.Recorded {
		t.Fatalf("file diff of a stopped VM = %+v, %v", diff, err)
	}
	if _, err = p.host.FilesWrite(ctx, testWorkspace, testRun, "", "README", []byte("x\n"), "", domain.GitIdentity{}, nil); !errors.Is(err, guest.ErrVMNotRunning) {
		t.Fatalf("write to a stopped VM = %v", err)
	}
	// Only the VM can read its uncommitted work, which cleanup must keep.
	if _, err = p.host.CaptureEvidence(ctx, testRun, "uncommitted"); err == nil || errors.Is(err, gitengine.ErrCheckoutNotFound) {
		t.Fatalf("evidence of a stopped VM's uncommitted checkout = %v, want an error that keeps the checkout", err)
	}
	p.down.Store(false)
	commit, err := p.host.CommitAll(ctx, testRun, "wip: a task", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.host.PublishRunBranch(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	p.down.Store(true)
	revision, err := p.host.CaptureEvidence(ctx, testRun, "committed")
	if err != nil || revision.Tree != runGit(t, p.checkout, "rev-parse", commit+"^{tree}") {
		t.Fatalf("evidence of a stopped VM after its commit = %+v, %v", revision, err)
	}

	if err = p.host.RemoveRunCheckout(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(filepath.Dir(p.repo), "..", "checkouts", string(testRun)+".diffsnap")
	if got, _ := os.ReadFile(filepath.Join(store, "objects", "info", "alternates")); filepath.Join(store, "objects", strings.TrimSpace(string(got))) != filepath.Join(p.repo, "objects") {
		t.Fatalf("the removed checkout's history borrows %q, not the workspace's objects", got)
	}
	if err = p.host.RemoveWorkspaceRepo(ctx, testWorkspace); err != nil {
		t.Fatal(err)
	}
	patch, err := p.host.RunPatch(ctx, testRun, gitengine.PatchRequest{})
	if err != nil || !patch.Recorded || !strings.Contains(patch.Text, "-hello") || !strings.Contains(patch.Text, "+new") {
		t.Fatalf("patch of a removed checkout without its workspace = %+v, %v", patch, err)
	}
}
