package relay

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/coder/websocket"
)

// A connection of a server the edge records as signing counts only once
// its first message verifies. A plain one is refused before the edge
// records anything of its hello, sends it a carried, replaces the
// server's live connection or wakes a request waiting for the server; a
// signed one then does all of that.
func TestRecordedServerConnectionCountsOnceItsFirstMessageVerifies(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	id := edgeproto.ServerID(signer.PublicKey())
	e.dir.mu.Lock()
	e.dir.signsSince[id] = time.Now()
	e.dir.mu.Unlock()
	rolledBack := func(h *edgeproto.Hello) {
		h.Name, h.AccessPolicy, h.AgentVersion = "renamed", edgeproto.PolicyApprovedDevices, "rolled-back"
	}
	stored := func() (edgeproto.AccessPolicy, []string) {
		e.dir.mu.Lock()
		defer e.dir.mu.Unlock()
		return e.dir.policies[id], slices.Clone(e.dir.enrollments)
	}
	refused := func(what string) {
		t.Helper()
		s := startSigning(t, e, signer, true, rolledBack)
		s.finish()
		send(t, s.ws, edgeproto.Ping{})
		m, err := recv(t.Context(), s.ws)
		var ce websocket.CloseError
		if !errors.As(err, &ce) || !strings.HasPrefix(ce.Reason, "unsigned; signed since ") {
			t.Fatalf("%s: got %T, %v; want the refusal before any other message", what, m, err)
		}
	}

	live := enrollSigning(t, e, signer, true)
	live.sendSigned(edgeproto.Signing{})
	live.ping()
	policy, enrollments := stored()
	refused("plain connection beside a live one")
	if p, en := stored(); p != policy || !slices.Equal(en, enrollments) {
		t.Fatalf("refused hello recorded: policy %q, enrollments %v; want %q, %v", p, en, policy, enrollments)
	}
	live.ping()

	_ = live.ws.Close(websocket.StatusNormalClosure, "")
	var back chan struct{}
	eventually(t, "server away", func() bool {
		e.r.mu.Lock()
		defer e.r.mu.Unlock()
		if a := e.r.away[id]; a != nil {
			back = a.back
			return true
		}
		return false
	})
	refused("plain connection while away")
	select {
	case <-back:
		t.Fatal("a refused connection woke the requests waiting for the server")
	default:
	}

	s := startSigning(t, e, signer, true, rolledBack)
	s.finish()
	s.sendSigned(edgeproto.Signing{})
	s.ping()
	select {
	case <-back:
	default:
		t.Fatal("a verified connection did not wake the requests waiting for the server")
	}
	if p, en := stored(); p != edgeproto.PolicyApprovedDevices || len(en) != len(enrollments)+1 || !strings.HasSuffix(en[len(en)-1], " rolled-back") {
		t.Fatalf("verified hello: policy %q, enrollments %v", p, en)
	}
}

// An enrollment that read no record before another connection of the
// same server sent its signed Signing either reads the record or makes it
// wait: the older connection, replaced, records nothing, so no server is
// recorded as signing while a plain connection is served.
func TestSigningRecordWaitsForTheServersTurn(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	a := enrollSigning(t, e, signer, true)
	a.ping()

	read, proceed := make(chan struct{}), make(chan struct{})
	committing := make(chan string, 2)
	var once sync.Once
	e.dir.mu.Lock()
	e.dir.enrollHook = func(edgeproto.AccessPolicy, bool) {
		once.Do(func() { close(read) })
		<-proceed
	}
	e.dir.signingHook = func() { committing <- "record written" }
	e.dir.mu.Unlock()
	e.r.turnWait = func(string) { committing <- "record waits for the turn" }

	b := startSigning(t, e, signer, true, nil)
	select {
	case <-read:
	case <-time.After(5 * time.Second):
		t.Fatal("the second enrollment did not read the claim")
	}
	a.sendSigned(edgeproto.Signing{})
	select {
	case got := <-committing:
		t.Log(got)
	case <-time.After(5 * time.Second):
		t.Fatal("the signing record neither waited nor was written")
	}
	close(proceed)
	b.finish()
	send(t, b.ws, edgeproto.Ping{})
	m, err := recv(t.Context(), b.ws)
	_, pong := m.(edgeproto.Pong)
	e.dir.mu.Lock()
	recorded := !e.dir.signsSince[b.id].IsZero()
	e.dir.mu.Unlock()
	if recorded == pong {
		t.Fatalf("recorded %v, plain connection answered %T, %v: want it served exactly when nothing is recorded", recorded, m, err)
	}
}

