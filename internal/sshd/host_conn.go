package sshd

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc/metadata"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/chanconn"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// HostConn is one control connection of a host that said Hello, with the
// calls of the down channel the host opened on that very connection. It
// never answers for a later connection of the same host: whatever admits
// a connection holds the HostConn it admitted, and nothing it sends then
// reaches a connection it did not.
type HostConn struct {
	s     *Server
	id    domain.HostID
	c     *hostConn
	calls hostpb.HostClient
	// worker is set for the connection of a certified worker, which has
	// no host record: id is empty, and the calls are the worker's.
	worker *workerLink
}

// HostConn returns the connection host is linked on now, once it has its
// down channel, and nil before.
func (s *Server) HostConn(host domain.HostID) *HostConn {
	c, calls := s.hosts.current(host)
	if c == nil || calls == nil {
		return nil
	}
	return &HostConn{s: s, id: host, c: c, calls: calls}
}

// Host is the host the connection authenticated as, and empty for a
// certified worker, which has no host record.
func (h *HostConn) Host() domain.HostID { return h.id }

// Current reports whether h is still the connection its host is linked on.
func (h *HostConn) Current() bool {
	if h.worker != nil {
		return !h.worker.ended.Load()
	}
	return h.s.hosts.isCurrent(h.id, h.c)
}

// Same reports whether o is the same connection.
func (h *HostConn) Same(o *HostConn) bool { return o != nil && h.c == o.c }

// Abort closes the connection.
func (h *HostConn) Abort() { h.c.abort() }

// PeerKey is the key the host signed this connection's handshake with,
// and nil for one that is no Ed25519 key.
func (h *HostConn) PeerKey() ed25519.PublicKey {
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(h.c.sconn.Permissions.Extensions[hostKeyExtension]))
	if err != nil {
		return nil
	}
	held, ok := key.(ssh.CryptoPublicKey)
	if !ok {
		return nil
	}
	public, _ := held.CryptoPublicKey().(ed25519.PublicKey)
	return public
}

// OpenGuest opens a guest stream on this very connection, with extra as
// its payload, and on none after it stopped being its host's. ctx bounds
// the wait for the host's answer.
func (h *HostConn) OpenGuest(ctx context.Context, extra []byte) (ssh.Channel, error) {
	if !h.Current() {
		return nil, ErrHostNotLinked
	}
	return openGuest(ctx, h.c.sconn, extra)
}

// openGuest opens a guest stream on conn within ctx's time.
func openGuest(ctx context.Context, conn ssh.Conn, extra []byte) (ssh.Channel, error) {
	return openGuestStream(ctx, conn, extra, nil)
}

