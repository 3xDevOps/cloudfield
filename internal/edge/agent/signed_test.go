package edgeagent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"golang.org/x/crypto/ssh"
)

const noProofRefusal = "but did not prove on this connection that it holds it"

// serverWith is a server on dir with hostKey, so it keeps its server id
// across restarts.
func serverWith(t *testing.T, edgeURL, dir string, sshd *fakeSSH, hostKey ssh.Signer) *Agent {
	t.Helper()
	a, err := New(Config{EdgeURL: edgeURL, DataDir: dir, SSH: sshd, HostKey: hostKey})
	if err != nil {
		t.Fatal(err)
	}
	a.minBackoff, a.maxBackoff = 10*time.Millisecond, 50*time.Millisecond
	return a
}

// enrollUntilDirectory runs a server on dir with edge until it pushed its
// directory, then stops it.
func enrollUntilDirectory(t *testing.T, edge *fakeEdge, dir string, sshd *fakeSSH, hostKey ssh.Signer) {
	t.Helper()
	a := serverWith(t, edge.srv.URL, dir, sshd, hostKey)
	stop, _ := run(t, a)
	defer stop()
	expect[edgeproto.Directory](t, edge.nextControl(t))
}

// noMessages fails when the server sent anything on ec before it closed.
func noMessages(t *testing.T, ec *edgeControl) {
	t.Helper()
	deadline := time.After(waitFor)
	for {
		select {
		case m, ok := <-ec.msgs:
			if !ok {
				return
			}
			t.Errorf("the server sent %T on an enrollment it refused", m)
		case <-deadline:
			t.Fatal("the server kept the refused enrollment open")
		}
	}
}

func TestFirstKeyProofIsRecorded(t *testing.T) {
	edge := newFakeEdge(t)
	signedNotices(edge, edge.priv, nil)
	dir, hostKey := t.TempDir(), newHostKey(t)
	before := time.Now().Add(-time.Second)
	enrollUntilDirectory(t, edge, dir, newFakeSSH(), hostKey)
	state := OpenState(dir)
	first, err := state.SignedSince(edge.pub)
	if err != nil || first.Before(before) {
		t.Fatalf("signed since = %v, %v; want the first proof's time", first, err)
	}
	enrollUntilDirectory(t, edge, dir, newFakeSSH(), hostKey)
	if again, err := state.SignedSince(edge.pub); err != nil || !again.Equal(first) {
		t.Fatalf("signed since after a second enrollment = %v, %v; want %v kept", again, err, first)
	}
}

func TestEdgeThatNeverProvedItsKeyKeepsConnecting(t *testing.T) {
	edge := newFakeEdge(t)
	signedNotices(edge, nil, nil)
	dir, hostKey := t.TempDir(), newHostKey(t)
	for range 2 {
		enrollUntilDirectory(t, edge, dir, newFakeSSH(), hostKey)
	}
	if since, err := OpenState(dir).SignedSince(edge.pub); err != nil || !since.IsZero() {
		t.Fatalf("signed since = %v, %v; want none", since, err)
	}
}

