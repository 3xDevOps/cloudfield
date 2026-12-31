package workerplacement

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// Request asks the selection service for a worker for one create. Its
// fields are those of the create statement the controller will sign, less
// the three the service fills in: the worker, what the statement is under
// and that document's seq. A controller sends the same Request at every
// attempt of a create.
type Request struct {
	Version    int               `json:"v"`
	Cell       string            `json:"cell"`
	Team       string            `json:"team"`
	Controller string            `json:"controller"`
	Epoch      int64             `json:"epoch"`
	Session    string            `json:"session"`
	Generation int64             `json:"generation"`
	Kind       string            `json:"kind"`
	Class      string            `json:"class"`
	Shape      placementv1.Shape `json:"shape"`
	CreateID   string            `json:"create_id"`
	IssuedAt   signed.Time       `json:"issued_at"`
	CreateBy   signed.Time       `json:"create_by"`
	EndBy      signed.Time       `json:"end_by"`
}

// Reply is a selection: the unsigned statement of Request with the worker
// and the team's serve order on it filled in, and the reference of that
// order as it was signed. It reserves room and admits nothing: the worker
// admits the create, under the statement the controller signs.
type Reply struct {
	Statement placementv1.Statement `json:"statement"`
	OrderRef  string                `json:"order_ref"`
}

// Selector reserves a worker for a create. The same Request reserves once
// however often it is sent, and is answered the same while the reservation
// can still be used.
type Selector interface {
	Select(ctx context.Context, r Request) (Reply, error)
}

var (
	// ErrMalformed is a Request the service could not read.
	ErrMalformed = errors.New("worker placement: the selection service could not read the request")
	// ErrDenied is a Request for another controller than the one the
	// service knows the connection by.
	ErrDenied = errors.New("worker placement: the selection service does not take this request from this controller")
	// ErrConflict is a create whose time to start has passed, or whose
	// create ID, or session and generation, the service holds for another
	// create.
	ErrConflict = errors.New("worker placement: the create has expired or conflicts with one the selection service holds")
	// ErrUnavailable is a service with no worker to give now, or none it
	// can stand behind.
	ErrUnavailable = errors.New("worker placement: the selection service has no worker it can give now")
	// ErrUnanswered is a Request with no answer this side can read. The
	// service may have reserved a worker for it: the same Request asks.
	ErrUnanswered = errors.New("worker placement: the selection service did not answer")
)

// maxReply is the longest answer read: a statement's fields are each far
// shorter than a signed envelope may be.
const maxReply = signed.MaxBytes

// Service is a selection service reached over HTTP.
type Service struct {
	client *http.Client
	base   string
	url    string
	// hold and finalize are empty for a service that takes no holds.
	hold, finalize string
}

// At returns the selection service at e, which takes selections at path.
// Every request goes on a connection of its own to the pinned key and
// shows certificate, by which the service knows the controller that asks.
// No redirect is followed.
func At(e fleetlink.Endpoint, certificate tls.Certificate, path string) (Service, error) {
	return at(e, certificate, path, nil)
}

func at(e fleetlink.Endpoint, certificate tls.Certificate, path string, get func(*tls.CertificateRequestInfo) (*tls.Certificate, error)) (Service, error) {
	var client *http.Client
	var err error
	if get != nil {
		client, err = e.ClientWithCertificate(get)
	} else {
		client, err = e.ClientAs(certificate)
	}
	if err != nil {
		return Service{}, err
	}
	if err = servicePath(path); err != nil {
		return Service{}, err
	}
	base := strings.TrimRight(e.URL, "/")
	return Service{client: client, base: base, url: base + path}, nil
}

func servicePath(path string) error {
	if u, err := url.Parse(path); err != nil || !strings.HasPrefix(path, "/") || u.Path != path {
		return fmt.Errorf("the selection service's path %q: want /a/path, with nothing after it", path)
	}
	return nil
}

