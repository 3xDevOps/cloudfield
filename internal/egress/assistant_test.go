package egress

import (
	"bufio"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type assistantProxy struct {
	sock     string
	upstream *httptest.Server
	hits     *atomic.Int32
}

// newAssistantProxy serves agent's Assistant proxy for member m1 on a unix
// socket. Every name resolves to a TLS upstream, which a dial to port 443
// reaches; the upstream answers with the request's Host and counts its
// handshakes.
func newAssistantProxy(t *testing.T, agent string) assistantProxy {
	t.Helper()
	hits := &atomic.Int32{}
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "upstream "+r.Host)
	}))
	upstream.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			hits.Add(1)
		}
	}
	upstream.StartTLS()
	t.Cleanup(upstream.Close)
	addr := netip.MustParseAddrPort(upstream.Listener.Addr().String())
	p := New(fakeNetwork{}, &fakeStore{}, &fakeBus{})
	p.lookup = func(context.Context, string) ([]netip.Addr, []netip.Addr, error) {
		return []netip.Addr{addr.Addr()}, []netip.Addr{addr.Addr()}, nil
	}
	p.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		if _, port, _ := net.SplitHostPort(address); port != "443" {
			return nil, fmt.Errorf("test dial to %s", address)
		}
		var d net.Dialer
		return d.DialContext(ctx, network, addr.String())
	}
	// A unix socket address holds 108 bytes; t.TempDir can be longer.
	dir, err := os.MkdirTemp("", "eg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	closer, err := p.ServeAssistant(dir, "m1", agent)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closer.Close() })
	return assistantProxy{sock: filepath.Join(dir, AssistantSocket), upstream: upstream, hits: hits}
}

func (ap assistantProxy) send(t *testing.T, request string) (*http.Response, string, net.Conn) {
	t.Helper()
	conn, err := net.Dial("unix", ap.sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err = io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: strings.Fields(request)[0]})
	if err != nil {
		t.Fatalf("%s: %v", strings.SplitN(request, "\r\n", 2)[0], err)
	}
	var body string
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(resp.Body)
		body = string(data)
	}
	return resp, body, conn
}

func (ap assistantProxy) connect(t *testing.T, target string) (*http.Response, string, net.Conn) {
	t.Helper()
	return ap.send(t, fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target))
}

// handshake speaks TLS through an open tunnel and returns the upstream's
// answer to a GET.
func (ap assistantProxy) handshake(conn net.Conn, cfg *tls.Config) (string, error) {
	cfg.RootCAs = ap.upstream.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	cfg.InsecureSkipVerify = true
	tc := tls.Client(conn, cfg)
	if err := tc.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return "", err
	}
	if err := tc.Handshake(); err != nil {
		return "", err
	}
	if _, err := fmt.Fprintf(tc, "GET / HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", cfg.ServerName); err != nil {
		return "", err
	}
	resp, err := http.ReadResponse(bufio.NewReader(tc), nil)
	if err != nil {
		return "", err
	}
	body, err := io.ReadAll(resp.Body)
	return string(body), err
}

func TestAssistantProxyTunnelsOnlyItsAgentsHosts(t *testing.T) {
	for agent, hosts := range AssistantHosts {
		t.Run(agent, func(t *testing.T) {
			ap := newAssistantProxy(t, agent)
			for _, host := range hosts {
				resp, body, conn := ap.connect(t, host+":443")
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("CONNECT %s:443 = %s %q, want 200", host, resp.Status, body)
				}
				got, err := ap.handshake(conn, &tls.Config{ServerName: host})
				if err != nil || got != "upstream "+host {
					t.Errorf("through the tunnel to %s = %q, %v", host, got, err)
				}
			}
			want := fmt.Sprintf("the Assistant reaches only %s's hosts: %s", agent, strings.Join(hosts, ", "))
			other := AssistantHosts["claude"][0]
			if agent == "claude" {
				other = AssistantHosts["codex"][0]
			}
			for _, target := range []string{hosts[0] + ":22", hosts[0] + ":80", other + ":443", "example.com:443"} {
				resp, body, _ := ap.connect(t, target)
				if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "cloudfield: egress to "+target+" denied; "+want) {
					t.Errorf("CONNECT %s = %s %q, want 403 naming %q", target, resp.Status, body, want)
				}
			}
		})
	}
	if _, err := New(fakeNetwork{}, &fakeStore{}, &fakeBus{}).ServeAssistant(t.TempDir(), "m1", "gemini"); err == nil {
		t.Error("ServeAssistant served an agent with no host list")
	}
}

