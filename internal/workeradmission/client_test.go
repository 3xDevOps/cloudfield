package workeradmission

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	admissionv1 "github.com/cloudfield-ai/cloudfield/wire/admission/v1"
)

const (
	cursorC = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	cursorD = "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
)

// service stands in for the service that reads a controller's snapshot:
// it answers the two requests of wire/admission/v1 over TLS 1.3 with
// whatever was last committed. It signs nothing: its snapshots are the
// test's.
type service struct {
	t   *testing.T
	srv *httptest.Server
	pin string

	mu     sync.Mutex
	cursor string
	// status and docs answer a read at cursor.
	status string
	docs   SnapshotEvidence
	// unconfirmed answers every read with recovery-unconfirmed.
	unconfirmed bool
	reads       int
}

func newService(t *testing.T) *service {
	t.Helper()
	s := &service{t: t}
	mux := http.NewServeMux()
	mux.HandleFunc(admissionv1.WatchPath, s.watch)
	mux.HandleFunc(admissionv1.CurrentPath, s.current)
	s.srv = httptest.NewUnstartedServer(mux)
	s.srv.TLS = &tls.Config{MinVersion: tls.VersionTLS13}
	s.srv.StartTLS()
	t.Cleanup(s.srv.Close)
	key := sha256.Sum256(s.srv.Certificate().RawSubjectPublicKeyInfo)
	s.pin = "sha256:" + base64.RawURLEncoding.EncodeToString(key[:])
	return s
}

// commit makes cursor the committed one, read as docs with status.
func (s *service) commit(cursor, status string, docs SnapshotEvidence) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cursor, s.status, s.docs = cursor, status, docs
}

func (s *service) connect(ctx context.Context) (*tls.Conn, error) {
	// The stand-in's certificate is its own: the Reader checks the key it
	// proved against the pin.
	d := tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13}} //nolint:gosec // see above
	conn, err := d.DialContext(ctx, "tcp", strings.TrimPrefix(s.srv.URL, "https://"))
	if err != nil {
		return nil, err
	}
	return conn.(*tls.Conn), nil
}

func (s *service) channel(r *http.Request) string {
	material, err := r.TLS.ExportKeyingMaterial(admissionv1.ChannelLabel, nil, admissionv1.ChannelBytes)
	if err != nil {
		s.t.Error(err)
	}
	return hex.EncodeToString(material)
}

func (s *service) watch(w http.ResponseWriter, r *http.Request) {
	var req admissionv1.WatchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	reply := admissionv1.WatchReply{Request: req, Channel: s.channel(r), Status: admissionv1.StatusSample}
	for deadline := time.Now().Add(50 * time.Millisecond); ; time.Sleep(time.Millisecond) {
		s.mu.Lock()
		reply.Cursor = s.cursor
		s.mu.Unlock()
		if req.After == "" {
			break
		}
		if reply.Status = admissionv1.StatusChanged; reply.Cursor == req.After {
			reply.Status = admissionv1.StatusUnchanged
			if time.Now().Before(deadline) {
				continue
			}
		}
		break
	}
	_ = json.NewEncoder(w).Encode(reply)
}

func (s *service) current(w http.ResponseWriter, r *http.Request) {
	var req admissionv1.CurrentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	reply := admissionv1.CurrentReply{Request: req, Channel: s.channel(r), Status: admissionv1.StatusChanged}
	s.mu.Lock()
	s.reads++
	switch {
	case s.unconfirmed:
		reply.Status = admissionv1.StatusRecoveryUnconfirmed
	case req.ExpectedCursor == s.cursor:
		reply.Status = s.status
		reply.KeyCertificate, reply.Floor, reply.TeamCertificate, reply.Snapshot = s.docs.KeyCertificate, s.docs.Floor, s.docs.TeamCertificate, s.docs.Snapshot
	}
	s.mu.Unlock()
	_ = json.NewEncoder(w).Encode(reply)
}

