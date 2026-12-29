package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerGuarded(protocol.MethodRunAutoAllowSet, permissions.Steer, runTarget, (*Server).runAutoAllowSet)
	registerGuarded(protocol.MethodPermissionPromptsSet, permissions.Launch, nil, (*Server).permissionPromptsSet)
}

// autoAllowClient is the kind of client behind a call that changes
// auto-allow. The built-in assistant is refused: its calls come from an
// agent's turn. A connector is known by its grant; the server's own
// dashboard has no connection identity; a client on an SSH connection is
// the CLI unless it says it is the dashboard `cloudfield gui` serves, which
// the server cannot tell apart from the CLI on the same device.
func autoAllowClient(ctx context.Context, method, declared string) (string, *protocol.Error) {
	if fromAssistant(ctx) {
		return "", &protocol.Error{Code: protocol.CodeDenied, Message: method + ": the assistant cannot turn Always allow on; a person does, on the permission card"}
	}
	id, ok := ctx.Value(connIdentityKey{}).(connIdentity)
	switch {
	case ok && id.connector != "":
		return domain.AutoAllowClientConnector, nil
	case !ok || declared == protocol.ClientDashboard:
		return domain.AutoAllowClientDashboard, nil
	case declared != "":
		return "", invalidParams(fmt.Sprintf("client must be %q or empty", protocol.ClientDashboard))
	}
	return domain.AutoAllowClientCLI, nil
}

// ApplyLaunchPrompts gives an independent launch without an override the
// member's New session choice. Callers without authority to set Allow
// still follow the member setting as they would without a saved Allow.
func ApplyLaunchPrompts(ctx context.Context, st store.AutoAllowStore, member domain.MemberID, opts *domain.LaunchOptions) error {
	choice, err := st.LaunchPrompts(ctx, member)
	if err != nil || choice == "" {
		return err
	}
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	if choice == domain.PermissionPromptsAllow && (fromAssistant(ctx) || id.connector != "" && !slices.Contains(id.scopes, ConnectorScopeControl)) {
		return nil
	}
	opts.PermissionPrompts, opts.PermissionPromptsClient = choice, domain.AutoAllowClientDashboard
	return nil
}

// always is a checked request to turn auto-allow on along with an answer.
type always struct {
	scope  string
	client string
}

// checkAlways validates an answer's always before the answer is given, so
// a refused one answers nothing: option must be the allow_once option of
// a pending agent permission request, and AlwaysMember needs a dashboard
// and a session the caller launched and still owns.
func (s *Server) checkAlways(ctx context.Context, member domain.MemberID, run domain.RunID, method, request, option, scope, declared string) (*always, *protocol.Error) {
	if scope == "" {
		return nil, nil
	}
	if scope != protocol.AlwaysSession && scope != protocol.AlwaysMember {
		return nil, invalidParams(fmt.Sprintf("always must be %q or %q", protocol.AlwaysSession, protocol.AlwaysMember))
	}
	client, perr := autoAllowClient(ctx, method, declared)
	if perr != nil {
		return nil, perr
	}
	if strings.HasPrefix(request, domain.SudoRequestPrefix) {
		return nil, invalidParams("always does not apply to a sudo request, which is asked every time")
	}
	if id, ok := ctx.Value(connIdentityKey{}).(connIdentity); ok && id.connector != "" {
		if perr := scopeRefusal(id, method+" with always", scopeControl); perr != nil {
			return nil, perr
		}
	}
	requests, err := s.cfg.Runs.ACPPendingReplayed(ctx, run)
	if err != nil {
		return nil, acpError(err)
	}
	i := slices.IndexFunc(requests, func(r acphost.Request) bool { return r.ID == request })
	if i < 0 {
		// Not pending: the answer itself says whether it was already
		// answered or never existed, and always goes with no answer.
		return nil, nil
	}
	pending := requests[i]
	if !pending.AutoAnswerable() || !pending.OneOption(option) || !slices.ContainsFunc(pending.Options, func(o acphost.Option) bool {
		return o.ID == option && o.Kind == "allow_once"
	}) {
		return nil, invalidParams("always goes only with the allow_once option of a permission request to use a tool; a plan or a mode change is asked every time")
	}
	if scope == protocol.AlwaysMember {
		if perr := s.ownSetting(ctx, member, run, method, client); perr != nil {
			return nil, perr
		}
	}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return nil, rpcError(err)
	}
	if !r.ACP || r.Mode != domain.LaunchACP || !r.Status.Live() {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
			"%s: Always allow requires a running Enhanced session. Session %s has mode %s and status %s", method, run, r.Mode, r.Status)}
	}
	return &always{scope: scope, client: client}, nil
}

