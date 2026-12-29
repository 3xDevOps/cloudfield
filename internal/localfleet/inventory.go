package localfleet

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	inventoryv1 "github.com/cloudfield-ai/cloudfield/wire/inventory/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// uploadLife is how long an upload may take from its challenge to the
// write that settles it.
const uploadLife = 2 * time.Minute

// maxStaged is how many bytes of event batches are kept for one machine
// ahead of the snapshot that settles them: over ten thousand creates and
// ends the server has not settled yet. A machine past it starts its chain
// again.
const maxStaged = 4 << 20

type challenge struct {
	value string
	at    time.Time
}

// upload is what is in memory of one machine's uploads: the challenge in
// force for each operation, the last request with its answer, and the
// parts of the upload that is arriving.
type upload struct {
	challenges map[string]challenge
	asked      string
	answered   inventoryv1.Reply
	parts      []inventoryv1.Part
	held       challenge
}

// upload is machine's. mu is held.
func (i *Issuer) upload(id string) *upload {
	u := i.uploads[id]
	if u == nil {
		u = &upload{challenges: map[string]challenge{}}
		i.uploads[id] = u
	}
	return u
}

// enrolment is who the calling machine is to this server now.
func (i *Issuer) enrolment(c call) (inventoryv1.Enrolment, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.st.enrolment(c)
}

func (s *state) enrolment(c call) (inventoryv1.Enrolment, error) {
	m := s.Machines[c.Machine]
	if m == nil || m.WithdrawnAt != nil || m.Key != encodeKey(c.Key) {
		return inventoryv1.Enrolment{}, denied(errors.New("this machine is not enrolled with the main machine"))
	}
	return inventoryv1.Enrolment{Operator: s.Operator, Cell: s.Cell, Worker: c.Machine, Certificate: inventoryv1.CertificateDigest(m.Certificate.Envelope)}, nil
}

