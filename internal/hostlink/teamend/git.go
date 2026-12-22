//go:build linux

package teamend

import (
	"context"
	"errors"
	"net"
	"sync/atomic"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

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
		}),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(guest.MaxPatchBytes+64<<10)))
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
	srv := grpc.NewServer(grpc.MaxRecvMsgSize(guestRequestBytes))
	guestpb.RegisterGitServer(srv, &relay{logical: target.RunID, physical: held.Checkout.Key, git: guestpb.NewGitClient(client)})
	go func() { _ = srv.Serve(chanconn.Listen(conn)) }()
	select {
	case <-ctx.Done():
	case <-conn.Done():
	}
	srv.Stop()
	_ = ch.Close()
}

// guestRequestBytes bounds one message of the controller, as the guest's
// own git service bounds it.
const guestRequestBytes = 8 << 20
