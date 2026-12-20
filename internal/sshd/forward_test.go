package sshd

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/devexec"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// forwardWait bounds each wait for a forward to act. CI runs this package
// under -race beside three other test processes on one machine, where a
// goroutine has gone unscheduled for seconds; the faults these tests catch
// never act at all, so a long bound hides none of them.
const forwardWait = 30 * time.Second

type forwardTestPayload struct {
	DestHost string
	DestPort uint32
	OrigHost string
	OrigPort uint32
}

// The forward keeps the session's sandbox from sleeping but not from being
// released: only the bytes it carries are use, at most once a minute.
func TestDirectTCPIPOwnerEchoAndHalfClose(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = listener.Close() }()
	installRunSSHTestService(t, e)

	serverDone := make(chan error, 1)
	go func() {
		conn, aerr := listener.Accept()
		if aerr != nil {
			serverDone <- aerr
			return
		}
		defer func() { _ = conn.Close() }()
		buf := make([]byte, 1024)
		for {
			n, rerr := conn.Read(buf)
			if n > 0 {
				if _, werr := conn.Write(buf[:n]); werr != nil {
					serverDone <- werr
					return
				}
			}
			if errors.Is(rerr, io.EOF) {
				_, rerr = conn.Write([]byte("done"))
				serverDone <- rerr
				return
			}
			if rerr != nil {
				serverDone <- rerr
				return
			}
		}
	}()

	client := e.dial(t)
	ch, reqs, err := client.OpenChannel("direct-tcpip", ssh.Marshal(forwardTestPayload{
		DestHost: "run:" + string(e.run.ID),
		DestPort: uint32(listener.Addr().(*net.TCPAddr).Port),
		OrigHost: "127.0.0.1",
	}))
	if err != nil {
		t.Fatalf("OpenChannel: %v", err)
	}
	go func() {
		for range reqs {
		}
	}()
	defer func() { _ = ch.Close() }()
	e.runs.mu.Lock()
	connected, held := slices.Clone(e.runs.connected), slices.Clone(e.runs.held)
	e.runs.mu.Unlock()
	if !slices.Equal(connected, []domain.RunID{e.run.ID}) || len(held) != 0 {
		t.Fatalf("connections held %v, operations held %v; want the forward held as a connection", connected, held)
	}
	checkForwardWork(t, e, nil)

	if _, err := ch.Write([]byte("hello")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got := readForwardBytes(t, ch, 5); string(got) != "hello" {
		t.Fatalf("echo = %q, want hello", got)
	}
	if err := ch.CloseWrite(); err != nil {
		t.Fatalf("CloseWrite: %v", err)
	}
	if got := readForwardBytes(t, ch, 4); string(got) != "done" {
		t.Fatalf("half-close response = %q, want done", got)
	}
	readForwardEOF(t, ch)
	if err := <-serverDone; err != nil {
		t.Fatalf("echo server: %v", err)
	}
	checkForwardWork(t, e, []domain.RunID{e.run.ID})
}

func checkForwardWork(t *testing.T, e *testEnv, want []domain.RunID) {
	t.Helper()
	e.runs.mu.Lock()
	defer e.runs.mu.Unlock()
	if len(e.runs.used) != 0 || !slices.Equal(e.runs.worked, want) {
		t.Fatalf("forward recorded uses %v and work %v, want no uses and work %v", e.runs.used, e.runs.worked, want)
	}
}