// ownSetting refuses a change of the caller's own setting from anything but
// a dashboard, and one made on a session they did not launch or no longer
// own: the setting covers only sessions they launched.
func (s *Server) ownSetting(ctx context.Context, member domain.MemberID, run domain.RunID, method, client string) *protocol.Error {
	if client != domain.AutoAllowClientDashboard {
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": Always allow for all your sessions is set only in the dashboard, on a permission card or in Settings"}
	}
	if run == "" {
		return nil
	}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return rpcError(err)
	}
	if r.MemberID != member || r.HomeMemberID != member {
		return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(
			"%s: session %s is not one you launched and own, so your setting for all your sessions does not cover it; choose Always allow in this session", method, run)}
	}
	return nil
}

// admitAlways rechecks, under the admission and before the answer is
// given, what a handoff could have changed since checkAlways.
func (s *Server) admitAlways(ctx context.Context, member domain.MemberID, run domain.RunID, method string, a *always) error {
	if a == nil || a.scope != protocol.AlwaysMember {
		return nil
	}
	if perr := s.ownSetting(ctx, member, run, method, a.client); perr != nil {
		return perr
	}
	return nil
}

// applyAlways records a's choice once the answer is given. It runs under
// the admission that let the caller answer.
func (s *Server) applyAlways(ctx context.Context, member domain.MemberID, run domain.RunID, a *always) error {
	if a == nil {
		return nil
	}
	if note, ok := ctx.Value(auditNoteKey{}).(*auditNote); ok {
		note.always = true
	}
	if a.scope == protocol.AlwaysMember {
		if err := s.setPermissionPrompts(ctx, member, true, domain.AutoAllowSourceCard, a.client); err != nil {
			return err
		}
		// Chosen on this session's card by its owner: where an off of its
		// own, a parent's off or another person's choice still decides for
		// it, the session itself is turned on by them.
		now, err := s.cfg.Store.RunAutoAllow(ctx, run)
		if err != nil || now.On && now.SetBy == member {
			return err
		}
	}
	return s.setRunAutoAllow(ctx, member, run, true, domain.AutoAllowSourceCard, a.client)
}

func (s *Server) setRunAutoAllow(ctx context.Context, member domain.MemberID, run domain.RunID, on bool, source, client string) error {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return err
	}
	if on && (!r.ACP || r.Mode == domain.LaunchHeadless || !r.Status.Live()) {
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
			"session %s is not a running Enhanced session (%s, %s), so it has no permission requests Cloudfield answers", run, r.Mode, r.Status)}
	}
	// The end this turn-on replaces is on the timeline first: one that
	// cloudfield-server member role wrote has no note until a look publishes it.
	if on {
		if _, err = scheduler.AutoAllowNow(ctx, s.cfg.Store, s.cfg.Bus, run); err != nil {
			return err
		}
	}
	row := store.AutoAllowRow{RunID: run, On: on, SetBy: member, SetAt: time.Now(), Source: source, Client: client}
	if err = s.cfg.Store.SetRunAutoAllow(ctx, row); err != nil {
		return err
	}
	word := "off in this session's saved settings"
	if on {
		word = "on for this session and the sessions under it"
	}
	noteErr := s.noteAutoAllow(ctx, r, member, "turned Always allow "+word+" (from the "+clientWord(client)+")")
	if !on {
		return noteErr
	}
	below, err := s.cfg.Store.RunsBelow(ctx, run)
	if err == nil {
		err = scheduler.EndLostAutoAllowOn(ctx, s.cfg.Store, s.cfg.Bus, append([]domain.RunID{run}, below...))
	}
	if err = errors.Join(noteErr, err); err != nil {
		return fmt.Errorf("turned Always allow on for session %s, but %w", run, err)
	}
	return nil
}

