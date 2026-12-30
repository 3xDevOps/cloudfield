package sshd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"

	"github.com/cloudfield-ai/cloudfield/internal/hostlink/chanconn"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
)

// workerLink is what a certified worker's connection holds beside the
// connection itself.
type workerLink struct {
	// silence ends the connection once Grace passed with no heartbeat,
	// from its admission on.
	silence *time.Timer
	// ended is set when the connection ended.
	ended atomic.Bool
	// linked closes once the worker has its down channel, and gone when
	// the connection ended.
	linked, gone chan struct{}
	once         sync.Once

	mu sync.Mutex
	// calls is the client of the calls the worker serves on its down
	// channel, and nil while it has none.
	calls hostpb.HostClient
}

func (w *workerLink) client() hostpb.HostClient {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.calls
}

func (w *workerLink) set(calls hostpb.HostClient) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = calls
	if calls != nil {
		w.once.Do(func() { close(w.linked) })
	}
}

// authenticateWorker is the public key callback for a certified worker.
// It says nothing of who the key is, but that it is a joined host's under
// Config.WorkersAreHosts: the connection carries nothing until
// Config.WorkerAdmit took what it claims.
func (s *Server) authenticateWorker(ctx context.Context, key ssh.PublicKey) (*ssh.Permissions, error) {
	if key.Type() != ssh.KeyAlgoED25519 {
		return nil, hostRefusal(errors.New("sshd: a certified worker's key is no Ed25519 key"), BannerNotAHost)
	}
	if s.cfg.WorkersAreHosts {
		h, err := s.cfg.Store.GetHostByPublicKey(ctx, string(ssh.MarshalAuthorizedKey(key)))
		if errors.Is(err, store.ErrNotFound) || err == nil && (h.RemovedAt != nil || h.LostAt != nil) {
			return nil, hostRefusal(errors.New("sshd: a worker's key is of no joined host"), BannerNotAHost)
		}
		if err != nil {
			return nil, fmt.Errorf("sshd: resolve worker key: %w", err)
		}
	}
	return &ssh.Permissions{Extensions: map[string]string{workerExtension: "1"}}, nil
}

// serveWorker serves the connection of a certified worker. It reaches no
// member code and no host record. A separate copy connection can only
// answer a pending request of an admitted link. Every control connection
// starts with Config.WorkerAdmit. Once admitted, the worker opens one
// control channel, where only its heartbeats are answered, and one down
// channel, where it serves the calls of its HostConn.
func (s *Server) serveWorker(ctx context.Context, sconn *ssh.ServerConn, chans <-chan ssh.NewChannel, reqs <-chan *ssh.Request, abort func()) {
	defer s.hostLink()()
	conn := &HostConn{s: s, c: &hostConn{sconn: sconn, abort: abort}, worker: &workerLink{linked: make(chan struct{}), gone: make(chan struct{})}}
	s.spawn(func() { ssh.DiscardRequests(reqs) })
	idle := time.AfterFunc(s.cfg.handshakeTimeout, abort)
	defer idle.Stop()
	var asked, admitted, refused, control, down bool
	var ended func()
	defer func() {
		conn.worker.ended.Store(true)
		close(conn.worker.gone)
		if conn.worker.silence != nil {
			conn.worker.silence.Stop()
		}
		if ended != nil {
			ended()
		}
	}()
	// refuse makes the first refusal final: nothing the connection opens
	// after it is taken, an admission neither. The worker closes on the
	// refusal; the one timer ends a connection that does not.
	refuse := func() {
		refused = true
		time.AfterFunc(refusedLinger, abort)
	}
	for nc := range chans {
		switch kind := nc.ChannelType(); {
		case refused:
			_ = nc.Reject(ssh.Prohibited, "the connection is not admitted")
		case kind == hostproto.ChannelCopy && !asked && !s.cfg.WorkersAreHosts && s.cfg.WorkerCopies != nil:
			s.serveWorkerCopy(ctx, conn, nc, idle)
			return
		case kind == linkwire.ChannelAdmit && !asked:
			asked = true
			if ended, admitted = s.admitWorker(ctx, conn, nc); !admitted {
				refuse()
				continue
			}
			idle.Stop()
			conn.worker.silence = time.AfterFunc(hostproto.Grace, abort)
		case !admitted:
			// Also a channel of an admission this server does not know.
			_ = nc.Reject(ssh.Prohibited, "the connection is not admitted")
			refuse()
		case kind == hostproto.ChannelControl && !control:
			control = true
			s.spawn(func() { s.serveWorkerControl(ctx, conn, nc) })
		case kind == hostproto.ChannelDown && !down:
			down = true
			s.spawn(func() { s.serveWorkerDown(ctx, conn, nc) })
		case kind == hostproto.ChannelStream && s.cfg.WorkerStreams != nil:
			s.spawn(func() { s.cfg.WorkerStreams(ctx, conn, nc) })
		default:
			_ = nc.Reject(ssh.UnknownChannelType, "unsupported channel type")
		}
	}
}

