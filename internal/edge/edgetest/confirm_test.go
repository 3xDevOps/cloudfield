package edgetest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/edge/relay"
	edgestore "github.com/3xDevOps/cloudfield/internal/edge/store"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// The tests here hold a claim connection open while the server waits up
// to 10 s for the edge, and the real client holds configDirMu for as long
// as its claim runs, so they do not run in parallel: a parallel test's
// client would wait behind them.

// holdFirstReport has the proxy hold the first claim report s sends, and
// hands it to the test on seen. The proxy passes on what the function
// the test sends on decide returns for it.
func holdFirstReport(t *testing.T, h *harness, s *serverNode) (seen <-chan logEntry, decide chan<- func(logEntry) (edgeproto.Message, bool)) {
	t.Helper()
	held := make(chan logEntry, 1)
	decided := make(chan func(logEntry) (edgeproto.Message, bool), 1)
	var taken atomic.Bool
	// Read once: a restart writes s.id while the proxy runs this.
	id := s.id
	h.proxy.setTamper(t, func(e logEntry) (edgeproto.Message, bool) {
		if _, ok := e.msg.(edgeproto.Claimed); !ok || e.fromEdge || e.serverID != id || !taken.CompareAndSwap(false, true) {
			return e.msg, true
		}
		held <- e
		return (<-decided)(e)
	})
	t.Cleanup(func() {
		select {
		case decided <- drop:
		default:
		}
	})
	return held, decided
}

// since returns the messages recorded at or after from.
func (p *proxy) since(from int) []logEntry {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]logEntry(nil), p.log[from:]...)
}

// dropFirstAnswer has the proxy lose the edge's first answer to a claim
// report of s, and closes the returned channel when it did.
func dropFirstAnswer(t *testing.T, h *harness, s *serverNode) <-chan struct{} {
	answered := make(chan struct{})
	var dropped atomic.Bool
	id := s.id
	h.proxy.setTamper(t, func(e logEntry) (edgeproto.Message, bool) {
		if _, ok := e.msg.(edgeproto.ClaimResult); ok && e.serverID == id && dropped.CompareAndSwap(false, true) {
			close(answered)
			return nil, false
		}
		return e.msg, true
	})
	return answered
}

// drop loses a held message, as a connection that ends under it does.
func drop(logEntry) (edgeproto.Message, bool) { return nil, false }

// claimAsync claims the server code names as c, and sends the claim's
// error when it returns.
func (h *harness) claimAsync(c *client, code string) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := h.claim(c, code)
		done <- err
	}()
	return done
}

// serverAdvice ends the server's refusal of a claim whose answer was lost
// while its code can claim again; clientAdvice the client's error after a
// claim connection that ended without an answer.
const (
	serverAdvice = "Run the same command again; if the edge answers that the server is already claimed or not connected, it has not reconnected yet: wait a few seconds."
	clientAdvice = "The claim was not confirmed. If the edge restarted before storing it, run the same command again."
)

// notConfirmed fails unless err is a claim that ended with either advice.
func notConfirmed(t *testing.T, err error) {
	t.Helper()
	if err == nil || !strings.HasSuffix(err.Error(), serverAdvice) && !strings.HasSuffix(err.Error(), clientAdvice) {
		t.Fatalf("claim whose answer was lost: %v, want it to end with %q or %q", err, serverAdvice, clientAdvice)
	}
}

// claimAgain waits for s to be connected and the edge to record no owner
// for it, then claims it as c with code, as running the same command
// again does.
func (h *harness) claimAgain(t *testing.T, c *client, s *serverNode, code string) {
	t.Helper()
	eventually(t, "the server connected", func() error {
		if !s.agent.Connected() {
			return errors.New("not connected")
		}
		return nil
	})
	eventually(t, "the edge records no owner", func() error {
		srv, err := h.edgeStore().Server(context.Background(), s.id)
		switch {
		case errors.Is(err, edgestore.ErrNotFound):
		case err != nil:
			return err
		case srv.Owner != nil:
			return fmt.Errorf("owner %s", srv.Owner.Login)
		}
		return nil
	})
	if res, err := h.claim(c, code); err != nil || res.Config.ServerID != s.id {
		t.Fatalf("the same command again: %+v, %v", res.Config, err)
	}
}