// setPermissionPrompts changes member's own setting and notes it on each
// running session the setting decides for: after turning it on, before
// turning it off.
func (s *Server) setPermissionPrompts(ctx context.Context, member domain.MemberID, on bool, source, client string) error {
	covered := func() ([]*domain.Run, error) {
		runs, err := s.cfg.Store.ListCurrentRuns(ctx, store.RunFilter{Member: member}, true, nil)
		if err != nil {
			return nil, err
		}
		var out []*domain.Run
		for _, r := range runs {
			if a, err := s.cfg.Store.RunAutoAllow(ctx, r.ID); err != nil {
				return nil, err
			} else if r.ACP && r.Mode != domain.LaunchHeadless && a.On && a.From == domain.AutoAllowMember {
				out = append(out, r)
			}
		}
		return out, nil
	}
	var runs []*domain.Run
	var err error
	if !on {
		if runs, err = covered(); err != nil {
			return err
		}
	}
	if err = s.cfg.Store.SetMemberAutoAllow(ctx, store.AutoAllowRow{SetBy: member, On: on, SetAt: time.Now(), Source: source, Client: client}); err != nil {
		return err
	}
	word := "off for all their sessions"
	var noteErr error
	if on {
		word = "on for all the sessions they launch"
		runs, noteErr = covered()
	}
	for _, r := range runs {
		if noteErr = s.noteAutoAllow(ctx, r, member, "turned Always allow "+word+" (from the "+clientWord(client)+")"); noteErr != nil {
			break
		}
	}
	if !on {
		return noteErr
	}
	// Every session the setting may cover, closed ones too, which can be
	// reopened.
	own, err := s.cfg.Store.ListRunsByMember(ctx, member)
	if err == nil {
		ids := make([]domain.RunID, 0, len(own))
		for _, r := range own {
			ids = append(ids, r.ID)
		}
		err = scheduler.EndLostAutoAllowOn(ctx, s.cfg.Store, s.cfg.Bus, ids)
	}
	if err = errors.Join(noteErr, err); err != nil {
		return fmt.Errorf("turned Always allow on for all your sessions, but %w", err)
	}
	return nil
}

func clientWord(client string) string {
	if client == domain.AutoAllowClientCLI {
		return "CLI"
	}
	return client
}

func (s *Server) noteAutoAllow(ctx context.Context, run *domain.Run, member domain.MemberID, message string) error {
	if _, err := s.cfg.Bus.Publish(ctx, events.Event{
		WorkspaceID: run.WorkspaceID, RunID: run.ID, ActorID: member,
		Payload: events.TimelinePayload{Kind: events.TimelineNote, Message: message},
	}); err != nil {
		return fmt.Errorf("record the Always allow change on the timeline: %w", err)
	}
	return nil
}

