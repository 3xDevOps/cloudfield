package edgeagent

import (
	"context"
	"crypto/ed25519"
	crand "crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	edgeclient "github.com/cloudfield-ai/cloudfield/internal/edge/client"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/shellquote"
	"github.com/cloudfield-ai/cloudfield/internal/version"
	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

// drained ends a session whose edge sent drain as it stopped.
type drained struct{ edgeproto.Drain }

func (drained) Error() string { return "edge is restarting (drain)" }

// wait is the drain's hint: RetryAfterMS plus a random part of JitterMS,
// each clamped to [0, limit] so a hint out of range neither fails the
// message nor parks the server.
func (d drained) wait(limit time.Duration) time.Duration {
	clamp := func(ms int64) time.Duration {
		return time.Duration(min(max(ms, 0), limit.Milliseconds())) * time.Millisecond
	}
	wait := clamp(d.RetryAfterMS)
	if jitter := clamp(d.JitterMS); jitter > 0 {
		wait += rand.N(jitter)
	}
	return wait
}

// session is one enrolled control connection, at protocol version
// protocol.
type session struct {
	c      *websocket.Conn
	frames *frames
	// signer signs the messages to an edge that asked, nil for none.
	// signing is set once Signing went out on the connection; only the
	// first message and then ping write it.
	signer   *signer
	signing  bool
	edgeKey  ed25519.PublicKey
	protocol int
	// origins are the relay origins requests relayed on the session may
	// come in on: the one the server dialed, then those Ready announced.
	origins []string
	// announced are the relay origins Ready listed, as it listed them:
	// nil when it sent no list, empty when none it listed is usable.
	announced []string
	// since is when the session enrolled.
	since time.Time
	// beats holds the latest answered ping recordBeats has not written, and
	// measured wakes it to write a new measurement.
	beats    chan time.Time
	measured chan struct{}
	// homeMu orders the Home messages and the changes to excluded, so that
	// none sent after excludeRegional names the relay it left out, until a
	// measurement that began after it.
	homeMu sync.Mutex

	mu sync.Mutex
	// transfers holds, by report id, each transfer waiting for the edge's
	// answer.
	transfers map[string]chan edgeproto.OwnerTransferResult
	// regional is the latest measurement of the edge and its regional
	// relays, nil before the first. excluded are the relays the server
	// could not attach a connection at since chooseRegional began its
	// latest measurement, each with that failure.
	regional *Regional
	excluded []Timing
}

func (s *session) send(m edgeproto.Message) error {
	data, err := edgeproto.EncodeControl(m)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	if s.signer != nil {
		return s.signer.write(ctx, s.c, data)
	}
	if err := s.c.Write(ctx, websocket.MessageText, data); err != nil {
		return fmt.Errorf("edgeagent: send: %w", err)
	}
	return nil
}

// signer signs the control messages of one connection whose edge asked
// for them, with the host key, numbered from 0, for the origin the server
// dialed, the challenge's nonce, the protocol and the transcript of the
// challenge, hello and ready.
type signer struct {
	key        ssh.Signer
	origin     string
	nonce      []byte
	transcript []byte
	protocol   int
	// writing holds the one write under way, so that the order of the
	// numbers is the order on the connection.
	writing chan struct{}
	next    uint64
	// failed is the error of a write that failed. The edge may have read
	// part of it, so nothing is written after it.
	failed error
}

// newSigner is the signer for a connection whose ready is ready, or nil
// when the edge did not ask or key is a DSA key, whose signatures hash
// with SHA-1 and which no edge accepts for these messages.
func newSigner(key ssh.Signer, origin string, ready edgeproto.Ready, nonce, transcript []byte, protocol int) *signer {
	if !ready.SignFrames || IsDSA(key.PublicKey()) {
		return nil
	}
	return &signer{key: key, origin: origin, nonce: nonce, transcript: transcript, protocol: protocol, writing: make(chan struct{}, 1)}
}

// IsDSA reports whether key is a DSA key, with which a server does not
// sign its control messages to the edge.
func IsDSA(key ssh.PublicKey) bool {
	return key.Type() == ssh.InsecureKeyAlgoDSA //nolint:staticcheck // named to never sign with it
}

// write signs frame as the next message and writes it on c, waiting for
// the write before it no longer than ctx allows.
func (g *signer) write(ctx context.Context, c *websocket.Conn, frame []byte) error {
	select {
	case g.writing <- struct{}{}:
	case <-ctx.Done():
		return fmt.Errorf("edgeagent: send: wait for the message before it: %w", ctx.Err())
	}
	defer func() { <-g.writing }()
	if g.failed != nil {
		return fmt.Errorf("edgeagent: send: an earlier message failed: %w", g.failed)
	}
	env, err := edgeproto.SignServerFrame(g.key, g.origin, g.nonce, g.transcript, g.protocol, g.next, frame)
	if err != nil {
		return fmt.Errorf("edgeagent: send: %w", err)
	}
	if err := c.Write(ctx, websocket.MessageText, env); err != nil {
		g.failed = err
		return fmt.Errorf("edgeagent: send: %w", err)
	}
	g.next++
	return nil
}

// DialError is a WebSocket upgrade the edge, or something in between,
// answered with Status instead of 101. Message is the error text its
// body carried, and for a redirect the Location it named, as sent and at
// most maxDialMessage bytes long.
type DialError struct {
	URL     string
	Status  int
	Message string
}

func (e *DialError) Error() string {
	status := fmt.Sprintf("%d %s", e.Status, http.StatusText(e.Status))
	if e.Message == "" {
		return fmt.Sprintf("dial %s: %s", e.URL, status)
	}
	return fmt.Sprintf("dial %s: %s: %s", e.URL, status, e.Message)
}

// errNoAnswer is a dial nothing answered: no connection could be made, or
// no handshake came in time. A TLS or protocol failure is an answer.
var errNoAnswer = errors.New("no answer")

type noAnswer struct{ error }

func (noAnswer) Is(target error) bool { return target == errNoAnswer }

func (n noAnswer) Unwrap() error { return n.error }

// errNoReady is an enrollment the edge refused after the hello for its
// signature, or dropped without a ready. Any other refusal, a ready that
// does not decode, a timeout or a cancellation is not one.
var errNoReady = errors.New("no ready")

type noReady struct{ error }

func (noReady) Is(target error) bool { return target == errNoReady }

func (n noReady) Unwrap() error { return n.error }

// noRedirect keeps every dial and probe on the origin it named.
var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// dial opens a WebSocket that lives until ctx is done or the returned
// cancel is called. Only the handshake is bounded by timeout: net/http ties
// an upgraded connection to its request's context, so a WithTimeout context
// would close the connection when the timer fired. The client honours
// HTTPS_PROXY and follows no redirect; a refused upgrade is a *DialError.
func dial(ctx context.Context, url string, header http.Header, timeout time.Duration) (*websocket.Conn, context.CancelFunc, error) {
	ctx, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(timeout, cancel)
	c, resp, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: header, HTTPClient: noRedirect})
	expired := !timer.Stop()
	if err == nil && expired {
		_ = c.CloseNow()
	}
	if err != nil || expired {
		cancel()
		return nil, nil, dialFailure(url, resp, err, expired, timeout)
	}
	return c, cancel, nil
}

