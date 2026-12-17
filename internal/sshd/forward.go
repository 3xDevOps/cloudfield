package sshd

import (
	"context"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/devexec"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

type directTCPIPPayload struct {
	DestHost string
	DestPort uint32
	OrigHost string
	OrigPort uint32
}

func (s *Server) handleDirectTCPIP(ctx context.Context, member domain.MemberID, nc ssh.NewChannel, forwards *runForwards) {
	var payload directTCPIPPayload
	if ssh.Unmarshal(nc.ExtraData(), &payload) != nil {
		rejectDirectTCPIP(nc, ssh.Prohibited, "invalid port forwarding payload")
		return
	}
	if payload.DestPort == 0 || payload.DestPort > 65535 {
		rejectDirectTCPIP(nc, ssh.Prohibited, "destination port must be between 1 and 65535")
		return
	}
	if err := ctx.Err(); err != nil {
		return
	}
	if run, ok := strings.CutPrefix(payload.DestHost, "run:"); ok && run != "" {
		// Never try the sandbox IP first: that can select a different
		// service, and a VM's address need not be routable here at all.
		f := forwards.acquire(ctx, s, member, run)
		defer forwards.release(f)
		<-f.ready
		if f.err != nil {
			rejectDirectTCPIP(nc, f.reason, rpcError(f.err).Message)
			return
		}
		payload.DestHost = "localhost"
		f.conn.forwardPort(f.ctx, nc, devexec.SessionTCPIP, ssh.Marshal(payload))
		return
	}
	if payload.DestHost != "terminal" {
		rejectDirectTCPIP(nc, ssh.Prohibited, "port forwarding targets must be run:<session-id> or terminal")
		return
	}
	if err := s.checkMember(ctx, member); err != nil {
		rejectDirectTCPIP(nc, ssh.Prohibited, rpcError(err).Message)
		return
	}
	addr, err := s.cfg.Runs.TerminalContainerAddr(ctx, member)
	if err != nil || addr == "" {
		rejectDirectTCPIP(nc, ssh.Prohibited, "environment terminal is not running")
		return
	}
	dialer := net.Dialer{Timeout: 10 * time.Second}
	tcpConn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(addr, strconv.Itoa(int(payload.DestPort))))
	if err != nil {
		rejectDirectTCPIP(nc, ssh.ConnectionFailed, err.Error())
		return
	}
	if ctx.Err() != nil {
		_ = tcpConn.Close()
		return
	}
	tcp, ok := tcpConn.(*net.TCPConn)
	if !ok {
		_ = tcpConn.Close()
		rejectDirectTCPIP(nc, ssh.ConnectionFailed, "forwarding connection is not TCP")
		return
	}

	ch, reqs, err := nc.Accept()
	if err != nil {
		_ = tcp.Close()
		return
	}
	channelCtx, cancelChannel := context.WithCancel(ctx)
	defer cancelChannel()
	// Request EOF marks a full channel close, not a client half-close.
	// Keep consuming requests while the proxy is live so SSH cannot stall,
	// and cancel the proxy once the peer has closed the whole channel.
	s.spawn(func() {
		for req := range reqs {
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
		cancelChannel()
	})
	s.spawn(func() {
		s.revokeTerminalForward(channelCtx, cancelChannel, member)
	})
	proxyDirectTCPIP(channelCtx, tcp, ch, nil)
	_ = tcp.Close()
	_ = ch.Close()
}

// runForwards belongs to one authenticated transport. Requests in a page
// load share one owned process per run, including while it starts. Retire
// it between bursts so a long-lived gateway can't keep a sandbox awake.
type runForwards struct {
	mu   sync.Mutex
	runs map[string]*runForward
}

type runForward struct {
	ctx    context.Context
	cancel context.CancelFunc
	users  int
	idle   *time.Timer

	// Published together by closing ready.
	ready  chan struct{}
	conn   *runSSHConn
	reason ssh.RejectionReason
	err    error
}

func (p *runForwards) acquire(ctx context.Context, s *Server, member domain.MemberID, run string) *runForward {
	p.mu.Lock()
	defer p.mu.Unlock()
	if f := p.runs[run]; f != nil && f.ctx.Err() == nil && (f.idle == nil || f.idle.Stop()) {
		f.idle = nil
		f.users++
		return f
	}
	if p.runs == nil {
		p.runs = make(map[string]*runForward)
	}
	ctx, cancel := context.WithCancel(ctx)
	f := &runForward{ctx: ctx, cancel: cancel, users: 1, ready: make(chan struct{})}
	p.runs[run] = f
	s.spawn(func() {
		defer func() {
			cancel()
			p.mu.Lock()
			if p.runs[run] == f {
				delete(p.runs, run)
			}
			if f.idle != nil {
				f.idle.Stop()
			}
			p.mu.Unlock()
		}()
		c, release, err := s.admitRunSSH(ctx, member, run)
		if err != nil {
			f.reason, f.err = ssh.Prohibited, err
			cancel()
			close(f.ready)
			return
		}
		defer release()
		hold, err := s.cfg.Runs.HoldRunConnection(ctx, c.run)
		if err == nil {
			defer hold()
			defer c.close()
			_, err = c.relayConn(ctx)
		}
		if err != nil {
			f.reason, f.err = ssh.ConnectionFailed, err
			cancel()
			close(f.ready)
			return
		}
		f.conn = c
		close(f.ready)
		c.revalidate(ctx, cancel)
	})
	return f
}

func (p *runForwards) release(f *runForward) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f.users--
	if f.users == 0 && f.ctx.Err() == nil {
		f.idle = time.AfterFunc(10*time.Second, f.cancel)
	}
}

