package workeradmission

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	admissionv1 "github.com/cloudfield-ai/cloudfield/wire/admission/v1"
)

// ErrNoCursor is a read with no committed cursor to read at: the watch
// has none armed.
var ErrNoCursor = errors.New("no committed cursor is being watched")

type ClientConfig struct {
	Scope Scope
	// Connect opens a new TLS 1.3 connection to the service's pinned key,
	// with its handshake done, that shows this controller's certificate.
	// Every request goes on a connection of its own.
	Connect func(ctx context.Context) (*tls.Conn, error)
	// Host is the service's host[:port], as a request names it.
	Host string
	// Reports is what the Control this client reads for gave it.
	Reports Reports
	Rand    io.Reader
	// Timeout bounds one request, a watch's wait included, and Retry is
	// how long the watch waits after one that failed.
	Timeout time.Duration
	Retry   time.Duration
}

// Client is a Source over the service that reads a controller's snapshot:
// wire/admission/v1. A read is made at the cursor its Watch has armed,
// and confirmed only while that cursor is still the committed one.
type Client struct {
	cfg ClientConfig

	mu sync.Mutex
	// armed is the cursor Watch waits at, and empty while it waits at
	// none.
	armed string
	// read is the cursor of the snapshot the last read answered with.
	read string
}

func NewClient(cfg ClientConfig) (*Client, error) {
	r := cfg.Reports
	if cfg.Connect == nil || cfg.Host == "" || cfg.Rand == nil || cfg.Timeout <= 0 || cfg.Retry <= 0 ||
		r.Snapshot == nil || r.View == nil || r.Changed == nil || r.Hold == nil {
		return nil, errors.New("workeradmission: incomplete client config")
	}
	return &Client{cfg: cfg}, nil
}

func (c *Client) scope() admissionv1.Scope {
	s := c.cfg.Scope
	return admissionv1.Scope{Operator: s.Operator, Cell: s.Cell, Team: s.Team, ControllerKey: s.ControllerKey, Epoch: int64(s.Epoch)}
}

// connection is one connection to the service, which carries one request.
type connection struct {
	conn    *tls.Conn
	channel string
	peer    string
}

func (c *Client) connect(ctx context.Context) (*connection, error) {
	conn, err := c.cfg.Connect(ctx)
	if err != nil {
		return nil, err
	}
	state := conn.ConnectionState()
	if state.Version != tls.VersionTLS13 || len(state.PeerCertificates) == 0 {
		_ = conn.Close()
		return nil, errors.New("the connection is not TLS 1.3 with a peer certificate")
	}
	material, err := state.ExportKeyingMaterial(admissionv1.ChannelLabel, nil, admissionv1.ChannelBytes)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	key := sha256.Sum256(state.PeerCertificates[0].RawSubjectPublicKeyInfo)
	return &connection{conn: conn, channel: hex.EncodeToString(material), peer: "sha256:" + base64.RawURLEncoding.EncodeToString(key[:])}, nil
}

// post sends req to path on k and decodes the service's 200 into reply.
// Anything else is no answer.
func (c *Client) post(ctx context.Context, k *connection, path string, req, reply any) error {
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if len(body) > admissionv1.MaxRequest {
		return fmt.Errorf("the request to %s is %d bytes, limit %d", path, len(body), admissionv1.MaxRequest)
	}
	// The request ends with ctx, whatever the connection is doing.
	defer context.AfterFunc(ctx, func() { _ = k.conn.Close() })()
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+c.cfg.Host+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Close = true
	if err = r.Write(k.conn); err != nil {
		return err
	}
	resp, err := http.ReadResponse(bufio.NewReader(k.conn), r)
	if err != nil {
		return err
	}
	defer resp.Body.Close() //nolint:errcheck // the reply is read or dropped below
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the service answered HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, admissionv1.MaxReply+1))
	switch {
	case err != nil:
		return err
	case len(raw) > admissionv1.MaxReply:
		return fmt.Errorf("the service's reply is over %d bytes", admissionv1.MaxReply)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err = dec.Decode(reply); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("more follows the service's reply")
	}
	return nil
}

// watch makes one watch request on a connection of its own and returns
// the committed cursor: a sample when after is empty, and otherwise the
// cursor once it left after or the service's wait ended.
func (c *Client) watch(ctx context.Context, after string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	k, err := c.connect(ctx)
	if err != nil {
		return "", err
	}
	defer k.conn.Close() //nolint:errcheck // the answer is in hand or lost
	nonce := make([]byte, 16)
	if _, err = io.ReadFull(c.cfg.Rand, nonce); err != nil {
		return "", fmt.Errorf("read nonce: %w", err)
	}
	req := admissionv1.WatchRequest{Scope: c.scope(), Operation: admissionv1.OperationWatch, Nonce: hex.EncodeToString(nonce), After: after}
	var reply admissionv1.WatchReply
	if err = c.post(ctx, k, admissionv1.WatchPath, req, &reply); err != nil {
		return "", err
	}
	if err = reply.Check(req, k.channel); err != nil {
		return "", err
	}
	if reply.Status == admissionv1.StatusRecoveryUnconfirmed {
		return "", ErrRecoveryUnconfirmed
	}
	return reply.Cursor, nil
}