// dialFailure is the error of a dial to url that failed with err, or
// whose timer expired. A response that arrived is an answer, whenever the
// timer fired: a refused upgrade is a *DialError, a failed one an error.
func dialFailure(url string, resp *http.Response, err error, expired bool, timeout time.Duration) error {
	if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
		var body edgeproto.ErrorBody
		if resp.Body != nil {
			_ = json.NewDecoder(resp.Body).Decode(&body)
		}
		msg := body.Error
		if loc := resp.Header.Get("Location"); loc != "" && resp.StatusCode/100 == 3 {
			msg = strings.TrimSpace(msg + " Location: " + loc)
		}
		return &DialError{URL: url, Status: resp.StatusCode, Message: truncate(msg, maxDialMessage)}
	}
	if resp != nil {
		if err == nil {
			err = fmt.Errorf("the upgrade completed after %s", timeout)
		}
		return fmt.Errorf("dial %s: %w", url, err)
	}
	if expired {
		return noAnswer{fmt.Errorf("dial %s: no handshake within %s", url, timeout)}
	}
	if op := (*net.OpError)(nil); errors.As(err, &op) && op.Op == "dial" {
		return noAnswer{fmt.Errorf("dial %s: %w", url, err)}
	}
	return fmt.Errorf("dial %s: %w", url, err)
}

func readData(ctx context.Context, c *websocket.Conn, timeout time.Duration) ([]byte, error) {
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	_, data, err := c.Read(rctx)
	if rctx.Err() == context.DeadlineExceeded {
		return nil, fmt.Errorf("edge silent for %s", timeout)
	}
	var closed websocket.CloseError
	if errors.As(err, &closed) && closed.Reason != "" {
		return nil, edgeClosed{closed}
	}
	return data, err
}

// edgeClosed is a close the edge sent with a reason, before the ready or
// after it.
type edgeClosed struct{ websocket.CloseError }

func (e edgeClosed) Error() string {
	return fmt.Sprintf("the edge closed the control connection (status %d): %s", int(e.Code), e.Reason)
}

func (e edgeClosed) Unwrap() error { return e.CloseError }

// during is err from a read on the control connection, prefixed with
// what, unless it is a close the edge gave a reason for, which reads the
// same at every step.
func during(what string, err error) error {
	if errors.As(err, new(edgeClosed)) {
		return err
	}
	return fmt.Errorf("%s: %w", what, err)
}

// frames reads the control messages of one enrollment. Once the ready
// came signed with key, every later message must come signed by key for
// serverID, origin, nonce and protocol, numbered next.
type frames struct {
	c                *websocket.Conn
	key              ed25519.PublicKey
	serverID, origin string
	nonce            []byte
	protocol         int
	next             uint64
}