func TestDirectTCPIPFullDisconnectReleasesBackend(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = listener.Close() }()
	installRunSSHTestService(t, e)

	backendConn := make(chan net.Conn, 1)
	backendFIN := make(chan struct{})
	backendDone := make(chan struct{})
	releaseBackend := make(chan struct{})
	go func() {
		defer close(backendDone)
		conn, aerr := listener.Accept()
		if aerr != nil {
			return
		}
		backendConn <- conn
		buf := make([]byte, 64)
		for {
			_, rerr := conn.Read(buf)
			if errors.Is(rerr, io.EOF) {
				close(backendFIN)
				<-releaseBackend
				_ = conn.Close()
				return
			}
			if rerr != nil {
				_ = conn.Close()
				return
			}
		}
	}()

	client := e.dial(t)
	ch, reqs, err := client.OpenChannel("direct-tcpip", ssh.Marshal(forwardTestPayload{
		DestHost: "run:" + string(e.run.ID),
		DestPort: uint32(listener.Addr().(*net.TCPAddr).Port),
		OrigHost: "127.0.0.1",
	}))
	if err != nil {
		t.Fatalf("OpenChannel: %v", err)
	}
	go func() {
		for range reqs {
		}
	}()
	if _, err = ch.Write([]byte("hello")); err != nil {
		t.Fatalf("write: %v", err)
	}
	var backend net.Conn
	select {
	case backend = <-backendConn:
	case <-time.After(forwardWait):
		t.Fatal("forward backend was not opened")
	}
	if err = client.Close(); err != nil {
		t.Fatalf("close SSH client: %v", err)
	}
	select {
	case <-backendFIN:
	case <-time.After(forwardWait):
		t.Fatal("backend did not observe the client's full disconnect")
	}

	// A stale forward must not poison the connection's ability to serve
	// another control channel and forward.
	freshListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("fresh listen: %v", err)
	}
	defer func() { _ = freshListener.Close() }()
	freshDone := make(chan struct{})
	go func() {
		conn, aerr := freshListener.Accept()
		if aerr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = io.Copy(conn, conn)
		close(freshDone)
	}()

	freshClient := e.dial(t)
	pipe := openSubsystem(t, freshClient, protocol.SubsystemControl, nil)
	if err = protocol.NewClient(pipe).Call(protocol.MethodServerInfo, struct{}{}, nil); err != nil {
		t.Fatalf("fresh control call: %v", err)
	}
	freshCh, freshReqs, err := freshClient.OpenChannel("direct-tcpip", ssh.Marshal(forwardTestPayload{
		DestHost: "run:" + string(e.run.ID),
		DestPort: uint32(freshListener.Addr().(*net.TCPAddr).Port),
		OrigHost: "127.0.0.1",
	}))
	if err != nil {
		t.Fatalf("fresh OpenChannel: %v", err)
	}
	go func() {
		for range freshReqs {
		}
	}()
	if _, err := freshCh.Write([]byte("fresh")); err != nil {
		t.Fatalf("fresh write: %v", err)
	}
	if got := readForwardBytes(t, freshCh, 5); string(got) != "fresh" {
		t.Fatalf("fresh echo = %q, want fresh", got)
	}
	_ = freshCh.Close()
	_ = freshClient.Close()
	select {
	case <-freshDone:
	case <-time.After(forwardWait):
		t.Fatal("fresh forward did not close")
	}

	closeDone := make(chan struct{})
	go func() {
		_ = e.srv.Close()
		close(closeDone)
	}()
	select {
	case <-closeDone:
	case <-time.After(forwardWait):
		// Unblock the pre-fix proxy so this test can fail without leaving
		// Server.Close stuck in a test cleanup.
		_ = backend.Close()
		select {
		case <-closeDone:
		case <-time.After(2 * time.Second):
		}
		t.Fatal("Server.Close waited on the disconnected forward")
	}
	close(releaseBackend)
	select {
	case <-backendDone:
	case <-time.After(forwardWait):
		t.Fatal("backend helper did not exit")
	}
}

type observedForwardService struct {
	RunSSHService
	checked func(context.Context, error)
}

func (s observedForwardService) CheckRunExec(ctx context.Context, run domain.RunID, p control.Principal, authorize func() error) error {
	err := s.RunSSHService.CheckRunExec(ctx, run, p, authorize)
	s.checked(ctx, err)
	if err != nil {
		return err
	}
	return ctx.Err()
}

