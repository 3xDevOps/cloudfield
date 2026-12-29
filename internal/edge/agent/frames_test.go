package edgeagent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"strconv"
	"strings"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

const unsignedFramesRefusal = "but did not sign its control messages on this connection (the ready is not signed)"

// signingEdge is an edge that signs its notices and, when the hello asks,
// its control messages.
func signingEdge(t *testing.T, priv ed25519.PrivateKey) *fakeEdge {
	t.Helper()
	e := newFakeEdgeWithKey(t, priv)
	e.signFrames = true
	signedNotices(e, e.priv, nil)
	return e
}

func newEdgeKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return priv
}

// claimedServer is the data directory of a server claimed by owner under
// key, with a key proof recorded, and the fake SSH whose directory holds
// the owner.
func claimedServer(t *testing.T, key ed25519.PublicKey, owner edgeproto.Account) (string, *fakeSSH) {
	t.Helper()
	dir := t.TempDir()
	setOwner(t, OpenState(dir), key, owner)
	sshd := newFakeSSH()
	sshd.entries = []edgeproto.DirectoryEntry{{Kind: edgeproto.EntryMember, Provider: owner.Provider, Subject: owner.Subject, Role: "admin"}}
	return dir, sshd
}

// keptClaimed fails unless the server on dir still has owner and records
// itself claimed at the edge.
func keptClaimed(t *testing.T, state *State, serverID string, owner edgeproto.Account) {
	t.Helper()
	if got, err := state.Owner(); err != nil || got == nil || *got != owner {
		t.Errorf("owner = %+v, %v; want %+v kept", got, err, owner)
	}
	if got, err := state.EdgeState(serverID); err != nil || got != edgeproto.StateClaimed {
		t.Errorf("edge state = %q, %v; want claimed kept", got, err)
	}
}

// The server asks every edge to sign its control messages, records the
// first enrollment whose signed ready verifies, keeps that first time,
// and applies the signed messages that follow.
func TestSignedControlMessagesAreRecorded(t *testing.T) {
	edge := signingEdge(t, newEdgeKey(t))
	dir, hostKey := t.TempDir(), newHostKey(t)
	before := time.Now().Add(-time.Second)
	enrollUntilDirectory(t, edge, dir, newFakeSSH(), hostKey)
	if hello := nextHello(t, edge); !hello.SignFrames || len(hello.NoticeNonce) != edgeproto.NonceSize {
		t.Fatalf("hello = %+v, want it to ask for signed control messages with a nonce", hello)
	}
	state := OpenState(dir)
	proof, frames, err := state.Signs(edge.pub)
	if err != nil || frames.Before(before) || proof.IsZero() {
		t.Fatalf("signs = %v, %v, %v; want both recorded", proof, frames, err)
	}

	a := serverWith(t, edge.srv.URL, dir, newFakeSSH(), hostKey)
	stop, _ := run(t, a)
	defer stop()
	ec := edge.nextControl(t)
	ec.send(edgeproto.Ping{})
	expect[edgeproto.Pong](t, ec)
	if _, again, err := state.Signs(edge.pub); err != nil || !again.Equal(frames) {
		t.Fatalf("frames after a second enrollment = %v, %v; want %v kept", again, err, frames)
	}
}

// An edge that sends its messages plain to a server that asks keeps
// connecting, and nothing records that it signs them.
func TestEdgeThatNeverSignsControlMessagesKeepsConnecting(t *testing.T) {
	edge := newFakeEdge(t)
	signedNotices(edge, edge.priv, nil)
	dir, hostKey := t.TempDir(), newHostKey(t)
	for range 2 {
		enrollUntilDirectory(t, edge, dir, newFakeSSH(), hostKey)
	}
	if proof, frames, err := OpenState(dir).Signs(edge.pub); err != nil || proof.IsZero() || !frames.IsZero() {
		t.Fatalf("signs = %v, %v, %v; want the key proof and no signed messages", proof, frames, err)
	}
}

