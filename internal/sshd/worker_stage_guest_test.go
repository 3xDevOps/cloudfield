//go:build linux

package sshd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/hosttunnel"
	"github.com/3xDevOps/cloudfield/internal/workerrecovery"
	"github.com/3xDevOps/cloudfield/internal/workerreplace"
)

var _ workerreplace.Worker = (*stageWorker)(nil)

// The test carries the ID of a create's statement and the mark of a
// first boot as metadata of the existing Host.Call. Nothing outside this
// test reads either.
const (
	stageStatementKey = "cloudfield-test-stage-statement"
	stageFirstBootKey = "cloudfield-test-stage-first-boot"
)

// stageChannel is a guest stream as the connection gRPC runs on. It has
// no deadlines: each call has its context.
type stageChannel struct {
	ssh.Channel
	closed func()
}

type stageAddr struct{}

func (stageAddr) Network() string { return "ssh" }
func (stageAddr) String() string  { return "guest-stream" }

func (c stageChannel) Close() error {
	if c.closed != nil {
		c.closed()
	}
	return c.Channel.Close()
}
func (stageChannel) LocalAddr() net.Addr              { return stageAddr{} }
func (stageChannel) RemoteAddr() net.Addr             { return stageAddr{} }
func (stageChannel) SetDeadline(time.Time) error      { return nil }
func (stageChannel) SetReadDeadline(time.Time) error  { return nil }
func (stageChannel) SetWriteDeadline(time.Time) error { return nil }

// Guest has the destination make the session's VM under the create's
// statement and start it for the first time with its agent held, and
// returns its git service as the connection of the admitted link reaches
// it. Every stream of that service is opened on that one connection,
// after the same checks as a stage.
func (w *stageWorker) Guest(ctx context.Context, dst workerrecovery.Target) (workerreplace.Guest, error) {
	h, err := w.header("guest", dst)
	if err != nil {
		return nil, err
	}
	on, err := w.current(ctx)
	if err != nil {
		return nil, err
	}
	for _, mark := range []string{stageStatementKey, stageFirstBootKey} {
		req := &hostpb.CallRequest{OpId: mark + "-" + h.Create, RunId: h.Run, Generation: h.Generation}
		if _, err = on.Calls().Call(metadata.AppendToOutgoingContext(ctx, mark, h.Create), req); err != nil {
			return nil, err
		}
		if again, checkErr := w.current(ctx); checkErr != nil || !again.Same(on) {
			return nil, errors.Join(checkErr, errStageMoved)
		}
	}
	target, err := json.Marshal(hosttunnel.Target{RunID: h.Run, Generation: h.Generation, Port: guest.GitPort})
	if err != nil {
		return nil, err
	}
	git, err := guest.NewGit(func(dialCtx context.Context) (net.Conn, error) {
		again, checkErr := w.current(dialCtx)
		if checkErr != nil || !again.Same(on) {
			return nil, errors.Join(checkErr, errStageMoved)
		}
		ch, openErr := on.OpenGuest(target)
		if openErr != nil {
			return nil, openErr
		}
		return stageChannel{Channel: ch}, nil
	})
	if err != nil {
		return nil, err
	}
	return &stageGuest{w: w, run: dst.Source.Run, git: git}, nil
}

// stageGuest is the held VM of one replacement. Its checkout has the
// session's own ID on every call: the worker's end gives it its own.
type stageGuest struct {
	w   *stageWorker
	run domain.RunID
	git *guest.Git
}

func (g *stageGuest) Git() *guest.Git { return g.git }

func (g *stageGuest) Setup(ctx context.Context, head string) error {
	c := g.w.checkout
	_, err := g.git.Setup(ctx, []guest.Checkout{{
		Key: string(g.run), Branch: c.GetBranch(), Base: c.GetCommit(), BaseBranch: c.GetBaseBranch(),
		UID: int(c.GetUid()), GID: int(c.GetGid()), Head: head,
	}})
	return err
}

