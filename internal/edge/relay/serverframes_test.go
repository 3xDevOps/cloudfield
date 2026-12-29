package relay

import (
	"bytes"
	"crypto/dsa" //nolint:staticcheck // a DSA host key still enrolls, and signs no server message
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

// signingServer is a server whose control messages the test sends signed
// with its host key, as a server that signs them does, or plain.
type signingServer struct {
	t          *testing.T
	ws         *websocket.Conn
	signer     ssh.Signer
	id, origin string
	nonce      []byte
	transcript []byte
	seq        uint64
	// challengeData and helloData are as they were on the connection, and
	// recorded is set when the edge recorded the server as signing before
	// it enrolled: then no carried follows the ready before the server's
	// first message.
	challengeData, helloData []byte
	recorded                 bool
}

// enrollSigning enrolls a server with signer, claimed by account "owner"
// when claimed is set, and reads the ready, and the carried unless the
// edge holds the server's record. It keeps what the server signs its
// messages for: the challenge's nonce and the transcript of the
// challenge, hello and ready as they were on the connection.
func enrollSigning(t *testing.T, e *env, signer ssh.Signer, claimed bool) *signingServer {
	t.Helper()
	s := startSigning(t, e, signer, claimed, nil)
	s.finish()
	return s
}

// startSigning sends the hello of a server with signer, changed by edit
// when set, and reads nothing after it; finish reads the edge's answer.
func startSigning(t *testing.T, e *env, signer ssh.Signer, claimed bool, edit func(*edgeproto.Hello)) *signingServer {
	t.Helper()
	id := edgeproto.ServerID(signer.PublicKey())
	e.dir.mu.Lock()
	if claimed {
		e.dir.owners[id] = true
		e.dir.ownerOf[id] = edgeproto.AccountPrincipal(account("owner"))
	}
	recorded := e.dir.owners[id] && !e.dir.signsSince[id].IsZero()
	e.dir.mu.Unlock()
	ws := dialControl(t, e)
	_, challengeData, err := ws.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	m, err := edgeproto.DecodeControl(challengeData)
	if err != nil {
		t.Fatal(err)
	}
	c := m.(edgeproto.Challenge)
	hello := helloFor(t, signer, e.origin, c.Nonce)
	if edit != nil {
		edit(&hello)
	}
	helloData, err := edgeproto.EncodeControl(hello)
	if err != nil {
		t.Fatal(err)
	}
	if err = ws.Write(t.Context(), websocket.MessageText, helloData); err != nil {
		t.Fatal(err)
	}
	return &signingServer{t: t, ws: ws, signer: signer, id: id, origin: e.origin, nonce: c.Nonce,
		challengeData: challengeData, helloData: helloData, recorded: recorded}
}

func (s *signingServer) finish() {
	s.t.Helper()
	_, readyData, err := s.ws.Read(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	if m, err := edgeproto.DecodeControl(readyData); err != nil || !m.(edgeproto.Ready).SignFrames {
		s.t.Fatalf("ready %s, %v: want one that asks for signed messages", readyData, err)
	}
	if !s.recorded {
		if _, ok := recvT(s.t, s.ws).(edgeproto.Carried); !ok {
			s.t.Fatal("want carried after ready")
		}
	}
	s.transcript = edgeproto.ServerFrameTranscript(s.challengeData, s.helloData, readyData)
}

func recvT(t *testing.T, ws *websocket.Conn) edgeproto.Message {
	t.Helper()
	m, err := recv(t.Context(), ws)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// signed is m signed as message seq of this connection.
func (s *signingServer) signed(m edgeproto.Message, seq uint64) []byte {
	s.t.Helper()
	frame, err := edgeproto.EncodeControl(m)
	if err != nil {
		s.t.Fatal(err)
	}
	env, err := edgeproto.SignServerFrame(s.signer, s.origin, s.nonce, s.transcript, edgeproto.Version, seq, frame)
	if err != nil {
		s.t.Fatal(err)
	}
	return env
}

func (s *signingServer) write(data []byte) {
	s.t.Helper()
	if err := s.ws.Write(s.t.Context(), websocket.MessageText, data); err != nil {
		s.t.Fatal(err)
	}
}

// sendSigned sends m signed as the next message.
func (s *signingServer) sendSigned(m edgeproto.Message) {
	s.t.Helper()
	s.write(s.signed(m, s.seq))
	s.seq++
}

// ping sends a signed ping and waits for its pong: every message sent
// before it has been handled.
func (s *signingServer) ping() {
	s.t.Helper()
	s.sendSigned(edgeproto.Ping{})
	for {
		if _, ok := recvT(s.t, s.ws).(edgeproto.Pong); ok {
			return
		}
	}
}

// closeReason waits for the edge to close s and returns the reason.
func (s *signingServer) closeReason() string {
	s.t.Helper()
	return s.closed().Reason
}

// closed waits for the edge to close s and returns its close frame.
func (s *signingServer) closed() websocket.CloseError {
	s.t.Helper()
	var ce websocket.CloseError
	if err := waitClosed(s.t, s.ws); !errors.As(err, &ce) {
		s.t.Fatalf("control connection ended with %v, want a close frame", err)
	}
	return ce
}

func (e *env) signingWrites() int {
	e.dir.mu.Lock()
	defer e.dir.mu.Unlock()
	return e.dir.signingWrites
}

// The edge records that a server signs its control messages only once a
// signed Signing arrived; then it refuses a connection from that server
// whose messages are not signed, with a reason that names the three ways
// back, and accepts one whose messages are.
func TestSigningIsRecordedOnlyAfterSigning(t *testing.T) {
	e := newEnv(t)
	signer := newSigner(t)
	s := enrollSigning(t, e, signer, true)
	s.ping()
	if n := e.signingWrites(); n != 0 {
		t.Fatalf("recorded after a signed ping: %d writes", n)
	}
	send(t, s.ws, edgeproto.Signing{})
	if reason := s.closeReason(); !strings.HasPrefix(reason, "frame 1: ") {
		t.Fatalf("plain signing on a signed connection: closed with %q", reason)
	}
	if n := e.signingWrites(); n != 0 {
		t.Fatalf("recorded after a plain signing: %d writes", n)
	}

	s = enrollSigning(t, e, signer, true)
	s.sendSigned(edgeproto.Signing{})
	s.ping()
	if n := e.signingWrites(); n != 1 {
		t.Fatalf("signed signing recorded %d times, want once", n)
	}

	plain := enrollSigning(t, e, signer, true)
	send(t, plain.ws, edgeproto.OwnerTransferred{ID: edgeproto.NewConnID(), Owner: edgeproto.AccountPrincipal(account("new"))})
	reason := plain.closeReason()
	e.dir.mu.Lock()
	since := e.dir.signsSince[s.id]
	e.dir.mu.Unlock()
	want := "unsigned; signed since " + since.UTC().Format(time.DateOnly) +
		": update the server again, or edge operator: accept-unsigned"
	if reason != want {
		t.Fatalf("plain connection after the record closed with %q, want %q", reason, want)
	}
	t.Logf("close reason the server shows: %s", reason)
	if owner, _ := e.dir.owner(s.id); owner != edgeproto.AccountPrincipal(account("owner")) {
		t.Fatalf("refused transfer recorded owner %+v", owner)
	}

	again := enrollSigning(t, e, signer, true)
	again.sendSigned(edgeproto.Signing{})
	again.ping()
	if n := e.signingWrites(); n != 1 {
		t.Fatalf("a recorded server's signing wrote again: %d writes", n)
	}

	e.dir.mu.Lock()
	delete(e.dir.signsSince, s.id)
	e.dir.mu.Unlock()
	accepted := enrollSigning(t, e, signer, true)
	send(t, accepted.ws, edgeproto.Ping{})
	if _, ok := recvT(t, accepted.ws).(edgeproto.Pong); !ok {
		t.Fatal("a plain connection after the record was cleared is not served")
	}
}

// The close reason fits a WebSocket close frame whole, at any date.
func TestUnsignedRefusalFitsACloseFrame(t *testing.T) {
	err := unsignedRefusal{since: time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)}
	if reason := closeReason(err); reason != err.Error() {
		t.Fatalf("close reason %q cuts %q", reason, err.Error())
	}
	for _, way := range []string{"update the server again", "accept-unsigned"} {
		if !strings.Contains(err.Error(), way) {
			t.Errorf("refusal %q does not name %q", err, way)
		}
	}
}

// A server that signs while unclaimed is recorded once it is claimed on
// that connection; a plain Signing on a plain connection records nothing.
func TestSigningOfAnUnclaimedServerIsRecordedAtItsClaim(t *testing.T) {
	e := newEnv(t)
	plain := enrollSigning(t, e, newSigner(t), true)
	send(t, plain.ws, edgeproto.Signing{})
	send(t, plain.ws, edgeproto.Ping{})
	if _, ok := recvT(t, plain.ws).(edgeproto.Pong); !ok {
		t.Fatal("want pong")
	}
	if n := e.signingWrites(); n != 0 {
		t.Fatalf("plain signing recorded: %d writes", n)
	}

	s := enrollSigning(t, e, newSigner(t), false)
	s.sendSigned(edgeproto.Signing{})
	s.ping()
	if n := e.signingWrites(); n != 0 {
		t.Fatalf("unclaimed server recorded: %d writes", n)
	}
	acct := account("7")
	conn := edgeproto.NewConnID()
	e.r.mu.Lock()
	e.r.claims[conn] = claimGrant{serverID: s.id, account: acct, expires: time.Now().Add(time.Minute)}
	e.r.mu.Unlock()
	s.sendSigned(edgeproto.Claimed{ConnID: conn, Owner: edgeproto.AccountPrincipal(acct)})
	s.ping()
	if n := e.signingWrites(); n != 1 {
		t.Fatalf("claimed signing server recorded %d times, want once", n)
	}
}

// On a connection whose messages came signed, a message signed with
// another key, for another connection, with a number already used or
// skipped, or not signed, closes the connection and is not applied,
// whatever it is.
func TestBadServerMessageClosesAndAppliesNothing(t *testing.T) {
	other := newSigner(t)
	newOwner := edgeproto.AccountPrincipal(account("new"))
	messages := []struct {
		name string
		m    edgeproto.Message
	}{
		{"owner transferred", edgeproto.OwnerTransferred{ID: edgeproto.NewConnID(), Owner: newOwner}},
		{"ownerless", edgeproto.Ownerless{}},
		{"unenroll", edgeproto.Unenroll{}},
		{"directory", edgeproto.Directory{Entries: []edgeproto.DirectoryEntry{
			{Kind: edgeproto.EntryMember, Provider: edgeproto.ProviderGitHub, Subject: "77", Role: "admin"}}}},
		{"claimed", edgeproto.Claimed{ConnID: edgeproto.NewConnID(), Owner: newOwner}},
	}
	faults := []struct {
		name string
		data func(s *signingServer, m edgeproto.Message) []byte
	}{
		{"another key", func(s *signingServer, m edgeproto.Message) []byte {
			o := *s
			o.signer = other
			return o.signed(m, 1)
		}},
		{"another connection", func(s *signingServer, m edgeproto.Message) []byte {
			o := *s
			o.transcript = bytes.Repeat([]byte{9}, edgeproto.TranscriptSize)
			return o.signed(m, 1)
		}},
		{"a used number", func(s *signingServer, m edgeproto.Message) []byte { return s.signed(m, 0) }},
		{"a skipped number", func(s *signingServer, m edgeproto.Message) []byte { return s.signed(m, 2) }},
		{"unsigned", func(_ *signingServer, m edgeproto.Message) []byte {
			data, _ := edgeproto.EncodeControl(m)
			return data
		}},
	}
	for _, msg := range messages {
		for _, fault := range faults {
			t.Run(msg.name+"/"+fault.name, func(t *testing.T) {
				e := newEnv(t)
				s := enrollSigning(t, e, newSigner(t), true)
				s.ping()
				s.write(fault.data(s, msg.m))
				if ce := s.closed(); ce.Code != websocket.StatusPolicyViolation || !strings.HasPrefix(ce.Reason, "frame 1: ") {
					t.Fatalf("closed with %v, want frame 1's error as a policy violation", ce)
				}
				e.dir.mu.Lock()
				defer e.dir.mu.Unlock()
				if e.dir.ownerOf[s.id] != edgeproto.AccountPrincipal(account("owner")) || !e.dir.owners[s.id] ||
					len(e.dir.unenrolled) != 0 || e.dir.dirWrites != 0 || len(e.dir.dirs[s.id]) != 0 || e.dir.claimsRecorded != 0 {
					t.Fatalf("applied: owner %+v, claimed %v, unenrolled %v, directory writes %d, claims %d",
						e.dir.ownerOf[s.id], e.dir.owners[s.id], e.dir.unenrolled, e.dir.dirWrites, e.dir.claimsRecorded)
				}
			})
		}
	}
}

// The same messages signed as the next number are applied, as a plain
// message from a server that never signs is, except an ownership report:
// on a plain connection the edge answers a transfer with the refusal and
// keeps the owner through an ownerless report, logging why.
func TestSignedServerMessagesAreApplied(t *testing.T) {
	var logged lockedLog
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	defer slog.SetDefault(previous)
	newOwner := edgeproto.AccountPrincipal(account("new"))
	for _, signs := range []bool{true, false} {
		e := newEnv(t)
		s := enrollSigning(t, e, newSigner(t), true)
		sendM := func(m edgeproto.Message) {
			if signs {
				s.sendSigned(m)
			} else {
				send(t, s.ws, m)
			}
		}
		id := edgeproto.NewConnID()
		sendM(edgeproto.OwnerTransferred{ID: id, Owner: newOwner})
		want := ""
		if !signs {
			want = "ownership report refused: " + string(edgeproto.RefusalClaimUnsigned)
		}
		if res, ok := recvT(t, s.ws).(edgeproto.OwnerTransferResult); !ok || res.ID != id || res.Error != want {
			t.Fatalf("signed %v: transfer answered %+v, want error %q", signs, res, want)
		}
		sendM(edgeproto.Directory{Entries: []edgeproto.DirectoryEntry{
			{Kind: edgeproto.EntryMember, Provider: edgeproto.ProviderGitHub, Subject: "77", Role: "admin"}}})
		eventually(t, "directory stored", func() bool {
			e.dir.mu.Lock()
			defer e.dir.mu.Unlock()
			return len(e.dir.dirs[s.id]) == 1
		})
		sendM(edgeproto.Ownerless{})
		sendM(edgeproto.Ping{})
		for {
			if _, ok := recvT(t, s.ws).(edgeproto.Pong); ok {
				break
			}
		}
		owner, owned := e.dir.owner(s.id)
		if owned == signs || (!signs && owner != edgeproto.AccountPrincipal(account("owner"))) {
			t.Fatalf("signed %v: owner %+v, %v after the transfer and ownerless", signs, owner, owned)
		}
		sendM(edgeproto.Unenroll{})
		closeWant := websocket.CloseError{Code: websocket.StatusNormalClosure, Reason: errUnenrolled.Error()}
		if !signs {
			closeWant = websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: "leave refused: control messages not signed (sign_frames)"}
		}
		if ce := s.closed(); ce != closeWant {
			t.Fatalf("signed %v: unenroll closed with %v, want %v", signs, ce, closeWant)
		}
		e.dir.mu.Lock()
		unenrolled := e.dir.unenrolled
		e.dir.mu.Unlock()
		if signs != (len(unenrolled) == 1) || len(unenrolled) > 1 {
			t.Fatalf("signed %v: unenrolled %v", signs, unenrolled)
		}
		if owner, owned := e.dir.owner(s.id); !signs && (!owned || owner != edgeproto.AccountPrincipal(account("owner"))) {
			t.Fatalf("plain unenroll: owner %+v, %v; want kept", owner, owned)
		}
	}
	if n := strings.Count(logged.String(), "kept the owner of a server that reported itself ownerless"); n != 1 {
		t.Fatalf("logged the kept owner %d times, want once: %s", n, logged.String())
	}
	if n := strings.Count(logged.String(), "kept a server that asked to leave"); n != 1 {
		t.Fatalf("logged the kept server %d times, want once: %s", n, logged.String())
	}
}

// A claimed server with a DSA host key, which never signs, asks to leave
// in a plain message: the edge keeps it and its owner, logs why and
// closes with the reason. An unclaimed server's plain leave still ends its
// connection: the edge stores nothing for it.
func TestPlainLeave(t *testing.T) {
	var logged lockedLog
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	defer slog.SetDefault(previous)
	e := newEnv(t)
	s := enrollSigning(t, e, dsaSigner(t), true)
	send(t, s.ws, edgeproto.Unenroll{})
	want := websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: "leave refused: DSA host key signs no control messages (sign_frames)"}
	if ce := s.closed(); ce != want {
		t.Fatalf("DSA leave closed with %v, want %v", ce, want)
	}
	if owner, owned := e.dir.owner(s.id); !owned || owner != edgeproto.AccountPrincipal(account("owner")) {
		t.Fatalf("DSA leave: owner %+v, %v; want kept", owner, owned)
	}
	if !strings.Contains(logged.String(), "kept a server that asked to leave") || !strings.Contains(logged.String(), "server="+s.id) {
		t.Fatalf("DSA leave not logged: %s", logged.String())
	}

	u := enrollSigning(t, e, newSigner(t), false)
	send(t, u.ws, edgeproto.Unenroll{})
	if ce := u.closed(); ce.Code != websocket.StatusNormalClosure || ce.Reason != errUnenrolled.Error() {
		t.Fatalf("unclaimed plain leave closed with %v", ce)
	}
	e.dir.mu.Lock()
	defer e.dir.mu.Unlock()
	if len(e.dir.unenrolled) != 0 {
		t.Fatalf("unenrolled %v, want none", e.dir.unenrolled)
	}
}