func waitFor[T any](t *testing.T, what string, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(waitTimeout):
		t.Fatalf("no %s within %s", what, waitTimeout)
		var zero T
		return zero
	}
}

// reported waits for the claim report held on seen, and fails with the
// claim's own error when the claim ends first.
func reported(t *testing.T, seen <-chan logEntry, done <-chan error) logEntry {
	t.Helper()
	select {
	case e := <-seen:
		return e
	case err := <-done:
		t.Fatalf("the claim ended before its report: %v", err)
	case <-time.After(waitTimeout):
		t.Fatalf("no claim report within %s", waitTimeout)
	}
	return logEntry{}
}

// agreeOn waits until the edge and s both hold u as s's owner, or both
// none when u is nil.
func (h *harness) agreeOn(t *testing.T, s *serverNode, u *ghUser) {
	t.Helper()
	want := "none"
	if u != nil {
		want = fmt.Sprint(u.ID)
	}
	eventually(t, "the edge and the server agree on the owner", func() error {
		atEdge, atServer := "none", "none"
		srv, err := h.edgeStore().Server(context.Background(), s.id)
		switch {
		case errors.Is(err, edgestore.ErrNotFound):
		case err != nil:
			return err
		case srv.Owner != nil:
			atEdge = srv.Owner.Subject
		}
		owner, err := s.state().Owner()
		if err != nil {
			return err
		}
		if owner != nil {
			atServer = owner.Subject
		}
		if atEdge != want || atServer != want {
			return fmt.Errorf("owner at the edge %s, at the server %s; want %s", atEdge, atServer, want)
		}
		return nil
	})
}

// codeSpent fails unless s's claim code is gone, as a recorded claim
// leaves it.
func codeSpent(t *testing.T, s *serverNode) {
	t.Helper()
	if c, ok, err := s.state().ClaimCode(); err != nil || ok {
		t.Fatalf("claim code after the claim: %+v, %v, %v; want none", c, ok, err)
	}
}

// noMembers fails unless s has no member: a claim the edge did not
// confirm admitted nobody.
func noMembers(t *testing.T, s *serverNode) {
	t.Helper()
	if members, err := s.db.ListMembers(context.Background()); err != nil || len(members) != 0 {
		t.Fatalf("members after a claim the edge did not confirm: %+v, %v; want none", members, err)
	}
}

// enrollHold is the relay's view of the edge's account service. Once
// armed, it holds the next enrollment, in the server's turn, after it
// read the claim, tells read what it read and waits for proceed.
type enrollHold struct {
	relay.Directory
	mu      sync.Mutex
	armed   bool
	read    chan bool
	proceed chan struct{}
	once    sync.Once
}

func (d *enrollHold) Enroll(ctx context.Context, serverID, name string, policy edgeproto.AccessPolicy, origin, agentVersion string) (bool, error) {
	claimed, err := d.Directory.Enroll(ctx, serverID, name, policy, origin, agentVersion)
	d.mu.Lock()
	held := d.armed
	d.armed = false
	d.mu.Unlock()
	if held {
		d.read <- claimed
		<-d.proceed
	}
	return claimed, err
}

func (d *enrollHold) arm() {
	d.mu.Lock()
	d.armed = true
	d.mu.Unlock()
}

func (d *enrollHold) release() { d.once.Do(func() { close(d.proceed) }) }

// holdEnrollments restarts h's edge with an enrollHold in front of its
// account service.
func holdEnrollments(t *testing.T, h *harness) *enrollHold {
	hold := &enrollHold{read: make(chan bool, 1), proceed: make(chan struct{})}
	t.Cleanup(hold.release)
	h.directory = func(d relay.Directory) relay.Directory {
		hold.Directory = d
		return hold
	}
	h.stopEdge()
	h.startEdge()
	return hold
}

// A move probe replaces the server's control connection while the claim
// report is on its way, and the report is lost with that connection. The
// claimant is told to run the same command again, nobody was admitted,
// and the same command claims.
func TestClaimLostInAMoveProbeRunsAgain(t *testing.T) {
	h := newHarness(t)
	s := h.newServer(edgeproto.PolicyAccount)
	al := h.login(alice)[0]
	seen, decide := holdFirstReport(t, h, s)
	code := s.claimCode(t, time.Now())
	done := h.claimAsync(al, code)
	reported(t, seen, done)

	if _, err := moveHeld(t, s, h.relayURL, "http://127.0.0.3:9"); err == nil {
		t.Fatal("move to an address the edge does not serve succeeded")
	}
	decide <- drop
	notConfirmed(t, waitFor(t, "claim result", done))
	h.agreeOn(t, s, nil)
	noMembers(t, s)
	h.claimAgain(t, al, s, code)
	h.agreeOn(t, s, &alice)
	codeSpent(t, s)
	h.mustDial(al, s)
}

