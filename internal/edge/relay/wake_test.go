package relay

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

// fakeWaker records every Wake call and answers with what wake returns.
type fakeWaker struct {
	mu    sync.Mutex
	calls []string
	wake  func(ctx context.Context, serverID string) error
}

func (f *fakeWaker) Wake(ctx context.Context, serverID string) error {
	f.mu.Lock()
	f.calls = append(f.calls, serverID)
	wake := f.wake
	f.mu.Unlock()
	if wake == nil {
		return nil
	}
	return wake(ctx, serverID)
}

func (f *fakeWaker) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// asleep is a claimed server that is not enrolled, with a member's device
// token for it.
type asleep struct {
	signer ssh.Signer
	id     string
	token  string
}

func newAsleep(t *testing.T, e *env, subject string) asleep {
	t.Helper()
	signer := newSigner(t)
	s := asleep{signer: signer, id: edgeproto.ServerID(signer.PublicKey())}
	member := account(subject)
	e.dir.mu.Lock()
	e.dir.owners[s.id] = true
	e.dir.ownerOf[s.id] = edgeproto.AccountPrincipal(account("owner"))
	e.dir.mu.Unlock()
	e.dir.addMember(s.id, member)
	_, s.token = e.addDevice(t, member, "dev-"+subject)
	return s
}

// dialSoon opens an ssh connection to serverID in the background and
// returns its outcome: nil once the edge upgraded it.
func dialSoon(ctx context.Context, e *env, serverID, token string) <-chan error {
	out := make(chan error, 1)
	go func() {
		ws, resp, err := websocket.Dial(ctx, e.wsBase+edgeproto.ConnectPath(serverID), &websocket.DialOptions{HTTPHeader: bearerHeader(token)})
		if ws != nil {
			defer func() { _ = ws.CloseNow() }()
		}
		if err != nil && resp != nil {
			var body edgeproto.ErrorBody
			_ = json.NewDecoder(resp.Body).Decode(&body)
			err = errors.New(body.Error)
		}
		out <- err
	}()
	return out
}

func waiting(e *env, serverID string) int {
	e.r.mu.Lock()
	defer e.r.mu.Unlock()
	if w := e.r.wakes[serverID]; w != nil {
		return w.waiters
	}
	return 0
}

// A member's connections to a server that is not connected share one Wake
// call and open once the server enrolls.
func TestWakeHoldsAdmittedConnections(t *testing.T) {
	e := newEnv(t)
	w := &fakeWaker{}
	e.r.waker = w
	s := newAsleep(t, e, "1")

	const n = 4
	var dials []<-chan error
	for range n {
		dials = append(dials, dialSoon(t.Context(), e, s.id, s.token))
	}
	eventually(t, "every connection held", func() bool { return waiting(e, s.id) == n })
	if got := w.called(); len(got) != 1 || got[0] != s.id {
		t.Fatalf("Wake calls %v, want one for %s", got, s.id)
	}
	a := claimedAgentWith(t, e, s.signer)
	for i, d := range dials {
		select {
		case err := <-d:
			if err != nil {
				t.Fatalf("held connection %d: %v", i, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("held connection %d did not open after the server enrolled", i)
		}
	}
	if got := w.called(); len(got) != 1 {
		t.Fatalf("Wake calls %v after the server enrolled, want the one", got)
	}
	e.r.mu.Lock()
	left := len(e.r.wakes)
	e.r.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d wakes kept after %s enrolled", left, a.id)
	}
}

// Nothing the edge did not authenticate and admit starts a server.
func TestWakeNeedsAnAdmittedConnection(t *testing.T) {
	e := newEnv(t)
	w := &fakeWaker{}
	e.r.waker = w
	e.r.wakeHold = 5 * time.Second
	s := newAsleep(t, e, "1")
	_, stranger := e.addDevice(t, account("2"), "dev-2")
	unknown := edgeproto.ServerID(newSigner(t).PublicKey())

	tests := []struct {
		name string
		path string
		head http.Header
		want edgeproto.Refusal
	}{
		{"no token", edgeproto.ConnectPath(s.id), http.Header{}, edgeproto.RefusalTokenRequired},
		{"unknown token", edgeproto.ConnectPath(s.id), bearerHeader(edgeproto.NewToken()), edgeproto.RefusalTokenRevoked},
		{"not a member", edgeproto.ConnectPath(s.id), bearerHeader(stranger), edgeproto.RefusalNotMember},
		{"unknown server", edgeproto.ConnectPath(unknown), bearerHeader(s.token), edgeproto.RefusalUnknownServer},
		{"claim connection", edgeproto.ClaimConnectPath(unknown), bearerHeader(s.token), edgeproto.RefusalNotConnected},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start := time.Now()
			status, text := e.getPath(t, tt.path, tt.head)
			if status != tt.want.Status() || text != string(tt.want) {
				t.Fatalf("got %d %q, want %d %q", status, text, tt.want.Status(), tt.want)
			}
			if held := time.Since(start); held >= e.r.wakeHold {
				t.Fatalf("held %s", held)
			}
		})
	}
	t.Run("connector request", func(t *testing.T) {
		start := time.Now()
		if got := postMCP(t, e, s.id); got != edgeproto.RefusalNotConnected.Status() {
			t.Fatalf("status %d, want %d", got, edgeproto.RefusalNotConnected.Status())
		}
		if held := time.Since(start); held >= e.r.wakeHold {
			t.Fatalf("held %s", held)
		}
	})
	if got := w.called(); len(got) != 0 {
		t.Fatalf("Wake calls %v, want none", got)
	}
}

