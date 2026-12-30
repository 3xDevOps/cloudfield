package edgeagent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// regionalInfo answers r with the info of a regional relay at r's host
// that holds key, as change leaves it.
func regionalInfo(w http.ResponseWriter, r *http.Request, key ed25519.PublicKey, change func(*edgeproto.RegionalInfo)) {
	info := edgeproto.RegionalInfo{Origin: "http://" + r.Host, Fingerprint: edgeproto.EdgeKeyFingerprint(key)}
	if change != nil {
		change(&info)
	}
	_ = json.NewEncoder(w).Encode(info)
}

// answering is the origin of a regional relay holding key that answers
// every GET with regionalInfo after delay(first), first being set for the
// first request on a connection.
func answering(t *testing.T, key ed25519.PublicKey, delay func(first bool) time.Duration, change func(*edgeproto.RegionalInfo)) string {
	t.Helper()
	var mu sync.Mutex
	seen := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		first := !seen[r.RemoteAddr]
		seen[r.RemoteAddr] = true
		mu.Unlock()
		time.Sleep(delay(first))
		regionalInfo(w, r, key, change)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func after(d time.Duration) func(bool) time.Duration { return func(bool) time.Duration { return d } }

// TestMeasureTakesTheFastestSecondAnswer measures the edge and relays:
// one whose connection is slow to set up, one that answers every request
// in 200ms, one whose answer never ends, and one that is gone. Only the
// second request on a connection counts, so the first relay beats an
// edge that answers in 400ms; an edge that answers at once beats the
// others, the endless answer is read only up to its limit, and the edge
// wins when no relay answers.
func TestMeasureTakesTheFastestSecondAnswer(t *testing.T) {
	key, _, _ := ed25519.GenerateKey(nil)
	coldStart := answering(t, key, func(first bool) time.Duration {
		if first {
			return 600 * time.Millisecond
		}
		return 0
	}, nil)
	steady := answering(t, key, after(200*time.Millisecond), nil)
	endless := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		regionalInfo(w, r, key, nil)
		for b := bytes.Repeat([]byte(" "), 32<<10); ; {
			if _, err := w.Write(b); err != nil {
				return
			}
		}
	}))
	t.Cleanup(endless.Close)
	gone := httptest.NewServer(nil)
	gone.Close()
	for _, tt := range []struct {
		name   string
		edge   string
		relays []string
		want   string
	}{
		{"a relay slow to connect, then fastest", answering(t, key, after(400*time.Millisecond), nil), []string{steady, coldStart, gone.URL}, coldStart},
		{"the edge fastest", answering(t, key, after(0), nil), []string{steady, endless.URL, gone.URL}, ""},
		{"the edge gone", gone.URL, []string{steady, gone.URL}, steady},
		{"nothing answering", gone.URL, []string{gone.URL}, ""},
	} {
		a := newAgent(t, tt.edge, t.TempDir(), nil)
		r := a.measure(t.Context(), key, tt.relays)
		if r.Relay != tt.want || len(r.Times) != 1+len(tt.relays) || r.Times[0].Origin != tt.edge || r.At.IsZero() {
			t.Errorf("%s: measured %+v, want %q chosen", tt.name, r, tt.want)
			continue
		}
		for i, origin := range tt.relays {
			if got := r.Times[i+1]; got.Origin != origin || (origin == gone.URL) != (got.Error != "") {
				t.Errorf("%s: timing of %s = %+v", tt.name, origin, got)
			}
		}
	}
}

