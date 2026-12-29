package hostlink

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/chanconn"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
)

// dialTimeout bounds a TCP dial and the SSH handshake after it.
const dialTimeout = 15 * time.Second

// Refused is an answer from the primary, or about it, that dialing again
// soon would not change: an unknown or removed key, a protocol below the
// minimum, a second copy of the key, a primary whose key is not the one
// the join code named. Every other failure is the primary not being
// reachable.
type Refused struct{ Reason string }

func (r *Refused) Error() string { return r.Reason }

func refused(format string, args ...any) error { return &Refused{Reason: fmt.Sprintf(format, args...)} }

var errWrongPrimary = errors.New("wrong primary key")

// dial opens an SSH connection to the primary at addr as a host, checking
// before it authenticates that the primary's key is the one serverID
// names.
func dial(ctx context.Context, addr, serverID string, signer ssh.Signer) (*ssh.Client, error) {
	client, _, err := dialKey(ctx, addr, serverID, hostproto.UserLink, signer, nil)
	return client, err
}

// dialKey is dial, and returns that key too. proved, when not nil, runs
// once the primary proved its key and before this machine shows its own; its
// error ends the dial.
func dialKey(ctx context.Context, addr, serverID, user string, signer ssh.Signer, proved func() error) (client *ssh.Client, primary ssh.PublicKey, err error) {
	d := net.Dialer{Timeout: dialTimeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	var banner strings.Builder
	cfg := &ssh.ClientConfig{
		User: user,
		Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if !edgeproto.HostKeyMatches(key, serverID) {
				return errWrongPrimary
			}
			primary = key
			if proved != nil {
				return proved()
			}
			return nil
		},
		BannerCallback: func(m string) error {
			banner.WriteString(m)
			return nil
		},
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(dialTimeout))
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		_ = conn.Close()
		if errors.Is(err, errWrongPrimary) {
			return nil, nil, refused("the machine at %s is not the main machine the join code named (server id %s)", addr, serverID)
		}
		if text := strings.TrimSpace(banner.String()); text != "" {
			return nil, nil, &Refused{Reason: text}
		}
		return nil, nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return ssh.NewClient(c, chans, reqs), primary, nil
}

// openChannel opens one of the link's channels; a refusal from the
// primary comes back as Refused.
func openChannel(client *ssh.Client, kind string) (ssh.Channel, error) {
	stalled := time.AfterFunc(dialTimeout, func() { _ = client.Close() })
	ch, reqs, err := client.OpenChannel(kind, nil)
	if !stalled.Stop() {
		return nil, fmt.Errorf("the main machine did not answer opening %s within %s", kind, dialTimeout)
	}
	var open *ssh.OpenChannelError
	if errors.As(err, &open) && open.Reason == ssh.Prohibited {
		return nil, &Refused{Reason: open.Message}
	}
	if err != nil {
		return nil, err
	}
	go ssh.DiscardRequests(reqs)
	return ch, nil
}

// primaryClient is a gRPC client of hostpb.Primary over the control
// channel of client.
func primaryClient(client *ssh.Client) (hostpb.PrimaryClient, func(), error) {
	ch, err := openChannel(client, hostproto.ChannelControl)
	if err != nil {
		return nil, nil, err
	}
	gc, err := chanconn.Client(chanconn.New(ch, client.LocalAddr(), client.RemoteAddr()))
	if err != nil {
		_ = ch.Close()
		return nil, nil, err
	}
	return hostpb.NewPrimaryClient(gc), func() { _ = gc.Close() }, nil
}

// callError turns a refusal the primary answers a call with into Refused.
func callError(err error) error {
	switch status.Code(err) {
	case codes.FailedPrecondition, codes.PermissionDenied:
		return &Refused{Reason: status.Convert(err).Message()}
	}
	return err
}

// hello says Hello and checks the primary's answer.
func hello(ctx context.Context, pc hostpb.PrimaryClient, release, hostname, bootID string) (*hostpb.HelloReply, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	reply, err := pc.Hello(ctx, &hostpb.HelloRequest{Protocol: hostproto.Version, MinProtocol: hostproto.MinVersion,
		Release: release, Hostname: hostname, BootId: bootID})
	if err != nil {
		return nil, callError(err)
	}
	if reply.GetMinProtocol() > hostproto.Version {
		return nil, refused("the main machine needs host protocol %d and this machine speaks %d: update this machine", reply.GetMinProtocol(), hostproto.Version)
	}
	if err := hostproto.CheckVersion(int(reply.GetProtocol())); err != nil {
		return nil, refused("the main machine speaks host protocol %d and this machine needs at least %d: update the main machine", reply.GetProtocol(), hostproto.MinVersion)
	}
	return reply, nil
}
