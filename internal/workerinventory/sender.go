// Package workerinventory sends what a worker holds to the fleet service
// that enrolled it, as wire/docs/worker-inventory.md describes: a
// challenge, one capture of the worker's journal under it, the snapshot in
// signed parts, and the service's settlement read against the header the
// journal stored. It opens no connection and nothing calls it: the caller
// gives it the exchange, on a connection it has pinned and authenticated.
package workerinventory

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	inventoryv1 "github.com/cloudfield-ai/cloudfield/wire/inventory/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// Exchange carries one message to the fleet service and returns its
// answer. An error is an answer that never came or a refusal: either way
// the sender takes nothing to be staged or settled.
type Exchange interface {
	Request(ctx context.Context, body inventoryv1.RequestBody) (inventoryv1.Reply, error)
	// Part posts one part. Only the answer to the last part of an upload
	// is read.
	Part(ctx context.Context, body inventoryv1.PartBody) (inventoryv1.Settlement, error)
}

// Enrolment is the worker's enrolment as the caller verified it, and the
// key of its machine certificate.
type Enrolment struct {
	inventoryv1.Enrolment
	Key ed25519.PrivateKey
	// NotAfter is when the machine certificate ends. Nothing is signed
	// after it.
	NotAfter time.Time
}

var (
	// ErrExpired is an enrolment whose certificate has ended.
	ErrExpired = errors.New("worker inventory: the machine certificate has ended")
	// ErrTooLarge is a snapshot that exceeds the largest upload with no
	// event left to send ahead. It is not cut short.
	ErrTooLarge = errors.New("worker inventory: what this machine holds does not fit in one snapshot")
	// ErrUnsettled is a Publish that ran out of attempts. No event was
	// forgotten for it, and what was staged stays staged.
	ErrUnsettled = errors.New("worker inventory: the service has not settled a snapshot")
)

// attempts is how many times one Publish asks for a snapshot challenge.
// Staging ahead, a lost answer and a refused upload each end one.
const attempts = 4

// Sender publishes one worker's inventory. A worker has one: two would
// each replace the header the other stored.
type Sender struct {
	journal  *workercheck.Worker
	exchange Exchange
	// now is the clock the journal's events were written at.
	now func() time.Time

	// busy holds one Publish at a time.
	busy chan struct{}
	// last is the last batch posted, staged or not. It is not stored: after
	// a restart the sender follows no chain.
	last *inventoryv1.Header
}

// New returns the sender of journal's worker. now is the clock given to
// that worker as its InventoryClock.
func New(journal *workercheck.Worker, exchange Exchange, now func() time.Time) *Sender {
	return &Sender{journal: journal, exchange: exchange, now: now, busy: make(chan struct{}, 1)}
}