func TestDirectTCPIPDisconnectCancelsRelayAdmission(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	svc := installRunSSHTestService(t, e)
	started, release, canceled := make(chan struct{}), make(chan struct{}), make(chan struct{})
	e.srv.cfg.Services.RunSSH = observedForwardService{svc, func(ctx context.Context, _ error) {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
			close(canceled)
		}
	}}
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()

	client := e.dial(t)
	openResult := make(chan error, 1)
	go func() {
		_, _, openErr := client.OpenChannel("direct-tcpip", ssh.Marshal(forwardTestPayload{
			DestHost: "run:" + string(e.run.ID),
			DestPort: 1,
			OrigHost: "127.0.0.1",
		}))
		openResult <- openErr
	}()
	select {
	case <-started:
	case <-time.After(forwardWait):
		close(release)
		t.Fatal("relay admission did not start")
	}
	_ = client.Close()
	select {
	case <-canceled:
	case <-time.After(forwardWait):
		close(release)
		select {
		case <-openResult:
		case <-time.After(2 * time.Second):
		}
		t.Fatal("disconnect did not cancel relay admission")
	}
	select {
	case err := <-openResult:
		if err == nil {
			t.Fatal("OpenChannel succeeded after client disconnect")
		}
	case <-time.After(forwardWait):
		t.Fatal("OpenChannel remained blocked after client disconnect")
	}
}

func TestDirectTCPIPRunSharesRelayAndRechecksEveryChannel(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.revalidateInterval = time.Hour })
	svc := installRunSSHTestService(t, e)
	signer, member := addMember(t, e, "Browser user", domain.RoleCollaborator, false)
	if _, err := e.store.ShareAccount(t.Context(), e.member.ID, member.ID); err != nil {
		t.Fatal(err)
	}
	client, err := e.dialWith(signer, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	payload := forwardTestPayload{DestHost: "run:" + string(e.run.ID), DestPort: uint32(listenLoopback(t, "site:"))}
	for range 3 {
		ch, reqs, err := client.OpenChannel("direct-tcpip", ssh.Marshal(payload))
		if err != nil {
			t.Fatal(err)
		}
		go ssh.DiscardRequests(reqs)
		if _, err := io.WriteString(ch, "request"); err != nil {
			t.Fatal(err)
		}
		if err := ch.CloseWrite(); err != nil {
			t.Fatal(err)
		}
		if got := readForwardBytes(t, ch, len("site:request")); string(got) != "site:request" {
			t.Fatalf("reply = %q", got)
		}
		_ = ch.Close()
	}
	if got := len(svc.starts()); got != 1 {
		t.Fatalf("started %d processes for one burst, want one", got)
	}
	if _, err := e.store.RevokeAccountShare(t.Context(), e.member.ID, member.ID); err != nil {
		t.Fatal(err)
	}
	_, _, afterRevoke := client.OpenChannel("direct-tcpip", ssh.Marshal(payload))
	var refused *ssh.OpenChannelError
	if !errors.As(afterRevoke, &refused) || refused.Reason != ssh.Prohibited {
		t.Fatalf("forward after account share revoked = %v, want prohibited", afterRevoke)
	}
	_ = client.Close()
	eventually(t, "the idle relay to stop on disconnect", func() bool { return svc.stops() == 1 })
}

func TestDirectTCPIPRunIPv6Loopback(t *testing.T) {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	defer func() { _ = ln.Close() }()
	e := newTestEnv(t, nil)
	installRunSSHTestService(t, e)
	go func() {
		if conn, err := ln.Accept(); err == nil {
			_, _ = io.WriteString(conn, "ipv6")
			_ = conn.Close()
		}
	}()
	ch := openDirectTCPIPChannel(t, e, e.signer, forwardTestPayload{
		DestHost: "run:" + string(e.run.ID), DestPort: uint32(ln.Addr().(*net.TCPAddr).Port),
	})
	if got := readForwardBytes(t, ch, 4); string(got) != "ipv6" {
		t.Fatalf("reply = %q, want ipv6", got)
	}
}

func listenForwardInterface(t *testing.T) *net.TCPListener {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	var site *net.TCPListener
	for _, addr := range addrs {
		network, ok := addr.(*net.IPNet)
		if !ok || network.IP.To4() == nil || !network.IP.IsGlobalUnicast() {
			continue
		}
		site, err = net.ListenTCP("tcp4", &net.TCPAddr{IP: network.IP})
		if err == nil {
			break
		}
	}
	if site == nil {
		t.Skip("no local IPv4 interface available")
	}
	t.Cleanup(func() { _ = site.Close() })
	return site
}

