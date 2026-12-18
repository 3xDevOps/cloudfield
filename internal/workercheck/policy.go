package workercheck

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/operator"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// same reports whether two documents are one: equal in what their signer
// wrote, whichever key signed them.
func same(a, b any) bool {
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(x, y)
}

// ApplyPolicy takes a limits or a settings document from the fleet link.
// keys are the limits keys in force for operator at now; cellID is the
// cell the link is for. It returns nil only once the document is stored
// and in force on the machine, so the caller acknowledges nothing before.
// A document already held is put in force again and changes nothing.
func (w *Worker) ApplyPolicy(ctx context.Context, operator, cellID, kind, envelope string, keys []ed25519.PublicKey, now time.Time) error {
	if err := w.here(kind, operator, cellID, ""); err != nil {
		return err
	}
	w.policy.Lock()
	defer w.policy.Unlock()
	switch signed.Kind(kind) {
	case signed.Limits:
		return w.applyLimits(ctx, envelope, keys, now)
	case signed.Settings:
		return w.applySettings(ctx, envelope, keys, now)
	}
	return fmt.Errorf("%w: a document of kind %q is no limits and no settings", ErrDocument, kind)
}

// applyLimits binds a limits document to a team this machine holds a
// serve order for. A removed team's document is stored and nothing more:
// it is taken so its sender stops sending, and opens nothing.
func (w *Worker) applyLimits(ctx context.Context, envelope string, keys []ed25519.PublicKey, now time.Time) error {
	var (
		doc operator.LimitsDocument
		err = errors.New("no limits key in force signed it")
	)
	for _, key := range keys {
		// The signature is checked before the team is read from the
		// payload.
		var payload []byte
		if payload, err = signed.Open(envelope, signed.Limits, key); err != nil {
			continue
		}
		var named struct {
			TeamID string `json:"team_id"`
		}
		if err = json.Unmarshal(payload, &named); err != nil {
			break
		}
		w.mu.Lock()
		_, known := w.state.Serve[named.TeamID]
		w.mu.Unlock()
		if !known {
			return fmt.Errorf("%w: limits of %q", ErrNotServed, named.TeamID)
		}
		doc, err = operator.VerifyLimits(key, w.cfg.Operator, named.TeamID, envelope, now)
		break
	}
	if err != nil {
		return fmt.Errorf("%w: limits: %w", ErrDocument, err)
	}

	w.mu.Lock()
	held, has := w.state.Limits[doc.TeamID]
	_, removed := w.state.Removed[doc.TeamID]
	switch {
	case has && doc.Seq < held.Seq:
		err = fmt.Errorf("%w: limits %d of %s, holding %d", ErrStale, doc.Seq, doc.TeamID, held.Seq)
	case has && doc.Seq == held.Seq:
		if !same(doc, held) {
			err = fmt.Errorf("%w: limits %d of %s", ErrConflict, doc.Seq, doc.TeamID)
		}
	case doc.Stale(now):
		err = fmt.Errorf("%w: limits of %s at %s", ErrExpired, doc.TeamID, doc.NotAfter.Format(time.RFC3339))
	default:
		err = w.update(func(s *State) { put(&s.Limits, doc.TeamID, doc) })
	}
	w.mu.Unlock()
	if err != nil || removed || doc.MinReader > Version {
		return err
	}
	return w.cfg.Enforcer.TeamLimits(ctx, teamkey.Key(doc.TeamID), doc.Limits)
}

func (w *Worker) applySettings(ctx context.Context, envelope string, keys []ed25519.PublicKey, now time.Time) error {
	var doc SettingsDocument
	if err := open(envelope, signed.Settings, keys, &doc, func(d *SettingsDocument) int { return d.Version }); err != nil {
		return err
	}
	set := doc.Settings
	negative := func(v *int64) bool { return v != nil && *v < 0 }
	switch {
	case doc.MinReader < 1 || doc.Seq == 0 || doc.IssuedAt.IsZero() ||
		!doc.NotAfter.After(doc.IssuedAt.Time) || doc.NotAfter.Sub(doc.IssuedAt.Time) > PolicyLife:
		return fmt.Errorf("%w: a settings document has a reader, a number from 1 and lives at most %s", ErrDocument, PolicyLife)
	case negative(set.CPUFloorMillicores) || negative(set.VMUnloadSeconds) || negative(set.WakeAllowanceMilli) ||
		set.WakeAllowanceMilli != nil && *set.WakeAllowanceMilli > 1000:
		return fmt.Errorf("%w: a setting is below 0 or the wake allowance is over 1000", ErrDocument)
	case now.Before(doc.IssuedAt.Add(-signed.ClockTolerance)):
		return fmt.Errorf("%w: settings issued at %s", ErrNotYetValid, doc.IssuedAt.Format(time.RFC3339))
	}
	if err := w.here("settings", doc.Operator, doc.CellID, ""); err != nil {
		return err
	}

	var err error
	w.mu.Lock()
	held := w.state.Settings
	switch {
	case held != nil && doc.Seq < held.Seq:
		err = fmt.Errorf("%w: settings %d, holding %d", ErrStale, doc.Seq, held.Seq)
	case held != nil && doc.Seq == held.Seq:
		if !same(doc, *held) {
			err = fmt.Errorf("%w: settings %d", ErrConflict, doc.Seq)
		}
	case now.After(doc.NotAfter.Add(signed.ClockTolerance)):
		err = fmt.Errorf("%w: settings at %s", ErrExpired, doc.NotAfter.Format(time.RFC3339))
	default:
		err = w.update(func(s *State) { s.Settings = &doc })
	}
	w.mu.Unlock()
	if err != nil || doc.MinReader > Version {
		return err
	}
	return w.cfg.Enforcer.CellSettings(ctx, doc.Settings)
}

