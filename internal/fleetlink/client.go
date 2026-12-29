package fleetlink

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
)

// Endpoint is a fleet service and the key a worker knows it by.
type Endpoint struct {
	// URL is the service's origin, https://host[:port].
	URL string `json:"url"`
	// Pin is "sha256:" and the unpadded base64url SHA-256 of the DER
	// SubjectPublicKeyInfo of the service's own certificate, the first it
	// presents.
	Pin string `json:"pin"`
	// Dialer, when set, makes the connections to the service in place of
	// TCP. It is not kept on disk.
	Dialer Dialer `json:"-"`
}

// Dialer makes a connection to the service. Its type is a pointer, so that
// two endpoints compare.
type Dialer interface {
	DialContext(ctx context.Context, network, addr string) (net.Conn, error)
}

const pinPrefix = "sha256:"

func (e Endpoint) check() ([]byte, error) {
	u, err := url.Parse(e.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("the fleet service's URL %q: want https://host[:port]", e.URL)
	}
	enc, ok := strings.CutPrefix(e.Pin, pinPrefix)
	sum, err := base64.RawURLEncoding.Strict().DecodeString(enc)
	if !ok || err != nil || len(sum) != sha256.Size {
		return nil, fmt.Errorf("the fleet service's pin %q: want sha256:<unpadded base64url of the SHA-256 of its public key>", e.Pin)
	}
	return sum, nil
}

// Refusal is a fleet service's answer that is not 200.
type Refusal struct {
	Status int
	Code   string
	Reason string
}

func (r *Refusal) Error() string {
	if r.Code == "" && r.Reason == "" {
		return fmt.Sprintf("the fleet service answered HTTP %d", r.Status)
	}
	return fmt.Sprintf("the fleet service answered HTTP %d %s: %s", r.Status, r.Code, r.Reason)
}

// requestTimeout bounds one call: the dial, the handshake and the reply.
const requestTimeout = 30 * time.Second

// Client reaches the service at e and nothing else: it trusts no
// certificate authority, accepts a connection only when the peer's own
// certificate has the pinned key, checked before any request is written,
// uses no proxy and follows no redirect.
func (e Endpoint) Client() (*http.Client, error) {
	pin, err := e.check()
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS13,
			// The pin is the whole check: VerifyConnection below
			// refuses every peer without the pinned key.
			InsecureSkipVerify: true, //nolint:gosec // see above
			VerifyConnection: func(cs tls.ConnectionState) error {
				// Only the leaf: the handshake proves the peer holds its
				// key, and nothing proves the rest of the list.
				if len(cs.PeerCertificates) > 0 {
					sum := sha256.Sum256(cs.PeerCertificates[0].RawSubjectPublicKeyInfo)
					if subtle.ConstantTimeCompare(sum[:], pin) == 1 {
						return nil
					}
				}
				return errWrongKey
			},
		},
		DisableKeepAlives: true,
	}
	if e.Dialer != nil {
		transport.DialContext = e.Dialer.DialContext
	}
	return &http.Client{
		Timeout:       requestTimeout,
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

var errWrongKey = errors.New("the machine that answered is not the fleet service this machine was given: its key does not match the pin")

// unanswered is a call the fleet service did not answer, or not to the
// end: it may have carried the call out.
type unanswered struct{ error }

func (u unanswered) Unwrap() error { return u.error }

// unread is a 200 that arrived whole and does not decode, or that is
// longer than a reply may be: the fleet service carried the call out, and
// this machine has none of its answer.
type unread struct{ error }

func (u unread) Unwrap() error { return u.error }

// post sends req to path and decodes a 200 into reply. Any other status is
// a *Refusal, also when its body was cut short or is longer than a reply
// may be. No answer, or a 200 cut short, is unanswered; a whole 200 that
// does not decode is unread, and so is a 200 once more of it arrived than
// a reply may hold. status, when set, is called with the status once it
// arrived, before the body is read.
func (e Endpoint) post(ctx context.Context, client *http.Client, path string, req, reply any, status func(int)) error {
	return e.postUpTo(ctx, client, path, req, reply, status, fleet.MaxRequest)
}

// postUpTo is post for a path whose service takes requests of up to limit
// bytes.
func (e Endpoint) postUpTo(ctx context.Context, client *http.Client, path string, req, reply any, status func(int), limit int) error {
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if len(body) > limit {
		return fmt.Errorf("the request to %s is %d bytes, limit %d", path, len(body), limit)
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(e.URL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(r)
	if err != nil {
		return unanswered{err}
	}
	defer resp.Body.Close() //nolint:errcheck // the reply is read or dropped below
	if status != nil {
		status(resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, fleet.MaxReply+1))
	if resp.StatusCode != http.StatusOK {
		// The status arrived whole: a refusal whose text was cut short or
		// is too long is still that refusal, without the text.
		refusal := &Refusal{Status: resp.StatusCode}
		var e fleet.ErrorBody
		if err == nil && len(raw) <= fleet.MaxReply && json.Unmarshal(raw, &e) == nil {
			refusal.Code, refusal.Reason = e.Error, e.Reason
		}
		return refusal
	}
	if err != nil {
		return unanswered{fmt.Errorf("read the fleet service's reply: %w", err)}
	}
	if len(raw) > fleet.MaxReply {
		return unread{fmt.Errorf("the fleet service's reply is over %d bytes", fleet.MaxReply)}
	}
	if err := json.Unmarshal(raw, reply); err != nil {
		return unread{fmt.Errorf("decode the fleet service's reply: %w", err)}
	}
	return nil
}