// badFrame is a message on a signed connection that is not the next one
// the edge signed.
type badFrame struct {
	seq uint64
	err error
}

func (b badFrame) Error() string { return fmt.Sprintf("frame %d: %v", b.seq, b.err) }

func (b badFrame) Unwrap() error { return b.err }

func (f *frames) read(ctx context.Context, timeout time.Duration) (edgeproto.Message, error) {
	for {
		data, err := readData(ctx, f.c, timeout)
		if err != nil {
			return nil, err
		}
		if f.key != nil {
			if !edgeproto.IsSignedFrame(data) {
				reason := errors.New("the edge sent it unsigned")
				if _, derr := edgeproto.DecodeControl(data); derr != nil && !errors.Is(derr, edgeproto.ErrUnknownMessage) {
					reason = derr
				}
				return nil, badFrame{f.next, reason}
			}
			if data, err = edgeproto.VerifyFrame(f.key, f.serverID, f.origin, f.nonce, f.protocol, f.next, data); err != nil {
				return nil, badFrame{f.next, err}
			}
			f.next++
		}
		m, err := edgeproto.DecodeControl(data)
		if errors.Is(err, edgeproto.ErrUnknownMessage) {
			slog.Debug("edge: skipping unknown control message", "error", err)
			continue
		}
		if err != nil && f.key != nil {
			return nil, badFrame{f.next - 1, err}
		}
		return m, err
	}
}

// readChallenge reads the edge's challenge and returns it with the bytes
// it came in, which the transcript covers.
func readChallenge(ctx context.Context, c *websocket.Conn) (edgeproto.Challenge, []byte, error) {
	for {
		data, err := readData(ctx, c, handshakeTimeout)
		if err != nil {
			return edgeproto.Challenge{}, nil, during("read challenge", err)
		}
		m, err := edgeproto.DecodeControl(data)
		if errors.Is(err, edgeproto.ErrUnknownMessage) {
			slog.Debug("edge: skipping unknown control message", "error", err)
			continue
		}
		if err != nil {
			return edgeproto.Challenge{}, nil, fmt.Errorf("read challenge: %w", err)
		}
		ch, ok := m.(edgeproto.Challenge)
		if !ok {
			return edgeproto.Challenge{}, nil, fmt.Errorf("edge sent %T, want a challenge", m)
		}
		return ch, data, nil
	}
}

// readReady reads the ready of an enrollment of this server at origin,
// with nonce and protocol. A signed one must verify, as message 0, under
// the edge key it names; the caller then accepts or refuses that key.
// The frames read the rest of the connection. The bytes are the ready's
// as they came, which the transcript covers.
func (a *Agent) readReady(ctx context.Context, c *websocket.Conn, origin string, nonce []byte, protocol int) (edgeproto.Ready, *frames, []byte, error) {
	f := &frames{c: c}
	for {
		data, err := readData(ctx, c, handshakeTimeout)
		if err != nil {
			return edgeproto.Ready{}, nil, nil, err
		}
		if !edgeproto.IsSignedFrame(data) {
			var m edgeproto.Message
			m, err = edgeproto.DecodeControl(data)
			if errors.Is(err, edgeproto.ErrUnknownMessage) {
				slog.Debug("edge: skipping unknown control message", "error", err)
				continue
			}
			if err != nil {
				return edgeproto.Ready{}, nil, nil, err
			}
			ready, ok := m.(edgeproto.Ready)
			if !ok {
				return edgeproto.Ready{}, nil, nil, fmt.Errorf("edge sent %T, want ready", m)
			}
			return ready, f, data, nil
		}
		frame, err := edgeproto.UnverifiedFrame(data)
		if err != nil {
			return edgeproto.Ready{}, nil, nil, err
		}
		m, err := edgeproto.DecodeControl(frame)
		if err != nil {
			return edgeproto.Ready{}, nil, nil, fmt.Errorf("signed ready: %w", err)
		}
		ready, ok := m.(edgeproto.Ready)
		if !ok {
			return edgeproto.Ready{}, nil, nil, fmt.Errorf("edge signed %T, want ready", m)
		}
		*f = frames{c: c, key: ready.EdgeKey, serverID: a.serverID, origin: origin, nonce: nonce, protocol: protocol}
		if _, err = edgeproto.VerifyFrame(f.key, f.serverID, f.origin, f.nonce, f.protocol, 0, data); err != nil {
			return edgeproto.Ready{}, nil, nil, fmt.Errorf("the edge at %s sent a signed ready that does not verify under the key it names, %s: %w",
				origin, edgeproto.EdgeKeyFingerprint(ready.EdgeKey), err)
		}
		f.next = 1
		return ready, f, data, nil
	}
}