func (g *stageGuest) Apply(ctx context.Context, key domain.RunID, head, tree string) error {
	if key != g.run {
		return fmt.Errorf("the held VM is session %s's, not %s's", g.run, key)
	}
	return g.git.ApplyTree(ctx, string(key), head, tree)
}

func (g *stageGuest) Close() error { return g.git.Close() }

// stageVM is a session VM as the worker's end stands it in: what the
// machine made under one create, and the git service of its guest. In it
// the checkout has the machine's own key.
type stageVM struct {
	generation int64
	create     string
	booted     bool
	git        guestpb.GitClient
}

// stageVMs is the VMs of one machine by the machine's key of each, which
// carries its team.
type stageVMs struct {
	mu  sync.Mutex
	vms map[string]*stageVM
}

// of is the VM of physical at generation, once it booted.
func (v *stageVMs) of(physical string, generation int64) (*stageVM, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if m := v.vms[physical]; m != nil && m.generation == generation && m.booted {
		return m, nil
	}
	return nil, errors.New("no such session")
}

// physical is the machine's own key of the checkout of the end's team's
// session run at generation: the one its bound disks record, and no
// other.
func (e *stageEnd) physical(run string, generation int64) (string, string, error) {
	held, err := e.disks.Held(e.team, run, generation)
	if err != nil {
		return "", "", err
	}
	if held.Run != run || held.Checkout.Key == "" || held.Checkout.Key == run {
		return "", "", fmt.Errorf("the disks of session %s are bound under key %q", run, held.Checkout.Key)
	}
	return held.Checkout.Key, held.Create, nil
}

// Call answers the two calls of a replacement's VM: made under the
// statement of exactly the create its disks are bound to, then booted
// once, held. git is the guest the machine's engine would start.
func (e *stageEnd) Call(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	physical, create, err := e.physical(req.GetRunId(), req.GetGeneration())
	if err != nil {
		return nil, status.Error(codes.NotFound, "no such session")
	}
	e.vms.mu.Lock()
	defer e.vms.mu.Unlock()
	m := e.vms.vms[physical]
	switch {
	case len(md.Get(stageStatementKey)) == 1 && md.Get(stageStatementKey)[0] == create && (m == nil || m.create == create):
		if m == nil {
			e.vms.vms[physical] = &stageVM{generation: req.GetGeneration(), create: create, git: e.guests[physical]}
		}
	case len(md.Get(stageFirstBootKey)) == 1 && m != nil && m.create == md.Get(stageFirstBootKey)[0] && m.generation == req.GetGeneration():
		m.booted = true
	default:
		return nil, status.Error(codes.FailedPrecondition, "refused")
	}
	return &hostpb.CallReply{OpId: req.GetOpId()}, nil
}

// guestStream serves the git service of the VM a stream names to the
// controller, on the stream: only for a session of the end's own team at
// the generation its disks are bound to, only its git port, and through
// a relay that knows the session by its own ID alone.
func (e *stageEnd) guestStream(ctx context.Context, nc ssh.NewChannel) {
	var t hosttunnel.Target
	if err := json.Unmarshal(nc.ExtraData(), &t); err != nil || t.Port != guest.GitPort {
		_ = nc.Reject(ssh.Prohibited, "not a stream this end takes")
		return
	}
	physical, _, err := e.physical(t.RunID, t.Generation)
	var m *stageVM
	if err == nil {
		m, err = e.vms.of(physical, t.Generation)
	}
	if err != nil {
		_ = nc.Reject(ssh.Prohibited, "no such session")
		return
	}
	ch, reqs, err := nc.Accept()
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	srv := grpc.NewServer()
	guestpb.RegisterGitServer(srv, &stageRelay{logical: t.RunID, physical: physical, git: m.git})
	lis := &stageListener{conn: make(chan net.Conn, 1), done: make(chan struct{})}
	lis.conn <- stageChannel{Channel: ch, closed: lis.end}
	stop := context.AfterFunc(ctx, lis.end)
	defer stop()
	_ = srv.Serve(lis)
	srv.Stop()
}

