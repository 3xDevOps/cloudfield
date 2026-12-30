package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// launchPrompts snapshots the policy for ACP tool requests. Enhanced
// sessions also consult the current Always allow choice on each request.
func (s *Scheduler) launchPrompts(ctx context.Context, member domain.MemberID, agent string, opts domain.LaunchOptions) (domain.PermissionPrompts, error) {
	choice := opts.PermissionPrompts
	if opts.PromptParent != "" {
		parent, err := AutoAllowNow(ctx, s.cfg.Store, s.cfg.Bus, opts.PromptParent)
		if err == nil && parent.Source == domain.AutoAllowSourceForNow {
			parent, err = s.cfg.Store.RunAutoAllow(ctx, opts.PromptParent)
		}
		if err != nil {
			return "", fmt.Errorf("scheduler: read parent permission prompts: %w", err)
		}
		if parent.From != "" {
			choice = domain.PermissionPromptsAsk
			if parent.On {
				choice = domain.PermissionPromptsAllow
			}
		}
	}
	if choice == "" {
		setting, err := s.cfg.Store.MemberAutoAllow(ctx, member)
		if err != nil {
			return "", fmt.Errorf("scheduler: read member permission prompts: %w", err)
		}
		if setting.SetBy != "" && !setting.On {
			choice = domain.PermissionPromptsAsk
		}
	}
	if choice == domain.PermissionPromptsAsk {
		return choice, nil
	}
	if _, override := s.harnesses[agent]; !override {
		if _, shipped := harness.Lookup(agent); shipped && agent != "custom" {
			return domain.PermissionPromptsAllow, nil
		}
	}
	return "", nil
}

// DefaultAutoAllowActive is false when the adapter refused its bypass
// mode or the user switched away from it.
func (s *Scheduler) DefaultAutoAllowActive(run *domain.Run) bool {
	profile, ok := harness.Lookup(run.Harness)
	if !ok || profile.ACPMode == "" {
		return ok
	}
	session := s.acp.session(run.ID)
	return session != nil && session.State().Mode == profile.ACPMode
}

// autoAnswer decides one permission request of run without a person: only
// while a person's choice covers the session, that person may still steer
// it, and nobody else holds its control. The choice is read and the answer
// recorded under the run's control admission, which turning it on and
// taking control both hold. Any failure to establish or record it leaves
// the request for a person.
func (s *Scheduler) autoAnswer(run domain.RunID, req acphost.Request, cancelled <-chan struct{}) (acphost.AutoAnswer, bool) {
	ctx := context.Background()
	var choice store.AutoAllow
	decide := func(controller domain.MemberID) error {
		var err error
		if choice, err = s.autoAllowedFor(ctx, run, controller); err != nil || !choice.On {
			return err
		}
		// A cancel holds this admission, so one that came first is seen
		// here and the turn's requests end cancelled, not allowed.
		select {
		case <-cancelled:
			choice = store.AutoAllow{}
			return nil
		default:
		}
		r, err := s.cfg.Store.GetRun(ctx, run)
		if err != nil {
			return err
		}
		if r.Mode == domain.LaunchHeadless && choice.Source != domain.AutoAllowSourceForNow {
			choice = store.AutoAllow{}
			return nil
		}
		why := "on by default"
		if choice.Source == domain.AutoAllowSourceDefault {
			if !s.DefaultAutoAllowActive(r) {
				choice = store.AutoAllow{}
				return nil
			}
		} else {
			name := string(choice.SetBy)
			if m, gerr := s.cfg.Store.GetMember(ctx, choice.SetBy); gerr == nil {
				name = m.DisplayName
			}
			why = "turned on by " + name
			if choice.Source == domain.AutoAllowSourceForNow {
				if !time.Now().Before(choice.ExpiresAt) {
					choice = store.AutoAllow{}
					return nil
				}
				why += " until " + choice.ExpiresAt.Format(time.RFC3339)
			}
		}
		// No record, no automatic answer.
		_, err = s.cfg.Bus.Publish(ctx, events.Event{WorkspaceID: r.WorkspaceID, RunID: run, Payload: events.TimelinePayload{
			Kind: events.TimelineNote, Message: "allowed automatically (Always allow, " + why + "): " + req.Title, AgentNamed: true,
		}})
		return err
	}
	admit := func(controller domain.MemberID) error {
		return s.cfg.Store.AdmitAutoAnswer(func() error { return decide(controller) })
	}
	var err error
	if s.cfg.Control == nil {
		err = admit("")
	} else {
		err = s.cfg.Control.AdmitSnapshot(string(run), func(holder control.Snapshot, held bool) error {
			if held {
				return admit(holder.MemberID)
			}
			return admit("")
		})
	}
	if err != nil {
		slog.Warn("scheduler: auto allow not applied; the request waits for a person", "run", run, "error", err)
		return acphost.AutoAnswer{}, false
	}
	if !choice.On {
		return acphost.AutoAnswer{}, false
	}
	return acphost.AutoAnswer{By: string(choice.SetBy), From: choice.From}, true
}