// Reconcile puts every stored limits and settings document in force
// again. A worker calls it when it starts, before it takes anything new:
// what was stored before a restart may not have reached the machine.
func (w *Worker) Reconcile(ctx context.Context) error {
	w.policy.Lock()
	defer w.policy.Unlock()
	w.mu.Lock()
	settings := w.state.Settings
	var limits []operator.LimitsDocument
	for team, doc := range w.state.Limits {
		if _, removed := w.state.Removed[team]; !removed && doc.MinReader <= Version {
			limits = append(limits, doc)
		}
	}
	w.mu.Unlock()
	slices.SortFunc(limits, func(a, b operator.LimitsDocument) int { return cmp.Compare(a.TeamID, b.TeamID) })
	if settings != nil && settings.MinReader <= Version {
		if err := w.cfg.Enforcer.CellSettings(ctx, settings.Settings); err != nil {
			return err
		}
	}
	for _, doc := range limits {
		if err := w.cfg.Enforcer.TeamLimits(ctx, teamkey.Key(doc.TeamID), doc.Limits); err != nil {
			return err
		}
	}
	return nil
}

// policyFor is the one answer to what holds for team's next create: its
// limits, or the refusal the operator's documents mean.
func (w *Worker) policyFor(team string) (operator.Limits, error) {
	if s := w.state.Settings; s != nil && s.MinReader > Version {
		return operator.Limits{}, fmt.Errorf("%w: settings %d", ErrReader, s.Seq)
	}
	doc, ok := w.state.Limits[team]
	switch {
	case !ok:
		return operator.Limits{}, nil
	case doc.MinReader > Version:
		return operator.Limits{}, fmt.Errorf("%w: limits %d", ErrReader, doc.Seq)
	case doc.Hold != nil:
		return operator.Limits{}, fmt.Errorf("%w: %s", ErrHeld, doc.Hold.ReasonCode)
	}
	return doc.Limits, nil
}

// RemoveTeam takes, from the fleet link, the machine order that ends what
// this machine holds of a team. keys are the placement keys in force for
// operator at now; cellID is the cell the link is for. It acts only on the
// withdrawal the order names, with no sandbox of the team left, and
// records the order before it returns nil. The team's links are then
// closed: every later call on them is refused. The same order again
// returns nil and does nothing, also after its end, after a restart and
// after the team was assigned anew. The team's serve order number, epoch
// and limits number are kept, so nothing older is taken later.
func (w *Worker) RemoveTeam(ctx context.Context, operator, cellID, kind, envelope string, keys []ed25519.PublicKey, now time.Time) error {
	if err := w.here(kind, operator, cellID, ""); err != nil {
		return err
	}
	if signed.Kind(kind) != signed.MachineOrder {
		return fmt.Errorf("%w: a document of kind %q is no machine order", ErrDocument, kind)
	}
	var o RemoveTeamOrder
	if err := open(envelope, signed.MachineOrder, keys, &o, func(o *RemoveTeamOrder) int { return o.Version }); err != nil {
		return err
	}
	team, err := teamkey.Parse(o.TeamID)
	switch {
	case err != nil:
		return fmt.Errorf("%w: %w", ErrDocument, err)
	case o.Action != ActionRemoveTeam || o.OrderID == "" || o.Epoch < 1 || o.WithdrawalSeq < 1 ||
		o.IssuedAt.IsZero() || !o.NotAfter.After(o.IssuedAt.Time):
		return fmt.Errorf("%w: an order to remove a team has an id, an epoch, a withdrawal number and an end", ErrDocument)
	}
	if err = w.here("machine order", o.Operator, o.CellID, o.WorkerID); err != nil {
		return err
	}
	digest := sha256.Sum256([]byte(envelope))

	w.policy.Lock()
	defer w.policy.Unlock()
	// ready is checked before the machine is cleaned and again before the
	// removal is recorded: an assignment may arrive in between.
	ready := func() error {
		held, ok := w.held(o.TeamID)
		switch {
		case !ok || held.Action != ActionWithdraw || held.Epoch != o.Epoch || held.Seq != o.WithdrawalSeq:
			return fmt.Errorf("%w: the order ends withdrawal %d at epoch %d of %s, which this machine does not hold now", ErrStale, o.WithdrawalSeq, o.Epoch, team)
		case slices.ContainsFunc(w.state.VMs, func(v VMRecord) bool { return v.Team == o.TeamID }):
			return fmt.Errorf("%w: %s", ErrResident, team)
		}
		return nil
	}
	w.mu.Lock()
	done, seen := w.state.Orders[o.OrderID]
	switch {
	case seen && done != digest:
		err = fmt.Errorf("%w: machine order %s", ErrConflict, o.OrderID)
	case seen:
	case now.Before(o.IssuedAt.Add(-signed.ClockTolerance)):
		err = fmt.Errorf("%w: machine order", ErrNotYetValid)
	case now.After(o.NotAfter.Add(signed.ClockTolerance)):
		err = fmt.Errorf("%w: machine order", ErrExpired)
	default:
		err = ready()
	}
	w.mu.Unlock()
	if err != nil || seen {
		return err
	}
	if err = w.cfg.Enforcer.TeamRemoved(ctx, team); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if err = ready(); err != nil {
		return err
	}
	if err = w.update(func(s *State) {
		put(&s.Orders, o.OrderID, digest)
		put(&s.Removed, o.TeamID, o.OrderID)
		delete(s.Leases, o.TeamID)
	}); err != nil {
		return err
	}
	w.cut(func(l *Link) bool { return l.Team == team })
	return nil
}