// enrollment is what one enrollment proved.
type enrollment struct {
	ready    edgeproto.Ready
	protocol int
	// notices are ready's notices when their signature verified against
	// the pinned key for this server, the origin it dialed and the nonce
	// it drew for this enrollment; nil otherwise.
	notices []edgeproto.Notice
	// pinned is set when this enrollment pinned the edge key, so its
	// notices are trusted on first use, as the pin is.
	pinned bool
	// pin is the pin the notices were verified under, its file held open
	// until the enrollment's owner calls pin.close.
	pin pin
	// frames reads the rest of the connection, and signer, when the
	// edge asked, signs what the server writes on it.
	frames *frames
	signer *signer
}

// enroll dials the control endpoint at origin and answers the challenge.
// It returns the enrolled connection and what the enrollment proved once
// the edge key matches the pinned one, pinning it on first enrollment.
// With only set, it neither pins nor names a pin, and refuses unless only
// is still the pin file in place and its key the one the edge presents.
func (a *Agent) enroll(ctx context.Context, origin string, only *pin) (*websocket.Conn, context.CancelFunc, enrollment, error) {
	c, cancel, err := dial(ctx, origin+edgeproto.PathServerControl, nil, handshakeTimeout)
	if err != nil {
		return nil, nil, enrollment{}, err
	}
	c.SetReadLimit(edgeproto.MaxControlMessageSize)
	e, err := a.handshake(ctx, c, origin, only)
	if err != nil {
		_ = c.Close(websocket.StatusPolicyViolation, truncate(err.Error(), 120))
		cancel()
		return nil, nil, enrollment{}, err
	}
	return c, cancel, e, nil
}

func (a *Agent) handshake(ctx context.Context, c *websocket.Conn, origin string, only *pin) (enrollment, error) {
	ch, challenge, err := readChallenge(ctx, c)
	if err != nil {
		return enrollment{}, err
	}
	if err = edgeproto.CheckVersion(ch.Version); err != nil {
		return enrollment{}, fmt.Errorf("edge speaks protocol %d: %w", ch.Version, err)
	}
	// The signature names the origin this server dialed, never ch.Origin:
	// a challenge relayed from another edge must not enroll there.
	sig, err := edgeproto.SignEnrollment(a.cfg.HostKey, origin, ch.Nonce)
	if err != nil {
		return enrollment{}, err
	}
	noticeNonce := make([]byte, edgeproto.NonceSize)
	_, _ = crand.Read(noticeNonce) // crypto/rand.Read never returns an error.
	protocol := min(edgeproto.Version, ch.Version)
	provisioned, _, err := a.firstOwnerOpen()
	if err != nil {
		return enrollment{}, err
	}
	hello, err := edgeproto.EncodeControl(edgeproto.Hello{
		Version:          protocol,
		HostKey:          a.cfg.HostKey.PublicKey().Marshal(),
		Signature:        sig,
		AgentVersion:     version.Version,
		Name:             a.name,
		AccessPolicy:     edgeproto.PolicyAccount,
		NoticeNonce:      noticeNonce,
		SignFrames:       true,
		ProvisionedOwner: provisioned,
	})
	if err != nil {
		return enrollment{}, err
	}
	wctx, cancel := context.WithTimeout(ctx, writeTimeout)
	err = c.Write(wctx, websocket.MessageText, hello)
	cancel()
	if err != nil {
		return enrollment{}, fmt.Errorf("send hello: %w", err)
	}
	ready, f, readyData, err := a.readReady(ctx, c, origin, noticeNonce, protocol)
	var closed websocket.CloseError
	refusedSignature := errors.As(err, &closed) && closed.Code == websocket.StatusPolicyViolation &&
		strings.HasPrefix(closed.Reason, edgeproto.ErrEnrollmentSignature.Error()+": ")
	// A bare EOF is the one ambiguous case: an edge that drops the
	// connection without a close frame may have refused the signature.
	if err != nil && ctx.Err() == nil && (refusedSignature || websocket.CloseStatus(err) == -1 && errors.Is(err, io.EOF)) {
		return enrollment{}, noReady{during("read ready", err)}
	}
	if err != nil {
		return enrollment{}, during("read ready", err)
	}
	if ready.ServerID != a.serverID {
		return enrollment{}, fmt.Errorf("edge enrolled server %s, this server is %s", ready.ServerID, a.serverID)
	}
	signs := newSigner(a.cfg.HostKey, origin, ready, ch.Nonce, edgeproto.ServerFrameTranscript(challenge, hello, readyData), protocol)
	if only != nil {
		if err = a.state.stillPinned(*only); err != nil {
			return enrollment{}, err
		}
		if !only.Key.Equal(ready.EdgeKey) {
			return enrollment{}, pinMismatch(only.Key, ready.EdgeKey)
		}
		e := enrollment{ready: ready, protocol: protocol, frames: f, signer: signs}
		if e.notices, err = a.verifiedReady(ready.EdgeKey, origin, noticeNonce, ready, f.key != nil); err != nil {
			return enrollment{}, err
		}
		return e, nil
	}
	cur, err := a.state.PinnedKey()
	if err != nil {
		return enrollment{}, err
	}
	if cur == nil {
		if err = a.state.refuseEarlierPins(); err != nil {
			return enrollment{}, err
		}
	}
	e := enrollment{ready: ready, protocol: protocol, frames: f, signer: signs}
	if e.pin, e.pinned, err = a.state.pinFirst(ready.EdgeKey); err != nil {
		return enrollment{}, err
	}
	if e.pinned {
		slog.Info("edge: pinned edge key", "edge", origin, "fingerprint", edgeproto.EdgeKeyFingerprint(ready.EdgeKey))
	}
	if e.notices, err = a.verifiedReady(ready.EdgeKey, origin, noticeNonce, ready, f.key != nil); err != nil {
		e.pin.close()
		return enrollment{}, err
	}
	return e, nil
}

