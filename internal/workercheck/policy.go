package workercheck

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamlimit"
	limitsv1 "github.com/cloudfield-ai/cloudfield/wire/limits/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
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
	if err := w.here(kind, operator, cellID); err != nil {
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
		doc limitsv1.Document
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
		doc, err = limitsv1.Verify(key, w.cfg.Operator, named.TeamID, envelope, now)
		break
	}
	if err != nil {
		return fmt.Errorf("%w: limits: %w", ErrDocument, err)
	}

	_, cpuErr := teamlimit.MilliCores(int64(doc.Limits.VCPUs))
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
	case cpuErr != nil:
		err = fmt.Errorf("%w: limits of %s: %w", ErrDocument, doc.TeamID, cpuErr)
	default:
		err = w.update(func(s *State) { put(&s.Limits, doc.TeamID, doc) })
	}
	w.mu.Unlock()
	if err != nil || removed {
		return err
	}
	return w.enforce(ctx, doc.TeamID)
}

// enforce puts team's stored limits in force on the machine, with
// w.policy held. Until it has, the team creates nothing: see policyFor.
func (w *Worker) enforce(ctx context.Context, team string) error {
	w.mu.Lock()
	doc, ok := w.state.Limits[team]
	w.mu.Unlock()
	if !ok || doc.MinReader > Version {
		return nil
	}
	// A document that was in force and is not taken again is not known
	// to be in force any more.
	err := w.cfg.Enforcer.TeamLimits(ctx, teamkey.Key(team), doc.Limits)
	w.mu.Lock()
	defer w.mu.Unlock()
	if err != nil {
		delete(w.inForce, team)
		return err
	}
	w.inForce[team] = doc.Seq
	return nil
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
	if err := w.here("settings", doc.Operator, doc.CellID); err != nil {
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
	if err != nil {
		return err
	}
	return w.enforceSettings(ctx, &doc)
}

func (w *Worker) enforceSettings(ctx context.Context, doc *SettingsDocument) error {
	w.appliedSettings = nil
	if doc.MinReader > Version {
		return nil
	}
	if err := w.cfg.Enforcer.CellSettings(ctx, doc.Settings); err != nil {
		return err
	}
	w.appliedSettings = doc
	return nil
}

// SettingsSequence is the newest settings number stored, even if applying
// those settings failed. An earlier number can never replace it.
func (w *Worker) SettingsSequence() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.state.Settings == nil {
		return 0
	}
	return w.state.Settings.Seq
}

// Reconcile puts every stored limits and settings document in force
// again. A worker calls it when it starts, before it takes anything new:
// what was stored before a restart may not have reached the machine.
func (w *Worker) Reconcile(ctx context.Context) error {
	w.policy.Lock()
	defer w.policy.Unlock()
	w.mu.Lock()
	settings := w.state.Settings
	var teams []string
	for team := range w.state.Limits {
		if _, removed := w.state.Removed[team]; !removed {
			teams = append(teams, team)
		}
	}
	w.mu.Unlock()
	slices.Sort(teams)
	if settings != nil {
		if err := w.enforceSettings(ctx, settings); err != nil {
			return err
		}
	}
	for _, team := range teams {
		if err := w.enforce(ctx, team); err != nil {
			return err
		}
	}
	return nil
}

// StaleLimits is the teams whose limits document is past its end at now.
// Its numbers stay in force; the machine reports it.
func (w *Worker) StaleLimits(now time.Time) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var teams []string
	for team, doc := range w.state.Limits {
		if _, removed := w.state.Removed[team]; !removed && doc.Stale(now) {
			teams = append(teams, team)
		}
	}
	slices.Sort(teams)
	return teams
}