// stageListener gives gRPC the one connection of a stream and ends with
// it.
type stageListener struct {
	conn chan net.Conn
	done chan struct{}
	once sync.Once
}

func (l *stageListener) end() { l.once.Do(func() { close(l.done) }) }

func (l *stageListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conn:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *stageListener) Close() error {
	l.end()
	return nil
}

func (*stageListener) Addr() net.Addr { return stageAddr{} }

// stageRelay is the git service of one VM as a controller's recovery
// reaches it: the five calls a recovery makes, each for the session's own
// ID, which the relay gives the guest as the machine's key. Any other key
// is refused as unknown, the machine's own included, and every other
// call is unimplemented.
type stageRelay struct {
	guestpb.UnimplementedGitServer
	logical, physical string
	git               guestpb.GitClient
}

func (r *stageRelay) key(key string) (string, error) {
	if key != r.logical {
		return "", status.Error(codes.NotFound, "no such checkout")
	}
	return r.physical, nil
}

func (r *stageRelay) Setup(ctx context.Context, req *guestpb.SetupRequest) (*guestpb.SetupReply, error) {
	if len(req.GetCheckouts()) != 1 {
		return nil, status.Error(codes.InvalidArgument, "a replacement has one checkout")
	}
	var err error
	if req.Checkouts[0].Key, err = r.key(req.Checkouts[0].GetKey()); err != nil {
		return nil, err
	}
	reply, err := r.git.Setup(ctx, req)
	if err != nil {
		return nil, err
	}
	for _, reset := range reply.GetResets() {
		if reset.GetKey() != r.physical {
			return nil, status.Error(codes.Internal, "the guest answered for another checkout")
		}
		reset.Key = r.logical
	}
	return reply, nil
}

func (r *stageRelay) Stage(ctx context.Context, req *guestpb.StageRequest) (*guestpb.StageReply, error) {
	var err error
	if req.Key, err = r.key(req.GetKey()); err != nil {
		return nil, err
	}
	return r.git.Stage(ctx, req)
}

func (r *stageRelay) ApplyTree(ctx context.Context, req *guestpb.ApplyTreeRequest) (*guestpb.ApplyTreeReply, error) {
	var err error
	if req.Key, err = r.key(req.GetKey()); err != nil {
		return nil, err
	}
	return r.git.ApplyTree(ctx, req)
}

func (r *stageRelay) Carry(req *guestpb.CarryRequest, out guestpb.Git_CarryServer) error {
	var err error
	if req.Key, err = r.key(req.GetKey()); err != nil {
		return err
	}
	in, err := r.git.Carry(out.Context(), req)
	if err != nil {
		return err
	}
	for {
		reply, recvErr := in.Recv()
		if errors.Is(recvErr, io.EOF) {
			return nil
		}
		if recvErr != nil {
			return recvErr
		}
		if err = out.Send(reply); err != nil {
			return err
		}
	}
}

// Install passes the chunks on. Only the first names the checkout.
func (r *stageRelay) Install(in guestpb.Git_InstallServer) error {
	out, err := r.git.Install(in.Context())
	if err != nil {
		return err
	}
	for first := true; ; first = false {
		chunk, recvErr := in.Recv()
		if errors.Is(recvErr, io.EOF) {
			break
		}
		if recvErr != nil {
			return recvErr
		}
		if first {
			if chunk.Key, err = r.key(chunk.GetKey()); err != nil {
				return err
			}
		} else if chunk.GetKey() != "" {
			return status.Error(codes.InvalidArgument, "a later chunk names a checkout")
		}
		if err = out.Send(chunk); err != nil {
			break
		}
	}
	reply, err := out.CloseAndRecv()
	if err != nil {
		return err
	}
	return in.SendAndClose(reply)
}
