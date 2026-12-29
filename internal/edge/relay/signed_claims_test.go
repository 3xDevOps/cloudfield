package relay

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/coder/websocket"
)

// claimAnswer is the edge's answer to a claim connection opened by claimSoon.
type claimAnswer struct {
	status int
	text   string
	err    error
}

// claimSoon opens a claim connection to serverID with token beside the
// test, and returns where its answer arrives.
func (e *env) claimSoon(t *testing.T, serverID, token string) <-chan claimAnswer {
	t.Helper()
	answer := make(chan claimAnswer, 1)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, e.base+edgeproto.ClaimConnectPath(serverID), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header = bearerHeader(token)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			answer <- claimAnswer{err: err}
			return
		}
		defer func() { _ = resp.Body.Close() }()
		var body edgeproto.ErrorBody
		err = json.NewDecoder(resp.Body).Decode(&body)
		answer <- claimAnswer{status: resp.StatusCode, text: body.Error, err: err}
	}()
	return answer
}

func (a claimAnswer) want(t *testing.T, refusal edgeproto.Refusal) {
	t.Helper()
	if a.err != nil || a.status != refusal.Status() || a.text != string(refusal) {
		t.Fatalf("claim answered %d %q (%v), want %d %q", a.status, a.text, a.err, refusal.Status(), refusal)
	}
}

// A claim connection to a server whose control messages are not signed is
// refused before the edge sends the server its open, so no claim code is
// tried: with the refusal that names what the server lacks, or, for a DSA
// host key, which signs none, the one that names the key. The server stays
// connected.
func TestClaimOfAPlainServerIsRefused(t *testing.T) {
	for _, tt := range []struct {
		name string
		dsa  bool
		want edgeproto.Refusal
	}{
		{"plain", false, edgeproto.RefusalClaimUnsigned},
		{"dsa", true, edgeproto.RefusalClaimDSA},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			signer := newSigner(t)
			if tt.dsa {
				signer = dsaSigner(t)
			}
			a := enrollPlain(t, e, signer)
			go a.run()
			_, token := e.addDevice(t, account("7"), "dev-7")
			status, text := e.getPath(t, edgeproto.ClaimConnectPath(a.id), bearerHeader(token))
			claimAnswer{status: status, text: text}.want(t, tt.want)
			e.r.mu.Lock()
			grants := len(e.r.claims)
			e.r.mu.Unlock()
			if grants != 0 {
				t.Fatal("a refused claim connection left a grant")
			}
			wantOpen(t, a)
			select {
			case m := <-a.msgs:
				t.Fatalf("the server received %T for a refused claim", m)
			default:
			}
		})
	}
}

// A claim connection waits for the server's first message on the
// enrollment's clock: a server that signs it late, but within the time
// its enrollment allows, is admitted, the claim connection opened before
// the message arrived; one that sends nothing by then is refused at that
// time, not a full wait after the claim connection opened, with a refusal
// that says no message came, not that the server does not sign. A server
// the edge records as signing, and whose enrollment waits for that
// message, is admitted by both waits within the same time.
func TestClaimWaitsForTheFirstMessageWithinTheEnrollment(t *testing.T) {
	const limit = 4 * time.Second
	late := limit / 2
	for _, tt := range []struct {
		name     string
		recorded bool
		first    time.Duration
	}{
		{"late signed message", false, late},
		{"late signed message, recorded server", true, late},
		{"no message", false, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			e.r.handshakeTimeout = limit
			e.r.attachDeadline = 100 * time.Millisecond
			signer := newSigner(t)
			id := edgeproto.ServerID(signer.PublicKey())
			if tt.recorded {
				e.dir.mu.Lock()
				e.dir.owners[id] = true
				e.dir.signsSince[id] = time.Now()
				e.dir.mu.Unlock()
			}
			_, token := e.addDevice(t, account("7"), "dev-7")
			start := time.Now()
			s := startSigning(t, e, signer, false, nil)
			s.finish()
			// The edge installs a recorded server's connection only once its
			// first message verified: a claim before that finds none.
			if tt.first == 0 {
				firstBy := e.registration(id).firstBy
				time.Sleep(time.Until(firstBy.Add(-limit / 2)))
				got := <-e.claimSoon(t, id, token)
				got.want(t, edgeproto.RefusalNoFirstMessage)
				// Not before the enrollment's end, and well before a full
				// wait started when the claim connection opened would end,
				// limit/2 after it.
				if after := time.Since(firstBy); after < 0 || after >= limit/4 {
					t.Fatalf("refused %s after the enrollment's end, want at it", after)
				}
				return
			}
			var answer <-chan claimAnswer
			if !tt.recorded {
				answer = e.claimSoon(t, id, token)
			}
			time.Sleep(time.Until(start.Add(tt.first)))
			s.sendSigned(edgeproto.Pong{})
			if tt.recorded {
				// Sent once the edge installed the connection.
				if _, ok := recvT(t, s.ws).(edgeproto.Carried); !ok {
					t.Fatal("want carried once the first message verified")
				}
				answer = e.claimSoon(t, id, token)
			}
			// The open reached the server, which attaches nothing.
			(<-answer).want(t, edgeproto.RefusalNotAttached)
		})
	}
}