func (s *Server) runAutoAllowSet(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunAutoAllowSetParams](raw)
	if perr != nil {
		return nil, perr
	}
	client, perr := autoAllowClient(ctx, protocol.MethodRunAutoAllowSet, p.Client)
	if perr != nil {
		return nil, perr
	}
	run := domain.RunID(p.RunID)
	if p.Was != protocol.AutoAllowOn && p.Was != protocol.AutoAllowOff && p.Was != protocol.AutoAllowInherit {
		return nil, invalidParams(fmt.Sprintf("was must be the session's own choice as last read: %q, %q or %q for none",
			protocol.AutoAllowOn, protocol.AutoAllowOff, protocol.AutoAllowInherit))
	}
	// Under each branch's admission: the session's own choice is still
	// what the caller read.
	unchanged := func() error {
		a, err := s.cfg.Store.RunAutoAllow(ctx, run)
		if err != nil {
			return err
		}
		is := protocol.AutoAllowInherit
		switch {
		case a.From != domain.AutoAllowSession:
		case a.On:
			is = protocol.AutoAllowOn
		default:
			is = protocol.AutoAllowOff
		}
		if is != p.Was {
			return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
				"%s: session %s's own choice is %q now, not %q; read the session again", protocol.MethodRunAutoAllowSet, run, is, p.Was)}
		}
		return nil
	}
	var err error
	switch p.State {
	case protocol.AutoAllowOff:
		// Asking again takes nothing from whoever controls the session, so
		// it is not refused while they do. It waits for an automatic
		// answer being decided, so none is recorded after it.
		off := func() error {
			// Again: a handoff may have come while this waited.
			if serr := checkSteer(ctx, s.cfg.Store, member, run); serr != nil {
				return serr
			}
			if cerr := unchanged(); cerr != nil {
				return cerr
			}
			// The off that ended a lost choice stays as it is: only a turn-on
			// replaces it.
			if lostBy, lerr := s.lostChoice(ctx, run); lerr != nil || lostBy != "" {
				return lerr
			}
			return s.setRunAutoAllow(ctx, member, run, false, domain.AutoAllowSourceSettings, client)
		}
		if s.cfg.Control == nil {
			err = off()
		} else {
			err = s.cfg.Control.AdmitSnapshot(string(run), func(control.Snapshot, bool) error { return off() })
		}
	case protocol.AutoAllowOn:
		perr = s.admitWithoutLease(ctx, member, run, protocol.MethodRunAutoAllowSet, "its permission requests are theirs to answer", func() error {
			if cerr := unchanged(); cerr != nil {
				return cerr
			}
			return s.setRunAutoAllow(ctx, member, run, true, domain.AutoAllowSourceSettings, client)
		})
	case protocol.AutoAllowInherit:
		// The setting it falls back to is the owner's, so only they say
		// the session follows it.
		perr = s.admitWithoutLease(ctx, member, run, protocol.MethodRunAutoAllowSet, "its permission requests are theirs to answer", func() error {
			r, gerr := s.cfg.Store.GetRun(ctx, run)
			if gerr != nil {
				return gerr
			}
			if r.MemberID != member {
				return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(
					"%s: only session %s's owner makes it follow their own setting; turn Always allow on or off for the session instead", protocol.MethodRunAutoAllowSet, run)}
			}
			if cerr := unchanged(); cerr != nil {
				return cerr
			}
			if lostBy, lerr := s.lostChoice(ctx, run); lerr != nil {
				return lerr
			} else if lostBy != "" {
				return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
					"%s: session %s asks because %s may no longer steer it; turn Always allow on for it, or leave it asking", protocol.MethodRunAutoAllowSet, run, lostBy)}
			}
			if cerr := s.cfg.Store.ClearRunAutoAllow(ctx, run); cerr != nil {
				if errors.Is(cerr, store.ErrNotFound) {
					return nil
				}
				return cerr
			}
			// The choice it now follows is judged at once, whatever the
			// session's status, before a right given back could arm it.
			noteErr := s.noteAutoAllow(ctx, r, member, "removed this session's own Always allow choice (from the "+clientWord(client)+")")
			below, berr := s.cfg.Store.RunsBelow(ctx, run)
			if berr == nil {
				berr = scheduler.EndLostAutoAllowOn(ctx, s.cfg.Store, s.cfg.Bus, append([]domain.RunID{run}, below...))
			}
			if jerr := errors.Join(noteErr, berr); jerr != nil {
				return fmt.Errorf("removed session %s's own Always allow choice, but %w", run, jerr)
			}
			return nil
		})
	default:
		return nil, invalidParams(fmt.Sprintf("state must be %q, %q or %q", protocol.AutoAllowOn, protocol.AutoAllowOff, protocol.AutoAllowInherit))
	}
	if perr != nil {
		return nil, perr
	}
	if err != nil {
		return nil, rpcError(err)
	}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.RunResult{Run: s.runSnapshot(ctx, member, r)}, nil
}

func (s *Server) permissionPromptsSet(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.PermissionPromptsSetParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.State != protocol.PermissionPromptsAsk && p.State != protocol.PermissionPromptsAllow {
		return nil, invalidParams(fmt.Sprintf("state must be %q or %q", protocol.PermissionPromptsAsk, protocol.PermissionPromptsAllow))
	}
	client, perr := autoAllowClient(ctx, protocol.MethodPermissionPromptsSet, p.Client)
	if perr != nil {
		return nil, perr
	}
	if perr := s.ownSetting(ctx, member, "", protocol.MethodPermissionPromptsSet, client); perr != nil {
		return nil, perr
	}
	// One member's two changes at once are told apart by this lock.
	s.authorizationMu.Lock()
	defer s.authorizationMu.Unlock()
	setting, err := s.cfg.Store.MemberAutoAllow(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	if is := permissionPromptsState(setting); is != p.Was {
		return nil, &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
			"%s: your setting is %q now, not %q; read it again", protocol.MethodPermissionPromptsSet, is, p.Was)}
	}
	// An implicit allow can become explicit. Replaying that write must
	// not clear a session the member has since set back to ask.
	if setting.SetBy == "" || p.Was != p.State {
		if err = s.setPermissionPrompts(ctx, member, p.State == protocol.PermissionPromptsAllow, domain.AutoAllowSourceSettings, client); err != nil {
			return nil, rpcError(err)
		}
	}
	out, err := s.permissionPrompts(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	return out, nil
}