func (c *Client) arm(cursor string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.armed = cursor
}

// Watch keeps a wait armed at the committed cursor until ctx ends. Each
// cursor it arms, the first included, is a change: a signal may have been
// missed before it. A wait that fails disarms and holds, and the next
// sample is taken after Retry.
func (c *Client) Watch(ctx context.Context) {
	for ctx.Err() == nil {
		cursor, err := c.watch(ctx, "")
		for err == nil {
			c.arm(cursor)
			c.cfg.Reports.Changed()
			next := cursor
			for err == nil && next == cursor {
				next, err = c.watch(ctx, cursor)
			}
			cursor = next
		}
		c.arm("")
		c.cfg.Reports.Hold()
		select {
		case <-ctx.Done():
		case <-time.After(c.cfg.Retry):
		}
	}
}

// Dial opens the connection one read is made on: Source.Dial.
func (c *Client) Dial(ctx context.Context) (Exchange, error) {
	k, err := c.connect(ctx)
	if err != nil {
		return nil, err
	}
	return &read{c: c, k: k}, nil
}

type read struct {
	c *Client
	k *connection
}

func (x *read) Channel() string { return x.k.channel }
func (x *read) Peer() string    { return x.k.peer }
func (x *read) Close() error    { return x.k.conn.Close() }

// Current reads the snapshot committed at the armed cursor. The snapshot
// and the documents beside it are verified and what they restrict is kept
// before anything of the answer is returned, also for a snapshot that
// holds no view. An answer that cannot be taken holds.
func (x *read) Current(ctx context.Context, q Query) (Answer, error) {
	c := x.c
	c.mu.Lock()
	cursor := c.armed
	c.read = ""
	c.mu.Unlock()
	if cursor == "" {
		return Answer{}, ErrNoCursor
	}
	req := admissionv1.CurrentRequest{Scope: c.scope(), Operation: admissionv1.OperationCurrent, Nonce: hex.EncodeToString(q.Nonce[:]), ExpectedCursor: cursor}
	var reply admissionv1.CurrentReply
	if err := c.post(ctx, x.k, admissionv1.CurrentPath, req, &reply); err != nil {
		return Answer{}, err
	}
	if err := reply.Check(req, x.k.channel); err != nil {
		c.cfg.Reports.Hold()
		return Answer{}, err
	}
	switch reply.Status {
	case admissionv1.StatusRecoveryUnconfirmed:
		return Answer{Query: q, Kind: RecoveryUnconfirmed}, nil
	case admissionv1.StatusChanged:
		c.cfg.Reports.Hold()
		return Answer{}, fmt.Errorf("%w: the committed cursor left the one read at", ErrChangePending)
	}
	s, err := c.cfg.Reports.Snapshot(SnapshotEvidence{
		KeyCertificate: reply.KeyCertificate, Floor: reply.Floor, TeamCertificate: reply.TeamCertificate, Snapshot: reply.Snapshot,
	})
	switch {
	case err != nil:
		c.cfg.Reports.Hold()
		return Answer{}, err
	case s.Status != reply.Status || s.Cursor != cursor:
		c.cfg.Reports.Hold()
		return Answer{}, fmt.Errorf("%w: the snapshot is %s at another cursor than the %s one asked for", ErrRequest, s.Status, reply.Status)
	case s.Status == admissionv1.StatusSuperseded:
		return Answer{Query: q, Kind: Superseded, MinRevision: uint64(s.MinRevision)}, nil
	}
	c.mu.Lock()
	c.read = cursor
	c.mu.Unlock()
	return Answer{
		Query: q, Kind: Current, Envelope: reply.Snapshot,
		Head: Head{Revision: uint64(s.Revision), Issuance: uint64(s.Issuance), Digest: sha256.Sum256([]byte(reply.Snapshot))},
	}, nil
}

// Open is Source.Open: the view of a snapshot's envelope, verified again
// under the identity key in force.
func (c *Client) Open(envelope string, now time.Time) (*View, error) {
	return c.cfg.Reports.View(envelope, now)
}

// Confirm is Source.Confirm: the cursor the answer's snapshot was read at
// is still the one armed, and a fresh sample says it is still committed.
func (c *Client) Confirm(ctx context.Context, _ Answer) error {
	c.mu.Lock()
	read, armed := c.read, c.armed
	c.mu.Unlock()
	if read == "" || read != armed {
		return fmt.Errorf("%w: the watch left the cursor the snapshot was read at", ErrChangePending)
	}
	now, err := c.watch(ctx, "")
	switch {
	case err != nil:
		return err
	case now != read:
		return fmt.Errorf("%w: the committed cursor left the one the snapshot was read at", ErrChangePending)
	}
	return nil
}