// A claim connection follows the server's newer control connection when
// the server reconnects, while the edge waits for the older one's first
// message or after it sent the older one the open: it waits for the newer
// connection's first message and, once that comes signed, opens there.
// When it comes plain, the claim connection is refused as unsigned and
// the newer connection is sent no open.
func TestClaimWaitsForTheFirstMessageOfANewerConnection(t *testing.T) {
	for _, tt := range []struct {
		name   string
		opened bool
		plain  bool
	}{
		{"during the wait", false, false},
		{"during the attach", true, false},
		{"during the attach, plain newer connection", true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			e.r.attachDeadline = 2 * time.Second
			signer := newSigner(t)
			id := edgeproto.ServerID(signer.PublicKey())
			_, token := e.addDevice(t, account("7"), "dev-7")
			older := enrollSigning(t, e, signer, false)
			if tt.opened {
				older.sendSigned(edgeproto.Pong{})
			}
			answer := e.claimSoon(t, id, token)
			if tt.opened {
				nextOpen(t, older)
			} else {
				time.Sleep(200 * time.Millisecond)
			}
			newer := enrollSigning(t, e, signer, false)
			select {
			case got := <-answer:
				t.Fatalf("claim answered %d %q before the newer connection's first message", got.status, got.text)
			case <-time.After(200 * time.Millisecond):
			}
			if tt.plain {
				noOpenBeforePong(t, newer)
				(<-answer).want(t, edgeproto.RefusalClaimUnsigned)
				noOpenBeforePong(t, newer)
				return
			}
			newer.sendSigned(edgeproto.Pong{})
			if open := nextOpen(t, newer); open.Kind != edgeproto.KindClaim {
				t.Fatalf("the newer connection was sent %+v, want the claim's open", open)
			}
			// The open reached the server, which attaches nothing.
			(<-answer).want(t, edgeproto.RefusalNotAttached)
		})
	}
}

// nextOpen returns the next open the edge sends s.
func nextOpen(t *testing.T, s *signingServer) edgeproto.Open {
	t.Helper()
	for {
		if open, ok := recvT(t, s.ws).(edgeproto.Open); ok {
			return open
		}
	}
}

// noOpenBeforePong sends s a plain ping and fails if the edge sends s an
// open before the pong: the edge answers messages in order.
func noOpenBeforePong(t *testing.T, s *signingServer) {
	t.Helper()
	data, err := edgeproto.EncodeControl(edgeproto.Ping{})
	if err != nil {
		t.Fatal(err)
	}
	s.write(data)
	for {
		switch m := recvT(t, s.ws).(type) {
		case edgeproto.Pong:
			return
		case edgeproto.Open:
			t.Fatalf("the newer connection was sent %+v before its first message", m)
		}
	}
}

// A claim reported on a plain connection is not recorded, with or without
// Confirm, even for a grant the edge opened on a signed connection of the
// same server; the confirmed report is answered with the refusal, the
// other closes the connection with it, and the grant stays.
func TestClaimReportOnAPlainConnectionIsRefused(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	a := enroll(t, e, signer)
	a.attach = true
	go a.run()
	acct := account("7")
	open := claimOpen(t, e, a, acct)
	b := enrollPlain(t, e, signer)
	go b.run()
	b.send(t, confirmed(open.ConnID, acct))
	wantClaimResult(t, b, open.ConnID, acct, string(edgeproto.RefusalClaimUnsigned))
	b.send(t, edgeproto.Claimed{ConnID: open.ConnID, Owner: edgeproto.AccountPrincipal(acct)})
	wantCloseReason(t, b, "ownership report refused: control messages not signed (sign_frames); update the server")
	if _, owned := e.dir.owner(a.id); owned || e.claimsRecorded() != 0 || !e.holdsClaim(open.ConnID) {
		t.Fatalf("after plain reports: owned %v, recorded %d, grant kept %v", owned, e.claimsRecorded(), e.holdsClaim(open.ConnID))
	}

	d := enrollPlain(t, e, dsaSigner(t))
	go d.run()
	d.send(t, edgeproto.Claimed{ConnID: edgeproto.NewConnID(), Owner: edgeproto.AccountPrincipal(acct)})
	wantCloseReason(t, d, "ownership report refused: DSA host key signs no control messages (sign_frames); use another key type")
}

// wantCloseReason waits for the edge to close a's control channel and
// fails unless it gave reason, whole.
func wantCloseReason(t *testing.T, a *agent, reason string) {
	t.Helper()
	var ce websocket.CloseError
	if err := a.closedWith(t); !errors.As(err, &ce) || ce.Reason != reason {
		t.Fatalf("closed with %v, want reason %q", err, reason)
	}
}

// A claimed server whose messages are not signed is relayed as before: its
// members connect and its directory is stored.
func TestClaimedPlainServerKeepsWorking(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	id := edgeproto.ServerID(signer.PublicKey())
	e.dir.mu.Lock()
	e.dir.owners[id] = true
	e.dir.ownerOf[id] = edgeproto.AccountPrincipal(account("owner"))
	e.dir.mu.Unlock()
	a := enrollPlain(t, e, signer)
	a.attach = true
	go a.run()
	acct := account("1")
	e.dir.addMember(a.id, acct)
	_, token := e.addDevice(t, acct, "dev-1")
	client, server := e.connect(t, a, token)
	roundTrip(t, client, server, "member connection to a plain claimed server")
	pushDirectory(t, a, "plain")
	eventually(t, "directory stored", storedDirectory(e, id, "plain"))
}