// session runs one control connection until it ends and returns how long
// it stayed enrolled with an accepted edge key.
func (a *Agent) session(ctx context.Context) (time.Duration, error) {
	c, cancel, e, err := a.enroll(ctx, a.origin, nil)
	if err != nil {
		return 0, err
	}
	defer e.pin.close()
	ready, protocol := e.ready, e.protocol
	defer cancel()
	defer c.CloseNow() //nolint:errcheck // the close error of a dead session is not actionable
	defer a.sessionEnded()
	if protocol < edgeproto.VersionRegionalRelay {
		// Such an edge sends no Carried and closes nothing by id.
		a.closeRelayed()
	}
	start := time.Now()
	origins := []string{a.origin}
	for _, o := range ready.RelayOrigins {
		if !slices.Contains(origins, o) {
			origins = append(origins, o)
		}
	}
	s := &session{c: c, frames: e.frames, signer: e.signer, edgeKey: ready.EdgeKey, protocol: protocol, origins: origins, announced: ready.RelayOrigins, since: start, beats: make(chan time.Time, 1),
		measured: make(chan struct{}, 1), transfers: map[string]chan edgeproto.OwnerTransferResult{}}
	// An edge that records this server as signing counts the connection
	// only once its first message verifies, within 10 seconds of the
	// challenge; what follows may wait on the disk or the directory.
	if s.signer != nil {
		first := edgeproto.Message(edgeproto.Ping{})
		if a.committed() {
			first = edgeproto.Signing{}
		}
		if err = a.sendSigned(s, first); err != nil {
			return time.Since(start), err
		}
	}
	// The ping also sends Signing once the start commits, which must not
	// wait for the work below.
	sctx, stop := context.WithCancel(ctx)
	defer stop()
	go a.ping(sctx, s)
	if err = a.setEdgeState(ready.State); err != nil {
		return time.Since(start), err
	}
	if err = a.state.writeNotices(e.pin, StoredNotices{ServerID: a.serverID, Received: start, FirstUse: e.pinned, Notices: e.notices}); err != nil {
		return time.Since(start), err
	}
	if stored, serr := a.state.Notices(a.serverID); serr == nil && !stored.Received.Before(start) {
		if n, ok := stored.For(a.origin); ok {
			slog.Warn("edge: "+NoticeLine(n, "sudo "+selfupdate.ServerCommand()+" edge move "+shellquote.Quote(n.Replacement)+
				" (with the service's --config <file>, if it has one) if edge-url there still names "+a.origin), "edge", a.origin, "replacement", n.Replacement, "date", n.Date, "first_use", e.pinned)
		}
	}
	if open, begun, perr := a.firstOwnerOpen(); perr != nil {
		return time.Since(start), perr
	} else if open {
		err = a.takeFirstOwner(ctx, s, ready, begun)
	} else {
		err = a.reconcileOwner(s, ready.State)
	}
	if err != nil {
		return time.Since(start), err
	}
	// Live only now: a transfer's report must follow the owner reported
	// here, or the edge would record this older one last. The status says
	// connected only once transfers and claims can use the session.
	a.setLive(s)
	heartbeat := time.Now()
	a.state.writeStatus(a.connected(s, heartbeat))
	slog.Info("edge: connected", "edge", a.origin, "server_id", a.serverID, "state", ready.State)
	go a.pushDirectory(sctx, s)
	go a.chooseRegional(sctx, s, ready.RegionalRelays)
	recorded := make(chan struct{})
	go func() {
		a.recordBeats(sctx, s, heartbeat)
		close(recorded)
	}()
	err = a.serve(ctx, sctx, s)
	a.setLive(nil)
	// The disconnected status the caller writes must land after the last
	// heartbeat.
	stop()
	<-recorded
	return time.Since(start), err
}