func (i *Issuer) inventoryRequest(_ context.Context, c call, body inventoryv1.RequestBody) (inventoryv1.Reply, error) {
	none := inventoryv1.Reply{}
	r, err := inventoryv1.OpenRequest(body.Request, c.Key)
	if err != nil {
		return none, denied(err)
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	who, err := i.st.enrolment(c)
	if err != nil {
		return none, err
	}
	if err = r.Check(who, r.Op, i.cfg.Now()); err != nil {
		return none, conflict(err)
	}
	u, m := i.upload(c.Machine), i.st.Machines[c.Machine]
	if u.asked == body.Request {
		return u.answered, nil
	}
	reply := inventoryv1.Reply{Nonce: r.Nonce, Applied: m.Applied, Staged: m.Staged}
	if r.Op == inventoryv1.OpChallenge {
		value := make([]byte, inventoryv1.NonceBytes)
		if _, err = rand.Read(value); err != nil {
			return none, err
		}
		reply.Challenge = base64.RawURLEncoding.EncodeToString(value)
		u.challenges[r.For] = challenge{reply.Challenge, i.cfg.Now()}
	}
	u.asked, u.answered = body.Request, reply
	return reply, nil
}

// inventoryPart takes one part of an upload. The answer to the last is
// given once what the upload settles is on disk, and to any other is
// empty.
func (i *Issuer) inventoryPart(ctx context.Context, c call, body inventoryv1.PartBody) (inventoryv1.Settlement, error) {
	none := inventoryv1.Settlement{}
	part, err := body.Open(c.Key)
	if err != nil {
		return none, denied(err)
	}
	i.mu.Lock()
	u := i.upload(c.Machine)
	if part.Proof.Part == 0 {
		u.parts = nil
	}
	u.parts = append(u.parts, part)
	parts := u.parts
	if part.Proof.Part != part.Proof.Parts-1 {
		misplaced := part.Proof.Part != len(parts)-1
		if misplaced {
			u.parts = nil
		}
		i.mu.Unlock()
		if misplaced {
			return none, conflict(errors.New("the parts of an upload arrive in order"))
		}
		return none, nil
	}
	u.parts = nil
	i.mu.Unlock()
	h, content, err := inventoryv1.Assemble(parts)
	if err != nil {
		return none, conflict(err)
	}
	return i.settle(ctx, c, h, content)
}

// in is the challenge in force for op, and empty once its time is up.
func (u *upload) in(op string, now time.Time) string {
	if ch := u.challenges[op]; now.Sub(ch.at) <= uploadLife {
		return ch.value
	}
	return ""
}

// settle applies a whole upload in one write: a batch extends the chain
// staged for the machine, and a snapshot replaces what it holds and ends
// the reservations it shows ended.
func (i *Issuer) settle(ctx context.Context, c call, h inventoryv1.Header, content []byte) (inventoryv1.Settlement, error) {
	none := inventoryv1.Settlement{}
	moved, err := i.moved(ctx, c.Machine)
	if err != nil {
		return none, err
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	u := i.upload(c.Machine)
	in := u.in(h.Op, i.cfg.Now())
	// Nothing of an inventory is in the server's own view, so no source is
	// to be signalled but for a document that happened to be due.
	sources, err := i.commitLocked(func(s *state) error {
		who, enrolErr := s.enrolment(c)
		if enrolErr != nil {
			return enrolErr
		}
		m := s.Machines[c.Machine]
		if h.Op == inventoryv1.OpStage {
			return m.stage(who, in, h, content)
		}
		return s.apply(m, who, in, h, content, moved)
	})
	for _, s := range sources {
		s.reports.Changed()
	}
	if err != nil {
		return none, err
	}
	delete(u.challenges, h.Op)
	m := i.st.Machines[c.Machine]
	return inventoryv1.Settlement{Worker: c.Machine, Applied: m.Applied, Staged: m.Staged}, nil
}

func (m *machine) stage(who inventoryv1.Enrolment, in string, h inventoryv1.Header, content []byte) error {
	replay, err := h.AgainstChain(who, in, m.Applied, m.Staged)
	if err != nil {
		return conflict(err)
	}
	if replay {
		return nil
	}
	b, err := inventoryv1.DecodeBatch(h, content)
	if err != nil {
		return conflict(err)
	}
	if h.Staged == (inventoryv1.Staged{}) {
		m.Events, m.StagedBytes = nil, 0
	}
	if m.StagedBytes += h.Bytes; m.StagedBytes > maxStaged {
		return conflict(fmt.Errorf("the events staged ahead of a snapshot are over %d bytes", maxStaged))
	}
	m.Events = append(m.Events, b.Events...)
	m.Staged = h.Chained()
	return nil
}

func (s *state) apply(m *machine, who inventoryv1.Enrolment, in string, h inventoryv1.Header, content []byte, moved map[string]bool) error {
	replay, err := h.Against(who, in, m.Applied, m.Staged)
	if err != nil {
		return conflict(err)
	}
	if replay {
		return nil
	}
	snap, err := inventoryv1.DecodeSnapshot(h, content)
	if err != nil {
		return conflict(err)
	}
	events := snap.Events
	if h.Staged != (inventoryv1.Staged{}) {
		events = append(m.Events, events...)
	}
	held, ended := map[string]bool{}, map[inventoryv1.Identity]bool{}
	holds := map[inventoryv1.Identity]bool{}
	for _, x := range snap.Holdings {
		held[x.CreateID], holds[x.Identity] = true, true
	}
	for n := len(events) - 1; n >= 0; n-- {
		switch e := events[n]; {
		case e.Type == inventoryv1.EventEnd:
			ended[e.Identity] = true
			delete(s.Reservations, e.CreateID)
		case e.Type == inventoryv1.EventCreate && !holds[e.Identity] && !ended[e.Identity]:
			return conflict(fmt.Errorf("event %d creates a generation the machine neither holds nor ended", e.N))
		}
	}
	for id, r := range s.Reservations {
		// A create whose window closed before the capture and that the
		// machine does not hold never made a VM and never will.
		closed := !r.CreateBy.IsZero() && h.CapturedAt.After(r.CreateBy.Add(signed.ClockTolerance))
		unopened := r.CreateBy.IsZero() && moved[r.Ask.Session]
		if r.Machine == who.Worker && !held[id] && (closed || unopened) {
			delete(s.Reservations, id)
		}
	}
	m.Applied, m.Staged, m.Events, m.StagedBytes, m.Holdings = h.Settled(), inventoryv1.Staged{}, nil, 0, snap.Holdings
	return nil
}

// moved is the sessions with room held on id for a create that was not
// asked for yet and that the server no longer has on it.
func (i *Issuer) moved(ctx context.Context, id string) (map[string]bool, error) {
	i.mu.Lock()
	var sessions []string
	for _, r := range i.st.Reservations {
		if r.Machine == id && r.CreateBy.IsZero() {
			sessions = append(sessions, r.Ask.Session)
		}
	}
	i.mu.Unlock()
	moved := map[string]bool{}
	for _, session := range sessions {
		at, err := i.cfg.Machines.Placed(ctx, session)
		if err != nil {
			return nil, fmt.Errorf("read where session %s runs: %w", session, err)
		}
		moved[session] = at != id
	}
	return moved, nil
}