func TestDirectTCPIPSteerOnlyReachesExposedPortAndRevokes(t *testing.T) {
	site := listenForwardInterface(t)
	addr := site.Addr().(*net.TCPAddr)
	e := newTestEnv(t, func(c *Config) { c.revalidateInterval = 20 * time.Millisecond })
	svc := installRunSSHTestService(t, e)
	e.runs.containerAddr = addr.IP.String()
	e.runs.sandboxes = map[domain.RunID]scheduler.SandboxState{e.run.ID: {State: protocol.SandboxAwake, Instance: "test-sandbox"}}
	signer, member := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	go func() {
		if conn, err := site.Accept(); err == nil {
			defer func() { _ = conn.Close() }()
			if conn.RemoteAddr().(*net.TCPAddr).IP.Equal(addr.IP) {
				_, _ = io.Copy(conn, conn)
			}
		}
	}()
	payload := forwardTestPayload{DestHost: "run:" + string(e.run.ID), DestPort: uint32(addr.Port)}
	ch := openDirectTCPIPChannel(t, e, signer, payload)
	if _, err := io.WriteString(ch, "public"); err != nil {
		t.Fatal(err)
	}
	if got := readForwardBytes(t, ch, 6); string(got) != "public" {
		t.Fatalf("exposed port echoed %q", got)
	}
	checkForwardWork(t, e, []domain.RunID{e.run.ID})
	if len(svc.starts()) != 0 {
		t.Fatal("steer without a login share started a process")
	}
	member.Role = domain.RoleViewer
	if err := e.store.UpdateMember(t.Context(), member); err != nil {
		t.Fatal(err)
	}
	readForwardEOF(t, ch)
}

func TestDirectTCPIPSteerOnlyNeverDialsServerLoopback(t *testing.T) {
	e := newTestEnv(t, nil)
	svc := installRunSSHTestService(t, e)
	e.runs.sandboxes = map[domain.RunID]scheduler.SandboxState{e.run.ID: {State: protocol.SandboxAwake, Instance: "test-sandbox"}}
	signer, _ := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	client, err := e.dialWith(signer, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	payload := forwardTestPayload{DestHost: "run:" + string(e.run.ID), DestPort: uint32(listenLoopback(t, "private"))}
	for _, address := range []string{"", "localhost", "0.0.0.0", "127.0.0.1", "::ffff:127.0.0.1", "::1"} {
		e.runs.mu.Lock()
		e.runs.containerAddr = address
		e.runs.mu.Unlock()
		assertForwardRejected(t, client, payload, "session has no live sandbox")
	}
	if len(svc.starts()) != 0 {
		t.Fatal("steer without a login share started a process")
	}
}

func TestRunForwardOnlyUsesTheSandboxInterfaceWhenNoLoopbackSiteAnswers(t *testing.T) {
	site := listenForwardInterface(t)
	port := site.Addr().(*net.TCPAddr).Port
	local, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = local.Close() }()
	answer := func(ln net.Listener, text string) {
		if conn, err := ln.Accept(); err == nil {
			if conn.RemoteAddr().(*net.TCPAddr).IP.Equal(ln.Addr().(*net.TCPAddr).IP) {
				_, _ = io.WriteString(conn, text)
			}
			_ = conn.Close()
		}
	}
	go answer(site, "bound")
	go answer(local, "local")
	e := newTestEnv(t, nil)
	installRunSSHTestService(t, e)
	client := e.dial(t)
	payload := forwardTestPayload{DestHost: "run:" + string(e.run.ID), DestPort: uint32(port)}
	for _, want := range []string{"local", "bound"} {
		ch, reqs, err := client.OpenChannel("direct-tcpip", ssh.Marshal(payload))
		if err != nil {
			t.Fatal(err)
		}
		go ssh.DiscardRequests(reqs)
		if got := readForwardBytes(t, ch, len(want)); string(got) != want {
			t.Fatalf("site = %q, want %q", got, want)
		}
		_ = ch.Close()
		_ = local.Close()
	}

	// An SSH login cannot ask its relay to go past loopback, even by
	// sending the private channel type directly.
	nested := mustDialRunSSH(t, e, e.signer)
	payload.DestHost = "localhost"
	_, _, privateErr := nested.OpenChannel(devexec.SessionTCPIP, ssh.Marshal(payload))
	var refused *ssh.OpenChannelError
	if !errors.As(privateErr, &refused) || refused.Reason != ssh.UnknownChannelType {
		t.Fatalf("private relay channel over SSH = %v, want unknown channel", privateErr)
	}
}