// reconcileOwner makes the edge's record of this server's owner, state,
// agree with this server's, which only a claim code from this host or a
// transfer sets. An edge without an owner makes the server forget its own.
// An edge recording a claimed server is told the server's owner again: a
// transfer that got no answer may or may not have been recorded there. An
// edge recording an owner the server does not have is told the server is
// ownerless, so a claim code can claim it: the server keeps its owner per
// edge key, and has none for a key `cloudfield-server edge trust` pinned in
// place of another.
func (a *Agent) reconcileOwner(s *session, state string) error {
	if state == edgeproto.StateUnclaimed {
		return a.forgetOwner()
	}
	owner, err := a.state.Owner()
	if err != nil {
		return err
	}
	if owner != nil {
		if err := edgeproto.CheckProvider(owner.Provider); err != nil {
			// A build from the v0.5.2-alpha.3 tag could record a Google
			// account as the owner, which no edge signs in any more.
			slog.Warn("edge: forgetting this server's owner", "edge", a.origin, "error", err)
			return a.disown(s, *owner)
		}
		return s.send(edgeproto.OwnerTransferred{ID: edgeproto.NewConnID(), Owner: edgeproto.AccountPrincipal(*owner)})
	}
	if a.cfg.FirstOwner != nil {
		slog.Warn("edge: the edge records an owner this server does not have; reporting the server ownerless. It took its first owner from an owner statement before, and a statement is good once",
			"edge", a.origin)
		return s.send(edgeproto.Ownerless{})
	}
	slog.Warn("edge: the edge records an owner this server does not have for its key; reporting the server ownerless. Claim it with a code from `"+selfupdate.ServerCommand()+" edge claim-code`",
		"edge", a.origin)
	return s.send(edgeproto.Ownerless{})
}

// forgetOwner drops an owner the edge does not know. The edge records
// ownership only from this server's reports, so its owner removed the
// server there while it was offline, the owner's account was deleted, or
// the edge lost its data. Claiming again takes a new claim code from this
// host, and the server itself still admits only its existing admins as
// the claimant.
func (a *Agent) forgetOwner() error {
	owner, err := a.state.Owner()
	if err != nil || owner == nil {
		return err
	}
	if err := a.state.ClearOwner(); err != nil {
		return err
	}
	slog.Warn("edge: the edge does not know this server's owner; claim it again with a code from `"+selfupdate.ServerCommand()+" edge claim-code`",
		"edge", a.origin, "owner_provider", owner.Provider, "owner_subject", owner.Subject)
	return nil
}

func (a *Agent) ping(ctx context.Context, s *session) {
	t := time.NewTicker(a.pingInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if s.signer != nil && !s.signing && a.committed() {
				if err := a.sendSigned(s, edgeproto.Signing{}); err != nil {
					return
				}
			}
			if err := s.send(edgeproto.Ping{}); err != nil {
				return
			}
		}
	}
}

// sendSigned sends m on s, a connection the server signs, and notes a
// Signing: the edge records from it that this server signs its control
// messages, and refuses unsigned ones from it from then on.
func (a *Agent) sendSigned(s *session, m edgeproto.Message) error {
	if err := s.send(m); err != nil {
		return err
	}
	if _, ok := m.(edgeproto.Signing); ok {
		s.signing = true
		slog.Info("edge: this start is committed; told the edge that this server signs its control messages", "edge", a.origin)
	}
	return nil
}

// connected is the status of live session s whose edge last answered at
// heartbeat.
func (a *Agent) connected(s *session, heartbeat time.Time) Status {
	s.mu.Lock()
	regional := s.regional
	s.mu.Unlock()
	return Status{Edge: a.origin, Connected: true, Since: s.since, PID: os.Getpid(), Heartbeat: heartbeat, Protocol: s.protocol, Regional: regional,
		FirstOwnerRefusal: a.firstOwnerRefused()}
}

// answered queues the heartbeat at now for recordBeats, replacing one it
// has not written yet. Only serve calls it, so the send cannot block.
func (s *session) answered(now time.Time) {
	select {
	case <-s.beats:
	default:
	}
	s.beats <- now
}

// recordBeats writes s's heartbeats, the first at heartbeat, and its
// measurements to the status file off the read loop, which a slow disk
// must not stall. It is the status file's one writer while s is live. A
// run of failed writes logs once.
func (a *Agent) recordBeats(ctx context.Context, s *session, heartbeat time.Time) {
	failing := false
	for {
		select {
		case <-ctx.Done():
			return
		case heartbeat = <-s.beats:
		case <-s.measured:
		}
		err := a.state.write(statusFile, a.connected(s, heartbeat))
		if err != nil && !failing {
			slog.Warn("edge: write status; later failures are not logged until a write succeeds", "error", err)
		}
		failing = err != nil
	}
}

// EdgeVersion is the protocol version of the enrolled control connection,
// 0 while there is none. Below edgeproto.VersionHTTP the edge does not
// relay MCP connector requests.
func (a *Agent) EdgeVersion() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.live == nil {
		return 0
	}
	return a.live.protocol
}

// RelayOrigins are the relay origins connector requests may come in on:
// those the enrolled control connection announced, from
// edgeproto.VersionRelayOrigin, else only the one the server dialed.
func (a *Agent) RelayOrigins() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.live == nil || a.live.protocol < edgeproto.VersionRelayOrigin {
		return []string{a.origin}
	}
	return slices.Clone(a.live.origins)
}