func TestAssistantProxyRequiresTheSNIToMatch(t *testing.T) {
	ap := newAssistantProxy(t, "claude")
	for _, sni := range []string{"example.com", "platform.claude.com", ""} {
		resp, body, conn := ap.connect(t, "api.anthropic.com:443")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("CONNECT = %s %q", resp.Status, body)
		}
		before := ap.hits.Load()
		cfg := &tls.Config{ServerName: sni}
		if sni == "" {
			// A client sends no SNI for an address.
			cfg.ServerName = "127.0.0.1"
		}
		if got, err := ap.handshake(conn, cfg); err == nil {
			t.Errorf("SNI %q through a tunnel to api.anthropic.com reached the upstream: %q", sni, got)
		}
		if ap.hits.Load() != before {
			t.Errorf("SNI %q: the proxy connected to the upstream", sni)
		}
	}
}

func TestAssistantProxyRefusesEncryptedClientHello(t *testing.T) {
	ap := newAssistantProxy(t, "claude")
	resp, body, conn := ap.connect(t, "api.anthropic.com:443")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT = %s %q", resp.Status, body)
	}
	cfg := &tls.Config{ServerName: "api.anthropic.com", MinVersion: tls.VersionTLS13, EncryptedClientHelloConfigList: echConfigList(t, "api.anthropic.com")}
	if got, err := ap.handshake(conn, cfg); err == nil {
		t.Errorf("a ClientHello with ECH reached the upstream: %q", got)
	}
	if ap.hits.Load() != 0 {
		t.Error("the proxy connected to the upstream for a ClientHello with ECH")
	}
}

func TestAssistantProxyTakesOnlyConnect(t *testing.T) {
	ap := newAssistantProxy(t, "claude")
	for _, request := range []string{
		"GET http://api.anthropic.com/ HTTP/1.1\r\nHost: api.anthropic.com\r\n\r\n",
		"GET / HTTP/1.1\r\nHost: api.anthropic.com\r\n\r\n",
		"POST https://api.anthropic.com/v1/messages HTTP/1.1\r\nHost: api.anthropic.com\r\nContent-Length: 0\r\n\r\n",
	} {
		resp, body, _ := ap.send(t, request)
		if resp.StatusCode == http.StatusOK || !strings.Contains(body, "cloudfield: the Assistant's proxy takes CONNECT only") {
			t.Errorf("%s = %s %q", strings.SplitN(request, "\r\n", 2)[0], resp.Status, body)
		}
	}
	if ap.hits.Load() != 0 {
		t.Error("a request that is not CONNECT reached the upstream")
	}
}

// echConfigList is an ECHConfigList (RFC 9849) for an X25519 key, enough
// for a client to send an encrypted_client_hello extension.
func echConfigList(t *testing.T, publicName string) []byte {
	t.Helper()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub := key.PublicKey().Bytes()
	var c []byte
	c = append(c, 1)                             // config_id
	c = binary.BigEndian.AppendUint16(c, 0x0020) // DHKEM(X25519, HKDF-SHA256)
	c = binary.BigEndian.AppendUint16(c, uint16(len(pub)))
	c = append(c, pub...)
	c = binary.BigEndian.AppendUint16(c, 4)
	c = binary.BigEndian.AppendUint16(c, 0x0001) // HKDF-SHA256
	c = binary.BigEndian.AppendUint16(c, 0x0001) // AES-128-GCM
	c = append(c, 0)                             // maximum_name_length
	c = append(c, byte(len(publicName)))
	c = append(c, publicName...)
	c = binary.BigEndian.AppendUint16(c, 0) // extensions
	var cfg []byte
	cfg = binary.BigEndian.AppendUint16(cfg, 0xfe0d)
	cfg = binary.BigEndian.AppendUint16(cfg, uint16(len(c)))
	cfg = append(cfg, c...)
	return append(binary.BigEndian.AppendUint16(nil, uint16(len(cfg))), cfg...)
}