func TestDirectTCPIPTerminalTarget(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = listener.Close() }()
	e.runs.setTerminalAddr("127.0.0.1")
	serverDone := make(chan error, 1)
	go func() {
		conn, aerr := listener.Accept()
		if aerr != nil {
			serverDone <- aerr
			return
		}
		defer func() { _ = conn.Close() }()
		_, copyErr := io.Copy(conn, conn)
		serverDone <- copyErr
	}()

	client := e.dial(t)
	ch, reqs, err := client.OpenChannel("direct-tcpip", ssh.Marshal(forwardTestPayload{
		DestHost: "terminal",
		DestPort: uint32(listener.Addr().(*net.TCPAddr).Port),
		OrigHost: "127.0.0.1",
	}))
	if err != nil {
		t.Fatalf("OpenChannel: %v", err)
	}
	go func() {
		for range reqs {
		}
	}()
	defer func() { _ = ch.Close() }()
	if _, err := ch.Write([]byte("hello")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got := readForwardBytes(t, ch, 5); string(got) != "hello" {
		t.Fatalf("echo = %q, want hello", got)
	}
	_ = ch.CloseWrite()
	if err := <-serverDone; err != nil {
		t.Fatalf("echo server: %v", err)
	}
}

func TestDirectTCPIPTerminalRevokesOnMembershipChange(t *testing.T) {
	for _, tc := range []struct {
		name    string
		revoke  func(*testing.T, *testEnv, *domain.Member)
		revoked func(*domain.Member, error) bool
	}{
		{
			name: "pending",
			revoke: func(t *testing.T, e *testEnv, member *domain.Member) {
				member.Pending = true
				if err := e.store.UpdateMember(t.Context(), member); err != nil {
					t.Fatalf("mark member pending: %v", err)
				}
			},
			revoked: func(m *domain.Member, err error) bool { return err == nil && m.Pending },
		},
		{
			name: "removed",
			revoke: func(t *testing.T, e *testEnv, member *domain.Member) {
				if err := e.store.DeleteMember(t.Context(), member.ID, ""); err != nil {
					t.Fatalf("remove member: %v", err)
				}
			},
			revoked: func(_ *domain.Member, err error) bool { return errors.Is(err, store.ErrNotFound) },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTestEnv(t, func(c *Config) {
				c.revalidateInterval = 50 * time.Millisecond
				c.WhoIs = &fakeWhoIs{err: errors.New("not on the tailnet")}
			})
			listener := startForwardEchoBackend(t)
			e.runs.setTerminalAddr("127.0.0.1")
			signer, member := signInByTailnet(t, e, "Terminal user", domain.RoleCollaborator, false)
			watch := watchMemberRevocation(e, member.ID, tc.revoked)
			ch := openDirectTCPIPChannel(t, e, signer, forwardTestPayload{
				DestHost: "terminal",
				DestPort: uint32(listener.Addr().(*net.TCPAddr).Port),
				OrigHost: "127.0.0.1",
			})

			if _, err := ch.Write([]byte("before")); err != nil {
				t.Fatalf("authorized write: %v", err)
			}
			if got := readForwardBytes(t, ch, len("before")); string(got) != "before" {
				t.Fatalf("authorized echo = %q, want before", got)
			}

			tc.revoke(t, e, member)
			waitForwardClosed(t, ch, watch)
		})
	}
}