// The server leaves the edge after the claim was confirmed: the leave
// removes the claim at the edge and on the server.
func TestClaimThenLeave(t *testing.T) {
	h := newHarness(t)
	s := h.newServer(edgeproto.PolicyAccount)
	al := h.login(alice)[0]
	h.claimServer(al, s)
	h.agreeOn(t, s, &alice)
	if err := moveAgent(t, s, h.relayURL).Leave(t.Context()); err != nil {
		t.Fatalf("leave: %v", err)
	}
	h.agreeOn(t, s, nil)
}

// `cloudfield-server edge leave` reads the server unclaimed, in the
// server's turn, before the claim report reaches the edge on the running
// server's connection, which the leave then replaces. Nothing records
// the claim: the claimant is refused, neither the edge nor the server
// keeps an owner, and nobody was admitted.
func TestLeaveBeforeTheClaimIsRecorded(t *testing.T) {
	h := newHarness(t)
	hold := holdEnrollments(t, h)
	s := h.newServer(edgeproto.PolicyAccount)
	al := h.login(alice)[0]
	seen, decide := holdFirstReport(t, h, s)
	done := h.claimAsync(al, s.claimCode(t, time.Now()))
	report := reported(t, seen, done)

	hold.arm()
	leaver := moveAgent(t, s, h.relayURL)
	left := make(chan error, 1)
	go func() { left <- leaver.Leave(context.Background()) }()
	if waitFor(t, "the leave's read of the claim", hold.read) {
		t.Fatal("the leave read the server claimed")
	}
	// The report, then a ping on the same connection: the pong shows the
	// edge read the report before the leave goes on.
	from := h.proxy.mark()
	decide <- func(e logEntry) (edgeproto.Message, bool) {
		for _, m := range []edgeproto.Message{e.msg, edgeproto.Ping{}} {
			data, err := edgeproto.EncodeControl(m)
			if err == nil {
				err = e.link.edge.Write(context.Background(), websocket.MessageText, data)
			}
			if err != nil {
				t.Errorf("write %T on the claim's connection: %v", m, err)
			}
		}
		return e.msg, false
	}
	h.proxy.await(t, "the pong after the report", from, func(e logEntry) bool {
		_, ok := e.msg.(edgeproto.Pong)
		return ok && e.fromEdge && e.link == report.link
	})
	from = h.proxy.mark()
	hold.release()
	if err := waitFor(t, "leave", left); err != nil {
		t.Fatalf("leave: %v", err)
	}
	// The leave's ready, then the running server's, which the leave
	// displaced, as it connects again.
	ready := func(e logEntry) bool {
		r, ok := e.msg.(edgeproto.Ready)
		return ok && r.ServerID == s.id
	}
	leaving := h.proxy.await(t, "the leave's ready", from, ready)
	back := h.proxy.await(t, "the running server back", from, func(e logEntry) bool {
		return ready(e) && e.link != leaving.link
	})
	if r := back.msg.(edgeproto.Ready); r.State != edgeproto.StateUnclaimed {
		t.Errorf("the edge holds the server %s after the leave, want unclaimed", r.State)
	}
	h.agreeOn(t, s, nil)
	if err := waitFor(t, "claim result", done); err == nil {
		t.Fatal("the claim succeeded across the leave")
	}
	noMembers(t, s)
}

