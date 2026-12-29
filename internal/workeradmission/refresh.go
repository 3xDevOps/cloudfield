package workeradmission

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// ErrNoCurrentView ends a read whose answer the Reader took and that
// brought no current view: a lowest revision alone, or no facts.
var ErrNoCurrentView = errors.New("the reader holds no current view for this controller")

// Query is one request for the current head of Scope. Channel and Nonce are
// those of the Reader's Begin.
type Query struct {
	Scope   Scope
	Channel string
	Nonce   [16]byte
}

// Answer is what the current-state reader said to one Query. Query is the
// request as the reader echoed it. Head and Envelope come with Current,
// where Envelope is the exact signed view; MinRevision with Superseded.
type Answer struct {
	Query       Query
	Kind        Kind
	Head        Head
	Envelope    string
	MinRevision uint64
}

// Exchange is one connection to the current-state reader, authenticated
// end to end before it is returned. Channel is a value of this connection
// alone, and Peer the identity the connection proved.
type Exchange interface {
	Channel() string
	Peer() string
	Current(ctx context.Context, q Query) (Answer, error)
	Close() error
}

type RefresherConfig struct {
	Reader *Reader
	Scope  Scope
	// Dial makes a new connection for each read.
	Dial func(ctx context.Context) (Exchange, error)
	// Open returns the view in a signed envelope once its signature, chain,
	// purpose and key floor hold at now. It sets no Digest.
	Open func(envelope string, now time.Time) (*View, error)
	// Confirm is asked once a Current answer arrived and before the Reader
	// is offered it. It returns nil only when the answer agrees with
	// whatever else was read with it and nothing has signalled a change
	// since the read began. Its error holds as Invalidate does, with the
	// next read left to the next Every or a signalled change, and the
	// answer is not handed on. An answer that only restricts is handed on
	// without it.
	Confirm func(ctx context.Context, a Answer) error
	// Review runs after every answer the Reader took, whatever it made of
	// it: Links.Review.
	Review func()
	// Failed is told each read of Run that did not end with a current view
	// installed.
	Failed func(error)
	Now    func() time.Time
	// Every is how often Run asks whether a read is due, and Timeout how
	// long one read may take from its dial to its answer.
	Every   time.Duration
	Timeout time.Duration
}

// Refresher keeps the Reader's view current. A Control runs one.
type Refresher struct {
	cfg    RefresherConfig
	change chan struct{}
	// mu is held for a whole read, so the review of one answer is done
	// before the Reader takes the next.
	mu sync.Mutex

	// gate guards generation and held, and is never held across a call.
	// generation counts the changes signalled. held is set by each and
	// cleared only by a read that began after the last and installed.
	gate       sync.Mutex
	generation uint64
	held       bool
}

func NewRefresher(cfg RefresherConfig) (*Refresher, error) {
	if cfg.Reader == nil || cfg.Dial == nil || cfg.Open == nil || cfg.Confirm == nil || cfg.Review == nil || cfg.Failed == nil || cfg.Now == nil || cfg.Every <= 0 || cfg.Timeout <= 0 {
		return nil, errors.New("workeradmission: incomplete refresher config")
	}
	return &Refresher{cfg: cfg, change: make(chan struct{}, 1)}, nil
}

// Changed asks Run for a read now: something said the view may have
// changed.
func (f *Refresher) Changed() {
	select {
	case f.change <- struct{}{}:
	default:
	}
}

// Invalidate takes the signal of a committed change. It grants nothing and
// says nothing of what changed. From its return no new link opens and no
// create goes out until a read begun after it installed a current view,
// whatever a read that is outstanding now brings back and however long its
// answer or its save takes. It asks Run for that read. A reconnect to
// whatever signals changes is one: a signal may have been missed.
func (f *Refresher) Invalidate() {
	f.hold()
	f.Changed()
}

// hold closes new links and creates as Invalidate does and asks for no
// read: Run makes the next when one is due.
func (f *Refresher) hold() {
	f.gate.Lock()
	f.generation++
	f.held = true
	f.gate.Unlock()
}

// Held reports a change signalled since the last read that could answer
// it: LinksConfig.Held.
func (f *Refresher) Held() bool {
	f.gate.Lock()
	defer f.gate.Unlock()
	return f.held
}