func TestDirectTCPIPRunRevokesOnSteerLoss(t *testing.T) {
	e := newTestEnv(t, func(c *Config) {
		c.revalidateInterval = 50 * time.Millisecond
		c.WhoIs = &fakeWhoIs{err: errors.New("not on the tailnet")}
	})
	listener := startForwardEchoBackend(t)
	installRunSSHTestService(t, e)
	signer, member := signInByTailnet(t, e, "Run user", domain.RoleCollaborator, false)
	if _, err := e.store.ShareAccount(t.Context(), e.member.ID, member.ID); err != nil {
		t.Fatal(err)
	}
	// One development authorization reads membership more than once.
	// Count failed admission checks rather than individual store reads.
	watch := &revocationWatch{seen: make(chan struct{})}
	e.srv.cfg.Services.RunSSH = observedForwardService{e.srv.cfg.Services.RunSSH, func(_ context.Context, err error) {
		if err != nil && watch.reads.Add(1) == 1 {
			close(watch.seen)
		}
	}}
	ch := openDirectTCPIPChannel(t, e, signer, forwardTestPayload{
		DestHost: "run:" + string(e.run.ID),
		DestPort: uint32(listener.Addr().(*net.TCPAddr).Port),
		OrigHost: "127.0.0.1",
	})

	if _, err := ch.Write([]byte("before")); err != nil {
		t.Fatalf("authorized write: %v", err)
	}
	if got := readForwardBytes(t, ch, len("before")); string(got) != "before" {
		t.Fatalf("authorized echo = %q, want before", got)
	}

	member.Role = domain.RoleViewer
	if err := e.store.UpdateMember(t.Context(), member); err != nil {
		t.Fatalf("demote member: %v", err)
	}
	waitForwardClosed(t, ch, watch)
}

func TestDirectTCPIPRejectsUnavailableTerminal(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.runs.terminalAddrErr = errors.New("not running")
	assertForwardRejected(t, e.dial(t), forwardTestPayload{DestHost: "terminal", DestPort: 1}, "environment terminal is not running")
}

func TestDirectTCPIPRejectsUnknownRun(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	installRunSSHTestService(t, e)
	client := e.dial(t)
	assertForwardRejected(t, client, forwardTestPayload{DestHost: "run:missing", DestPort: 1}, "session not found")
}

func TestDirectTCPIPRejectsProtectedRunCollaborator(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	installRunSSHTestService(t, e)
	if err := e.store.SetRunProtected(t.Context(), e.run.ID, true); err != nil {
		t.Fatalf("protect run: %v", err)
	}
	signer, _ := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	client, err := e.dialWith(signer, nil)
	if err != nil {
		t.Fatalf("dial collaborator: %v", err)
	}
	defer func() { _ = client.Close() }()
	assertForwardRejected(t, client, forwardTestPayload{DestHost: "run:" + string(e.run.ID), DestPort: 1}, "permission denied: session is protected: only its owner or an admin may steer")
}

func TestDirectTCPIPRejectsNonRunDestination(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	assertForwardRejected(t, e.dial(t), forwardTestPayload{DestHost: "127.0.0.1", DestPort: 1}, "port forwarding targets must be run:<session-id> or terminal")
}

func TestDirectTCPIPRejectsViewer(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	installRunSSHTestService(t, e)
	signer, _ := addMember(t, e, "Vera", domain.RoleViewer, false)
	client, err := e.dialWith(signer, nil)
	if err != nil {
		t.Fatalf("dial viewer: %v", err)
	}
	defer func() { _ = client.Close() }()
	assertForwardRejected(t, client, forwardTestPayload{DestHost: "run:" + string(e.run.ID), DestPort: 1}, "permission denied: steer requires the collaborator role")
}

func startForwardEchoBackend(t *testing.T) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = io.Copy(conn, conn)
	}()
	return listener
}