// autoAllowedFor is autoAllowed while controller, if any, holds the run's
// control.
func (s *Scheduler) autoAllowedFor(ctx context.Context, run domain.RunID, controller domain.MemberID) (store.AutoAllow, error) {
	choice, changed, err := judgeAutoAllow(ctx, s.cfg.Store, s.cfg.Bus, run)
	if err != nil || changed || !choice.On {
		return store.AutoAllow{}, err
	}
	// The choice and the right to steer were read apart. Unless the very
	// same choice still stands, an off and a new grant may have crossed,
	// and no moment had both.
	if again, err := s.cfg.Store.EffectiveAutoAllow(ctx, run); err != nil || again != choice {
		return store.AutoAllow{}, err
	}
	if controller != "" && controller != choice.SetBy {
		return store.AutoAllow{}, nil
	}
	return choice, nil
}

// AutoAllowNow is the choice that covers run now, whatever its mode or
// status. An on choice whose chooser may not steer run is ended first, for
// good: run's own row turns off with source steer-lost, naming the chooser,
// and only a person choosing again turns it back on. A request, a read of
// the session's record and every change that can take the right away all
// end it here. The timeline note of such an off is published at each look
// until it is in the log, under an id the row fixes, so a failed publish
// is not lost and a repeated one is no second note; when only the note
// fails, the choice is returned with the error. With bus nil, as in
// cloudfield-server member role, the server's next look publishes it.
func AutoAllowNow(ctx context.Context, st store.Store, bus events.Bus, run domain.RunID) (store.AutoAllow, error) {
	for {
		choice, changed, err := judgeAutoAllow(ctx, st, bus, run)
		if !changed {
			return choice, err
		}
	}
}

// judgeAutoAllow is AutoAllowNow read once. changed, with no choice, is a
// choice that changed while its end was being written: a request waits for
// a person, and a read judges again.
func judgeAutoAllow(ctx context.Context, st store.Store, bus events.Bus, run domain.RunID) (store.AutoAllow, bool, error) {
	choice, effective, err := st.AutoAllowForReview(ctx, run)
	if err != nil {
		return store.AutoAllow{}, false, err
	}
	if choice.On {
		err = ChooserMaySteer(ctx, st, choice.SetBy, run)
		if err == nil {
			return effective, false, nil
		}
		if !errors.Is(err, store.ErrNotFound) && !errors.Is(err, permissions.ErrDenied) && !errors.Is(err, permissions.ErrNoAccess) {
			return store.AutoAllow{}, false, err
		}
		at := time.Now()
		if err = st.EndRunAutoAllow(ctx, run, choice, at); errors.Is(err, store.ErrConflict) {
			return store.AutoAllow{}, true, nil
		} else if err != nil {
			return store.AutoAllow{}, false, err
		}
		choice = store.AutoAllow{From: domain.AutoAllowSession, AutoAllowRow: store.AutoAllowRow{
			RunID: run, SetBy: choice.SetBy, SetAt: time.Unix(0, at.UnixNano()).UTC(), Source: domain.AutoAllowSourceSteerLost}}
	}
	if choice.From == domain.AutoAllowSession && choice.Source == domain.AutoAllowSourceSteerLost && bus != nil {
		return choice, false, noteLost(ctx, st, bus, run, choice.AutoAllowRow)
	}
	return choice, false, nil
}

// PublishLostNote publishes the timeline note of run's own steer-lost off,
// if it has one, whatever run's status, and judges nothing.
func PublishLostNote(ctx context.Context, st store.Store, bus events.Bus, run domain.RunID) error {
	choice, err := st.RunAutoAllow(ctx, run)
	if err != nil || choice.From != domain.AutoAllowSession || choice.Source != domain.AutoAllowSourceSteerLost {
		return err
	}
	return noteLost(ctx, st, bus, run, choice.AutoAllowRow)
}

