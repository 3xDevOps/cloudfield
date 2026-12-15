package egress

import (
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"time"
)

// extensionECH is the encrypted_client_hello extension (RFC 9849).
const extensionECH = 0xfe0d

// helloTimeout bounds how long a tunnel waits for the client's ClientHello.
const helloTimeout = 10 * time.Second

// answerTimeout bounds writing a tunnel's 200 answer.
const answerTimeout = 10 * time.Second

type clientHello struct {
	sni string
	ech bool
	// raw is every byte read from the client, to replay upstream.
	raw []byte
}

var errHelloRead = errors.New("client hello read")

// readClientHello reads the TLS ClientHello a client sends into a tunnel.
func readClientHello(client io.Reader) (clientHello, error) {
	rec := &recordingConn{r: client}
	var hello clientHello
	err := tls.Server(rec, &tls.Config{GetConfigForClient: func(info *tls.ClientHelloInfo) (*tls.Config, error) {
		hello.sni = info.ServerName
		hello.ech = slices.Contains(info.Extensions, extensionECH)
		return nil, errHelloRead
	}}).Handshake()
	if !errors.Is(err, errHelloRead) {
		return clientHello{}, fmt.Errorf("read the TLS ClientHello: %w", err)
	}
	hello.raw = rec.read
	return hello, nil
}

// refusal is why a tunnel opened for host refuses this hello, or "".
func (h clientHello) refusal(host string) string {
	switch {
	case h.ech:
		return fmt.Sprintf("cloudfield: egress to %s denied: the TLS connection hid its name (Encrypted ClientHello)", host)
	case !strings.EqualFold(h.sni, host):
		return fmt.Sprintf("cloudfield: egress to %s denied: the TLS connection named %q", host, h.sni)
	}
	return ""
}

// recordingConn hands the TLS server what the client sent and keeps it;
// what the server writes back, such as an alert, is dropped.
type recordingConn struct {
	r    io.Reader
	read []byte
}

func (c *recordingConn) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.read = append(c.read, b[:n]...)
	return n, err
}

func (c *recordingConn) Write(b []byte) (int, error)      { return len(b), nil }
func (c *recordingConn) Close() error                     { return nil }
func (c *recordingConn) LocalAddr() net.Addr              { return &net.UnixAddr{} }
func (c *recordingConn) RemoteAddr() net.Addr             { return &net.UnixAddr{} }
func (c *recordingConn) SetDeadline(time.Time) error      { return nil }
func (c *recordingConn) SetReadDeadline(time.Time) error  { return nil }
func (c *recordingConn) SetWriteDeadline(time.Time) error { return nil }