// After an edge signed its control messages, a plain ready from its key
// is refused before the server applies it or an Unenroll right behind
// it, and the refusal names both ways back: update the edge, or edge
// trust, which lets it in again.
func TestPlainReadyAfterSignedOnesIsRefused(t *testing.T) {
	signed := signingEdge(t, newEdgeKey(t))
	signed.state = edgeproto.StateClaimed
	owner := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1"}
	dir, sshd := claimedServer(t, signed.pub, owner)
	hostKey := newHostKey(t)
	enrollUntilDirectory(t, signed, dir, sshd, hostKey)
	state := OpenState(dir)
	_, frames, err := state.Signs(signed.pub)
	if err != nil || frames.IsZero() {
		t.Fatalf("frames = %v, %v; want recorded", frames, err)
	}

	plain := newFakeEdgeWithKey(t, signed.priv)
	plain.state = edgeproto.StateClaimed
	signedNotices(plain, plain.priv, nil)
	plain.afterReady = []edgeproto.Message{edgeproto.Unenroll{}}
	a := serverWith(t, plain.srv.URL, dir, sshd, hostKey)
	// A retry would leave a second refused connection queued for the
	// enrollment after edge trust.
	a.minBackoff, a.maxBackoff = time.Hour, 2*time.Hour
	stop, _ := run(t, a)
	st := waitStatus(t, state, func(st Status) bool { return strings.Contains(st.Error, unsignedFramesRefusal) })
	want := "the edge at " + plain.origin + " presented the pinned key " + edgeproto.EdgeKeyFingerprint(signed.pub) + " " + unsignedFramesRefusal
	for _, part := range []string{"update it again", "sudo cloudfield-server edge trust", "--config", frames.Format(time.DateOnly)} {
		if !strings.HasPrefix(st.Error, want) || !strings.Contains(st.Error, part) {
			t.Fatalf("status error = %q, want it to start %q and hold %q", st.Error, want, part)
		}
	}
	noMessages(t, plain.nextControl(t))
	stop()
	keptClaimed(t, state, a.serverID, owner)
	if _, got, err := state.Signs(signed.pub); err != nil || !got.Equal(frames) {
		t.Errorf("frames = %v, %v; want %v kept", got, err, frames)
	}

	if err := trustKey(state, signed.pub); err != nil {
		t.Fatal(err)
	}
	plain.afterReady = nil
	enrollUntilDirectory(t, plain, dir, sshd, hostKey)
	if _, got, err := state.Signs(plain.pub); err != nil || !got.IsZero() {
		t.Errorf("frames after edge trust and a plain enrollment = %v, %v; want none", got, err)
	}
}

// A signed ready that does not verify as message 0 of this enrollment is
// refused before the key is pinned, with or without a record.
func TestSignedReadyThatDoesNotVerifyIsRefused(t *testing.T) {
	other := newEdgeKey(t)
	for _, tc := range []struct {
		name string
		sign func(f frameSigner, frame []byte) ([]byte, error)
	}{
		{"another key", func(f frameSigner, frame []byte) ([]byte, error) {
			f.key = other
			return f.sign(0, frame)
		}},
		{"another number", func(f frameSigner, frame []byte) ([]byte, error) { return f.sign(1, frame) }},
		{"another protocol", func(f frameSigner, frame []byte) ([]byte, error) {
			f.protocol--
			return f.sign(0, frame)
		}},
		{"another nonce", func(f frameSigner, frame []byte) ([]byte, error) {
			f.nonce = make([]byte, edgeproto.NonceSize)
			return f.sign(0, frame)
		}},
		{"another server", func(f frameSigner, frame []byte) ([]byte, error) {
			f.serverID = "aaaaaaaaaaaaaaaaaaaaaaaaaa"
			return f.sign(0, frame)
		}},
		{"another origin", func(f frameSigner, frame []byte) ([]byte, error) {
			f.origin = "https://edge2.example.test"
			return f.sign(0, frame)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			edge := signingEdge(t, newEdgeKey(t))
			edge.signReady = tc.sign
			edge.afterReady = []edgeproto.Message{edgeproto.Unenroll{}}
			dir := t.TempDir()
			state := OpenState(dir)
			a := serverWith(t, edge.srv.URL, dir, newFakeSSH(), newHostKey(t))
			stop, _ := run(t, a)
			st := waitStatus(t, state, func(st Status) bool { return st.Error != "" })
			want := "the edge at " + edge.origin + " sent a signed ready that does not verify under the key it names, " + edgeproto.EdgeKeyFingerprint(edge.pub)
			if !strings.Contains(st.Error, want) {
				t.Fatalf("status error = %q, want %q", st.Error, want)
			}
			noMessages(t, edge.nextControl(t))
			stop()
			if pinned, err := state.PinnedKey(); err != nil || pinned != nil {
				t.Errorf("pinned = %v, %v; want none", pinned, err)
			}
			if proof, frames, err := state.Signs(edge.pub); err != nil || !proof.IsZero() || !frames.IsZero() {
				t.Errorf("signs = %v, %v, %v; want none", proof, frames, err)
			}
		})
	}
}