func (s *Server) revokeTerminalForward(ctx context.Context, cancel context.CancelFunc, member domain.MemberID) {
	ticker := time.NewTicker(s.cfg.revalidateInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if s.checkMember(ctx, member) == nil {
				continue
			}
			cancel()
			return
		}
	}
}

func rejectDirectTCPIP(nc ssh.NewChannel, reason ssh.RejectionReason, message string) {
	_ = nc.Reject(reason, message)
}

// halfCloser is the far side of a forward: a TCP connection, or the channel
// a run's forwarding relay opened.
type halfCloser interface {
	io.ReadWriteCloser
	CloseWrite() error
}

// usage tells the scheduler a person used a run when bytes cross one of its
// connections, at most once a minute: a connection that carries nothing is
// no use. A nil usage tells nothing.
type usage struct {
	note func()
	at   atomic.Int64
}

func (s *Server) usage(run domain.RunID) *usage {
	return &usage{note: func() { s.cfg.Runs.NoteUse(run) }}
}

func (u *usage) carried() {
	if u == nil {
		return
	}
	now := time.Now().UnixNano()
	if last := u.at.Load(); now-last >= int64(time.Minute) && u.at.CompareAndSwap(last, now) {
		u.note()
	}
}

// meteredReader reports each read that carried bytes to use.
type meteredReader struct {
	io.Reader
	use *usage
}

func (r meteredReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 {
		r.use.carried()
	}
	return n, err
}

func proxyDirectTCPIP(ctx context.Context, tcp halfCloser, ch ssh.Channel, use *usage) {
	var closeOnce sync.Once
	closeBoth := func() {
		closeOnce.Do(func() {
			_ = tcp.Close()
			_ = ch.Close()
		})
	}

	watchDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			closeBoth()
		case <-watchDone:
		}
	}()
	defer close(watchDone)

	copyDone := make(chan error, 2)
	go func() {
		_, err := io.Copy(tcp, meteredReader{ch, use})
		if err == nil {
			err = tcp.CloseWrite()
		}
		if err != nil {
			closeBoth()
		}
		copyDone <- err
	}()
	go func() {
		_, err := io.Copy(ch, meteredReader{tcp, use})
		if err == nil {
			err = ch.CloseWrite()
		}
		if err != nil {
			closeBoth()
		}
		copyDone <- err
	}()

	for range 2 {
		if err := <-copyDone; err != nil {
			closeBoth()
		}
	}
	closeBoth()
}
