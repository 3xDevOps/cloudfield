package sshd

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/chanconn"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/version"
)

// refusedLinger is how long a refused host connection stays open, so the
// refusal reaches the host before the close does.
const refusedLinger = time.Second

// hostProbeTimeout bounds the round trip that tells whether a host's bulk
// connection is still alive before a new one replaces it.
const hostProbeTimeout = 5 * time.Second

// serveHost serves a host's connection. It never reaches member code: a
// host opens one control or one bulk channel, and on its control
// connection, once its Hello was accepted, its down channel and tunnel
// streams. Nothing else is served.
func (s *Server) serveHost(ctx context.Context, id domain.HostID, sconn *ssh.ServerConn,
	chans <-chan ssh.NewChannel, reqs <-chan *ssh.Request, abort func()) {
	defer s.hostLink()()
	c := &hostConn{sconn: sconn, abort: abort, join: sconn.Permissions.Extensions[hostJoinExtension] != ""}
	ok, evict := s.hosts.add(id, c, time.Now())
	for _, old := range evict {
		old.abort()
	}
	defer s.hostDisconnected(id, c)
	if !ok {
		s.hosts.refused(id, BannerSecondHostCopy, time.Now())
		return
	}
	s.spawn(func() { s.watchHost(ctx, id, c) })
	s.spawn(func() { ssh.DiscardRequests(reqs) })
	idle := time.AfterFunc(s.cfg.handshakeTimeout, abort)
	defer idle.Stop()
	var refused string
	for nc := range chans {
		kind := nc.ChannelType()
		switch {
		case kind == hostproto.ChannelControl || kind == hostproto.ChannelBulk:
		case kind == hostproto.ChannelFleet && s.cfg.HostFleet == nil:
			// The type a server without the endpoints does not know either:
			// the host keeps its link and asks again.
			_ = nc.Reject(ssh.UnknownChannelType, cmp.Or(s.cfg.HostFleetOff, "unsupported channel type"))
			continue
		case kind == hostproto.ChannelFleet && refused == "":
			if !s.hosts.isCurrent(id, c) {
				_ = nc.Reject(ssh.Prohibited, errHostChannelEarly)
				continue
			}
			s.hostHTTP(ctx, id, c, nc, maxFleetChannels, s.cfg.HostFleet)
			continue
		case kind == hostproto.ChannelCopy && s.cfg.HostCopy != nil && refused == "":
			idle.Stop()
			old, why := s.hosts.claimCopy(id, c)
			if why != "" {
				_ = nc.Reject(ssh.Prohibited, why)
				if c.role == "" {
					refused = why
					time.AfterFunc(refusedLinger, abort)
				}
				continue
			}
			if old != nil {
				old.abort()
			}
			s.hostHTTP(ctx, id, c, nc, maxCopyChannels, s.cfg.HostCopy)
			continue
		case kind == hostproto.ChannelFleet:
			_ = nc.Reject(ssh.Prohibited, refused)
			continue
		case kind == hostproto.ChannelDown || kind == hostproto.ChannelStream && s.cfg.HostStreams != nil:
			if refused != "" {
				_ = nc.Reject(ssh.Prohibited, refused)
			} else {
				s.spawn(func() { s.hostChannel(ctx, id, c, nc) })
			}
			continue
		default:
			_ = nc.Reject(ssh.UnknownChannelType, "unsupported channel type")
			continue
		}
		idle.Stop()
		if refused != "" {
			_ = nc.Reject(ssh.Prohibited, refused)
			continue
		}
		if refused = s.claimHostChannel(id, c, kind); refused != "" {
			_ = nc.Reject(ssh.Prohibited, refused)
			// The host closes on the refusal; this ends a host that does not.
			time.AfterFunc(refusedLinger, abort)
			continue
		}
		ch, chReqs, err := nc.Accept()
		if err != nil {
			abort()
			continue
		}
		s.spawn(func() { ssh.DiscardRequests(chReqs) })
		if kind == hostproto.ChannelBulk {
			s.spawn(func() {
				_, _ = io.Copy(io.Discard, ch)
				abort()
			})
			continue
		}
		s.spawn(func() { s.serveHostControl(ctx, id, c, ch, abort) })
	}
}

// maxFleetChannels is how many fleet channels one connection holds open.
const maxFleetChannels = 8

// maxCopyChannels is how many downloads one copy connection holds open: the
// one that runs, and a short call beside it.
const maxCopyChannels = 2

