//go:build linux

package teamend

import (
	"context"
	"errors"
	"io"
	"net"
	"sync/atomic"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/fleetsession"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
	"github.com/3xDevOps/cloudfield/internal/hostlink/chanconn"
	"github.com/3xDevOps/cloudfield/internal/hosttunnel"
)

// git serves the git service of the VM target names to the controller,
// on the stream: only for a session the link may reach at the generation
// its disks are bound to, and through a relay that knows the session by
// its own ID alone. The checkout's key on this machine never crosses.
func (t *tunnel) git(ctx context.Context, nc ssh.NewChannel, target hosttunnel.Target) {
	dialer, ok := t.guests.(hosttunnel.Dialer)
	team, err := t.streams.Stage.Sessions.Team(fleetsession.WithLink(ctx, t.link))
	if err != nil || !ok {
		_ = nc.Reject(ssh.Prohibited, "no such session")
		return
	}
	held, err := t.streams.Stage.Disks.Held(team, target.RunID, target.Generation)
	if err != nil || held.Run != target.RunID || held.Checkout.Key == "" || held.Checkout.Key == target.RunID {
		_ = nc.Reject(ssh.Prohibited, "no such session")
		return
	}
	vm, err := dialer.DialGuest(ctx, target.RunID, target.Generation, guest.GitPort)
	if err != nil {
		_ = nc.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	defer func() { _ = vm.Close() }()
	var used atomic.Bool
	client, err := grpc.NewClient("passthrough:///guest",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			if used.Swap(true) {
				return nil, errors.New("the VM's stream is closed")
			}
			return vm, nil
		}))
	if err != nil {
		_ = nc.Reject(ssh.ConnectionFailed, "this machine cannot reach the session's VM")
		return
	}
	defer func() { _ = client.Close() }()
	ch, reqs, err := nc.Accept()
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	conn := chanconn.New(ch, streamAddr{}, streamAddr{})
	srv := grpc.NewServer()
	guestpb.RegisterGitServer(srv, &relay{logical: target.RunID, physical: held.Checkout.Key, git: guestpb.NewGitClient(client)})
	go func() { _ = srv.Serve(chanconn.Listen(conn)) }()
	select {
	case <-ctx.Done():
	case <-conn.Done():
	}
	srv.Stop()
	_ = ch.Close()
}

// relay is the git service of one VM as its controller reaches it: the
// five calls a recovery makes, each for the session's own ID, which the
// relay gives the guest as the machine's key. Any other key is refused as
// unknown, the machine's own included, and every other call is
// unimplemented.
type relay struct {
	guestpb.UnimplementedGitServer
	logical, physical string
	git               guestpb.GitClient
}

func (r *relay) key(key string) (string, error) {
	if key != r.logical {
		return "", status.Error(codes.NotFound, "no such checkout")
	}
	return r.physical, nil
}

func (r *relay) Setup(ctx context.Context, req *guestpb.SetupRequest) (*guestpb.SetupReply, error) {
	if len(req.GetCheckouts()) != 1 {
		return nil, status.Error(codes.InvalidArgument, "a session on a worker has one checkout")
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

func (r *relay) Stage(ctx context.Context, req *guestpb.StageRequest) (*guestpb.StageReply, error) {
	var err error
	if req.Key, err = r.key(req.GetKey()); err != nil {
		return nil, err
	}
	return r.git.Stage(ctx, req)
}

func (r *relay) ApplyTree(ctx context.Context, req *guestpb.ApplyTreeRequest) (*guestpb.ApplyTreeReply, error) {
	var err error
	if req.Key, err = r.key(req.GetKey()); err != nil {
		return nil, err
	}
	return r.git.ApplyTree(ctx, req)
}

func (r *relay) Carry(req *guestpb.CarryRequest, out guestpb.Git_CarryServer) error {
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
func (r *relay) Install(in guestpb.Git_InstallServer) error {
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