// reading is a Control of c's controller that reads the service with a
// Client, on the tests' fixed clock.
func (c *cell) reading(ctx context.Context, s *service) *Control[*conn] {
	c.t.Helper()
	ctl, err := NewControl[*conn](ControlConfig{
		Anchor: public(c.root), Scope: c.scope, HostKey: public(c.host), Reader: s.pin, Dir: c.t.TempDir(),
		Source: func(r Reports) (Source, error) {
			return NewClient(ClientConfig{
				Scope: c.scope, Connect: s.connect, Host: strings.TrimPrefix(s.srv.URL, "https://"), Reports: r,
				Rand: rand.Reader, Timeout: 10 * time.Second, Retry: 5 * time.Millisecond,
			})
		},
		Failed: func(error) {}, Every: 5 * time.Millisecond, Timeout: 10 * time.Second, Rand: rand.Reader, Now: func() time.Time { return t0 },
	})
	if err != nil {
		c.t.Fatal(err)
	}
	go ctl.Run(ctx)
	return ctl
}

// opens waits until a connection of worker is admitted, or refused with
// want, and fails when neither happens.
func opens(t *testing.T, ctl *Control[*conn], p Presented, shuts *atomic.Int32, want error) {
	t.Helper()
	var err error
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if _, err = ctl.Open(p, &conn{}, func() { shuts.Add(1) }); errors.Is(err, want) {
			return
		}
	}
	t.Fatalf("Open = %v, want %v", err, want)
}

// committed is a current snapshot numbered seq read at cursor, which
// assigns w1 and w9 and denies the named workers.
func (c *cell) committed(seq int64, cursor string, denied ...string) SnapshotEvidence {
	return c.snapped(testKey(1), seq, func(s *admissionv1.Snapshot) { s.Cursor = cursor }, denied...)
}

// A controller admits a worker only on a snapshot it read at the cursor
// its watch is armed at and confirmed there, takes each committed change
// with a fresh read, and holds while the service cannot be read whole.
func TestAClientReadsAtTheWatchedCursorAndFollowsChanges(t *testing.T) {
	c := newCell(t)
	s := newService(t)
	s.commit(cursorA, admissionv1.StatusCurrent, c.committed(1, cursorA))
	ctl := c.reading(t.Context(), s)
	k := &trusted{c: c}
	w1, w9 := k.presents(testKey(1), "w1", 11), k.presents(testKey(1), "w9", 19)
	var first, later atomic.Int32
	opens(t, ctl, w9, &first, nil)
	opens(t, ctl, w1, &later, nil)

	// A committed change that denies w9 ends its link and is read whole
	// before anything new is admitted.
	s.commit(cursorB, admissionv1.StatusCurrent, c.committed(2, cursorB, "w9"))
	opens(t, ctl, w9, &later, ErrDenied)
	opens(t, ctl, w1, &later, nil)
	if first.Load() != 1 {
		t.Fatalf("the denied worker's link was shut %d times", first.Load())
	}

	// A snapshot that was read at another cursor than the committed one
	// is not this read's answer: nothing new is admitted on it.
	s.commit(cursorC, admissionv1.StatusCurrent, c.committed(3, cursorB, "w9"))
	opens(t, ctl, w1, &later, ErrChangePending)
	s.mu.Lock()
	reads := s.reads
	s.mu.Unlock()
	for deadline := time.Now().Add(200 * time.Millisecond); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if _, err := ctl.Open(w1, &conn{}, func() {}); err == nil {
			t.Fatal("a link was admitted on a snapshot of another cursor")
		}
	}
	s.mu.Lock()
	if s.reads == reads {
		t.Error("the snapshot of another cursor was not read again")
	}
	s.mu.Unlock()

	// The service cannot confirm what is committed: closed until a read
	// is confirmed. Once it can, and commits a whole snapshot, links open
	// again.
	s.mu.Lock()
	s.unconfirmed = true
	s.mu.Unlock()
	opens(t, ctl, w1, &later, ErrRecoveryUnconfirmed)
	s.mu.Lock()
	s.unconfirmed = false
	s.mu.Unlock()
	s.commit(cursorD, admissionv1.StatusCurrent, c.committed(4, cursorD, "w9"))
	opens(t, ctl, w1, &later, nil)
	opens(t, ctl, w9, &later, ErrDenied)

	// A superseded snapshot restricts and holds until a view at its
	// minimum is read.
	s.commit(cursorA, admissionv1.StatusSuperseded, c.snapped(testKey(1), 5, func(n *admissionv1.Snapshot) {
		superseded(n)
		n.Cursor = cursorA
	}, "w9"))
	opens(t, ctl, w1, &later, ErrSuperseded)
	s.commit(cursorB, admissionv1.StatusCurrent, c.snapped(testKey(1), 6, func(n *admissionv1.Snapshot) {
		n.Cursor, n.Revision = cursorB, 8
	}, "w9"))
	opens(t, ctl, w1, &later, nil)

	// The service is gone: the watch is lost and nothing new is admitted.
	s.srv.Close()
	opens(t, ctl, w1, &later, ErrChangePending)
}