// errHostCopyEarly refuses a copy connection of a host with no link.
const errHostCopyEarly = "open this connection once the control connection said Hello"

// hostHTTP has serve answer on one channel the host opened, with at most
// limit open on its connection. It asks for no mode: a host nobody turned on
// enrols and reports, and is sent no order.
func (s *Server) hostHTTP(ctx context.Context, id domain.HostID, c *hostConn, nc ssh.NewChannel, limit int32,
	serve func(context.Context, domain.HostID, ed25519.PublicKey, net.Conn)) {
	if c.http.Add(1) > limit {
		c.http.Add(-1)
		_ = nc.Reject(ssh.ResourceShortage, "too many of these channels are open on this connection")
		return
	}
	s.spawn(func() {
		defer c.http.Add(-1)
		s.serveHostHTTP(ctx, id, c, nc, serve)
	})
}

func (s *Server) serveHostHTTP(ctx context.Context, id domain.HostID, c *hostConn, nc ssh.NewChannel,
	serve func(context.Context, domain.HostID, ed25519.PublicKey, net.Conn)) {
	key := (&HostConn{c: c}).PeerKey()
	if key == nil {
		_ = nc.Reject(ssh.Prohibited, "this machine's key is no Ed25519 key")
		return
	}
	ch, chReqs, err := nc.Accept()
	if err != nil {
		return
	}
	s.spawn(func() { ssh.DiscardRequests(chReqs) })
	serve(ctx, id, key, chanconn.New(ch, c.sconn.LocalAddr(), c.sconn.RemoteAddr()))
}

// HostState is what this server holds of host's link now.
func (s *Server) HostState(host domain.HostID) HostLinkState { return s.hosts.State(host) }

// errHostChannelEarly refuses a down channel or tunnel stream opened
// anywhere but on a control connection whose Hello was accepted.
const errHostChannelEarly = "open this channel on the control connection after Hello"

// hostChannel takes a down channel or a tunnel stream the host opened.
func (s *Server) hostChannel(ctx context.Context, id domain.HostID, c *hostConn, nc ssh.NewChannel) {
	if !s.hosts.isCurrent(id, c) {
		_ = nc.Reject(ssh.Prohibited, errHostChannelEarly)
		return
	}
	if nc.ChannelType() == hostproto.ChannelStream {
		s.cfg.HostStreams(ctx, id, nc)
		return
	}
	// Claimed before the store is read, so a host opening many at once
	// costs one read; the claim is given back when the open is refused.
	if why := s.hosts.claimDown(id, c); why != "" {
		_ = nc.Reject(ssh.Prohibited, why)
		return
	}
	h, err := s.cfg.Store.GetHost(ctx, id)
	if err != nil {
		s.hosts.releaseDown(c)
		_ = nc.Reject(ssh.ConnectionFailed, fmt.Sprintf("read this host: %v", err))
		return
	}
	if h.Mode == domain.HostJoined {
		s.hosts.releaseDown(c)
		_ = nc.Reject(ssh.Prohibited, "this host takes no calls until it is turned on")
		return
	}
	ch, chReqs, err := nc.Accept()
	if err != nil {
		return
	}
	s.spawn(func() { ssh.DiscardRequests(chReqs) })
	conn := chanconn.New(ch, c.sconn.LocalAddr(), c.sconn.RemoteAddr())
	gc, err := chanconn.Client(conn)
	if err != nil {
		_ = ch.Close()
		return
	}
	s.hosts.setCalls(c, hostpb.NewHostClient(gc))
	select {
	case <-ctx.Done():
	case <-conn.Done():
	}
	s.hosts.setCalls(c, nil)
	_ = gc.Close()
}

// ErrHostNotLinked is a host with no control connection that said Hello,
// or, for its calls, no down channel on it.
var ErrHostNotLinked = errors.New("the machine is not connected to the main machine")

// HostCalls returns the client of the calls host serves on its down
// channel.
func (s *Server) HostCalls(host domain.HostID) (hostpb.HostClient, error) {
	_, calls := s.hosts.current(host)
	if calls == nil {
		return nil, fmt.Errorf("%w: it has no down channel", ErrHostNotLinked)
	}
	return calls, nil
}

// OpenHostGuest opens a guest stream to host on its control connection,
// with extra as its payload. ctx bounds the wait for the host's answer.
func (s *Server) OpenHostGuest(ctx context.Context, host domain.HostID, extra []byte) (ssh.Channel, error) {
	c, _ := s.hosts.current(host)
	if c == nil {
		return nil, ErrHostNotLinked
	}
	return openGuest(ctx, c.sconn, extra)
}

