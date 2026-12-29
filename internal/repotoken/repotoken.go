// Package repotoken asks a token broker for a GitHub token that reaches one
// repository and lasts at most an hour. The broker takes the caller's team
// from the connection, so the HTTP client the caller supplies carries the
// identity; a request names only the repository.
package repotoken

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/github"
)

const (
	// MaxLifetime is the longest a token may still have to live when it
	// arrives.
	MaxLifetime = time.Hour
	maxReply    = 64 << 10
	maxToken    = 4096
	// TeamCertificateHeader and KeyCertificateHeader carry the signed
	// documents that bind the certificate a NewTLS client presents to its
	// team.
	TeamCertificateHeader = "Cloudfield-Team-Certificate"
	KeyCertificateHeader  = "Cloudfield-Key-Certificate"
	maxDocument           = 16 << 10
)

// ErrDenied reports that the broker refused the repository: it is not one
// the caller's team installed.
var ErrDenied = errors.New("the token broker denied the repository")

// ErrUnavailable reports that the broker could not answer now.
var ErrUnavailable = errors.New("the token broker is unavailable")

// Token is a credential for one repository.
type Token struct {
	Value     string
	ExpiresAt time.Time
}

// Client asks one broker. It keeps no token: every Token call is a request.
type Client struct {
	endpoint string
	http     *http.Client
	now      func() time.Time
	// documents maps a request header to the file its value is read from
	// at each request.
	documents map[string]string
}

// New returns a client of the broker at base, an https URL with no path,
// query or user. The transport of client authenticates the caller; its
// redirect policy is replaced, since a redirect would carry the request to
// a server the caller did not name.
func New(base string, client *http.Client) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("repotoken: broker URL: %w", err)
	}
	if u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" {
		return nil, fmt.Errorf("repotoken: broker URL %q must be https://host[:port]", base)
	}
	if client == nil {
		return nil, errors.New("repotoken: an HTTP client that authenticates the caller is required")
	}
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{endpoint: "https://" + u.Host + "/v1/repository-token", http: &c, now: time.Now}, nil
}

// NewTLS returns a client of the broker at base that trusts only the
// certificate authorities in caFile to sign the broker's certificate, and
// presents the certificate in certFile with the key in keyFile over TLS
// 1.3. Each request carries the signed documents in teamCertificateFile and
// keyCertificateFile, which bind that key to its team. The pair and the
// documents are read at each use, so renewed ones are used without a
// restart.
func NewTLS(base, caFile, certFile, keyFile, teamCertificateFile, keyCertificateFile string) (*Client, error) {
	authorities, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("repotoken: read the broker's certificate authorities: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(authorities) {
		return nil, fmt.Errorf("repotoken: %s holds no PEM certificate", caFile)
	}
	if _, err = tls.LoadX509KeyPair(certFile, keyFile); err != nil {
		return nil, fmt.Errorf("repotoken: read the certificate presented to the broker: %w", err)
	}
	c, err := New(base, &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
		ForceAttemptHTTP2: true,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: pool,
			GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
				pair, pairErr := tls.LoadX509KeyPair(certFile, keyFile)
				return &pair, pairErr
			}},
	}})
	if err != nil {
		return nil, err
	}
	c.documents = map[string]string{TeamCertificateHeader: teamCertificateFile, KeyCertificateHeader: keyCertificateFile}
	for header := range c.documents {
		if _, err = c.document(header); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// document reads the signed document sent in header: one line of printable
// ASCII.
func (c *Client) document(header string) (string, error) {
	data, err := os.ReadFile(c.documents[header])
	if err != nil {
		return "", fmt.Errorf("repotoken: read the %s document: %w", header, err)
	}
	value := strings.TrimSpace(string(data))
	if value == "" || len(value) > maxDocument || strings.ContainsFunc(value, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", fmt.Errorf("repotoken: %s is not one line of at most %d printable characters", c.documents[header], maxDocument)
	}
	return value, nil
}

// Token returns a token for repository, an owner/name. It refuses a reply
// that is not a token with a positive lifetime of at most MaxLifetime.
func (c *Client) Token(ctx context.Context, repository string) (Token, error) {
	if !github.ValidFullName(repository) {
		return Token{}, fmt.Errorf("repotoken: %q is not an owner/name repository", repository)
	}
	body, _ := json.Marshal(struct {
		Repository string `json:"repository"`
	}{repository})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return Token{}, fmt.Errorf("repotoken: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for header := range c.documents {
		value, documentErr := c.document(header)
		if documentErr != nil {
			return Token{}, documentErr
		}
		req.Header.Set(header, value)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return Token{}, fmt.Errorf("repotoken: ask for a token for %s: %w", repository, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
	if err != nil {
		return Token{}, fmt.Errorf("repotoken: read the broker's reply for %s: %w", repository, err)
	}
	if len(data) > maxReply {
		return Token{}, fmt.Errorf("repotoken: the broker's reply for %s is over %d bytes", repository, maxReply)
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden:
		return Token{}, fmt.Errorf("repotoken: %s: %w", repository, ErrDenied)
	case http.StatusServiceUnavailable:
		return Token{}, fmt.Errorf("repotoken: %s: %w", repository, ErrUnavailable)
	default:
		return Token{}, fmt.Errorf("repotoken: the broker answered %s for %s", resp.Status, repository)
	}
	var reply struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expires_at"`
	}
	if err = json.Unmarshal(data, &reply); err != nil {
		return Token{}, fmt.Errorf("repotoken: the broker's reply for %s: %w", repository, err)
	}
	if reply.Token == "" || len(reply.Token) > maxToken || strings.ContainsFunc(reply.Token, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return Token{}, fmt.Errorf("repotoken: the broker's reply for %s holds no usable token", repository)
	}
	expires, err := time.Parse(time.RFC3339, reply.ExpiresAt)
	if err != nil {
		return Token{}, fmt.Errorf("repotoken: the broker's expiry for %s: %w", repository, err)
	}
	now := c.now()
	if !expires.After(now) {
		return Token{}, fmt.Errorf("repotoken: the token for %s expired at %s", repository, expires.UTC().Format(time.RFC3339))
	}
	if expires.Sub(now) > MaxLifetime {
		return Token{}, fmt.Errorf("repotoken: the token for %s lasts until %s, over the %s limit", repository, expires.UTC().Format(time.RFC3339), MaxLifetime)
	}
	return Token{Value: reply.Token, ExpiresAt: expires.UTC()}, nil
}