// ConnectorOrigins are the relay origins the edge announced on the live
// control connection, none when every one it listed is unusable here, or
// the one the server dialed when it sent no list, read with its version
// and the edge's state in one snapshot: none unless the connection is up
// at edgeproto.VersionRelayOrigin or later and the edge reports the
// server claimed, since the relay refuses every other connection to it.
func (a *Agent) ConnectorOrigins() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case a.live == nil || a.live.protocol < edgeproto.VersionRelayOrigin || a.edgeState != edgeproto.StateClaimed:
		return nil
	case a.live.announced != nil:
		return slices.Clone(a.live.announced)
	}
	return []string{a.origin}
}

// Notices are the verified notices of the server's latest enrollment at
// the edge holding the pinned key.
func (a *Agent) Notices() (StoredNotices, error) { return a.state.Notices(a.serverID) }

// EdgeKey is the key of the edge the control connection is enrolled
// with, nil while there is none.
func (a *Agent) EdgeKey() ed25519.PublicKey {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.live == nil {
		return nil
	}
	return a.live.edgeKey
}

func (a *Agent) setLive(s *session) {
	a.mu.Lock()
	a.live = s
	a.mu.Unlock()
}

func (a *Agent) setEdgeState(state string) error {
	a.edgeStateMu.Lock()
	defer a.edgeStateMu.Unlock()
	a.mu.Lock()
	a.edgeReports++
	a.edgeState = state
	a.mu.Unlock()
	return a.state.writeEdgeState(a.serverID, state)
}

// setClaimed records the claim reported when edgeReports was reports,
// unless a state was recorded since: that one is newer than the claim.
func (a *Agent) setClaimed(reports uint64) error {
	a.edgeStateMu.Lock()
	defer a.edgeStateMu.Unlock()
	a.mu.Lock()
	stale := a.edgeReports != reports
	if !stale {
		a.edgeState = edgeproto.StateClaimed
	}
	a.mu.Unlock()
	if stale {
		return nil
	}
	return a.state.writeEdgeState(a.serverID, edgeproto.StateClaimed)
}