func openGuestStream(ctx context.Context, conn ssh.Conn, extra []byte, closed chan struct{}) (ssh.Channel, error) {
	type opened struct {
		ch  ssh.Channel
		err error
	}
	extra = bytes.Clone(extra)
	done := make(chan opened, 1)
	go func() {
		ch, reqs, err := conn.OpenChannel(hostproto.ChannelGuest, extra)
		var refused *ssh.OpenChannelError
		switch {
		case err == nil:
			// SSH closes the request queue with the channel. Observe
			// that end without taking any of the caller's reply bytes.
			go func() {
				ssh.DiscardRequests(reqs)
				if closed != nil {
					close(closed)
				}
			}()
		case !errors.As(err, &refused):
			// The connection ended before the machine said yes or no.
			err = fmt.Errorf("%w: it does not answer, its connection was cut: %w", ErrHostNotLinked, err)
		}
		done <- opened{ch, err}
	}()
	select {
	case o := <-done:
		return o.ch, o.err
	case <-ctx.Done():
		go func() {
			if o := <-done; o.ch != nil {
				_ = o.ch.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

// guestTarget is hosttunnel.Target, the payload of a guest stream into a
// VM. That package's tests import this one, so it is not imported here.
type guestTarget struct {
	RunID      string `json:"run_id"`
	Generation int64  `json:"generation"`
	Port       uint32 `json:"port"`
}

// DialGuest connects to port in the VM of run at generation, on this very
// connection. The worker refuses a VM its record of this connection's
// controller does not hold at that generation.
func (h *HostConn) DialGuest(ctx context.Context, run string, generation int64, port uint32) (net.Conn, error) {
	target, err := json.Marshal(guestTarget{RunID: run, Generation: generation, Port: port})
	if err != nil {
		return nil, err
	}
	ch, err := h.OpenGuest(ctx, target)
	if err != nil {
		return nil, err
	}
	return chanconn.New(ch, h.c.sconn.LocalAddr(), h.c.sconn.RemoteAddr()), nil
}

// Admitted asks the worker, on this very connection, what it answered the
// first create of run's generation with. Anything but a whole answer is an
// error.
func (h *HostConn) Admitted(ctx context.Context, run string, generation int64) (workercheck.Admission, error) {
	return h.admission(ctx, linkwire.AskAdmitted, run, generation)
}

// Made is Admitted answered only where the worker would first start the
// VM that create made: an error says nothing of what the worker holds.
func (h *HostConn) Made(ctx context.Context, run string, generation int64) (workercheck.Admission, error) {
	return h.admission(ctx, linkwire.AskMade, run, generation)
}

func (h *HostConn) admission(ctx context.Context, asked int, run string, generation int64) (workercheck.Admission, error) {
	none := workercheck.Admission{}
	ask, err := json.Marshal(linkwire.AdmissionAsk{Admission: asked, Run: run, Generation: generation})
	if err != nil {
		return none, err
	}
	ch, err := h.OpenGuest(ctx, ask)
	if err != nil {
		return none, err
	}
	defer func() { _ = ch.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = ch.Close() })
	defer stop()
	var admission workercheck.Admission
	if err = linkwire.ReadFrame(ch, &admission); err != nil {
		return none, fmt.Errorf("the worker did not answer its admission of %s generation %d: %w", run, generation, err)
	}
	return admission, nil
}

// client is the calls of this very connection, while it is the one they
// were bound to.
func (h *HostConn) client() (hostpb.HostClient, error) {
	calls := h.calls
	if h.worker != nil {
		calls = h.worker.client()
	}
	if calls == nil || !h.Current() {
		return nil, fmt.Errorf("%w: the connection the call was bound to is no longer the host's, or has no down channel", ErrHostNotLinked)
	}
	return calls, nil
}

// Call sends a call of the Host service on the down channel of this very
// connection.
func (h *HostConn) Call(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	calls, err := h.client()
	if err != nil {
		return nil, err
	}
	return calls.Call(ctx, req)
}

// Create sends req as a create under a serve order, with the statement
// the controller signed for it.
func (h *HostConn) Create(ctx context.Context, statement string, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	return h.Call(metadata.AppendToOutgoingContext(ctx, linkwire.StatementKey, statement), req)
}

// FirstBoot sends req as the first boot of a VM that a create under a
// serve order made.
func (h *HostConn) FirstBoot(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	return h.Call(metadata.AppendToOutgoingContext(ctx, linkwire.FirstBootKey, "1"), req)
}

// Egress sets the egress list of one VM on the down channel of this very
// connection.
func (h *HostConn) Egress(ctx context.Context, req *hostpb.EgressRequest) (*hostpb.EgressReply, error) {
	calls, err := h.client()
	if err != nil {
		return nil, err
	}
	return calls.Egress(ctx, req)
}

// List reads the VMs the host answers this connection for.
func (h *HostConn) List(ctx context.Context) (*hostpb.ListReply, error) {
	calls, err := h.client()
	if err != nil {
		return nil, err
	}
	return calls.List(ctx, &hostpb.ListRequest{})
}

// Linked returns nil once this connection has its down channel, and an
// error when ctx ended or the connection did before that.
func (h *HostConn) Linked(ctx context.Context) error {
	if h.worker == nil {
		_, err := h.client()
		return err
	}
	if h.worker.ended.Load() {
		return ErrHostNotLinked
	}
	select {
	case <-h.worker.linked:
		return nil
	case <-h.worker.gone:
		return ErrHostNotLinked
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Thaw lifts the hold on the VMs the worker has for this connection's
// controller. A controller thaws after each link opens, before it creates
// or boots anything on it.
func (h *HostConn) Thaw(ctx context.Context) error {
	calls, err := h.client()
	if err != nil {
		return err
	}
	_, err = calls.Group(ctx, &hostpb.GroupRequest{Action: "thaw"})
	return err
}
