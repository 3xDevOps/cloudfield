package localops

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/http/httputil"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// The transport can only dial this one SSH destination, never a host named
// by a request or redirect. SSH channels have no socket deadlines; HTTP
// cancellation closes the stream instead.
type siteStream struct {
	io.ReadWriteCloser
	addr *net.TCPAddr
}

func (c siteStream) LocalAddr() net.Addr              { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (c siteStream) RemoteAddr() net.Addr             { return c.addr }
func (c siteStream) SetDeadline(time.Time) error      { return os.ErrNoDeadline }
func (c siteStream) SetReadDeadline(time.Time) error  { return os.ErrNoDeadline }
func (c siteStream) SetWriteDeadline(time.Time) error { return os.ErrNoDeadline }

func siteTransport(port int, dial func() (io.ReadWriteCloser, error)) *http.Transport {
	return &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			stream, err := dial()
			if err != nil {
				return nil, err
			}
			return siteStream{stream, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}}, nil
		},
		DisableCompression: true,
		IdleConnTimeout:    30 * time.Second,
	}
}

// DetectSite checks the protocol without navigating, sending credentials,
// or following redirects. A TLS endpoint may answer plain HTTP with 400.
// Only this header-only probe tolerates a self-signed development certificate;
// browsers still negotiate TLS end to end and apply their own trust policy.
// Automatic discovery requires a page, not merely an HTTP management API.
// An empty scheme and nil error is a conclusive non-site. Transport errors
// reach the person opening the port and allow discovery to retry later.
func DetectSite(ctx context.Context, port int, dial func() (io.ReadWriteCloser, error), requirePage bool) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	transport := siteTransport(port, dial)
	transport.DisableKeepAlives = true
	transport.MaxResponseHeaderBytes = 64 << 10
	transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	transport.TLSHandshakeTimeout = 2 * time.Second
	addr := "localhost:" + strconv.Itoa(port)
	for _, scheme := range []string{"http", "https"} {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		var received atomic.Bool
		trace := &httptrace.ClientTrace{GotFirstResponseByte: func() { received.Store(true) }}
		req, _ := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodHead, scheme+"://"+addr+"/", nil)
		req.Header.Set("Accept", "text/html,application/xhtml+xml")
		res, err := transport.RoundTrip(req)
		if err != nil {
			// A TLS listener can drop the plaintext connection. Do not
			// send a second probe to a service with a non-HTTP banner.
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if received.Load() {
				return "", nil
			}
			if scheme == "http" && (errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET)) {
				continue
			}
			return "", err
		}
		_ = res.Body.Close()
		code := res.StatusCode
		if code == http.StatusBadRequest && scheme == "http" {
			continue
		}
		if requirePage {
			mime, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
			mime = strings.TrimSpace(mime)
			page := code >= 200 && code < 300 && (strings.EqualFold(mime, "text/html") || strings.EqualFold(mime, "application/xhtml+xml"))
			redirect := code >= 300 && code < 400 && res.Header.Get("Location") != ""
			if !page && !redirect {
				if code >= 500 || code == http.StatusRequestTimeout || code == http.StatusTooManyRequests {
					return "", errors.New(res.Status)
				}
				return "", nil
			}
		}
		return scheme, nil
	}
	return "", nil
}

// Only DNS labels under the reserved localhost suffix can name virtual
// hosts. Never rewrite an arbitrary Host into a trusted loopback authority.
var siteSubdomain = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+localhost$`)

// A forwarded HTTP site sees the same loopback authority on requests,
// redirects and WebSocket upgrades that it sees inside the run. Do not
// translate unrelated origins (that would defeat the site's CSRF checks).
func (m *ForwardManager) serveSite(entry *forwardEntry, dial func() (io.ReadWriteCloser, error), port, local int) {
	defer close(entry.done)
	transport := siteTransport(port, dial)
	defer transport.CloseIdleConnections()
	remotePort := strconv.Itoa(port)
	defaultHost := "localhost:" + remotePort
	localPort := strconv.Itoa(local)
	proxy := &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(r *httputil.ProxyRequest) {
			host := r.In.Context().Value(siteHostKey{}).(string)
			r.Out.URL.Scheme = "http"
			r.Out.URL.Host = r.In.Host
			for _, key := range []string{"Origin", "Referer"} {
				mapAuthority(r.Out.Header, key, host, r.In.Host)
			}
		},
		ModifyResponse: func(res *http.Response) error {
			host := res.Request.Context().Value(siteHostKey{}).(string)
			for _, key := range []string{"Location", "Access-Control-Allow-Origin"} {
				mapAuthority(res.Header, key, res.Request.Host, host)
			}
			return nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	server := http.Server{
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			host, p, err := net.SplitHostPort(r.Host)
			if local == 80 && err != nil {
				host, p, err = r.Host, "80", nil
			}
			remoteHost := defaultHost
			if len(host) <= 253 && siteSubdomain.MatchString(strings.ToLower(host)) {
				remoteHost = host + ":" + remotePort
			} else if host != "localhost" && host != "127.0.0.1" && host != "::1" {
				http.Error(w, "expected a loopback host", http.StatusForbidden)
				return
			}
			if err != nil || p != localPort {
				http.Error(w, "expected the forwarded port", http.StatusForbidden)
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), siteHostKey{}, r.Host))
			r.Host = remoteHost
			proxy.ServeHTTP(w, r)
		}),
	}
	_ = server.Serve(siteListener{entry.listener, func(conn net.Conn) net.Conn {
		fc := m.track(entry, conn)
		if fc == nil {
			return nil
		}
		return &siteConn{Conn: conn, remove: sync.OnceFunc(func() { m.remove(entry, fc) })}
	}})
	cancel()
	entry.wg.Wait()
}

type siteHostKey struct{}

func mapAuthority(header http.Header, key, from, to string) {
	if raw := header.Get(key); raw != "" {
		if u, err := url.Parse(raw); err == nil && u.Host == from && (u.Scheme == "http" || (key == "Location" && u.Scheme == "")) {
			u.Host = to
			header.Set(key, u.String())
		}
	}
}

// Track the actual TCP connection, including after a WebSocket hijack.
type siteListener struct {
	net.Listener
	track func(net.Conn) net.Conn
}

func (l siteListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	tracked := l.track(conn)
	if tracked == nil {
		return nil, net.ErrClosed
	}
	return tracked, nil
}

type siteConn struct {
	net.Conn
	remove func()
}

func (c *siteConn) Close() error {
	c.remove()
	return c.Conn.Close()
}