// The edge records the claim, but its answer is lost, and the owner
// removes the server at the edge while the server is offline. The server
// comes back with no owner, and nothing recreates the edge's record.
func TestRemovalWhileTheClaimsAnswerIsLost(t *testing.T) {
	h := newHarness(t)
	s := h.newServer(edgeproto.PolicyAccount)
	al := h.login(alice)[0]
	b, err := h.signIn(alice)
	if err != nil {
		t.Fatal(err)
	}
	answered := dropFirstAnswer(t, h, s)
	done := h.claimAsync(al, s.claimCode(t, time.Now()))
	waitFor(t, "the edge's answer", answered)
	h.waitEdgeOwner(t, s, &alice)

	h.proxy.cutServers()
	eventually(t, "server off the edge", func() error {
		if h.relay().Online(s.id) {
			return errors.New("still online")
		}
		return nil
	})
	resp, page, err := b.post("/servers/remove", url.Values{"server": {s.id}})
	if err != nil || resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("remove on the Servers page: %v %v\n%s", err, resp, page)
	}
	h.proxy.restoreServers()
	h.agreeOn(t, s, nil)
	if srv, err := h.edgeStore().Server(t.Context(), s.id); !errors.Is(err, edgestore.ErrNotFound) {
		t.Fatalf("the edge holds %+v, %v after the removal; want no row", srv, err)
	}
	if err := waitFor(t, "claim result", done); err == nil {
		t.Fatal("the claim whose answer was lost succeeded")
	}
	noMembers(t, s)
}

// The server process stops while its claim report is on the way, and the
// report is lost. The claimant is told the claim was not confirmed, and
// the same command claims with the restarted server.
func TestClaimLostInAServerRestartRunsAgain(t *testing.T) {
	h := newHarness(t)
	s := h.newServer(edgeproto.PolicyAccount)
	al := h.login(alice)[0]
	seen, decide := holdFirstReport(t, h, s)
	code := s.claimCode(t, time.Now())
	done := h.claimAsync(al, code)
	reported(t, seen, done)
	decide <- drop
	s.restart(s.policy)
	notConfirmed(t, waitFor(t, "claim result", done))
	h.agreeOn(t, s, nil)
	h.claimAgain(t, al, s, code)
	h.agreeOn(t, s, &alice)
	codeSpent(t, s)
	h.mustDial(al, s)
}

// The edge records the claim and its answer is lost. The server waits 10
// s for it, records no owner, admits nobody, keeps the code with one
// attempt spent and closes its control connection; the claimant gets the
// timeout and is told to run the same command again. The next connection
// tells the edge the server is ownerless, and the same command claims. A
// restart after that leaves both as they are.
func TestLostAnswerThenTheSameCommandClaims(t *testing.T) {
	h := newHarness(t)
	s := h.newServer(edgeproto.PolicyAccount)
	al := h.login(alice)[0]
	answered := dropFirstAnswer(t, h, s)
	code := s.claimCode(t, time.Now())
	done := h.claimAsync(al, code)
	waitFor(t, "the edge's answer", answered)
	h.waitEdgeOwner(t, s, &alice)
	err := waitFor(t, "claim result", done)
	if err == nil || !strings.Contains(err.Error(), "the edge did not answer the claim within 10s") || !strings.HasSuffix(err.Error(), serverAdvice) {
		t.Fatalf("claim whose answer was lost: %v, want the timeout named, then %q", err, serverAdvice)
	}
	noMembers(t, s)
	if left := s.claimAttemptsLeft(t); left != edgeproto.ClaimCodeAttempts-1 {
		t.Fatalf("%d claim attempts left, want %d", left, edgeproto.ClaimCodeAttempts-1)
	}
	h.claimAgain(t, al, s, code)
	h.agreeOn(t, s, &alice)
	codeSpent(t, s)

	s.restart(s.policy)
	h.agreeOn(t, s, &alice)
	h.mustDial(al, s)
}

// The edge restarts after the claim report reached it and before it
// stored the claim. The claimant is told to run the same command again;
// the server keeps the code with the attempt spent, and the same command
// claims.
func TestClaimLostInAnEdgeRestart(t *testing.T) {
	h := newHarness(t)
	s := h.newServer(edgeproto.PolicyAccount)
	al := h.login(alice)[0]
	seen, decide := holdFirstReport(t, h, s)
	code := s.claimCode(t, time.Now())
	done := h.claimAsync(al, code)
	reported(t, seen, done)
	decide <- drop
	h.stopEdge()
	h.startEdge()
	notConfirmed(t, waitFor(t, "claim result", done))
	h.agreeOn(t, s, nil)
	noMembers(t, s)
	if left := s.claimAttemptsLeft(t); left != edgeproto.ClaimCodeAttempts-1 {
		t.Fatalf("%d claim attempts left, want %d", left, edgeproto.ClaimCodeAttempts-1)
	}
	h.claimAgain(t, al, s, code)
	h.agreeOn(t, s, &alice)
}