// After an edge proved it holds its key, a ready from that key whose
// notices are not signed for this server, the origin it dialed and its
// nonce is refused before the server applies any of it or of an Unenroll
// sent right behind it: the owner, the edge state and the record stay,
// and nothing is sent to the edge.
func TestConnectionWithoutKeyProofAfterOneWithItIsRefused(t *testing.T) {
	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		sign func(e *fakeEdge, id string, nonce []byte) []byte
	}{
		{"no signature", func(*fakeEdge, string, []byte) []byte { return nil }},
		{"another key", func(e *fakeEdge, id string, nonce []byte) []byte {
			return edgeproto.SignNotices(other, id, e.origin, nonce, nil)
		}},
		{"another server", func(e *fakeEdge, _ string, nonce []byte) []byte {
			return edgeproto.SignNotices(e.priv, "aaaaaaaaaaaaaaaaaaaaaaaaaa", e.origin, nonce, nil)
		}},
		{"another origin", func(e *fakeEdge, id string, nonce []byte) []byte {
			return edgeproto.SignNotices(e.priv, id, "https://edge2.example.test", nonce, nil)
		}},
		{"another nonce", func(e *fakeEdge, id string, _ []byte) []byte {
			return edgeproto.SignNotices(e.priv, id, e.origin, make([]byte, edgeproto.NonceSize), nil)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			signed := newFakeEdge(t)
			signed.state = edgeproto.StateClaimed
			signedNotices(signed, signed.priv, nil)
			dir, hostKey := t.TempDir(), newHostKey(t)
			state := OpenState(dir)
			owner := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1"}
			setOwner(t, state, signed.pub, owner)
			sshd := newFakeSSH()
			sshd.entries = []edgeproto.DirectoryEntry{{Kind: edgeproto.EntryMember, Provider: owner.Provider, Subject: owner.Subject, Role: "admin"}}
			enrollUntilDirectory(t, signed, dir, sshd, hostKey)
			since, err := state.SignedSince(signed.pub)
			if err != nil || since.IsZero() {
				t.Fatalf("signed since = %v, %v; want the first proof recorded", since, err)
			}

			unsigned := newFakeEdgeWithKey(t, signed.priv)
			unsigned.notices = func(id string, nonce []byte) ([]edgeproto.Notice, []byte) {
				return nil, tc.sign(unsigned, id, nonce)
			}
			unsigned.afterReady = []edgeproto.Message{edgeproto.Unenroll{}}
			a := serverWith(t, unsigned.srv.URL, dir, sshd, hostKey)
			stop, _ := run(t, a)
			st := waitStatus(t, state, func(st Status) bool { return strings.Contains(st.Error, noProofRefusal) })
			want := "the edge at " + unsigned.origin + " presented the pinned key " + edgeproto.EdgeKeyFingerprint(signed.pub) + " " + noProofRefusal
			if !strings.HasPrefix(st.Error, want) || !strings.Contains(st.Error, "edge trust") || !strings.Contains(st.Error, "--config") {
				t.Fatalf("status error = %q, want it to start %q and name edge trust with the service's --config", st.Error, want)
			}
			noMessages(t, unsigned.nextControl(t))
			stop()
			if got, err := state.Owner(); err != nil || got == nil || *got != owner {
				t.Errorf("owner = %+v, %v; want %+v kept", got, err, owner)
			}
			if got, err := state.EdgeState(a.serverID); err != nil || got != edgeproto.StateClaimed {
				t.Errorf("edge state = %q, %v; want claimed kept", got, err)
			}
			if got, err := state.SignedSince(signed.pub); err != nil || !got.Equal(since) {
				t.Errorf("signed since = %v, %v; want %v kept", got, err, since)
			}
		})
	}
}

// trustKey does what edge trust does after a yes for key: it pins key,
// or removes its proof record when key is pinned.
func trustKey(state *State, key ed25519.PublicKey) error {
	was, err := state.PinnedKey()
	if err != nil {
		return err
	}
	since, frames, sinceErr := state.Signs(key)
	return state.Trust(key, was, since, frames, sinceErr)
}

// A later edge's notices verify as sent: after the edge proved its key, a
// ready whose signed notices hold an entry this build does not know is
// accepted, and only the entries it knows are kept.
func TestLaterEdgeNoticesKeepTheConnection(t *testing.T) {
	edge := newFakeEdge(t)
	signedNotices(edge, edge.priv, nil)
	dir, hostKey := t.TempDir(), newHostKey(t)
	enrollUntilDirectory(t, edge, dir, newFakeSSH(), hostKey)
	state := OpenState(dir)
	if since, err := state.SignedSince(edge.pub); err != nil || since.IsZero() {
		t.Fatalf("signed since = %v, %v; want the first proof recorded", since, err)
	}

	known := edgeproto.Notice{State: edgeproto.NoticeRetiring, Origin: "https://edge.example.test", Replacement: "https://edge2.example.test"}
	later := edgeproto.Notice{State: "moved", Origin: "https://edge3.example.test", Replacement: "https://edge2.example.test"}
	signedNotices(edge, edge.priv, []edgeproto.Notice{later, known})
	edge.unchecked = true
	enrollUntilDirectory(t, edge, dir, newFakeSSH(), hostKey)
	stored, err := state.Notices(edgeproto.ServerID(hostKey.PublicKey()))
	if err != nil || len(stored.Notices) != 1 || stored.Notices[0] != known {
		t.Fatalf("stored notices = %+v, %v; want only %+v", stored.Notices, err, known)
	}
}

