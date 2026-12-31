package sshd

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"io"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/hostlink/chanconn"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
)

type copyMatch struct {
	peer, nonce [32]byte
}

type pendingCopy struct {
	owner  *HostConn
	ctx    context.Context
	ready  chan linkwire.CopyStream
	closed <-chan struct{}
}

// OpenCopyControl also signals when the worker ends just this stage or
// export, even while its admitted connection stays up.
func (h *HostConn) OpenCopyControl(ctx context.Context, extra []byte) (ssh.Channel, <-chan struct{}, error) {
	if !h.Current() {
		return nil, nil, ErrHostNotLinked
	}
	closed := make(chan struct{})
	ch, err := openGuestStream(ctx, h.c.sconn, extra, closed)
	return ch, closed, err
}

// Copies is bound to the stage or export stream opened on h after its
// admission check. Only that stream conveys the single-use rendezvous.
func (h *HostConn) Copies(scope workeradmission.Scope, control io.Writer, closed <-chan struct{}) *linkwire.Copies {
	if h.worker == nil || h.s.cfg.WorkersAreHosts || h.s.cfg.WorkerCopies == nil {
		return nil
	}
	return &linkwire.Copies{Config: h.s.cfg.WorkerCopies, Team: scope.Team, Epoch: scope.Epoch,
		Open: func(ctx context.Context) (linkwire.CopyStream, error) {
			return h.openCopy(ctx, control, closed)
		}}
}

func (h *HostConn) openCopy(ctx context.Context, control io.Writer, closed <-chan struct{}) (linkwire.CopyStream, error) {
	if !h.Current() || h.worker.client() == nil {
		return linkwire.CopyStream{}, ErrHostNotLinked
	}
	match := copyMatch{peer: sha256.Sum256(h.PeerKey())}
	_, _ = rand.Read(match.nonce[:])
	wait := &pendingCopy{owner: h, ctx: ctx, ready: make(chan linkwire.CopyStream), closed: closed}
	h.s.workerCopies.Store(match, wait)
	defer h.s.workerCopies.Delete(match)
	if _, err := control.Write(match.nonce[:]); err != nil {
		return linkwire.CopyStream{}, err
	}
	// The worker may still be assembling the previous image. This
	// image's context covers that wait as well as the transfer.
	select {
	case stream := <-wait.ready:
		return stream, nil
	case <-ctx.Done():
		return linkwire.CopyStream{}, ctx.Err()
	case <-closed:
		return linkwire.CopyStream{}, io.ErrUnexpectedEOF
	case <-h.worker.gone:
		return linkwire.CopyStream{}, ErrHostNotLinked
	}
}

// serveWorkerCopy serves exactly one image on a new SSH connection. The
// peer must have signed both handshakes and received the nonce on the
// original admitted stream. This connection never becomes a control link.
func (s *Server) serveWorkerCopy(ctx context.Context, conn *HostConn, nc ssh.NewChannel, idle *time.Timer) {
	match := copyMatch{peer: sha256.Sum256(conn.PeerKey())}
	if len(nc.ExtraData()) != len(match.nonce) {
		return
	}
	copy(match.nonce[:], nc.ExtraData())
	value, ok := s.workerCopies.LoadAndDelete(match)
	if !ok {
		return
	}
	wait := value.(*pendingCopy)
	if !wait.owner.Current() || wait.ctx.Err() != nil {
		return
	}
	ch, reqs, err := nc.Accept()
	if err != nil {
		return
	}
	s.spawn(func() { ssh.DiscardRequests(reqs) })
	idle.Stop()
	done := make(chan struct{})
	abort := sync.OnceFunc(func() { conn.Abort(); close(done) })
	defer abort()
	stream := linkwire.CopyStream{Worker: match.peer, Channel: hostproto.ChannelCopy, Abort: abort,
		Conn: chanconn.New(ch, conn.c.sconn.LocalAddr(), conn.c.sconn.RemoteAddr())}
	select {
	case wait.ready <- stream:
	case <-wait.ctx.Done():
		return
	case <-wait.closed:
		return
	case <-wait.owner.worker.gone:
		return
	case <-ctx.Done():
		return
	}
	select {
	case <-done:
	case <-wait.ctx.Done():
	case <-wait.closed:
	case <-wait.owner.worker.gone:
	case <-ctx.Done():
	}
}