func openDirectTCPIPChannel(t *testing.T, e *testEnv, signer ssh.Signer, payload forwardTestPayload) ssh.Channel {
	t.Helper()
	client, err := e.dialWith(signer, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	ch, reqs, err := client.OpenChannel("direct-tcpip", ssh.Marshal(payload))
	if err != nil {
		t.Fatalf("open direct-tcpip channel: %v", err)
	}
	t.Cleanup(func() { _ = ch.Close() })
	go func() {
		for range reqs {
		}
	}()
	return ch
}

// revocationWatch counts the server's reads of member that return what
// revoked recognizes, and closes seen on the first: once a forward's check
// has read the revocation, the forward must close without reading it again.
type revocationWatch struct {
	store.Store
	member  domain.MemberID
	revoked func(*domain.Member, error) bool
	reads   atomic.Int32
	seen    chan struct{}
}

func (w *revocationWatch) GetMember(ctx context.Context, id domain.MemberID) (*domain.Member, error) {
	m, err := w.Store.GetMember(ctx, id)
	if id == w.member && w.revoked(m, err) && w.reads.Add(1) == 1 {
		close(w.seen)
	}
	return m, err
}

func watchMemberRevocation(e *testEnv, member domain.MemberID, revoked func(*domain.Member, error) bool) *revocationWatch {
	w := &revocationWatch{Store: e.store, member: member, revoked: revoked, seen: make(chan struct{})}
	e.srv.cfg.Store = w
	return w
}

// waitForwardClosed waits for the forward's revalidation to read the
// revocation, then for ch to close. The forward's loop returns after the
// check that cancels it, so a second revoked read before the close means a
// check saw the revocation and kept the forward open; the waits only catch
// a forward that never rechecks or never closes.
func waitForwardClosed(t *testing.T, ch ssh.Channel, w *revocationWatch) {
	t.Helper()
	select {
	case <-w.seen:
	case <-time.After(forwardWait):
		t.Fatal("forward did not recheck authorization after the revocation")
	}
	closed := make(chan error, 1)
	go func() {
		buf := make([]byte, 1)
		_, err := ch.Read(buf)
		closed <- err
	}()
	select {
	case err := <-closed:
		if err == nil {
			t.Fatal("forward read returned data after authorization revocation")
		}
		if n := w.reads.Load(); n != 1 {
			t.Fatalf("forward closed after %d checks read the revocation, want 1", n)
		}
	case <-time.After(forwardWait):
		t.Fatal("forward remained open after authorization revocation")
	}
}

func assertForwardRejected(t *testing.T, client *ssh.Client, payload forwardTestPayload, message string) {
	t.Helper()
	_, _, err := client.OpenChannel("direct-tcpip", ssh.Marshal(payload))
	if err == nil {
		t.Fatal("OpenChannel succeeded, want rejection")
	}
	var openErr *ssh.OpenChannelError
	if !errors.As(err, &openErr) {
		t.Fatalf("OpenChannel error = %T %v, want *ssh.OpenChannelError", err, err)
	}
	if openErr.Reason != ssh.Prohibited {
		t.Errorf("rejection reason = %v, want ssh.Prohibited", openErr.Reason)
	}
	if openErr.Message != message {
		t.Errorf("rejection message = %q, want %q", openErr.Message, message)
	}
}

func readForwardBytes(t *testing.T, ch ssh.Channel, n int) []byte {
	t.Helper()
	result := make(chan struct {
		data []byte
		err  error
	}, 1)
	go func() {
		data := make([]byte, n)
		_, err := io.ReadFull(ch, data)
		result <- struct {
			data []byte
			err  error
		}{data: data, err: err}
	}()
	select {
	case result := <-result:
		if result.err != nil {
			t.Fatalf("read %d bytes: %v", n, result.err)
		}
		return result.data
	case <-time.After(forwardWait):
		t.Fatalf("timed out reading %d bytes", n)
		return nil
	}
}

func readForwardEOF(t *testing.T, ch ssh.Channel) {
	t.Helper()
	result := make(chan error, 1)
	go func() {
		buf := make([]byte, 1)
		_, err := ch.Read(buf)
		result <- err
	}()
	select {
	case err := <-result:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("read after half-close = %v, want EOF", err)
		}
	case <-time.After(forwardWait):
		t.Fatal("timed out waiting for forwarding EOF")
	}
}