// TestMeasureChoosesOnlyARelayOfThisEdge measures relays that answer at
// once but hold another edge's key, serve another origin, are draining or
// send more than 64 KiB of headers, beside one that answers in 200ms and
// an edge that answers in 400ms: the 200ms relay is chosen, and each
// other relay's timing says why it was not.
func TestMeasureChoosesOnlyARelayOfThisEdge(t *testing.T) {
	key, _, _ := ed25519.GenerateKey(nil)
	padded := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Padding", strings.Repeat("x", 100<<10))
		regionalInfo(w, r, key, nil)
	}))
	t.Cleanup(padded.Close)
	relays := []string{
		answering(t, key, after(0), func(i *edgeproto.RegionalInfo) { i.Fingerprint = "SHA256:other" }),
		answering(t, key, after(0), func(i *edgeproto.RegionalInfo) { i.Origin = "http://relay.example.test" }),
		answering(t, key, after(0), func(i *edgeproto.RegionalInfo) { i.Draining = true }),
		padded.URL,
		answering(t, key, after(200*time.Millisecond), nil),
	}
	a := newAgent(t, answering(t, key, after(400*time.Millisecond), nil), t.TempDir(), nil)
	r := a.measure(t.Context(), key, relays)
	if r.Relay != relays[4] {
		t.Fatalf("chose %q, times %+v", r.Relay, r.Times)
	}
	for i, want := range []string{"other edge key", `other origin: the relay serves "http://relay.example.test"`, "draining", "headers exceeded"} {
		if got := r.Times[i+1].Error; !strings.Contains(got, want) {
			t.Errorf("timing of %s: error %q, want %q", relays[i], got, want)
		}
	}
}

// TestMeasureKeepsARelaysErrorShort measures a relay that answers a header
// line of 32 KiB, which net/http quotes in its error: the timing the server
// logs and writes to its status every 20 seconds keeps at most
// maxDialMessage bytes of it.
func TestMeasureKeepsARelaysErrorShort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		c, aerr := ln.Accept()
		if aerr != nil {
			return
		}
		defer c.Close() //nolint:errcheck // test server
		_, _ = http.ReadRequest(bufio.NewReader(c))
		_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\n"+strings.Repeat("x", 32<<10)+"\r\n\r\n")
	}()
	key, _, _ := ed25519.GenerateKey(nil)
	a := newAgent(t, answering(t, key, after(0), nil), t.TempDir(), nil)
	r := a.measure(t.Context(), key, []string{"http://" + ln.Addr().String()})
	if e := r.Times[1].Error; len(e) > maxDialMessage || !strings.HasSuffix(e, "...") {
		t.Fatalf("the relay's error is %d bytes: %.200q", len(e), e)
	}
}

// TestMeasureRefusesARelaySwitchingProtocols measures a relay that answers
// 101 Switching Protocols and then holds the connection silent: the
// measurement ends at once with the status, although net/http stops
// watching the deadline of a request whose connection switched.
func TestMeasureRefusesARelaySwitchingProtocols(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	closed := make(chan error, 1)
	go func() {
		c, aerr := ln.Accept()
		if aerr != nil {
			return
		}
		defer c.Close() //nolint:errcheck // test server
		_, _ = http.ReadRequest(bufio.NewReader(c))
		_, _ = io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		_, err := io.Copy(io.Discard, c)
		closed <- err
	}()
	key, _, _ := ed25519.GenerateKey(nil)
	a := newAgent(t, answering(t, key, after(0), nil), t.TempDir(), nil)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	measured := make(chan Regional, 1)
	go func() { measured <- a.measure(ctx, key, []string{"http://" + ln.Addr().String()}) }()
	select {
	case r := <-measured:
		if e := r.Times[1].Error; !strings.Contains(e, "answered 101 Switching Protocols") {
			t.Fatalf("the relay's error is %q, want its status", e)
		}
	case <-time.After(waitFor):
		t.Fatal("the measurement still waits on the switched connection")
	}
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("reading switched connection to EOF: %v", err)
		}
	case <-time.After(waitFor):
		t.Fatal("relay did not see EOF after the measurement")
	}
}

