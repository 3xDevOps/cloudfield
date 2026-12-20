package connection

import (
	"compress/gzip"
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

const testOrigin = "https://example.com"

func testNetwork(t *testing.T, h http.Handler) network {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	return network{
		roots: roots,
		lookup: func(ctx context.Context, network, host string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
		},
		dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr != "8.8.8.8:443" {
				t.Errorf("dial %q", addr)
			}
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	}
}

func TestConnectionPublicTLSOnEveryRequest(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	var calls atomic.Int32
	n := testNetwork(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
		case "/large":
			w.Header().Set("Content-Encoding", "gzip")
			z := gzip.NewWriter(w)
			_, _ = io.WriteString(z, strings.Repeat("a", 1<<20+1))
			_ = z.Close()
		case "/slow":
			<-r.Context().Done()
			// Returning would send an implicit 200 during TLS shutdown.
			panic(http.ErrAbortHandler)
		case "/header":
			w.Header().Set("X-Large", strings.Repeat("a", 128<<10))
		default:
			_, _ = io.WriteString(w, "ok")
		}
	}))
	for _, bad := range []string{
		"http://example.com", "https://evil@example.com", "https://example.com?token=sample",
		"https://example.com/#", "https://[fe80::1%25zone]", "https://example.com:0",
		"https://example.com:65536", "https://example.com/a/../b", "https://127.1",
		"https://0x7f000001", "https://example.com/%2f", "https://example.com\\@foo",
		"//example.com", "https://example.com:", "https://example.com//path",
	} {
		if ValidateEndpoint(bad) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	ctx := t.Context()
	get := func(ctx context.Context, c *http.Client, path string) error {
		req, _ := http.NewRequestWithContext(ctx, "GET", testOrigin+path, nil)
		resp, err := c.Do(req)
		if err == nil {
			_, err = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
		}
		return err
	}
	c := n.client()
	for _, path := range []string{"/metadata", "/register", "/token", "/mcp", "/close"} {
		if err := get(ctx, c, path); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/header", "/redirect", "/large"} {
		if err := get(ctx, c, path); err == nil || path == "/large" && !errors.Is(err, ErrLimit) {
			t.Errorf("%s: %v", path, err)
		}
	}
	if calls.Load() != 8 {
		t.Fatal(calls.Load())
	}
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if err := get(short, c, "/slow"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	untrusted := n
	untrusted.roots = x509.NewCertPool()
	if err := get(ctx, untrusted.client(), "/"); err == nil {
		t.Fatal("certificate")
	}
	var address string
	n.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr(address)}, nil
	}
	c = n.client()
	for _, address = range []string{
		"8.8.8.8", "::ffff:127.0.0.1", "10.0.0.1",
		"100.64.1.1", "192.0.0.7", "192.0.2.1",
		"198.18.0.1", "198.51.100.4", "203.0.113.5",
		"240.0.0.1", "169.254.169.254", "::",
		"::1", "64:ff9b::808:808", "fc00::1",
		"2001:db8::1", "2001::1", "2002::1",
		"3fff::1", "ff00::1",
	} {
		if err := get(ctx, c, "/"); (err == nil) != (address == "8.8.8.8") {
			t.Errorf("peer %s: %v", address, err)
		}
	}
}

func TestConnectionCancelStopsPendingDials(t *testing.T) {
	for _, reason := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(reason.Error(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				release := make(chan struct{})
				defer close(release)
				var attempts int
				var stopped error
				n := network{
					lookup: func(context.Context, string, string) ([]netip.Addr, error) {
						return []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("8.8.4.4")}, nil
					},
					dial: func(dialCtx context.Context, _, _ string) (net.Conn, error) {
						attempts++
						if reason == context.Canceled {
							cancel()
						}
						select {
						case <-dialCtx.Done():
							stopped = dialCtx.Err()
						case <-release:
						}
						return nil, errors.New("dial stopped")
					},
				}
				req, _ := http.NewRequestWithContext(ctx, http.MethodGet, testOrigin, nil)
				resp, err := n.client().Do(req)
				if err == nil {
					_ = resp.Body.Close()
				}
				synctest.Wait()
				if !errors.Is(err, reason) || stopped != reason || attempts != 1 {
					t.Fatalf("request = %v, dial = %v, attempts = %d", err, stopped, attempts)
				}
			})
		})
	}
}

func TestConnectionCredentialEchoStaysPrivate(t *testing.T) {
	const secret = "made-up-access"
	for _, echo := range []string{secret, `made-\u0075p-access`} {
		n := testNetwork(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"result":{"text":"`+echo+`"}}`)
		}))
		c := n.client()
		req, _ := http.NewRequestWithContext(t.Context(), "POST", testOrigin, nil)
		req.Header.Set("Authorization", "Bearer "+secret)
		resp, err := c.Do(req)
		if err == nil {
			_, err = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
		}
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Fatal("credential echo")
		}
	}
}

func TestConnectionCredentialEchoInCatalog(t *testing.T) {
	for _, secret := range []string{"made-up-access", "made-up-refresh", "made-up-secret", "made-up-code", "made-up-verifier"} {
		for _, text := range []string{
			"{\n \"result\": {\n \"name\": \"" + strings.Replace(secret, "made", "ma\\u0064e", 1) + "\"\n}\n}",
			"event: message\ndata: {\"result\":\ndata: \"" + strings.Replace(secret, "made", "ma\\u0064e", 1) + "\"}\n\n",
		} {
			if !echoes([]byte(text), secret) {
				t.Fatal("escaped credential")
			}
		}
	}
}