// A server whose first message is plain stays plain for the connection:
// a later envelope is skipped, and nothing is recorded.
func TestPlainConnectionSkipsEnvelopes(t *testing.T) {
	e := newEnv(t)
	s := enrollSigning(t, e, newSigner(t), true)
	send(t, s.ws, edgeproto.Ping{})
	if _, ok := recvT(t, s.ws).(edgeproto.Pong); !ok {
		t.Fatal("want pong")
	}
	s.write(s.signed(edgeproto.Signing{}, 0))
	s.write(s.signed(edgeproto.Ownerless{}, 1))
	send(t, s.ws, edgeproto.Ping{})
	if _, ok := recvT(t, s.ws).(edgeproto.Pong); !ok {
		t.Fatal("want pong")
	}
	if owner, ok := e.dir.owner(s.id); !ok || owner != edgeproto.AccountPrincipal(account("owner")) || e.signingWrites() != 0 {
		t.Fatalf("an envelope on a plain connection was applied: owner %+v %v, signing writes %d", owner, ok, e.signingWrites())
	}
}

func dsaSigner(t *testing.T) ssh.Signer {
	t.Helper()
	var key dsa.PrivateKey
	if err := dsa.GenerateParameters(&key.Parameters, rand.Reader, dsa.L1024N160); err != nil {
		t.Fatal(err)
	}
	if err := dsa.GenerateKey(&key, rand.Reader); err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(&key)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

// A message signed with a DSA host key is refused with the reason
// edgeproto gives; a DSA server that sends plain messages is served and
// never recorded.
func TestDSASignedServerMessageRefused(t *testing.T) {
	signer := dsaSigner(t)
	e := newEnv(t)
	s := enrollSigning(t, e, signer, true)
	if _, err := edgeproto.SignServerFrame(signer, s.origin, s.nonce, s.transcript, edgeproto.Version, 0, []byte(`{"type":"signing"}`)); err == nil {
		t.Fatal("SignServerFrame signs with a DSA host key")
	}
	frame := []byte(`{"type":"signing"}`)
	msg := []byte("cloudfield-server-frame-v1\x00host\x00" + s.id + "\x00" + s.origin + "\x00")
	msg = append(append(msg, s.nonce...), s.transcript...)
	msg = binary.BigEndian.AppendUint32(msg, uint32(edgeproto.Version))
	msg = binary.BigEndian.AppendUint64(msg, 0)
	sig, err := signer.Sign(rand.Reader, append(msg, frame...))
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding.EncodeToString
	s.write([]byte(`{"type":"signed","key":"host","seq":0,"frame":"` + b64(frame) + `","sig":"` + b64(ssh.Marshal(sig)) + `"}`))
	if reason := s.closeReason(); !strings.HasPrefix(reason, "frame 0: edgeproto: server messages are not signed with DSA host keys") {
		t.Fatalf("DSA-signed message closed with %q", reason)
	}

	plain := enrollSigning(t, e, signer, true)
	send(t, plain.ws, edgeproto.Signing{})
	send(t, plain.ws, edgeproto.Ping{})
	if _, ok := recvT(t, plain.ws).(edgeproto.Pong); !ok {
		t.Fatal("a DSA server's plain messages are not served")
	}
	if n := e.signingWrites(); n != 0 {
		t.Fatalf("DSA server recorded: %d writes", n)
	}
}