// An edge that does not offer to confirm claims, as an edge before this
// version, gets the report without Confirm, and the server records the
// owner once it is sent, as before. A claim waiting for an edge that
// confirmed claims, rolled back meanwhile, ends with the connection, and
// the claimant claims again.
func TestClaimWithAnEdgeThatDoesNotConfirm(t *testing.T) {
	h := newHarness(t)
	s := h.newServer(edgeproto.PolicyAccount)
	al := h.login(alice)[0]
	seen, decide := holdFirstReport(t, h, s)
	code := s.claimCode(t, time.Now())
	done := h.claimAsync(al, code)
	if m := reported(t, seen, done).msg.(edgeproto.Claimed); !m.Confirm {
		t.Fatalf("report %+v to an edge that confirms claims does not ask it to", m)
	}
	decide <- drop

	from := h.proxy.mark()
	h.proxy.setTamper(t, func(e logEntry) (edgeproto.Message, bool) {
		if r, ok := e.msg.(edgeproto.Ready); ok && e.fromEdge {
			r.ConfirmsClaims = false
			return r, true
		}
		return e.msg, true
	})
	h.proxy.closeLinks()
	if err := waitFor(t, "claim result", done); err == nil {
		t.Fatal("the claim ended with the rolled-back edge's connection succeeded")
	}
	h.agreeOn(t, s, nil)
	noMembers(t, s)
	eventually(t, "the server connected", func() error {
		if !s.agent.Connected() {
			return errors.New("not connected")
		}
		return nil
	})

	res, err := h.claim(al, code)
	if err != nil || res.Config.ServerID != s.id {
		t.Fatalf("claim again: %+v, %v", res.Config, err)
	}
	h.agreeOn(t, s, &alice)
	codeSpent(t, s)
	var reports int
	for _, e := range h.proxy.since(from) {
		switch m := e.msg.(type) {
		case edgeproto.Claimed:
			reports++
			if m.Confirm {
				t.Errorf("report %+v asks an edge that does not confirm claims to confirm", m)
			}
		case edgeproto.ClaimResult:
			t.Errorf("the edge answered %+v to a report without Confirm", m)
		}
	}
	if reports != 1 {
		t.Errorf("%d claim reports to the edge that does not confirm, want 1", reports)
	}
	h.mustDial(al, s)
}

// The claimant's device is revoked while the edge records an --admin
// claim, so the admission after the edge's answer refuses it. The
// client shows the refusal inside what happened to the claim, and that
// the code is gone: the --admin code was destroyed before admission.
func TestRevokedDuringTheClaimSaysTheCodeIsGone(t *testing.T) {
	h := newHarness(t)
	s := h.newServer(edgeproto.PolicyAccount)
	al := h.login(alice)[0]
	h.claimServer(al, s)
	if err := moveAgent(t, s, h.relayURL).Leave(t.Context()); err != nil {
		t.Fatalf("leave: %v", err)
	}
	h.agreeOn(t, s, nil)
	eventually(t, "the server connected again", func() error {
		if !s.agent.Connected() {
			return errors.New("not connected")
		}
		return nil
	})
	member := s.memberOf(t, alice)
	seen, decide := holdFirstReport(t, h, s)
	done := h.claimAsync(al, s.recoveryCode(t, member.ID))
	reported(t, seen, done)
	devices := s.devicesOf(t, member.ID)
	if len(devices) != 1 {
		t.Fatalf("alice's devices: %+v", devices)
	}
	if err := s.local(t, member.ID, protocol.MethodMemberDeviceRevoke, protocol.MemberDeviceRevokeParams{DeviceID: string(devices[0].ID)}, nil); err != nil {
		t.Fatalf("revoke alice's device: %v", err)
	}
	decide <- func(e logEntry) (edgeproto.Message, bool) { return e.msg, true }
	err := waitFor(t, "claim result", done)
	for _, want := range []string{
		"the claim failed on the server: the edge recorded the claim, and the server did not admit the claimant: device ",
		"was revoked on this server; claim from another device",
		"Claim with a new code from `sudo cloudfield-server edge claim-code --admin <member id>`",
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("claim whose device was revoked while the edge recorded it: %v, want %q in it", err, want)
		}
	}
	codeSpent(t, s)
	h.agreeOn(t, s, nil)
}