func TestNewClientRefusesWhatLacksAPart(t *testing.T) {
	s := newService(t)
	whole := ClientConfig{
		Connect: s.connect, Host: "reader.example", Rand: rand.Reader, Timeout: time.Second, Retry: time.Second,
		Reports: Reports{
			Snapshot: func(SnapshotEvidence) (admissionv1.Snapshot, error) { return admissionv1.Snapshot{}, nil },
			View:     func(string, time.Time) (*View, error) { return nil, nil },
			Changed:  func() {}, Hold: func() {},
		},
	}
	if _, err := NewClient(whole); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*ClientConfig){
		"no connection": func(c *ClientConfig) { c.Connect = nil },
		"no host":       func(c *ClientConfig) { c.Host = "" },
		"no randomness": func(c *ClientConfig) { c.Rand = nil },
		"no timeout":    func(c *ClientConfig) { c.Timeout = 0 },
		"no retry":      func(c *ClientConfig) { c.Retry = 0 },
		"no verifier":   func(c *ClientConfig) { c.Reports.Snapshot = nil },
		"no view":       func(c *ClientConfig) { c.Reports.View = nil },
		"no change":     func(c *ClientConfig) { c.Reports.Changed = nil },
		"no hold":       func(c *ClientConfig) { c.Reports.Hold = nil },
	} {
		cfg := whole
		edit(&cfg)
		if _, err := NewClient(cfg); err == nil {
			t.Errorf("NewClient with %s made a client", name)
		}
	}
}

// A read needs a watched cursor, and is confirmed only while that cursor
// is still the one armed and a fresh sample still returns it.
func TestConfirmNeedsTheCursorStillWatchedAndCommitted(t *testing.T) {
	c := newCell(t)
	s := newService(t)
	tr := c.trust(&trustStore{})
	client, err := NewClient(ClientConfig{
		Scope: c.scope, Connect: s.connect, Host: "reader.example", Rand: rand.Reader, Timeout: 10 * time.Second, Retry: time.Second,
		Reports: Reports{
			Snapshot: func(e SnapshotEvidence) (admissionv1.Snapshot, error) {
				taken, _, applyErr := tr.ApplySnapshot(e, t0)
				return taken, applyErr
			},
			View: tr.View, Changed: func() {}, Hold: func() {},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	read := func() (Answer, error) {
		x, dialErr := client.Dial(ctx)
		if dialErr != nil {
			t.Fatal(dialErr)
		}
		defer func() { _ = x.Close() }()
		return x.Current(ctx, Query{Scope: c.scope, Channel: x.Channel(), Nonce: [16]byte{1}})
	}
	s.commit(cursorA, admissionv1.StatusCurrent, c.committed(1, cursorA))
	_, err = read()
	wantErr(t, err, ErrNoCursor)

	client.arm(cursorA)
	a, err := read()
	if err != nil || a.Kind != Current || a.Head.Revision != 7 {
		t.Fatalf("a read at the watched cursor = %+v, %v", a, err)
	}
	if err = client.Confirm(ctx, a); err != nil {
		t.Fatal(err)
	}

	// The committed cursor moves after the read, before the watch says so.
	if a, err = read(); err != nil {
		t.Fatal(err)
	}
	s.commit(cursorB, admissionv1.StatusCurrent, c.committed(2, cursorB))
	wantErr(t, client.Confirm(ctx, a), ErrChangePending)

	// The watch moves on after the read.
	client.arm(cursorB)
	if a, err = read(); err != nil {
		t.Fatal(err)
	}
	client.arm(cursorC)
	wantErr(t, client.Confirm(ctx, a), ErrChangePending)

	// A read answered as changed is no answer.
	_, err = read()
	wantErr(t, err, ErrChangePending)
}