// noteLost publishes the timeline note of row, run's off that ended the
// choice of a member who may no longer steer it.
func noteLost(ctx context.Context, st store.Store, bus events.Bus, run domain.RunID, row store.AutoAllowRow) error {
	r, err := st.GetRun(ctx, run)
	if err != nil {
		return err
	}
	name := string(row.SetBy)
	if m, gerr := st.GetMember(ctx, row.SetBy); gerr == nil {
		name = m.DisplayName
	}
	_, err = bus.Publish(ctx, events.Event{ID: "auto-allow-lost-" + string(run) + "-" + strconv.FormatInt(row.SetAt.UnixNano(), 10),
		Time: row.SetAt.UTC(), WorkspaceID: r.WorkspaceID, RunID: run, Payload: events.TimelinePayload{
			Kind: events.TimelineNote, Message: "Always allow was turned off: " + name + " may no longer steer this session",
		}})
	// A conflict is that note already in the log, worded when the member
	// had another name.
	if err != nil && !errors.Is(err, events.ErrEventIDConflict) {
		return fmt.Errorf("record the end of Always allow on the timeline: %w", err)
	}
	return nil
}

// EndLostAutoAllow ends, on every session an on choice may cover, whatever
// its mode or status, a choice whose chooser may no longer steer that
// session: a closed session can be reopened and a Standard one switched to
// Enhanced. A failure on one session does not stop the others.
func EndLostAutoAllow(ctx context.Context, st store.Store, bus events.Bus) error {
	runs, err := st.AutoAllowCandidates(ctx)
	if err != nil {
		return fmt.Errorf("end the Always allow choices of members who may no longer steer: %w", err)
	}
	return EndLostAutoAllowOn(ctx, st, bus, runs)
}

// EndLostAutoAllowOn is EndLostAutoAllow on runs alone. A turn-on judges
// the sessions it covers with it at once, so one its chooser may not steer
// is not left to be armed by a right given back later.
func EndLostAutoAllowOn(ctx context.Context, st store.Store, bus events.Bus, runs []domain.RunID) error {
	var errs []error
	for _, run := range runs {
		if _, err := AutoAllowNow(ctx, st, bus, run); err != nil && !errors.Is(err, store.ErrNotFound) {
			errs = append(errs, fmt.Errorf("session %s: %w", run, err))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("end Always allow where its member may no longer steer the session: %w", err)
	}
	return nil
}

// judgeExposed judges run and the sessions under it once a status write
// that removes run's own on choice committed: a choice it hid, a parent's
// or its owner's setting, decides for it from then on and is judged then,
// before a right given back could arm it. The status stands whatever
// happens here, so a failure is logged, and a later sweep judges it.
func (s *Scheduler) judgeExposed(ctx context.Context, run domain.RunID, status domain.RunStatus) {
	if !store.EndsAutoAllow(status) {
		return
	}
	below, err := s.cfg.Store.RunsBelow(ctx, run)
	if err == nil {
		err = EndLostAutoAllowOn(ctx, s.cfg.Store, s.cfg.Bus, append([]domain.RunID{run}, below...))
	}
	if err != nil {
		slog.Warn("scheduler: judging the Always allow choice a closed session's own choice hid failed; a later sweep judges it", "run", run, "error", err)
	}
}

// ChooserMaySteer is nil while member may steer run now: the one check of
// whether a choice member made may still cover run.
func ChooserMaySteer(ctx context.Context, st store.Store, member domain.MemberID, run domain.RunID) error {
	m, err := st.GetMember(ctx, member)
	if err != nil {
		return err
	}
	r, err := st.GetRun(ctx, run)
	if err != nil {
		return err
	}
	ws, err := st.GetWorkspace(ctx, r.WorkspaceID)
	if err != nil {
		return err
	}
	target := permissions.Target{Workspace: r.WorkspaceID, Owner: r.MemberID, Protected: r.Protected, SteerOthers: ws.SteerOthers}
	for _, repo := range r.Extras {
		target.Extra = append(target.Extra, repo.WorkspaceID)
	}
	return permissions.Check(permissions.Steer, permissions.ActorOf(m), target)
}