// After an edge proved it holds its key, a ready whose notices cannot be
// read as sent, whatever list the signature covers, is refused, and the
// stored notices stay: a notices member that comes more than once, a list
// over MaxRelayOrigins, an entry that is not a notice.
func TestUnreadableNoticesAreRefusedAfterAProof(t *testing.T) {
	signed := newFakeEdge(t)
	warning := edgeproto.Notice{State: edgeproto.NoticeRetiring, Origin: signed.origin, Replacement: "https://edge2.example.test"}
	signedNotices(signed, signed.priv, []edgeproto.Notice{warning})
	dir, hostKey := t.TempDir(), newHostKey(t)
	enrollUntilDirectory(t, signed, dir, newFakeSSH(), hostKey)
	state := OpenState(dir)
	since, err := state.SignedSince(signed.pub)
	if err != nil || since.IsZero() {
		t.Fatalf("signed since = %v, %v; want the first proof recorded", since, err)
	}
	serverID := edgeproto.ServerID(hostKey.PublicKey())

	retired := edgeproto.Notice{State: edgeproto.NoticeRetired, Origin: signed.origin, Replacement: "https://edge3.example.test"}
	entry, err := json.Marshal(retired)
	if err != nil {
		t.Fatal(err)
	}
	var many []edgeproto.Notice
	for i := range edgeproto.MaxRelayOrigins + 1 {
		many = append(many, edgeproto.Notice{State: edgeproto.NoticeRetiring, Origin: fmt.Sprintf("https://old%d.example.test", i), Replacement: signed.origin})
	}
	manyJSON, err := json.Marshal(many)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, members, err string
		signedList         []edgeproto.Notice
	}{
		{"a signed empty list after a notice", `"notices":[` + string(entry) + `],"notices":[]`, "more than once", nil},
		{"a notice after a signed empty list", `"notices":[],"notices":[` + string(entry) + `]`, "more than once", nil},
		{"a notice after a member that is not a list", `"notices":5,"notices":[` + string(entry) + `]`, "more than once", nil},
		{"a signed empty list under another spelling", `"Notices":[` + string(entry) + `],"notices":[]`, "more than once", nil},
		{"more than the limit, all signed", `"notices":` + string(manyJSON), "more than 16 notices", many},
		{"an entry that is not a notice", `"notices":[{"state":5},` + string(entry) + `]`, "notice 1", []edgeproto.Notice{retired}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			edge := newFakeEdgeWithKey(t, signed.priv)
			signedNotices(edge, edge.priv, tc.signedList)
			edge.unchecked, edge.noticesJSON = true, tc.members
			a := serverWith(t, edge.srv.URL, dir, newFakeSSH(), hostKey)
			stop, _ := run(t, a)
			refusal := "the edge at " + edge.origin + " presented the pinned key "
			st := waitStatus(t, state, func(st Status) bool { return strings.HasPrefix(st.Error, refusal) })
			if !strings.Contains(st.Error, noProofRefusal) || !strings.Contains(st.Error, tc.err) {
				t.Errorf("status error = %q, want the refusal naming %q", st.Error, tc.err)
			}
			stop()
			if stored, err := state.Notices(serverID); err != nil || len(stored.Notices) != 1 || stored.Notices[0] != warning {
				t.Errorf("stored notices = %+v, %v; want only %+v kept", stored.Notices, err, warning)
			}
			if got, err := state.SignedSince(signed.pub); err != nil || !got.Equal(since) {
				t.Errorf("signed since = %v, %v; want %v kept", got, err, since)
			}
		})
	}
}

// A record that holds no time is unreadable: the server refuses every
// connection, edge status and edge trust show the error, and edge trust
// removes it.
func TestKeyProofRecordWithoutATimeIsUnreadable(t *testing.T) {
	edge := newFakeEdge(t)
	signedNotices(edge, edge.priv, nil)
	dir, hostKey := t.TempDir(), newHostKey(t)
	enrollUntilDirectory(t, edge, dir, newFakeSSH(), hostKey)
	state := OpenState(dir)
	if err := state.write(keyDirFile(edge.pub, signedFile), map[string]any{"ready": nil}); err != nil {
		t.Fatal(err)
	}
	if _, err := state.SignedSince(edge.pub); err == nil || !strings.Contains(err.Error(), "holds no time") {
		t.Fatalf("signed since of a record without a time = %v, want an error", err)
	}
	a := serverWith(t, edge.srv.URL, dir, newFakeSSH(), hostKey)
	stop, _ := run(t, a)
	waitStatus(t, state, func(st Status) bool { return strings.Contains(st.Error, "holds no time") })
	stop()
	for len(edge.controls) > 0 {
		<-edge.controls
	}
	if err := trustKey(state, edge.pub); err != nil {
		t.Fatal(err)
	}
	enrollUntilDirectory(t, edge, dir, newFakeSSH(), hostKey)
	if since, err := state.SignedSince(edge.pub); err != nil || since.IsZero() {
		t.Fatalf("signed since after edge trust = %v, %v; want the proof recorded again", since, err)
	}
}