// A record that cannot be written closes the connection with the write's
// cause first, so the server sends Signing again on its next one: the
// store's error, which names the server, would not fit a close frame.
func TestSigningRecordFailureClosesTheConnection(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	e.dir.signingErr = fmt.Errorf("edgestore: record signing of %s: %w", edgeproto.ServerID(signer.PublicKey()), errors.New("disk I/O error (10)"))
	s := enrollSigning(t, e, signer, true)
	s.sendSigned(edgeproto.Signing{})
	if reason, want := s.closeReason(), "disk I/O error (10) (signing not recorded)"; reason != want {
		t.Fatalf("closed with %q, want %q", reason, want)
	}
}

// A claim that cannot write the signing record with the owner closes the
// connection with the write's cause, not as an internal error, through a
// report with or without Confirm.
func TestClaimSigningRecordFailureClosesWithTheCause(t *testing.T) {
	for _, confirm := range []bool{false, true} {
		e := newEnv(t)
		e.dir.recordErr = fmt.Errorf("edgestore: record claim: %w", errors.New("disk I/O error (10)"))
		s := enrollSigning(t, e, newSigner(t), false)
		s.sendSigned(edgeproto.Signing{})
		s.ping()
		acct := account("7")
		conn := edgeproto.NewConnID()
		e.r.mu.Lock()
		e.r.claims[conn] = claimGrant{serverID: s.id, account: acct, expires: time.Now().Add(time.Minute)}
		e.r.mu.Unlock()
		s.sendSigned(edgeproto.Claimed{ConnID: conn, Owner: edgeproto.AccountPrincipal(acct), Confirm: confirm})
		if reason, want := s.closeReason(), "edgestore: record claim: disk I/O error (10) (signing not recorded)"; reason != want {
			t.Fatalf("confirm %v: closed with %q, want %q", confirm, reason, want)
		}
	}
}

// A Signing is recorded once: after the operator cleared the record, a
// claim on the same connection writes it again only after a new Signing.
func TestRecordedSigningIsNotCarriedIntoAClaim(t *testing.T) {
	for _, confirm := range []bool{false, true} {
		e := newEnv(t)
		s := enrollSigning(t, e, newSigner(t), true)
		s.sendSigned(edgeproto.Signing{})
		s.ping()
		e.dir.mu.Lock()
		delete(e.dir.signsSince, s.id)
		e.dir.mu.Unlock()
		acct := account("owner")
		conn := edgeproto.NewConnID()
		e.r.mu.Lock()
		e.r.claims[conn] = claimGrant{serverID: s.id, account: acct, expires: time.Now().Add(time.Minute)}
		e.r.mu.Unlock()
		s.sendSigned(edgeproto.Claimed{ConnID: conn, Owner: edgeproto.AccountPrincipal(acct), Confirm: confirm})
		if confirm {
			for {
				if res, ok := recvT(t, s.ws).(edgeproto.ClaimResult); ok {
					if res.Error != "" {
						t.Fatalf("claim refused: %s", res.Error)
					}
					break
				}
			}
		}
		s.ping()
		recorded := func() bool {
			e.dir.mu.Lock()
			defer e.dir.mu.Unlock()
			return !e.dir.signsSince[s.id].IsZero()
		}
		if recorded() {
			t.Fatalf("confirm %v: the claim wrote the record again without a new Signing", confirm)
		}
		s.sendSigned(edgeproto.Signing{})
		s.ping()
		if !recorded() {
			t.Fatalf("confirm %v: a new Signing was not recorded", confirm)
		}
	}
}

// A connection enrolled while the record was held records a Signing that
// arrives after the operator cleared the record.
func TestSigningAfterAcceptUnsignedIsRecorded(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	id := edgeproto.ServerID(signer.PublicKey())
	e.dir.mu.Lock()
	e.dir.signsSince[id] = time.Now()
	e.dir.mu.Unlock()
	s := enrollSigning(t, e, signer, true)
	s.ping()
	e.dir.mu.Lock()
	delete(e.dir.signsSince, id)
	e.dir.mu.Unlock()
	s.sendSigned(edgeproto.Signing{})
	s.ping()
	if n := e.signingWrites(); n != 1 {
		t.Fatalf("a Signing after accept-unsigned recorded %d times, want once", n)
	}
}

