package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	edgeagent "github.com/3xDevOps/cloudfield/internal/edge/agent"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/server"
	"github.com/3xDevOps/cloudfield/internal/serversetup"
	"github.com/3xDevOps/cloudfield/internal/sshd"
	"github.com/coder/websocket"
)

// sent is what the edge puts in every field it fills in these tests.
const sent = "edge-said\n\x1b[31m"

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// edgeCommand runs one edge command against the edge at url for the
// server whose data directory is dir.
type edgeCommand func(t *testing.T, dir, url string, out io.Writer) error

func withConfig(t *testing.T, dir, url string) (string, map[string]string) {
	t.Helper()
	path := filepath.Join(dir, "server.conf")
	values := map[string]string{"data-dir": dir, "edge-url": url}
	if err := serversetup.WriteConfig(path, values); err != nil {
		t.Fatal(err)
	}
	return path, values
}

func leaveCommand(t *testing.T, dir, url string, out io.Writer) error {
	path, _ := withConfig(t, dir, url)
	return edgeLeave(out, dir, url, edgeproto.PolicyAccount, path, leaveWait)
}

func moveCommand(t *testing.T, dir, url string, out io.Writer) error {
	path, values := withConfig(t, dir, url)
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	if err := edgeagent.OpenState(dir).Trust(pub, nil, time.Time{}, time.Time{}, nil); err != nil {
		t.Fatal(err)
	}
	return edgeMove(out, dir, url, edgeproto.PolicyAccount, "https://edge-new.example.test", path, values)
}

func trustCommand(_ *testing.T, dir, url string, out io.Writer) error {
	return edgeTrust(out, strings.NewReader(""), dir, url)
}

// serveThenStatus runs the server's edge connection until it records
// how the edge ended it, then runs edge status while the server waits to
// reconnect: a stopped server records its own reason instead.
func serveThenStatus(t *testing.T, dir, url string, out io.Writer) error {
	path, _ := withConfig(t, dir, url)
	hostKey, err := sshd.LoadOrCreateHostKey(server.HostKeyPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	agent, err := edgeagent.New(edgeagent.Config{EdgeURL: url, DataDir: dir, HostKey: hostKey, AccessPolicy: edgeproto.PolicyAccount})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		agent.Run(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		st, ran, err := edgeagent.OpenState(dir).Status()
		if err != nil {
			t.Fatal(err)
		}
		if ran && strings.Contains(st.Error, "edge-said") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the server recorded no end of its edge connection")
		}
	}
	return edgeStatus(out, dir, url, path, edgeproto.PolicyAccount, time.Now())
}

// timingsThenStatus records a regional relay measurement as a running
// server writes it, then runs edge status.
func timingsThenStatus(t *testing.T, dir, url string, out io.Writer) error {
	path, _ := withConfig(t, dir, url)
	now := time.Now()
	st := edgeagent.Status{Edge: url, Connected: true, Since: now, PID: os.Getpid(), Heartbeat: now,
		Regional: &edgeagent.Regional{At: now, Times: []edgeagent.Timing{{Origin: "https://relay.example.test", Error: sent}}}}
	data, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(edgeagent.StateDir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(edgeagent.StateDir(dir), "status.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return edgeStatus(out, dir, url, path, edgeproto.PolicyAccount, now)
}

// certificateNamed is a TLS certificate valid only for name.
func certificateNamed(t *testing.T, name string) tls.Certificate {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}
}

// Text an edge, a server behind it or a TLS certificate supplies reaches
// no output of an edge command, nor the server's log, with a line break
// or escape sequence in it. Each row is one place such text comes in; a
// new place is a new row. A row passes only if the text reaches stdout or
// the returned error, so a row that misses its print site fails.
func TestEdgeCommandsCleanTextFromTheEdge(t *testing.T) {
	closing := func(w http.ResponseWriter, r *http.Request) {
		if c, err := websocket.Accept(w, r, nil); err == nil {
			_ = c.Close(websocket.StatusPolicyViolation, sent)
		}
	}
	refusing := func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(edgeproto.ErrorBody{Error: sent})
	}
	badInfo := func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(edgeproto.EdgeInfo{SigninOrigin: "https://" + sent})
	}
	for _, row := range []struct {
		name    string
		edge    http.HandlerFunc
		tlsName bool
		run     edgeCommand
	}{
		{"edge leave, close reason", closing, false, leaveCommand},
		{"edge leave, refusal text", refusing, false, leaveCommand},
		{"edge leave, refused leave", leavingEdge(&websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: sent}), false, leaveCommand},
		{"edge leave, certificate name", nil, true, leaveCommand},
		{"edge move, close reason", closing, false, moveCommand},
		{"edge move, refusal text", refusing, false, moveCommand},
		{"edge move, certificate name", nil, true, moveCommand},
		{"edge trust, refusal text", refusing, false, trustCommand},
		{"edge trust, certificate name", nil, true, trustCommand},
		{"edge trust, edge info", badInfo, false, trustCommand},
		{"edge status, how the edge ended the running server's connection", closing, false, serveThenStatus},
		{"edge status, regional relay timings", http.NotFound, false, timingsThenStatus},
	} {
		t.Run(row.name, func(t *testing.T) {
			logs := &lockedBuffer{}
			w := log.Writer()
			log.SetOutput(logs)
			t.Cleanup(func() { log.SetOutput(w) })

			edge := httptest.NewUnstartedServer(row.edge)
			url := ""
			if row.tlsName {
				edge.TLS = &tls.Config{Certificates: []tls.Certificate{certificateNamed(t, sent+".example.test")}}
				edge.StartTLS()
				_, port, _ := net.SplitHostPort(edge.Listener.Addr().String())
				url = "https://localhost:" + port
			} else {
				edge.Start()
				url = edge.URL
			}
			defer edge.Close()

			var out bytes.Buffer
			err := row.run(t, t.TempDir(), url, &out)
			errText := ""
			if err != nil {
				errText = err.Error()
			}
			for _, text := range []struct{ what, text string }{{"stdout", out.String()}, {"error", errText}, {"log", logs.String()}} {
				if strings.Contains(text.text, "\x1b") || strings.Contains(text.text, "edge-said\n") {
					t.Errorf("%s holds the edge's text as sent: %q", text.what, text.text)
				}
			}
			if !strings.Contains(out.String()+errText, "edge-said") {
				t.Errorf("neither stdout nor the error holds the edge's text; stdout %q, error %q", out.String(), errText)
			}
		})
	}
}