func (f *Refresher) signalled() uint64 {
	f.gate.Lock()
	defer f.gate.Unlock()
	return f.generation
}

// release lifts the hold when no change was signalled since generation.
func (f *Refresher) release(generation uint64) bool {
	f.gate.Lock()
	defer f.gate.Unlock()
	if f.generation != generation {
		return false
	}
	f.held = false
	return true
}

// Run reads when Changed was called and whenever the Reader says a read is
// due, until ctx ends. A read that installed no current view leaves one
// due, so it is made again at the next Every.
func (f *Refresher) Run(ctx context.Context) {
	tick := time.NewTicker(f.cfg.Every)
	defer tick.Stop()
	for {
		if err := f.Refresh(ctx); err != nil && ctx.Err() == nil {
			f.cfg.Failed(err)
		}
		for due := false; !due; {
			select {
			case <-ctx.Done():
				return
			case <-f.change:
				due = true
			case <-tick.C:
				due = f.cfg.Reader.RefreshDue() || f.Held()
			}
		}
	}
}

// Refresh makes one read on a new connection and hands its answer to the
// Reader. It returns nil only when a current view is installed and no
// change was signalled since the read began. A connection that is lost
// before its answer changes nothing, and an answer that a signalled change
// overtook is not handed on.
func (f *Refresher) Refresh(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, f.cfg.Timeout)
	defer cancel()
	generation := f.signalled()
	ex, err := f.cfg.Dial(ctx)
	if err != nil {
		return fmt.Errorf("reach the current-state reader: %w", err)
	}
	defer func() { _ = ex.Close() }()
	channel := ex.Channel()
	req, err := f.cfg.Reader.Begin(channel)
	if err != nil {
		return err
	}
	q := Query{Scope: f.cfg.Scope, Channel: channel, Nonce: req.Nonce}
	ans, err := ex.Current(ctx, q)
	switch {
	case err != nil:
		f.cfg.Reader.Abandon(channel)
		return fmt.Errorf("read the current view: %w", err)
	case ans.Query != q:
		f.cfg.Reader.Abandon(channel)
		return fmt.Errorf("%w: the answer echoes another request", ErrRequest)
	}
	if ans.Kind == Current {
		if err = f.cfg.Confirm(ctx, ans); err != nil {
			f.cfg.Reader.Abandon(channel)
			f.hold()
			return fmt.Errorf("%w: %w", ErrChangePending, err)
		}
	}
	if f.signalled() != generation {
		f.cfg.Reader.Abandon(channel)
		return fmt.Errorf("%w: the answer was read before it", ErrChangePending)
	}
	resp := Response{Channel: channel, Peer: ex.Peer(), Nonce: q.Nonce, Scope: q.Scope, Kind: ans.Kind, MinRevision: ans.MinRevision}
	var openErr error
	if ans.Kind == Current {
		resp.Head = ans.Head
		resp.View, openErr = f.view(ans)
	}
	err = f.cfg.Reader.Apply(resp)
	f.cfg.Review()
	switch {
	case errors.Is(err, ErrNoPayload) && openErr != nil:
		return fmt.Errorf("%w: %w", err, openErr)
	case err != nil:
		return err
	case ans.Kind != Current:
		return fmt.Errorf("%w (answer kind %d)", ErrNoCurrentView, ans.Kind)
	case !f.release(generation):
		return fmt.Errorf("%w: the view was installed and stays held", ErrChangePending)
	}
	return nil
}

// view opens the envelope of a Current answer. The digest is taken from the
// bytes that arrived, so the Reader refuses a view that is not the head the
// answer bound.
func (f *Refresher) view(ans Answer) (*View, error) {
	if n := len(ans.Envelope); n == 0 || n > signed.MaxBytes {
		return nil, fmt.Errorf("the signed view is %d bytes, and one is 1 to %d", n, signed.MaxBytes)
	}
	v, err := f.cfg.Open(ans.Envelope, f.cfg.Now())
	if err != nil {
		return nil, fmt.Errorf("open the signed view: %w", err)
	}
	v.Head.Digest = sha256.Sum256([]byte(ans.Envelope))
	return v, nil
}