// watchHost closes the connection of a host that is removed: one removed
// before the connection was registered, which Close could not find, and
// one removed by another process, such as a console command. It closes a
// control connection that answered no heartbeat within the grace period
// too, so a link cut without a TCP reset ends then, not when TCP gives up.
func (s *Server) watchHost(ctx context.Context, id domain.HostID, c *hostConn) {
	tick := time.NewTicker(s.cfg.revalidateInterval)
	defer tick.Stop()
	for {
		h, err := s.cfg.Store.GetHost(ctx, id)
		if errors.Is(err, store.ErrNotFound) || err == nil && h.RemovedAt != nil {
			slog.Info("sshd: closing a removed host's connection", "host", id)
			c.abort()
			return
		}
		if s.hosts.silent(id, c, time.Now()) {
			slog.Info("sshd: closing a host's control connection that answered no heartbeat", "host", id, "grace", hostproto.Grace)
			c.abort()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// claimHostChannel gives c the role kind asks for, or returns why not.
func (s *Server) claimHostChannel(id domain.HostID, c *hostConn, kind string) string {
	if c.role != "" {
		return "a host connection carries one channel"
	}
	now := time.Now()
	if kind == hostproto.ChannelControl {
		old, ok := s.hosts.claimControl(id, c, now)
		if !ok {
			return s.secondCopy(id, c, now)
		}
		if old != nil {
			old.abort()
		}
		return ""
	}
	holder := s.hosts.claimBulk(id, c, nil)
	if holder == nil {
		return ""
	}
	if answers(holder.sconn, hostProbeTimeout) {
		return s.secondCopy(id, c, now)
	}
	holder.abort()
	if s.hosts.claimBulk(id, c, holder) != nil {
		return s.secondCopy(id, c, now)
	}
	return ""
}

func (s *Server) secondCopy(id domain.HostID, c *hostConn, now time.Time) string {
	s.hosts.refused(id, BannerSecondHostCopy, now)
	slog.Warn("sshd: a second machine connected with a host's key", "host", id, "addr", c.sconn.RemoteAddr().String())
	return BannerSecondHostCopy
}

// answers says whether conn answers a global request within timeout. A
// client answers one it does not know with a refusal, which is still an
// answer.
func answers(conn ssh.Conn, timeout time.Duration) bool {
	done := make(chan error, 1)
	go func() {
		_, _, err := conn.SendRequest("keepalive@cloudfield", true, nil)
		done <- err
	}()
	select {
	case err := <-done:
		return err == nil
	case <-time.After(timeout):
		return false
	}
}

func (s *Server) hostDisconnected(id domain.HostID, c *hostConn) {
	heard, wasUp := s.hosts.drop(id, c)
	if !wasUp || heard.IsZero() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), authTimeout)
	defer cancel()
	if h, err := s.cfg.Store.GetHost(ctx, id); errors.Is(err, store.ErrNotFound) || err == nil && h.RemovedAt != nil {
		slog.Info("sshd: removed host disconnected", "host", id, "last_heard", heard)
	} else if !c.join {
		slog.Info("sshd: host disconnected; its link is unreachable", "host", id, "last_heard", heard)
	}
	if err := s.cfg.Store.TouchHost(ctx, id, heard); err != nil {
		slog.Warn("sshd: record when a host was last seen", "host", id, "error", err)
	}
}

// serveHostControl serves hostpb.Primary to the host on its control
// channel until either side closes it.
func (s *Server) serveHostControl(ctx context.Context, id domain.HostID, c *hostConn, ch ssh.Channel, abort func()) {
	conn := chanconn.New(ch, c.sconn.LocalAddr(), c.sconn.RemoteAddr())
	g := grpc.NewServer(grpc.MaxRecvMsgSize(64<<10), grpc.MaxConcurrentStreams(8))
	hostpb.RegisterPrimaryServer(g, &primaryService{s: s, id: id, conn: c})
	s.spawn(func() { _ = g.Serve(chanconn.Listen(conn)) })
	select {
	case <-ctx.Done():
	case <-conn.Done():
	}
	g.Stop()
	abort()
}

// primaryService is hostpb.Primary for one control connection.
type primaryService struct {
	hostpb.UnimplementedPrimaryServer
	s        *Server
	id       domain.HostID
	conn     *hostConn
	hello    atomic.Bool
	asked    atomic.Bool
	reported atomic.Bool
}

var errNoHello = status.Error(codes.FailedPrecondition, "say Hello first")

// current reads the host. One removed since it connected loses all its
// connections once the refusal is on its way.
func (p *primaryService) current(ctx context.Context) (*domain.Host, error) {
	h, err := p.s.cfg.Store.GetHost(ctx, p.id)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "read this host: %v", err)
	}
	if h.RemovedAt != nil {
		time.AfterFunc(refusedLinger, func() { p.s.hosts.Close(p.id) })
		return nil, status.Error(codes.PermissionDenied, BannerNotAHost)
	}
	return h, nil
}