// TestMeasureLeavesNoConnectionToAStalledRelay measures, twice, a relay
// that offers HTTP/2 over TLS and never answers: once the measurements
// give up, no connection to the relay stays open. Over HTTP/2 a
// connection stays open only when the stream's reset loses a race with
// CloseIdleConnections, which two measurements make all but certain. The
// relay's certificate is the only one trusted, through SSL_CERT_FILE and an
// empty SSL_CERT_DIR, which a process reads only at its first certificate
// check, so the test measures in a process of its own.
func TestMeasureLeavesNoConnectionToAStalledRelay(t *testing.T) {
	if os.Getenv("EDGEAGENT_TEST_STALLED_RELAY") == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
		cmd.Env = append(os.Environ(), "EDGEAGENT_TEST_STALLED_RELAY=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	var open, asked atomic.Int64
	relay := httptest.NewUnstartedServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		<-r.Context().Done()
	}))
	relay.EnableHTTP2 = true
	relay.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		switch s {
		case http.StateNew:
			open.Add(1)
		case http.StateClosed, http.StateHijacked:
			open.Add(-1)
		}
	}
	relay.StartTLS()
	t.Cleanup(relay.Close)
	roots := filepath.Join(t.TempDir(), "roots.pem")
	if err := os.WriteFile(roots, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: relay.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", roots)
	t.Setenv("SSL_CERT_DIR", t.TempDir())
	for range 2 {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		_, err := secondAnswer(ctx, relay.URL+edgeproto.PathRegionalInfo, func([]byte) error { return nil })
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("measured %v, want the deadline exceeded", err)
		}
	}
	if n := asked.Load(); n != 2 {
		t.Fatalf("the relay got %d requests, want 2", n)
	}
	for deadline := time.Now().Add(waitFor); open.Load() > 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("connections to the stalled relay still open: %d", open.Load())
		}
	}
}

// TestHomeIsReportedAndMeasuredAgain follows a server whose edge lists a
// regional relay: it reports a choice after the ready and writes it with
// both timings to its status, measures and reports again every
// homeInterval, and once the relay stops answering, writes the edge as
// its choice with the relay's error.
func TestHomeIsReportedAndMeasuredAgain(t *testing.T) {
	edge := newFakeEdge(t)
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { regionalInfo(w, r, edge.pub, nil) }))
	defer relay.Close()
	edge.regionalRelays = []string{relay.URL}
	a := newAgent(t, edge.srv.URL, t.TempDir(), newFakeSSH())
	a.homeInterval = 100 * time.Millisecond
	run(t, a)
	ec := edge.nextControl(t)
	if home := expect[edgeproto.Home](t, ec); home.RegionalRelay != "" && home.RegionalRelay != relay.URL {
		t.Fatalf("server reported %+v", home)
	}
	first := waitStatus(t, a.state, func(st Status) bool { return st.Regional != nil }).Regional
	if len(first.Times) != 2 || first.Times[0].Origin != edge.origin || first.Times[1].Origin != relay.URL ||
		first.Times[0].Error != "" || first.Times[1].Error != "" {
		t.Fatalf("status after the first measurement: %+v", first)
	}
	waitStatus(t, a.state, func(st Status) bool { return st.Regional != nil && st.Regional.At.After(first.At) })
	expect[edgeproto.Home](t, ec)

	relay.Close()
	st := waitStatus(t, a.state, func(st Status) bool { return st.Regional != nil && st.Regional.Times[1].Error != "" })
	if !st.Connected || st.Regional.Relay != "" {
		t.Fatalf("status once the relay stopped: %+v %+v", st, st.Regional)
	}
}

// TestNoHomeWithoutRegionalRelays: a server whose edge lists no regional
// relay measures nothing and sends no Home, and an https edge listing
// only an http relay counts as listing none.
func TestNoHomeWithoutRegionalRelays(t *testing.T) {
	edge := newFakeEdge(t)
	a := newAgent(t, edge.srv.URL, t.TempDir(), newFakeSSH())
	a.homeInterval = 10 * time.Millisecond
	run(t, a)
	ec := edge.nextControl(t)
	expect[edgeproto.Directory](t, ec)
	quiet := time.After(300 * time.Millisecond)
	for done := false; !done; {
		select {
		case m := <-ec.msgs:
			if _, ok := m.(edgeproto.Home); ok {
				t.Fatalf("server sent %+v to an edge that lists no regional relay", m)
			}
		case <-quiet:
			done = true
		}
	}
	if st, _, err := a.state.Status(); err != nil || !st.Connected || st.Regional != nil {
		t.Fatalf("status %+v, %v", st, err)
	}

	secure := newAgent(t, "https://edge.example.test", t.TempDir(), nil)
	s := &session{measured: make(chan struct{}, 1)}
	secure.chooseRegional(t.Context(), s, []string{"http://127.0.0.1:1"})
	if s.regional != nil {
		t.Fatalf("an https edge had the server measure an http relay: %+v", s.regional)
	}
}