// admitWorker asks Config.WorkerAdmit about the claim nc carries and
// answers the controller's certificate on nc once the connection is
// admitted.
func (s *Server) admitWorker(ctx context.Context, conn *HostConn, nc ssh.NewChannel) (ended func(), admitted bool) {
	refuse := func(why error) (func(), bool) {
		slog.Warn("sshd: a certified worker's connection is not admitted", "addr", conn.c.sconn.RemoteAddr().String(), "error", why)
		_ = nc.Reject(ssh.Prohibited, "this controller does not admit the connection")
		return nil, false
	}
	var claim linkwire.Claim
	dec := json.NewDecoder(bytes.NewReader(nc.ExtraData()))
	dec.DisallowUnknownFields()
	if len(nc.ExtraData()) > linkwire.AdmitMax {
		return refuse(errors.New("the claim is too long"))
	}
	if err := dec.Decode(&claim); err != nil {
		return refuse(err)
	}
	key := conn.PeerKey()
	if key == nil {
		return refuse(errors.New("the connection proved no Ed25519 key"))
	}
	action := workeradmission.Assign
	if claim.Withdrawn {
		action = workeradmission.Withdraw
	}
	certificate, ended, err := s.cfg.WorkerAdmit(ctx, conn, workeradmission.Presented{
		PeerKey: key, MachineCertificate: claim.Certificate,
		OrderAction: action, OrderRef: claim.Ref, OrderEpoch: claim.Epoch, OrderSeq: claim.Seq,
	})
	if err != nil {
		return refuse(err)
	}
	ch, chReqs, err := nc.Accept()
	if err != nil {
		return ended, false
	}
	s.spawn(func() { ssh.DiscardRequests(chReqs) })
	if err = linkwire.WriteFrame(ch, linkwire.Admitted{Certificate: certificate}); err != nil {
		return ended, false
	}
	return ended, true
}

// workerBeats answers a certified worker's heartbeats and nothing else of
// hostpb.Primary: the worker's own clock judges the link by them.
type workerBeats struct {
	link *workerLink
	hostpb.UnimplementedPrimaryServer
}

func (b workerBeats) Heartbeat(_ context.Context, req *hostpb.HeartbeatRequest) (*hostpb.HeartbeatReply, error) {
	b.link.silence.Reset(hostproto.Grace)
	return &hostpb.HeartbeatReply{Seq: req.GetSeq()}, nil
}

func (s *Server) serveWorkerControl(ctx context.Context, conn *HostConn, nc ssh.NewChannel) {
	ch, chReqs, err := nc.Accept()
	if err != nil {
		return
	}
	s.spawn(func() { ssh.DiscardRequests(chReqs) })
	c := chanconn.New(ch, conn.c.sconn.LocalAddr(), conn.c.sconn.RemoteAddr())
	g := grpc.NewServer(grpc.MaxRecvMsgSize(64<<10), grpc.MaxConcurrentStreams(8))
	hostpb.RegisterPrimaryServer(g, workerBeats{link: conn.worker})
	s.spawn(func() { _ = g.Serve(chanconn.Listen(c)) })
	select {
	case <-ctx.Done():
	case <-c.Done():
	}
	g.Stop()
	conn.Abort()
}

func (s *Server) serveWorkerDown(ctx context.Context, conn *HostConn, nc ssh.NewChannel) {
	ch, chReqs, err := nc.Accept()
	if err != nil {
		return
	}
	s.spawn(func() { ssh.DiscardRequests(chReqs) })
	c := chanconn.New(ch, conn.c.sconn.LocalAddr(), conn.c.sconn.RemoteAddr())
	gc, err := chanconn.Client(c)
	if err != nil {
		_ = ch.Close()
		return
	}
	conn.worker.set(hostpb.NewHostClient(gc))
	select {
	case <-ctx.Done():
	case <-c.Done():
	}
	conn.worker.set(nil)
	_ = gc.Close()
}