// replaced ends a control connection another one took over from.
func (p *primaryService) replaced() error {
	time.AfterFunc(refusedLinger, p.conn.abort)
	return status.Error(codes.Aborted, "a newer connection of this host replaced this one")
}

func (p *primaryService) refuse(err error) error {
	p.s.hosts.refused(p.id, err.Error(), time.Now())
	return status.Error(codes.FailedPrecondition, err.Error())
}

func (p *primaryService) Hello(ctx context.Context, req *hostpb.HelloRequest) (*hostpb.HelloReply, error) {
	if p.asked.Swap(true) {
		return nil, status.Error(codes.FailedPrecondition, "Hello is answered once per connection")
	}
	if err := hostproto.CheckVersion(int(req.GetProtocol())); err != nil {
		return nil, p.refuse(err)
	}
	if req.GetMinProtocol() > hostproto.Version {
		return nil, p.refuse(fmt.Errorf("this server speaks host protocol %d and this machine needs at least %d: update the server", hostproto.Version, req.GetMinProtocol()))
	}
	h, err := p.current(ctx)
	if err != nil {
		return nil, err
	}
	addr := p.conn.sconn.RemoteAddr().String()
	now := time.Now()
	current, touch := p.s.hosts.hello(p.id, p.conn, req.GetRelease(), now)
	if !current {
		return nil, p.replaced()
	}
	if err := p.s.cfg.Store.SetHostHello(ctx, p.id, req.GetHostname(), req.GetRelease(), int(req.GetProtocol()), addr); err != nil {
		return nil, status.Errorf(codes.Unavailable, "record this host's hello: %v", err)
	}
	p.s.hosts.greeted(p.conn)
	p.hello.Store(true)
	p.touch(ctx, touch, now)
	slog.Info("sshd: host connected", "host", p.id, "release", req.GetRelease(), "protocol", req.GetProtocol(), "addr", addr)
	return &hostpb.HelloReply{
		HostId:       string(h.ID),
		ServerId:     edgeproto.ServerID(p.s.hostKey.PublicKey()),
		Protocol:     hostproto.Version,
		MinProtocol:  hostproto.MinVersion,
		Release:      version.String(),
		Mode:         string(h.Mode),
		GraceSeconds: int32(hostproto.Grace / time.Second),
	}, nil
}

func (p *primaryService) Heartbeat(ctx context.Context, req *hostpb.HeartbeatRequest) (*hostpb.HeartbeatReply, error) {
	if !p.hello.Load() {
		return nil, errNoHello
	}
	h, err := p.current(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	current, touch := p.s.hosts.heartbeat(p.id, p.conn, time.Duration(req.GetLastRttMicros())*time.Microsecond, now)
	if !current {
		return nil, p.replaced()
	}
	p.touch(ctx, touch, now)
	return &hostpb.HeartbeatReply{Seq: req.GetSeq(), Mode: string(h.Mode)}, nil
}

func (p *primaryService) Report(_ context.Context, r *hostpb.MachineReport) (*hostpb.ReportReply, error) {
	if !p.hello.Load() {
		return nil, errNoHello
	}
	if !p.s.hosts.reported(p.id, p.conn, r, time.Now()) {
		return nil, p.replaced()
	}
	if !p.reported.Swap(true) {
		slog.Info("sshd: host reported", "host", p.id, "memory_bytes", r.GetMemTotalBytes(), "cpus", r.GetCpuCount(), "kvm", r.GetKvm())
	}
	return &hostpb.ReportReply{}, nil
}

func (p *primaryService) touch(ctx context.Context, due bool, at time.Time) {
	if !due {
		return
	}
	if err := p.s.cfg.Store.TouchHost(ctx, p.id, at); err != nil && !errors.Is(err, context.Canceled) {
		slog.Warn("sshd: record when a host was last seen", "host", p.id, "error", err)
	}
}
