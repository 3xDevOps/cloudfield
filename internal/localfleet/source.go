package localfleet

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
	fleetv1 "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
)

// source is a controller's reader of the snapshot this process issues. It
// gives the controller the signed documents and nothing else: the
// controller verifies them as it does those of any other service.
type source struct {
	issuer  *Issuer
	reports workeradmission.Reports

	mu sync.Mutex
	// read is the cursor of the snapshot the last read answered with.
	read string
}

// Source is server.WorkerSessions.Source.
func (i *Issuer) Source(r workeradmission.Reports) (workeradmission.Source, error) {
	if r.Snapshot == nil || r.View == nil || r.Changed == nil {
		return nil, errors.New("localfleet: incomplete reports")
	}
	s := &source{issuer: i, reports: r}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.sources = append(i.sources, s)
	return s, nil
}

func (s *state) evidence() workeradmission.SnapshotEvidence {
	return workeradmission.SnapshotEvidence{
		KeyCertificate: s.KeyCertificates[fleetv1.PurposeIdentity].Envelope, Floor: s.Floors[fleetv1.PurposeIdentity],
		TeamCertificate: s.TeamCertificate.Envelope, Snapshot: s.Snapshot.Envelope,
	}
}

func (s *source) cursor() string {
	s.issuer.mu.Lock()
	defer s.issuer.mu.Unlock()
	return s.issuer.st.Snapshot.Cursor
}

func (s *source) Dial(context.Context) (workeradmission.Exchange, error) {
	channel, err := randomHex()
	if err != nil {
		return nil, err
	}
	return &exchange{source: s, channel: channel}, nil
}

func (s *source) Open(envelope string, now time.Time) (*workeradmission.View, error) {
	return s.reports.View(envelope, now)
}

func (s *source) Confirm(context.Context, workeradmission.Answer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.read == "" || s.read != s.cursor() {
		return fmt.Errorf("%w: the snapshot read is not the one issued last", workeradmission.ErrChangePending)
	}
	return nil
}

// Watch only waits: commit signals each change itself.
func (s *source) Watch(ctx context.Context) { <-ctx.Done() }

type exchange struct {
	source  *source
	channel string
}

func (x *exchange) Channel() string { return x.channel }
func (x *exchange) Peer() string    { return Reader }
func (x *exchange) Close() error    { return nil }

func (x *exchange) Current(ctx context.Context, q workeradmission.Query) (workeradmission.Answer, error) {
	i := x.source.issuer
	select {
	case <-i.settled:
	case <-ctx.Done():
		return workeradmission.Answer{}, fmt.Errorf("this server has not read yet which of its machines are still joined: %w", ctx.Err())
	}
	i.mu.Lock()
	evidence, issued := i.st.evidence(), i.st.Snapshot
	i.mu.Unlock()
	if _, err := x.source.reports.Snapshot(evidence); err != nil {
		return workeradmission.Answer{}, err
	}
	x.source.mu.Lock()
	x.source.read = issued.Cursor
	x.source.mu.Unlock()
	return workeradmission.Answer{
		Query: q, Kind: workeradmission.Current, Envelope: issued.Envelope,
		Head: workeradmission.Head{Revision: uint64(issued.Revision), Issuance: uint64(issued.Seq), Digest: sha256.Sum256([]byte(issued.Envelope))},
	}, nil
}