// Publish sends one snapshot of everything the worker holds and returns
// nil only once the service has applied exactly that snapshot and the
// journal has forgotten the events it carried, and no others. Events that
// do not fit beside the holdings are staged ahead in batches first. Any
// error leaves every event in the journal: a later Publish first reads
// what the service did with a snapshot left unanswered, then starts from
// what the service holds. Calls wait for one another.
func (s *Sender) Publish(ctx context.Context, e Enrolment) error {
	select {
	case s.busy <- struct{}{}:
		defer func() { <-s.busy }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := s.resume(ctx, e); err != nil {
		return err
	}
	var cause error
	for range attempts {
		settled, err := s.attempt(ctx, e)
		if settled {
			return nil
		}
		if err != nil && !errors.Is(err, errAgain) {
			return err
		}
		cause = err
	}
	return fmt.Errorf("%w: %w", ErrUnsettled, cause)
}

// resume reads what the service did with a snapshot whose header the
// journal still stores, one whose answer a cut link or a restart took,
// before a new header takes its place. Only that header's own tuple
// forgets its events. An answer that settles nothing leaves them for the
// snapshot that follows; no answer, and a write that fails, end the
// Publish with the header still stored.
func (s *Sender) resume(ctx context.Context, e Enrolment) error {
	h, pending, err := s.journal.InventoryPending()
	if err != nil || !pending {
		return err
	}
	if h.Operator != e.Operator || h.Cell != e.Cell || h.Worker != e.Worker {
		return fmt.Errorf("%w: the snapshot being sent is of worker %q", workercheck.ErrScope, h.Worker)
	}
	reply, err := s.ask(ctx, e, inventoryv1.OpCursor, "")
	if err != nil {
		return err
	}
	if _, err = s.journal.InventoryApplied(reply.Applied); err != nil && !errors.Is(err, inventoryv1.ErrDiverged) {
		return err
	}
	return nil
}

// errAgain wraps what ended an attempt that a new challenge may get past.
var errAgain = errors.New("worker inventory: the attempt settled nothing")

// attempt is one snapshot challenge and what follows from the capture
// under it: the snapshot, or the batches that make room for the next.
func (s *Sender) attempt(ctx context.Context, e Enrolment) (settled bool, err error) {
	reply, err := s.ask(ctx, e, inventoryv1.OpChallenge, inventoryv1.OpSnapshot)
	if err != nil {
		return false, err
	}
	applied, chain := reply.Applied, s.follow(e, reply.Applied, reply.Staged)
	after := applied.Cursor
	if chain != (inventoryv1.Staged{}) {
		after = chain.Through
	}
	// After the challenge: the service counts its deadline from there.
	now, err := s.clock(ctx, e)
	if err != nil {
		return false, err
	}
	capture, err := s.journal.CaptureInventory(after, now)
	if err != nil {
		return false, err
	}
	fits, err := fit(capture.Snapshot)
	if err != nil {
		return false, err
	}
	if !fits {
		return false, s.stage(ctx, e, applied, chain, capture.Snapshot)
	}
	h, bodies, err := inventoryv1.SignSnapshot(e.Key, inventoryv1.Header{
		Version: inventoryv1.Version, Op: inventoryv1.OpSnapshot, Enrolment: e.Enrolment, Challenge: reply.Challenge,
		Applied: applied, Staged: chain, Seq: applied.Seq + 1, Cursor: capture.Cursor, CapturedAt: capture.CapturedAt,
	}, capture.Snapshot)
	if err != nil {
		return false, err
	}
	if err = s.journal.InventorySending(h); err != nil {
		return false, err
	}
	answer, err := s.upload(ctx, h, bodies)
	if err == nil {
		_, err = answer.Check(h)
	}
	var lost error
	if err != nil && !errors.Is(err, inventoryv1.ErrDiverged) {
		// The answer is lost or is no answer to h: only a fresh read says
		// what the service did with the snapshot.
		lost = err
		if reply, err = s.ask(ctx, e, inventoryv1.OpCursor, ""); err != nil {
			return false, errors.Join(lost, err)
		}
		answer.Applied = reply.Applied
	}
	if settled, err = s.journal.InventoryApplied(answer.Applied); settled {
		s.last = nil
		return true, nil
	}
	if err == nil || errors.Is(err, inventoryv1.ErrDiverged) {
		return false, errors.Join(fmt.Errorf("%w: snapshot %d is not what the service has applied", errAgain, h.Seq), lost)
	}
	return false, err
}

// fit reports whether snapshot is one upload.
func fit(snapshot inventoryv1.Snapshot) (bool, error) {
	content, err := json.Marshal(snapshot)
	if err != nil {
		return false, fmt.Errorf("worker inventory: %w", err)
	}
	return len(content) <= inventoryv1.MaxBytes, nil
}

// follow is the chain of this sender's own batches that the service
// holds past applied, which the next upload follows. A chain the sender
// did not stage under e, such as one from before a restart or a renewal,
// is not followed: the service drops it for the upload that follows none.
func (s *Sender) follow(e Enrolment, applied inventoryv1.Applied, staged inventoryv1.Staged) inventoryv1.Staged {
	if s.last == nil || s.last.Enrolment != e.Enrolment {
		s.last = nil
		return inventoryv1.Staged{}
	}
	ok, err := s.last.StageOutcome(applied, staged)
	switch {
	case ok:
		return s.last.Chained()
	case err == nil:
		return s.last.Staged
	}
	s.last = nil
	return inventoryv1.Staged{}
}

// stage sends the oldest events of snapshot ahead in batches after chain,
// until the rest fit beside what the worker holds. It always returns an
// error: the snapshot that settles them is the next attempt's, under a
// challenge of its own.
func (s *Sender) stage(ctx context.Context, e Enrolment, applied inventoryv1.Applied, chain inventoryv1.Staged, snapshot inventoryv1.Snapshot) error {
	for {
		if len(snapshot.Events) == 0 {
			return ErrTooLarge
		}
		batch, err := inventoryv1.Pack(snapshot.Events)
		if err != nil {
			return err
		}
		reply, err := s.ask(ctx, e, inventoryv1.OpChallenge, inventoryv1.OpStage)
		if err != nil {
			return err
		}
		if reply.Applied != applied || chain != (inventoryv1.Staged{}) && reply.Staged != chain {
			return fmt.Errorf("%w: the service holds something else than when the events were captured", errAgain)
		}
		now, err := s.clock(ctx, e)
		if err != nil {
			return err
		}
		h, bodies, err := inventoryv1.SignBatch(e.Key, inventoryv1.Header{
			Version: inventoryv1.Version, Op: inventoryv1.OpStage, Enrolment: e.Enrolment, Challenge: reply.Challenge,
			Applied: applied, Staged: chain, Cursor: batch.Events[len(batch.Events)-1].N, CapturedAt: signed.At(now),
		}, batch)
		if err != nil {
			return err
		}
		// Before the first part, so a lost answer is read against h.
		s.last = &h
		answer, err := s.upload(ctx, h, bodies)
		if err != nil || answer.Worker != h.Worker {
			lost := err
			if reply, err = s.ask(ctx, e, inventoryv1.OpCursor, ""); err != nil {
				return errors.Join(lost, err)
			}
			answer.Applied, answer.Staged = reply.Applied, reply.Staged
		}
		staged, err := h.StageOutcome(answer.Applied, answer.Staged)
		switch {
		case err != nil && !errors.Is(err, inventoryv1.ErrDiverged):
			return err
		case !staged:
			return fmt.Errorf("%w: the batch through event %d is not staged", errAgain, h.Cursor)
		}
		chain, snapshot.Events = h.Chained(), snapshot.Events[len(batch.Events):]
		fits, err := fit(snapshot)
		if err != nil {
			return err
		}
		if fits {
			return fmt.Errorf("%w: events through %d are staged ahead of the snapshot", errAgain, chain.Through)
		}
	}
}

// ask signs one request with a nonce of its own and returns the answer
// to exactly that request.
func (s *Sender) ask(ctx context.Context, e Enrolment, op, what string) (inventoryv1.Reply, error) {
	now, err := s.clock(ctx, e)
	if err != nil {
		return inventoryv1.Reply{}, err
	}
	nonce := make([]byte, inventoryv1.NonceBytes)
	if _, err = rand.Read(nonce); err != nil {
		return inventoryv1.Reply{}, fmt.Errorf("worker inventory: %w", err)
	}
	r := inventoryv1.Request{
		Version: inventoryv1.Version, Op: op, For: what, Enrolment: e.Enrolment,
		Nonce: base64.RawURLEncoding.EncodeToString(nonce), IssuedAt: signed.At(now),
	}
	doc, err := inventoryv1.SignRequest(e.Key, r)
	if err != nil {
		return inventoryv1.Reply{}, err
	}
	reply, err := s.exchange.Request(ctx, inventoryv1.RequestBody{WorkerID: e.Worker, Request: doc})
	if err != nil {
		return inventoryv1.Reply{}, fmt.Errorf("worker inventory: %s request: %w", op, err)
	}
	if err = reply.Check(r); err != nil {
		return inventoryv1.Reply{}, err
	}
	return reply, nil
}

// upload posts the parts of h in order and returns the answer to the
// last.
func (s *Sender) upload(ctx context.Context, h inventoryv1.Header, bodies []inventoryv1.PartBody) (answer inventoryv1.Settlement, err error) {
	for i, body := range bodies {
		if err = ctx.Err(); err != nil {
			return inventoryv1.Settlement{}, err
		}
		if answer, err = s.exchange.Part(ctx, body); err != nil {
			return inventoryv1.Settlement{}, fmt.Errorf("worker inventory: part %d of %d of a %s: %w", i, h.Parts, h.Op, err)
		}
	}
	return answer, nil
}

// clock is the time to sign at, while ctx is live and e's certificate
// has not ended.
func (s *Sender) clock(ctx context.Context, e Enrolment) (time.Time, error) {
	if err := ctx.Err(); err != nil {
		return time.Time{}, err
	}
	now := s.now()
	if !now.Before(e.NotAfter) {
		return time.Time{}, fmt.Errorf("%w at %s", ErrExpired, e.NotAfter.UTC().Format(time.RFC3339))
	}
	return now, nil
}