// policyFor is the one answer to what holds for team's next create: its
// limits, or the refusal the operator's documents mean. checked is the
// number of the limits document the create's grant was checked against, 0
// for none: a machine that holds no document, or an older one, does not
// know those limits and admits nothing under them. Where the operator has
// issued the team no document, the limits are the local ones.
func (w *Worker) policyFor(team teamkey.Key, checked int64) (operator.Limits, error) {
	if s := w.state.Settings; s != nil && s.MinReader > Version {
		return operator.Limits{}, fmt.Errorf("%w: settings %d", ErrReader, s.Seq)
	}
	doc, ok := w.state.Limits[team.String()]
	switch {
	case uint64(checked) > doc.Seq:
		return operator.Limits{}, fmt.Errorf("%w: the grant was checked against limits %d, this machine holds %d", ErrLimitsPending, checked, doc.Seq)
	case !ok && w.cfg.LocalLimits != nil:
		return w.cfg.LocalLimits(team), nil
	case !ok:
		return operator.Limits{}, nil
	case doc.MinReader > Version:
		return operator.Limits{}, fmt.Errorf("%w: limits %d", ErrReader, doc.Seq)
	case doc.Hold != nil:
		return operator.Limits{}, fmt.Errorf("%w: %s", ErrHeld, doc.Hold.ReasonCode)
	case w.inForce[team.String()] != doc.Seq:
		return operator.Limits{}, fmt.Errorf("%w: limits %d", ErrLimitsPending, doc.Seq)
	}
	return doc.Limits, nil
}

// Standing is the refusal the operator's documents mean now for a new
// create on l, as policyFor answers one checked against no limits
// document, and nil when they mean none. What made a VM for l's team asks
// again before it makes or first starts it.
func (w *Worker) Standing(l *Link) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.live(l); err != nil {
		return err
	}
	_, err := w.policyFor(l.Team, 0)
	return err
}

// RemoveTeam takes, from the fleet link, the machine order that ends what
// this machine holds of a team. keys are the placement keys in force for
// operator at now; cellID is the cell the link is for. It acts only on the
// withdrawal the order names, with no sandbox of the team left, and
// records the order before it returns nil. The team's links are then
// closed: every later call on them is refused. The same order again
// returns nil and does nothing, also after its end, after a restart and
// after the team was assigned anew. The team's serve order number, epoch,
// limits number and highest lease are kept, so nothing older is taken
// later.
func (w *Worker) RemoveTeam(ctx context.Context, operator, cellID, kind, envelope string, keys []ed25519.PublicKey, now time.Time) error {
	if err := w.here(kind, operator, cellID); err != nil {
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
	if err = w.mine("machine order", o.Operator, o.CellID, o.WorkerID); err != nil {
		return err
	}
	digest := sha256.Sum256([]byte(envelope))

	// No assignment and no create of the team lands while its units are
	// removed: an assignment waits for w.policy, and a withdrawn team
	// creates nothing.
	w.policy.Lock()
	defer w.policy.Unlock()
	w.mu.Lock()
	done, seen := w.state.Orders[o.OrderID]
	held, ok := w.held(o.TeamID)
	switch {
	case seen && done != digest:
		err = fmt.Errorf("%w: machine order %s", ErrConflict, o.OrderID)
	case seen:
	case now.Before(o.IssuedAt.Add(-signed.ClockTolerance)):
		err = fmt.Errorf("%w: machine order", ErrNotYetValid)
	case now.After(o.NotAfter.Add(signed.ClockTolerance)):
		err = fmt.Errorf("%w: machine order", ErrExpired)
	case !ok || held.Action != ActionWithdraw || held.Epoch != o.Epoch || held.Seq != o.WithdrawalSeq:
		err = fmt.Errorf("%w: the order ends withdrawal %d at epoch %d of %s, which this machine does not hold now", ErrStale, o.WithdrawalSeq, o.Epoch, team)
	case slices.ContainsFunc(w.state.VMs, func(v VMRecord) bool { return v.Team == o.TeamID }):
		err = fmt.Errorf("%w: %s", ErrResident, team)
	}
	if err == nil && !seen {
		// From here the slice may change, so the team's limits are not
		// known to be in force until the Enforcer takes them again.
		delete(w.inForce, o.TeamID)
	}
	w.mu.Unlock()
	if err != nil || seen {
		return err
	}
	if err = w.cfg.Enforcer.TeamRemoved(ctx, team); err != nil {
		return err
	}
	w.mu.Lock()
	err = w.update(func(s *State) {
		put(&s.Orders, o.OrderID, digest)
		put(&s.Removed, o.TeamID, o.OrderID)
		delete(s.Routes, o.TeamID)
		if s.Inventory != nil {
			delete(s.Inventory.Linked, o.TeamID)
		}
	})
	var cut []*Link
	if err == nil {
		cut = w.cut(func(l *Link) bool { return l.Team == team })
	}
	w.mu.Unlock()
	for _, l := range cut {
		w.closed(l)
	}
	return err
}