// Trust changes nothing when the pin or the proof record is no longer
// what edge trust showed.
func TestTrustRefusesWhatChangedSinceItWasShown(t *testing.T) {
	key, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	state := OpenState(t.TempDir())
	if err := trustKey(state, key); err != nil {
		t.Fatal(err)
	}
	if err := state.recordSigned(key, time.Now()); err != nil {
		t.Fatal(err)
	}
	const changed = "changed since edge trust showed them"
	if err := state.Trust(key, nil, time.Time{}, time.Time{}, nil); err == nil || !strings.Contains(err.Error(), changed) {
		t.Fatalf("trust shown no pin = %v, want refused", err)
	}
	if err := state.Trust(key, key, time.Time{}, time.Time{}, nil); err == nil || !strings.Contains(err.Error(), changed) {
		t.Fatalf("trust shown no record = %v, want refused", err)
	}
	if since, err := state.SignedSince(key); err != nil || since.IsZero() {
		t.Fatalf("signed since after refused trusts = %v, %v; want kept", since, err)
	}
}

// Only edge trust, removing the record or pinning the key again, makes
// the server accept a connection without the key proof from an edge that
// has proved it.
func TestEdgeTrustAcceptsConnectionsWithoutKeyProofAgain(t *testing.T) {
	edge := newFakeEdge(t)
	signedNotices(edge, edge.priv, nil)
	dir, hostKey := t.TempDir(), newHostKey(t)
	state := OpenState(dir)
	enrollUntilDirectory(t, edge, dir, newFakeSSH(), hostKey)
	signedNotices(edge, nil, nil)
	a := serverWith(t, edge.srv.URL, dir, newFakeSSH(), hostKey)
	stop, _ := run(t, a)
	waitStatus(t, state, func(st Status) bool { return strings.Contains(st.Error, noProofRefusal) })
	stop()
	for len(edge.controls) > 0 {
		<-edge.controls
	}

	if err := trustKey(state, edge.pub); err != nil {
		t.Fatal(err)
	}
	enrollUntilDirectory(t, edge, dir, newFakeSSH(), hostKey)

	signedNotices(edge, edge.priv, nil)
	enrollUntilDirectory(t, edge, dir, newFakeSSH(), hostKey)
	if since, err := state.SignedSince(edge.pub); err != nil || since.IsZero() {
		t.Fatalf("signed since = %v, %v; want the proof recorded again", since, err)
	}
	other, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []ed25519.PublicKey{other, edge.pub} {
		if err := trustKey(state, key); err != nil {
			t.Fatal(err)
		}
	}
	if since, err := state.SignedSince(edge.pub); err != nil || !since.IsZero() {
		t.Fatalf("signed since after pinning the key again = %v, %v; want none", since, err)
	}
}

// edge move probes both addresses under the pinned key only, and refuses
// the same way when either does not prove it holds it.
func TestMoveRefusesAProbeWithoutKeyProof(t *testing.T) {
	for _, tc := range []struct {
		name               string
		fromSigns, toSigns bool
	}{
		{"current address", false, true},
		{"target", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			from := newFakeEdge(t)
			to := newFakeEdgeWithKey(t, from.priv)
			from.relayOrigins = []string{from.origin, to.origin}
			to.relayOrigins = from.relayOrigins
			a := moveAgentAt(t, from.origin, from.pub)
			if err := a.state.recordSigned(from.pub, time.Now()); err != nil {
				t.Fatal(err)
			}
			for _, e := range []struct {
				edge  *fakeEdge
				signs bool
			}{{from, tc.fromSigns}, {to, tc.toSigns}} {
				key := e.edge.priv
				if !e.signs {
					key = nil
				}
				signedNotices(e.edge, key, nil)
			}
			_, err := moveHeld(t, a, to.origin)
			if err == nil || !strings.Contains(err.Error(), noProofRefusal) {
				t.Fatalf("move = %v, want refused without the key proof", err)
			}
		})
	}
}

func TestLeaveRefusesAConnectionWithoutKeyProof(t *testing.T) {
	edge := newFakeEdge(t)
	signedNotices(edge, nil, nil)
	dir := t.TempDir()
	state := OpenState(dir)
	owner := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1"}
	setOwner(t, state, edge.pub, owner)
	if err := state.recordSigned(edge.pub, time.Now()); err != nil {
		t.Fatal(err)
	}
	a := newAgent(t, edge.srv.URL, dir, nil)
	// Issuance refuses a server with an owner: a code left beside one.
	if err := state.write(claimFile, ClaimCode{Hash: "h", ExpiresAt: time.Now().Add(time.Hour), AttemptsLeft: 1}); err != nil {
		t.Fatal(err)
	}
	if err := a.Leave(context.Background()); err == nil || !strings.Contains(err.Error(), noProofRefusal) {
		t.Fatalf("leave = %v, want refused without the key proof", err)
	}
	noMessages(t, edge.nextControl(t))
	if got, err := state.Owner(); err != nil || got == nil || *got != owner {
		t.Errorf("owner = %+v, %v; want %+v kept", got, err, owner)
	}
	if _, ok, _ := state.ClaimCode(); !ok {
		t.Error("claim code removed by a refused leave")
	}
}