// A refused start ends the hold at once, and a start no server follows
// ends it at wakeHold.
func TestWakeThatBringsNoServer(t *testing.T) {
	t.Run("refused", func(t *testing.T) {
		e := newEnv(t)
		e.r.waker = &fakeWaker{wake: func(context.Context, string) error { return errors.New("no room") }}
		e.r.wakeHold = 5 * time.Second
		s := newAsleep(t, e, "1")
		start := time.Now()
		status, text := e.get(t, s.id, bearerHeader(s.token))
		if status != edgeproto.RefusalNotConnected.Status() || text != string(edgeproto.RefusalNotConnected) {
			t.Fatalf("got %d %q", status, text)
		}
		if held := time.Since(start); held >= e.r.wakeHold {
			t.Fatalf("held %s after the start was refused", held)
		}
	})
	t.Run("never enrolls", func(t *testing.T) {
		e := newEnv(t)
		w := &fakeWaker{}
		e.r.waker = w
		e.r.wakeHold = 300 * time.Millisecond
		s := newAsleep(t, e, "1")
		start := time.Now()
		status, text := e.get(t, s.id, bearerHeader(s.token))
		if status != edgeproto.RefusalNotConnected.Status() || text != string(edgeproto.RefusalNotConnected) {
			t.Fatalf("got %d %q", status, text)
		}
		if held := time.Since(start); held < e.r.wakeHold || held > 3*time.Second {
			t.Fatalf("held %s, want about %s", held, e.r.wakeHold)
		}
		eventually(t, "the wake forgotten", func() bool {
			e.r.mu.Lock()
			defer e.r.mu.Unlock()
			return len(e.r.wakes) == 0
		})
		if got := w.called(); len(got) != 1 {
			t.Fatalf("Wake calls %v, want one", got)
		}
	})
}