// pushDirectory sends the directory whenever it may have changed, and
// re-reads it every directoryRefresh for changes another process made,
// such as `cloudfield-server member link` creating a link. An
// unchanged directory is not sent again. When the owner's identity is no
// longer a member's, the server is ownerless: the agent forgets the owner
// and tells the edge.
func (a *Agent) pushDirectory(ctx context.Context, s *session) {
	var sent []edgeproto.DirectoryEntry
	for {
		// The owner is read before the directory: a claim or a transfer
		// records an owner only once its member is in the directory.
		owner, err := a.state.Owner()
		var entries []edgeproto.DirectoryEntry
		if err == nil {
			entries, err = a.cfg.SSH.EdgeDirectory(ctx)
		}
		if err == nil && (sent == nil || !slices.Equal(sent, entries)) {
			if err = s.send(edgeproto.Directory{Entries: entries}); err == nil {
				sent = append(make([]edgeproto.DirectoryEntry, 0, len(entries)), entries...)
			}
		}
		if err == nil && owner != nil && !isMember(entries, *owner) {
			err = a.disown(s, *owner)
		}
		if err != nil && ctx.Err() == nil {
			slog.Error("edge: push directory", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-a.cfg.SSH.EdgeDirectoryChanged():
		case <-time.After(a.directoryRefresh):
		}
	}
}

func (a *Agent) serve(run, ctx context.Context, s *session) error {
	for {
		m, err := s.frames.read(ctx, a.idleTimeout)
		if errors.As(err, new(badFrame)) {
			return fmt.Errorf("closed the control connection: %w", err)
		}
		if err != nil {
			return during("control connection", err)
		}
		// Ending run closes the relayed connections, and the edge can send
		// an open in their place before ctx, derived from run, ends. Their
		// slots free only as they finish closing, so an answer could refuse
		// it as over the limit; unanswered, the edge holds it.
		if err := run.Err(); err != nil {
			return fmt.Errorf("control connection: server stopping: %w", err)
		}
		switch m := m.(type) {
		case edgeproto.Ping:
			if err := s.send(edgeproto.Pong{}); err != nil {
				return err
			}
		case edgeproto.Pong:
			s.answered(time.Now())
		case edgeproto.Open:
			a.open(s, m)
		case edgeproto.DeviceRevoked:
			a.revokeDevice(m.DeviceID)
		case edgeproto.Carried:
			if err := a.carried(s, m); err != nil {
				return err
			}
		case edgeproto.CloseConn:
			a.mu.Lock()
			if cancel := a.relayed[m.ConnID]; cancel != nil {
				cancel()
			}
			a.mu.Unlock()
		case edgeproto.OwnerTransferResult:
			s.transferAnswered(m)
		case edgeproto.AccountDeleted:
			// Unanswered, the edge sends the deletion again at the next
			// enrollment.
			if err := a.cfg.SSH.EdgeAccountDeleted(ctx, m.Provider, m.Subject); err != nil {
				return fmt.Errorf("apply the deletion of %s account %s at the edge: %w", m.Provider, m.Subject, err)
			}
			if err := s.send(edgeproto.AccountDeletionApplied(m)); err != nil {
				return err
			}
		case edgeproto.Unenroll:
			a.closeRelayed()
			if err := errors.Join(a.setEdgeState(edgeproto.StateUnclaimed), a.state.ClearOwner()); err != nil {
				return err
			}
			return errors.New("the owner removed this server at the edge; it stays reachable directly and over the tailnet")
		case edgeproto.Drain:
			return drained{m}
		default:
			return fmt.Errorf("edge sent %T on an enrolled connection", m)
		}
	}
}

// ErrLeaveRefused is an edge's answer to a leave that keeps the server and
// its owner.
var ErrLeaveRefused = errors.New("the edge kept this server")

// ErrLeaveUnsigned is ErrLeaveRefused for a leave on a connection whose
// control messages the edge did not take as signed.
var ErrLeaveUnsigned = fmt.Errorf("%w", ErrLeaveRefused)

// LeaveAnswer is how an edge answered a leave it did not refuse.
type LeaveAnswer int

const (
	// LeaveUnanswered is an edge that did not close the connection within
	// the wait.
	LeaveUnanswered LeaveAnswer = iota
	// LeaveApplied is an edge that removed the server.
	LeaveApplied
	// LeaveNotListed is an edge that had already removed the server.
	LeaveNotListed
)

// Leave tells the edge the operator removed this server and waits up to
// wait for the edge to close the connection. Unless the edge kept the
// server, with ErrLeaveRefused, or ctx ended first, it then forgets the
// owner and the claim code. The answer holds only without an error. The
// pinned edge key is kept.
func (a *Agent) Leave(ctx context.Context, wait time.Duration) (LeaveAnswer, error) {
	c, cancel, e, err := a.enroll(ctx, a.origin, nil)
	if err != nil {
		return 0, cleaned{fmt.Errorf("edgeagent: leave %s: %w", a.origin, err)}
	}
	e.pin.close()
	defer cancel()
	defer c.CloseNow() //nolint:errcheck // the connection is done either way
	s := &session{c: c, signer: e.signer}
	if err = s.send(edgeproto.Unenroll{}); err != nil {
		return 0, cleaned{fmt.Errorf("edgeagent: leave %s: %w", a.origin, err)}
	}
	answer, err := leaveAnswer(ctx, c, wait)
	if err != nil {
		return 0, cleaned{fmt.Errorf("edgeagent: leave %s: %w", a.origin, err)}
	}
	return answer, errors.Join(a.setEdgeState(edgeproto.StateUnclaimed), a.state.ClearOwner(), a.state.RemoveClaimCode())
}

// leaveAnswer reads c until the edge closes it, wait passes or ctx ends,
// and reads the edge's answer from the close: see edgeproto.CloseUnenrolled.
// An edge from before its leave answers closes with status 1000 and no
// reason.
func leaveAnswer(ctx context.Context, c *websocket.Conn, wait time.Duration) (LeaveAnswer, error) {
	rctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	for {
		_, _, err := c.Read(rctx)
		if err == nil {
			continue
		}
		var closed websocket.CloseError
		if !errors.As(err, &closed) {
			if ctx.Err() != nil {
				return 0, fmt.Errorf("wait for the edge's answer: %w", context.Cause(ctx))
			}
			return LeaveUnanswered, nil
		}
		kept := edgeClosed{closed}
		switch {
		case closed.Code != websocket.StatusPolicyViolation:
			if strings.HasPrefix(closed.Reason, edgeproto.CloseReplaced) || strings.HasPrefix(closed.Reason, edgeproto.CloseForgetFailed) {
				return 0, fmt.Errorf("%w: %w", ErrLeaveRefused, kept)
			}
			return LeaveApplied, nil
		case closed.Reason == edgeproto.CloseUnenrolled:
			return LeaveNotListed, nil
		case strings.HasPrefix(closed.Reason, edgeproto.CloseLeaveRefused):
			return 0, fmt.Errorf("%w: %w", ErrLeaveUnsigned, kept)
		}
		return 0, fmt.Errorf("%w: %w", ErrLeaveRefused, kept)
	}
}

// maxDialMessage bounds the refusal text a DialError and a Timing keep.
const maxDialMessage = 1024

// cleaned is err with its text through edgeclient.Clean; errors.Is and
// errors.As still see err. Every exported function that talks to an edge
// returns its errors cleaned, and State.Status cleans what the running
// server recorded, so no caller prints text from the edge as sent.
type cleaned struct{ err error }

func (e cleaned) Error() string { return edgeclient.Clean(e.err.Error()) }

func (e cleaned) Unwrap() error { return e.err }

func cleanErr(err *error) {
	if *err != nil {
		*err = cleaned{*err}
	}
}

// truncate is s cut on a rune boundary to at most n bytes, ending "..."
// when cut.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := n - len("...")
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i] + "..."
}