// On a signed connection, a later message that is plain, altered, signed
// by another key, sent again, or not the next one closes the control
// connection, and the server applies none of it.
func TestLaterMessageThatIsNotTheNextSignedOneClosesTheConnection(t *testing.T) {
	other := newEdgeKey(t)
	for _, tc := range []struct {
		name   string
		seq    uint64
		send   func(t *testing.T, ec *edgeControl, unenroll []byte)
		reason string
	}{
		{"plain", 2, func(t *testing.T, ec *edgeControl, unenroll []byte) { ec.write(unenroll) }, "the edge sent it unsigned"},
		{"not JSON", 2, func(t *testing.T, ec *edgeControl, unenroll []byte) { ec.write(unenroll[:len(unenroll)-1]) },
			"edgeproto: decode control message: unexpected end of JSON input"},
		{"signed but not a valid message", 2, func(t *testing.T, ec *edgeControl, unenroll []byte) {
			ec.write(signedAt(t, *ec.signer, ec.seq, []byte(`{"type":"device_revoked"}`)))
		}, "edgeproto: invalid device_revoked: invalid device id"},
		{"altered", 2, func(t *testing.T, ec *edgeControl, unenroll []byte) {
			ping := []byte(`{"type":"ping"}`)
			env := string(signedAt(t, *ec.signer, ec.seq, ping))
			b64 := base64.StdEncoding.EncodeToString
			ec.write([]byte(strings.Replace(env, b64(ping), b64(unenroll), 1)))
		}, "edgeproto: the frame is not signed by the edge key for this server, address, nonce and protocol"},
		{"another key", 2, func(t *testing.T, ec *edgeControl, unenroll []byte) {
			f := *ec.signer
			f.key = other
			ec.write(signedAt(t, f, ec.seq, unenroll))
		}, "edgeproto: the frame is not signed by the edge key for this server, address, nonce and protocol"},
		{"sent again", 2, func(t *testing.T, ec *edgeControl, unenroll []byte) {
			ec.write(signedAt(t, *ec.signer, ec.seq-1, []byte(`{"type":"ping"}`)))
		}, "edgeproto: signed frame 1, want 2"},
		{"a skipped number", 2, func(t *testing.T, ec *edgeControl, unenroll []byte) {
			ec.write(signedAt(t, *ec.signer, ec.seq+1, unenroll))
		}, "edgeproto: signed frame 3, want 2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			edge := signingEdge(t, newEdgeKey(t))
			edge.state = edgeproto.StateClaimed
			owner := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1"}
			dir, sshd := claimedServer(t, edge.pub, owner)
			a := serverWith(t, edge.srv.URL, dir, sshd, newHostKey(t))
			// The server must not reconnect while the test reads the status.
			a.minBackoff, a.maxBackoff = time.Hour, 2*time.Hour
			stop, _ := run(t, a)
			defer stop()
			ec := edge.nextControl(t)
			ec.send(edgeproto.Ping{})
			expect[edgeproto.Pong](t, ec)
			unenroll, err := edgeproto.EncodeControl(edgeproto.Unenroll{})
			if err != nil {
				t.Fatal(err)
			}
			tc.send(t, ec, unenroll)
			state := OpenState(dir)
			st := waitStatus(t, state, func(st Status) bool { return !st.Connected && st.Error != "" })
			want := "closed the control connection: frame " + strconv.FormatUint(tc.seq, 10) + ": " + tc.reason
			if !strings.HasPrefix(st.Error, want) {
				t.Fatalf("status error = %q, want it to start %q", st.Error, want)
			}
			keptClaimed(t, state, a.serverID, owner)
		})
	}
}

func signedAt(t *testing.T, f frameSigner, seq uint64, frame []byte) []byte {
	t.Helper()
	env, err := f.sign(seq, frame)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

// edge move and edge leave refuse a plain ready from a key that has
// signed its control messages, as a running server does.
func TestMoveAndLeaveRefuseAPlainReadyAfterSignedOnes(t *testing.T) {
	t.Run("move", func(t *testing.T) {
		from := newFakeEdge(t)
		to := newFakeEdgeWithKey(t, from.priv)
		from.relayOrigins = []string{from.origin, to.origin}
		to.relayOrigins = from.relayOrigins
		a := moveAgentAt(t, from.origin, from.pub)
		if err := a.state.recordFrames(from.pub, time.Now()); err != nil {
			t.Fatal(err)
		}
		for _, e := range []*fakeEdge{from, to} {
			signedNotices(e, e.priv, nil)
		}
		if _, err := moveHeld(t, a, to.origin); err == nil || !strings.Contains(err.Error(), unsignedFramesRefusal) {
			t.Fatalf("move = %v, want refused without signed control messages", err)
		}
	})
	t.Run("leave", func(t *testing.T) {
		edge := newFakeEdge(t)
		signedNotices(edge, edge.priv, nil)
		owner := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1"}
		dir, _ := claimedServer(t, edge.pub, owner)
		state := OpenState(dir)
		if err := state.recordFrames(edge.pub, time.Now()); err != nil {
			t.Fatal(err)
		}
		a := newAgent(t, edge.srv.URL, dir, nil)
		if _, err := a.Leave(context.Background(), waitFor); err == nil || !strings.Contains(err.Error(), unsignedFramesRefusal) {
			t.Fatalf("leave = %v, want refused without signed control messages", err)
		}
		noMessages(t, edge.nextControl(t))
		if got, err := state.Owner(); err != nil || got == nil || *got != owner {
			t.Errorf("owner = %+v, %v; want %+v kept", got, err, owner)
		}
	})
}