func (s Service) Select(ctx context.Context, r Request) (Reply, error) {
	var reply Reply
	if err := s.post(ctx, s.url, r, &reply); err != nil {
		return Reply{}, err
	}
	return reply, nil
}

// post sends in to the path at to and reads the service's answer into out.
// A nil out requires the exact two-byte answer {}.
func (s Service) post(ctx context.Context, to string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("worker placement: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, to, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("worker placement: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnanswered, err)
	}
	if out == nil && resp.StatusCode == http.StatusOK {
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 3))
		if err = errors.Join(readErr, resp.Body.Close()); err != nil {
			return fmt.Errorf("%w: %w", ErrUnanswered, err)
		}
		if string(raw) != "{}" {
			return fmt.Errorf("%w: expected exactly {}", ErrUnanswered)
		}
		return nil
	}
	defer resp.Body.Close() //nolint:errcheck // the reply is read or dropped below
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusBadRequest:
		return ErrMalformed
	case http.StatusForbidden:
		return ErrDenied
	case http.StatusConflict:
		return ErrConflict
	case http.StatusServiceUnavailable:
		return ErrUnavailable
	default:
		return fmt.Errorf("%w: HTTP %d", ErrUnanswered, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnanswered, err)
	}
	if len(raw) > maxReply {
		return fmt.Errorf("%w: its answer is over %d bytes", ErrUnanswered, maxReply)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err = dec.Decode(out); err != nil {
		return fmt.Errorf("%w: %w", ErrUnanswered, err)
	}
	if dec.More() {
		return fmt.Errorf("%w: more follows its answer", ErrUnanswered)
	}
	return nil
}

// statement is the create statement of r on worker under the serve order
// numbered seq, unsigned.
func (r Request) statement(worker string, seq int64) placementv1.Statement {
	return placementv1.Statement{
		Version: r.Version, Cell: r.Cell, Worker: worker, Team: r.Team, Controller: r.Controller, Epoch: r.Epoch,
		Under: placementv1.UnderOrder, Seq: seq, Session: r.Session, Kind: r.Kind, Class: r.Class,
		Generation: r.Generation, Shape: r.Shape, EndBy: r.EndBy, CreateID: r.CreateID, IssuedAt: r.IssuedAt, CreateBy: r.CreateBy,
	}
}

// Statement is the create statement of r's selection, unsigned, and false
// before a worker was selected and before its window to start was opened.
func (r Reservation) Statement() (placementv1.Statement, bool) {
	if !r.selected() || r.Request.IssuedAt.IsZero() {
		return placementv1.Statement{}, false
	}
	return r.Request.statement(r.Worker, r.Seq), true
}

// selected returns the statement to sign for reply when reply is a
// selection for r and nothing else: every field r gave comes back as it
// was given, and the service filled in a worker, a serve order and that
// order's reference.
func (r Request) selected(reply Reply) (placementv1.Statement, error) {
	s := reply.Statement
	want := r.statement(s.Worker, s.Seq)
	got, err := json.Marshal(s)
	if err != nil {
		return placementv1.Statement{}, fmt.Errorf("%w: %w", ErrReply, err)
	}
	asked, err := json.Marshal(want)
	if err != nil {
		return placementv1.Statement{}, fmt.Errorf("%w: %w", ErrReply, err)
	}
	switch {
	case !bytes.Equal(got, asked):
		return placementv1.Statement{}, fmt.Errorf("%w: its statement is not the one asked for, under a serve order", ErrReply)
	case s.Worker == "" || s.Seq < 1:
		return placementv1.Statement{}, fmt.Errorf("%w: it names no worker or no serve order", ErrReply)
	case !isReference(reply.OrderRef):
		return placementv1.Statement{}, fmt.Errorf("%w: its order reference is not a SHA-256 in lower-case hex", ErrReply)
	}
	return want, nil
}

func isReference(ref string) bool {
	if len(ref) != 64 {
		return false
	}
	for _, c := range ref {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