// A Signing that finds the server's row gone, after an operator's
// `servers remove`, stays to be written by a claim on the connection.
func TestSigningWithoutARowIsRecordedByTheClaim(t *testing.T) {
	for _, confirm := range []bool{false, true} {
		e := newEnv(t)
		s := enrollSigning(t, e, newSigner(t), true)
		e.dir.mu.Lock()
		delete(e.dir.owners, s.id)
		delete(e.dir.ownerOf, s.id)
		e.dir.mu.Unlock()
		s.sendSigned(edgeproto.Signing{})
		s.ping()
		acct := account("7")
		conn := edgeproto.NewConnID()
		e.r.mu.Lock()
		e.r.claims[conn] = claimGrant{serverID: s.id, account: acct, expires: time.Now().Add(time.Minute)}
		e.r.mu.Unlock()
		s.sendSigned(edgeproto.Claimed{ConnID: conn, Owner: edgeproto.AccountPrincipal(acct), Confirm: confirm})
		if confirm {
			for {
				if res, ok := recvT(t, s.ws).(edgeproto.ClaimResult); ok {
					if res.Error != "" {
						t.Fatalf("claim refused: %s", res.Error)
					}
					break
				}
			}
		} else {
			s.ping()
		}
		e.dir.mu.Lock()
		claims, since := e.dir.claimsRecorded, e.dir.signsSince[s.id]
		e.dir.mu.Unlock()
		if claims != 1 || since.IsZero() {
			t.Fatalf("confirm %v: %d claims recorded, signing since %v; want the claim with its record", confirm, claims, since)
		}
	}
}

// A server that signed while unclaimed has the record written with its
// owner, in one write, through a report with or without Confirm.
func TestClaimRecordsSigningWithTheOwner(t *testing.T) {
	for _, confirm := range []bool{false, true} {
		e := newEnv(t)
		e.dir.signingErr = errors.New("test: a write apart from the claim")
		s := enrollSigning(t, e, newSigner(t), false)
		s.sendSigned(edgeproto.Signing{})
		s.ping()
		acct := account("7")
		conn := edgeproto.NewConnID()
		e.r.mu.Lock()
		e.r.claims[conn] = claimGrant{serverID: s.id, account: acct, expires: time.Now().Add(time.Minute)}
		e.r.mu.Unlock()
		s.sendSigned(edgeproto.Claimed{ConnID: conn, Owner: edgeproto.AccountPrincipal(acct), Confirm: confirm})
		if confirm {
			for {
				if res, ok := recvT(t, s.ws).(edgeproto.ClaimResult); ok {
					if res.Error != "" {
						t.Fatalf("claim refused: %s", res.Error)
					}
					break
				}
			}
		} else {
			s.ping()
		}
		e.dir.mu.Lock()
		claims, since := e.dir.claimsRecorded, e.dir.signsSince[s.id]
		e.dir.mu.Unlock()
		if claims != 1 || since.IsZero() {
			t.Fatalf("confirm %v: %d claims recorded, signing since %v; want the claim with its record", confirm, claims, since)
		}
	}
}

// lockedLog holds the lines the relay logs from its goroutines.
type lockedLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// The edge logs that it records a server as signing only when it wrote
// the record: an operator's `servers remove` leaves no row to write.
func TestSigningLoggedOnlyWhenWritten(t *testing.T) {
	e := newEnv(t)
	s := enrollSigning(t, e, newSigner(t), true)
	s.ping()
	e.dir.mu.Lock()
	delete(e.dir.owners, s.id)
	delete(e.dir.ownerOf, s.id)
	e.dir.mu.Unlock()
	var logged lockedLog
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	defer slog.SetDefault(previous)
	s.sendSigned(edgeproto.Signing{})
	s.ping()
	slog.SetDefault(previous)
	if got := logged.String(); strings.Contains(got, "unsigned ones are refused") {
		t.Fatalf("logged a record that was not written: %s", got)
	}
}