// Access is checked again after the hold: an account the server's
// directory dropped while the server started is refused.
func TestWakeChecksAccessAgainAfterTheHold(t *testing.T) {
	e := newEnv(t)
	e.r.waker = &fakeWaker{}
	s := newAsleep(t, e, "1")
	dial := dialSoon(t.Context(), e, s.id, s.token)
	eventually(t, "the connection held", func() bool { return waiting(e, s.id) == 1 })
	e.dir.mu.Lock()
	e.dir.dirs[s.id] = nil
	e.dir.mu.Unlock()
	claimedAgentWith(t, e, s.signer)
	select {
	case err := <-dial:
		if err == nil || err.Error() != string(edgeproto.RefusalNotMember) {
			t.Fatalf("a held connection of a dropped account: %v, want %q", err, edgeproto.RefusalNotMember)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the held connection never ended")
	}
}

// A connection opened again after its open went to a server that then left
// is refused as before: nothing is started for it.
func TestWakeNeverFollowsASentOpen(t *testing.T) {
	e := newEnv(t)
	w := &fakeWaker{}
	e.r.waker = w
	e.r.wakeHold = 5 * time.Second
	s := newAsleep(t, e, "1")
	a := enroll(t, e, s.signer)
	go a.run()
	start := time.Now()
	dial := dialSoon(t.Context(), e, s.id, s.token)
	first := next[edgeproto.Open](t, a)
	e.r.mu.Lock()
	delete(e.r.servers, s.id)
	e.r.conns[first.ConnID].cancel(errConnClosed)
	e.r.mu.Unlock()
	select {
	case err := <-dial:
		if err == nil || err.Error() != string(edgeproto.RefusalNotConnected) {
			t.Fatalf("a connection whose server left after its open: %v, want %q", err, edgeproto.RefusalNotConnected)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the connection never ended")
	}
	if held := time.Since(start); held >= e.r.wakeHold {
		t.Fatalf("held %s", held)
	}
	if got := w.called(); len(got) != 0 {
		t.Fatalf("Wake calls %v, want none", got)
	}
}

// A server that enrolled between the refusal and the wait is opened at
// once, with no start asked for.
func TestWakeFindsAServerThatJustEnrolled(t *testing.T) {
	e := newEnv(t)
	w := &fakeWaker{}
	e.r.waker = w
	s := newAsleep(t, e, "1")
	a := claimedAgentWith(t, e, s.signer)
	if !e.r.awaitWake(t.Context(), a.id, account("1")) {
		t.Fatal("a server with a control channel is not enrolled")
	}
	if got := w.called(); len(got) != 0 {
		t.Fatalf("Wake calls %v, want none", got)
	}
}

// One server enrolling opens only its own held connections.
func TestWakeIsPerServer(t *testing.T) {
	e := newEnv(t)
	w := &fakeWaker{}
	e.r.waker = w
	e.r.wakeHold = time.Second
	one, two := newAsleep(t, e, "1"), newAsleep(t, e, "2")
	first := dialSoon(t.Context(), e, one.id, one.token)
	second := dialSoon(t.Context(), e, two.id, two.token)
	eventually(t, "both held", func() bool { return waiting(e, one.id) == 1 && waiting(e, two.id) == 1 })
	claimedAgentWith(t, e, one.signer)
	if err := <-first; err != nil {
		t.Fatalf("the connection to the server that enrolled: %v", err)
	}
	if err := <-second; err == nil || err.Error() != string(edgeproto.RefusalNotConnected) {
		t.Fatalf("the connection to the other server: %v, want %q", err, edgeproto.RefusalNotConnected)
	}
	got := w.called()
	if len(got) != 2 || got[0] == got[1] {
		t.Fatalf("Wake calls %v, want one for each server", got)
	}
}

// A client that gives up leaves the hold, and the start goes on for the
// others.
func TestWakeOutlivesAClientThatLeaves(t *testing.T) {
	e := newEnv(t)
	ended := make(chan error, 1)
	e.r.waker = &fakeWaker{wake: func(ctx context.Context, _ string) error {
		<-ctx.Done()
		ended <- context.Cause(ctx)
		return ctx.Err()
	}}
	e.r.wakeHold = time.Second
	s := newAsleep(t, e, "1")
	ctx, cancel := context.WithCancel(t.Context())
	gone := dialSoon(ctx, e, s.id, s.token)
	eventually(t, "the connection held", func() bool { return waiting(e, s.id) == 1 })
	cancel()
	<-gone
	eventually(t, "the hold left", func() bool { return waiting(e, s.id) == 0 })
	select {
	case err := <-ended:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("the Wake call ended with %v, want its own deadline", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the Wake call never ended")
	}
}

// A connector request starts no server, and waits for one a member's
// connection is starting.
func TestWakeHoldsAConnectorRequest(t *testing.T) {
	e := newEnv(t)
	w := &fakeWaker{}
	e.r.waker = w
	s := newAsleep(t, e, "1")
	dial := dialSoon(t.Context(), e, s.id, s.token)
	eventually(t, "the connection held", func() bool { return waiting(e, s.id) == 1 })
	answer := make(chan int, 1)
	go func() { answer <- postMCP(t, e, s.id) }()
	eventually(t, "the request held", func() bool {
		e.r.mu.Lock()
		defer e.r.mu.Unlock()
		return e.r.httpWaiting[s.id] == 1
	})
	a := claimedAgentWith(t, e, s.signer)
	release := make(chan struct{})
	close(release)
	holdData(t, a, release)
	if err := <-dial; err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-answer:
		if got != http.StatusOK {
			t.Fatalf("the held request: status %d, want 200", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the held request never ended")
	}
	if got := w.called(); len(got) != 1 {
		t.Fatalf("Wake calls %v, want one", got)
	}
}

func TestSocketWaker(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wake.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan WakeRequest, 2)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/elsewhere", func(w http.ResponseWriter, _ *http.Request) {
		got <- WakeRequest{ServerID: "posted again"}
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("POST "+PathWake, func(w http.ResponseWriter, req *http.Request) {
		var body WakeRequest
		if derr := json.NewDecoder(req.Body).Decode(&body); derr != nil {
			http.Error(w, derr.Error(), http.StatusBadRequest)
			return
		}
		got <- body
		if strings.HasPrefix(body.ServerID, "moved") {
			http.Redirect(w, req, "/v1/elsewhere", http.StatusTemporaryRedirect)
			return
		}
		if strings.HasPrefix(body.ServerID, "full") {
			http.Error(w, "no room", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	waker := SocketWaker(path)
	if err = waker.Wake(t.Context(), "srv-1"); err != nil {
		t.Fatal(err)
	}
	if body := <-got; body.ServerID != "srv-1" {
		t.Fatalf("posted %+v", body)
	}
	err = waker.Wake(t.Context(), "full-1")
	if err == nil || err.Error() != "wake socket: 503 Service Unavailable: no room" {
		t.Fatalf("a refused start: %v", err)
	}
	<-got
	err = waker.Wake(t.Context(), "moved-1")
	if err == nil || !strings.HasPrefix(err.Error(), "wake socket: 307 Temporary Redirect") {
		t.Fatalf("a redirected start: %v", err)
	}
	if body := <-got; body.ServerID != "moved-1" {
		t.Fatalf("posted %+v", body)
	}
	select {
	case body := <-got:
		t.Fatalf("a redirect was followed: %+v", body)
	case <-time.After(100 * time.Millisecond):
	}
	if err = SocketWaker(filepath.Join(t.TempDir(), "none.sock")).Wake(t.Context(), "srv-1"); err == nil {
		t.Fatal("a missing socket: no error")
	}
}

// One account starts at most four servers at a time. Past that its
// connection to another server is refused, one to a server it is already
// starting shares that start, and another account starts its own. A client
// that leaves frees nothing; a start that ends does.
func TestWakeStartsPerAccount(t *testing.T) {
	e := newEnv(t)
	fail := make(chan struct{})
	w := &fakeWaker{wake: func(ctx context.Context, _ string) error {
		select {
		case <-fail:
			return errors.New("not started")
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	e.r.waker = w
	e.r.wakeHold = time.Minute
	refused := func(what string, out <-chan error) {
		t.Helper()
		select {
		case err := <-out:
			if err == nil || err.Error() != string(edgeproto.RefusalNotConnected) {
				t.Fatalf("%s: %v, want %q", what, err, edgeproto.RefusalNotConnected)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: held, want it refused", what)
		}
	}

	var held []<-chan error
	var started []asleep
	for range 4 {
		s := newAsleep(t, e, "1")
		started = append(started, s)
		held = append(held, dialSoon(t.Context(), e, s.id, s.token))
		eventually(t, "the connection held", func() bool { return waiting(e, s.id) == 1 })
	}
	fifth := newAsleep(t, e, "1")
	refused("a fifth server for one account", dialSoon(t.Context(), e, fifth.id, fifth.token))

	held = append(held, dialSoon(t.Context(), e, started[0].id, started[0].token))
	eventually(t, "a second connection shares the start", func() bool { return waiting(e, started[0].id) == 2 })

	ctx, cancel := context.WithCancel(t.Context())
	left := dialSoon(ctx, e, started[1].id, started[1].token)
	eventually(t, "a second connection held", func() bool { return waiting(e, started[1].id) == 2 })
	cancel()
	<-left
	eventually(t, "the connection left", func() bool { return waiting(e, started[1].id) == 1 })
	refused("a fifth server after a client left", dialSoon(t.Context(), e, fifth.id, fifth.token))

	other := newAsleep(t, e, "2")
	held = append(held, dialSoon(t.Context(), e, other.id, other.token))
	eventually(t, "another account's server started", func() bool { return waiting(e, other.id) == 1 && len(w.called()) == 5 })
	if got := w.called(); slices.Contains(got, fifth.id) {
		t.Fatalf("Wake calls %v, want the first account's four servers and the other account's", got)
	}

	close(fail)
	for _, out := range held {
		refused("a connection whose start failed", out)
	}
	refused("the fifth server once the starts ended", dialSoon(t.Context(), e, fifth.id, fifth.token))
	if got := w.called(); !slices.Contains(got, fifth.id) {
		t.Fatalf("Wake calls %v, want one for the fifth server once the starts ended", got)
	}
}