func permissionPromptsState(setting store.AutoAllowRow) string {
	if setting.SetBy != "" && !setting.On {
		return protocol.PermissionPromptsAsk
	}
	return protocol.PermissionPromptsAllow
}

func (s *Server) permissionPrompts(ctx context.Context, member domain.MemberID) (protocol.PermissionPromptsResult, error) {
	setting, err := s.cfg.Store.MemberAutoAllow(ctx, member)
	if err != nil {
		return protocol.PermissionPromptsResult{}, err
	}
	out := protocol.PermissionPromptsResult{State: permissionPromptsState(setting)}
	if setting.SetBy != "" {
		out.SetAt = setting.SetAt.Format(time.RFC3339)
	}
	out.Sessions, err = s.cfg.Store.MemberAutoAllowReach(ctx, member)
	return out, err
}

// lostChoice is the member whose choice run's own off ended because they
// may no longer steer it, empty when run has no such off.
func (s *Server) lostChoice(ctx context.Context, run domain.RunID) (domain.MemberID, error) {
	a, err := s.cfg.Store.RunAutoAllow(ctx, run)
	if err != nil || a.From != domain.AutoAllowSession || a.Source != domain.AutoAllowSourceSteerLost {
		return "", err
	}
	return a.SetBy, nil
}

// endLostAutoAllow is scheduler.EndLostAutoAllow. Each change that can
// take the right to steer away calls it holding authorizationMu, before it
// returns, so the right given back finds no choice to bring back. The sweep
// reaches workspaces the caller may not see, so its error names no session
// and no store error; the server log has them.
func (s *Server) endLostAutoAllow(ctx context.Context, method string) error {
	if err := scheduler.EndLostAutoAllow(ctx, s.cfg.Store, s.cfg.Bus); err != nil {
		slog.Error("sshd: ending Always allow choices whose member may no longer steer the session", "after", method, "error", err)
		return errors.New("ending the Always allow choices it took away failed on some sessions, which the server log names; a running one ends at its next request or read, a closed one only at a later sweep while the right is still lost")
	}
	return nil
}

// runAutoAllow is the choice that covers run, for its record: nil while it
// asks, and then off says whose "off" it is, the session's own or a
// parent's, and lostBy whose choice ended because they may no longer
// steer the session. Reading a live session ends such a choice, as a
// request does, in any mode: a Standard session shows none, but can be
// switched to Enhanced. Reading a session that is not running judges
// nothing, but publishes the note of an end no look published yet.
func (s *Server) runAutoAllow(ctx context.Context, run *domain.Run) (on *protocol.AutoAllow, off string, lostBy string, temporary *protocol.AllowForNow) {
	if !run.Status.Live() {
		if err := scheduler.PublishLostNote(ctx, s.cfg.Store, s.cfg.Bus, run.ID); err != nil {
			slog.Warn("sshd: publishing the end of the session's Always allow choice", "run", run.ID, "error", err)
		}
		return nil, "", "", temporary
	}
	// A failed note comes with the choice it is about, which is shown; the
	// next look publishes the note.
	a, err := scheduler.AutoAllowNow(ctx, s.cfg.Store, s.cfg.Bus, run.ID)
	if err != nil {
		slog.Warn("sshd: judging the session's Always allow choice for its record", "run", run.ID, "error", err)
	}
	if a.Source == domain.AutoAllowSourceForNow {
		temporary = wireAllowForNow(a.SetBy, a.SetAt, a.ExpiresAt, a.Client)
		a, err = s.cfg.Store.RunAutoAllow(ctx, run.ID)
		if err != nil {
			slog.Warn("sshd: reading saved Always allow choice", "run", run.ID, "error", err)
		}
	}
	if !run.ACP || run.Mode == domain.LaunchHeadless {
		return nil, "", "", temporary
	}
	if !a.On {
		if a.From == domain.AutoAllowSession && a.Source == domain.AutoAllowSourceSteerLost {
			lostBy = string(a.SetBy)
		}
		return nil, a.From, lostBy, temporary
	}
	if a.Source == domain.AutoAllowSourceDefault && (s.cfg.Runs == nil || !s.cfg.Runs.DefaultAutoAllowActive(run)) {
		return nil, "", "", temporary
	}
	return &protocol.AutoAllow{From: a.From, SetBy: string(a.SetBy), SetAt: a.SetAt.Format(time.RFC3339), Source: a.Source, Client: a.Client}, "", "", temporary
}
