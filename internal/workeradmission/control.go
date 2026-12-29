package workeradmission

import (
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"path/filepath"
	"time"

	admissionv1 "github.com/cloudfield-ai/cloudfield/wire/admission/v1"
)

// Source is the current-state reader as a controller reaches it: a new
// authenticated connection for each read, the view of a signed envelope
// once its signature, chain, purpose and key floor hold, and whether an
// answer agrees with whatever else was read with it. They are
// RefresherConfig's Dial, Open and Confirm. Watch runs until ctx ends and
// reports each committed change it is signalled. Client is the Source of
// the service that reads a controller's snapshot.
type Source interface {
	Dial(ctx context.Context) (Exchange, error)
	Open(envelope string, now time.Time) (*View, error)
	Confirm(ctx context.Context, a Answer) error
	Watch(ctx context.Context)
}

// Reports is what a Source tells the Control it reads for, and what the
// Control verifies for it.
type Reports struct {
	// Evidence takes one set of evidence, exactly as it arrived, before
	// the answer it came with is returned from Exchange.Current. What
	// restricts is in force when it returns, whatever its error.
	Evidence func(Evidence) error
	// Snapshot takes a controller snapshot with the documents beside it,
	// as Evidence takes a set, and returns the snapshot once all four
	// verified: Trust.ApplySnapshot.
	Snapshot func(SnapshotEvidence) (admissionv1.Snapshot, error)
	// View is Trust.View: Source.Open for a snapshot's envelope.
	View func(envelope string, now time.Time) (*View, error)
	// Changed takes the signal of a committed change, and each reconnect
	// to whatever signals them: Refresher.Invalidate.
	Changed func()
	// Hold closes new links and creates as Changed does, until a later
	// read installs, and asks for no read now: for an answer that could
	// not be taken.
	Hold func()
}

type ControlConfig struct {
	// Anchor, Scope and HostKey are TrustConfig's.
	Anchor  ed25519.PublicKey
	Scope   Scope
	HostKey ed25519.PublicKey
	// Reader is the pinned identity of the current-state reader.
	Reader string
	// Dir is where the verified evidence and the admission state are
	// kept across restarts. Only the controller's user reads it.
	Dir string
	// Source makes the reader's client. It may call what it is given from
	// the moment it is asked.
	Source func(Reports) (Source, error)
	// Failed, Every and Timeout are RefresherConfig's; an answer is also
	// refused once Timeout has passed since its request.
	Failed  func(error)
	Every   time.Duration
	Timeout time.Duration
	Rand    io.Reader
	Now     func() time.Time
}

// Control is one controller's admission of its workers' links: the
// evidence it verified, the view it reads, and the links admitted under
// both. A transport opens and closes links on it and shows each worker
// TeamCertificate. It starts closed, and admits nothing before Run read a
// current view that its Source confirmed.
type Control[C any] struct {
	*Links[C]
	trust     *Trust
	source    Source
	refresher *Refresher
	now       func() time.Time
}

func NewControl[C any](cfg ControlConfig) (*Control[C], error) {
	if cfg.Source == nil || cfg.Dir == "" {
		return nil, errors.New("workeradmission: a control needs the current-state reader's client and a directory for its state")
	}
	trust, err := NewTrust(TrustConfig{
		Anchor: cfg.Anchor, Scope: cfg.Scope, HostKey: cfg.HostKey, Store: TrustFile{Path: filepath.Join(cfg.Dir, "trust.json")},
	})
	if err != nil {
		return nil, err
	}
	reader, err := New(Config{
		Scope: cfg.Scope, Reader: cfg.Reader, Store: FileStore{Path: filepath.Join(cfg.Dir, "admission.json")},
		Rand: cfg.Rand, RequestTimeout: cfg.Timeout, Now: cfg.Now, Denied: trust.Denied,
	})
	if err != nil {
		return nil, err
	}
	c := &Control[C]{trust: trust, now: cfg.Now}
	if c.Links, err = NewLinks[C](LinksConfig{
		Reader: reader, Identity: trust.Identity, Controller: trust.Controller, Now: cfg.Now,
		Held: func() bool { return c.refresher.Held() },
	}); err != nil {
		return nil, err
	}
	if c.refresher, err = NewRefresher(RefresherConfig{
		Reader: reader, Scope: cfg.Scope,
		Dial:    func(ctx context.Context) (Exchange, error) { return c.source.Dial(ctx) },
		Open:    func(envelope string, now time.Time) (*View, error) { return c.source.Open(envelope, now) },
		Confirm: func(ctx context.Context, a Answer) error { return c.source.Confirm(ctx, a) },
		Review:  c.Review, Failed: cfg.Failed, Now: cfg.Now, Every: cfg.Every, Timeout: cfg.Timeout,
	}); err != nil {
		return nil, err
	}
	if c.source, err = cfg.Source(Reports{
		Evidence: c.evidence, Snapshot: c.snapshot, View: trust.View, Changed: c.refresher.Invalidate, Hold: c.refresher.hold,
	}); err != nil {
		return nil, err
	}
	if c.source == nil {
		return nil, errors.New("workeradmission: the current-state reader's client was not made")
	}
	return c, nil
}

// evidence is Reports.Evidence: a floor or deny list that changed is
// reviewed against every link before it returns.
func (c *Control[C]) evidence(e Evidence) error {
	restricted, err := c.trust.Apply(e, c.now())
	if restricted {
		c.Review()
	}
	return err
}

// snapshot is Reports.Snapshot: a floor or a restriction that changed is
// reviewed against every link before it returns.
func (c *Control[C]) snapshot(e SnapshotEvidence) (admissionv1.Snapshot, error) {
	s, restricted, err := c.trust.ApplySnapshot(e, c.now())
	if restricted {
		c.Review()
	}
	return s, err
}

// TeamCertificate is Trust.TeamCertificate.
func (c *Control[C]) TeamCertificate(now time.Time) (string, error) {
	return c.trust.TeamCertificate(now)
}

// Run keeps the view current until ctx ends: the Source's Watch, and
// Refresher.Run.
func (c *Control[C]) Run(ctx context.Context) {
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		c.source.Watch(ctx)
	}()
	c.refresher.Run(ctx)
	<-watched
}
