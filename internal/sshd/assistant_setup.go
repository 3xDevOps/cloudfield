package sshd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/assistant/setup"
	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func init() {
	registerMethod(protocol.MethodAssistantSetupGet, (*Server).assistantSetupGet)
	registerMethod(protocol.MethodAssistantSetupSave, (*Server).assistantSetupSave)
}

// SetupWiring is what the setup methods read and write beside their own
// record: the member's level, the rules of the third question, and the
// workspace caps.
type SetupWiring interface {
	store.SetupTx
	// MemberLevel is the member's level and its version; "" and 0 when
	// they have none.
	MemberLevel(ctx context.Context, m domain.MemberID) (string, int, error)
	// RuleState is one of the member's rules as a form shows it.
	RuleState(ctx context.Context, m domain.MemberID, ruleID string) (store.RuleSeen, error)
	// SetupCaps counts the workspaces the member works in and lists those
	// whose team caps the Assistant below the top level.
	SetupCaps(ctx context.Context, m domain.MemberID) (int, []setup.WorkspaceCap, error)
	// AnswersPerDay is the daily answer limit for each session's work, 0
	// when none applies.
	AnswersPerDay(ctx context.Context, m domain.MemberID) (int, error)
	// CarryReason says why the member's sessions with agent start as
	// ordinary sessions, with a detail line; an empty reason when they are
	// carried. It starts nothing.
	CarryReason(ctx context.Context, m domain.MemberID, agent string) (reason.Reason, string, error)
	// RulesLive reports whether the member's rules are checked; without it
	// the setup asks nothing to check first.
	RulesLive() bool
	// RulesWritable reports whether the server accepts new rules; while
	// rules are checked but not accepted, the setup shows them as they are.
	RulesWritable() bool
}

// setupState is what both setup methods read before they act.
type setupState struct {
	st       store.SetupStore
	wiring   SetupWiring
	record   *store.SetupRecord
	existing bool
	level    string
	levelVer int
	status   *protocol.AssistantStatus
	form     protocol.SetupForm
	// seen is each rule of the record as the form shows it.
	seen map[string]store.RuleSeen
}

func (s *Server) setupStepsOn() []int {
	if s.cfg.CarryAnswers {
		return []int{1}
	}
	return []int{}
}

func setupOff(method string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": the setup questions are off on this server (assistant-carry-answers)"}
}

// setupDevice refuses a save from anything but a person's own signed-in
// device, read again at the call: what it widens is theirs alone to widen.
func (s *Server) setupDevice(ctx context.Context, method string) *protocol.Error {
	if perr := memberOnly(ctx, method); perr != nil {
		return perr
	}
	denied := &protocol.Error{Code: protocol.CodeDenied, Message: method + ": changing what the Assistant may do without asking needs the Cloudfield app or CLI on a signed-in device"}
	id, ok := ctx.Value(connIdentityKey{}).(connIdentity)
	if !ok || id.device == "" || id.edgeSignIn || id.connectorClient != "" {
		return denied
	}
	if err := s.checkConnIdentity(ctx, id); errors.As(err, new(GrantRefused)) {
		return denied
	} else if err != nil {
		return rpcError(fmt.Errorf("%s: %w", method, err))
	}
	return nil
}

func (s *Server) readSetup(ctx context.Context, member domain.MemberID, method string) (*setupState, *protocol.Error) {
	if !s.cfg.CarryAnswers {
		return nil, setupOff(method)
	}
	if perr := memberOnly(ctx, method); perr != nil {
		return nil, perr
	}
	st, ok := s.cfg.Store.(store.SetupStore)
	if !ok || s.cfg.Setup == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": this server has no setup store"}
	}
	out := &setupState{st: st, wiring: s.cfg.Setup}
	var err error
	out.record, err = st.AssistantSetup(ctx, member)
	switch {
	case errors.Is(err, store.ErrNotFound):
		out.record = nil
		if out.existing, err = st.SetupExisting(ctx, member); err != nil {
			return nil, rpcError(err)
		}
	case err != nil:
		return nil, rpcError(err)
	default:
		out.existing = out.record.Path == store.SetupPathExisting
	}
	if out.level, out.levelVer, err = out.wiring.MemberLevel(ctx, member); err != nil {
		return nil, rpcError(fmt.Errorf("%s: read level: %w", method, err))
	}
	if svc := s.cfg.Services.Assistant; svc != nil {
		status, serr := svc.Status(ctx, member)
		if serr != nil {
			return nil, assistantError(serr)
		}
		out.status = &status
	}
	workspaces, caps, err := out.wiring.SetupCaps(ctx, member)
	if err != nil {
		return nil, rpcError(fmt.Errorf("%s: read caps: %w", method, err))
	}
	perDay, err := out.wiring.AnswersPerDay(ctx, member)
	if err != nil {
		return nil, rpcError(fmt.Errorf("%s: read limits: %w", method, err))
	}
	out.form = setup.Build(setup.Facts{Steps: s.setupStepsOn(), Workspaces: workspaces, Caps: caps, AnswersPerDay: perDay, NoRules: !out.wiring.RulesLive(),
		RulesReadOnly: out.wiring.RulesLive() && !out.wiring.RulesWritable()})
	out.form.LevelVersion = out.levelVer
	out.form.AssistantOff = out.status != nil && !out.status.UseAssistant
	out.form.Offer = out.offer()
	if perr := s.setupDevice(ctx, method); perr != nil && perr.Code != protocol.CodeDenied {
		return nil, perr
	} else if perr != nil {
		// A caller whose save would be refused is offered nothing, so the
		// panel never shows a form it cannot record.
		out.form.Offer = protocol.SetupOfferNone
	}
	if out.form.Prefill, out.form.Locked, err = out.prefill(ctx, member); err != nil {
		return nil, rpcError(fmt.Errorf("%s: %w", method, err))
	}
	out.form.RulesDigest = rulesDigest(out.form.Prefill, out.form.Locked)
	if out.record != nil {
		r := setupRecord(out.record, out.level)
		out.form.Record = &r
	}
	out.form.Ordinary = []protocol.SetupAgentLine{}
	if method == protocol.MethodAssistantSetupGet {
		if out.form.Ordinary, err = out.ordinary(ctx, member); err != nil {
			return nil, rpcError(fmt.Errorf("%s: %w", method, err))
		}
	}
	return out, nil
}

// ordinary lists the member's agents whose sessions start as ordinary
// sessions, and those the check could not answer for.
func (x *setupState) ordinary(ctx context.Context, member domain.MemberID) ([]protocol.SetupAgentLine, error) {
	agents, err := x.st.SetupAgents(ctx, member, setup.AgentsMax)
	if err != nil {
		return nil, err
	}
	lines := []protocol.SetupAgentLine{}
	for _, agent := range agents {
		r, detail, cerr := x.wiring.CarryReason(ctx, member, agent)
		if cerr == nil && r == "" {
			continue
		}
		name := agent
		if p, ok := harness.Lookup(agent); ok {
			name = p.Label()
		}
		lines = append(lines, setup.OrdinaryLine(agent, name, r, detail, cerr))
	}
	return lines, nil
}

// offer is what the panel offers: the form once to a member new to the
// Assistant and once more after defaults, the card once to one who used
// it before, and nothing while it is not signed in or failed.
func (x *setupState) offer() string {
	if x.status == nil || x.status.State == protocol.AssistantStateSetup || x.status.State == protocol.AssistantStateFailed {
		return protocol.SetupOfferNone
	}
	switch {
	case x.record == nil && x.existing:
		return protocol.SetupOfferCard
	case x.record == nil:
		return protocol.SetupOfferForm
	case (x.record.Outcome == protocol.SetupShown || x.record.Outcome == protocol.SetupDefaults) && x.record.Offers < 2:
		return protocol.SetupOfferForm
	}
	return protocol.SetupOfferNone
}

func (x *setupState) prefill(ctx context.Context, member domain.MemberID) (protocol.SetupAnswers, map[string]protocol.SetupLock, error) {
	a := protocol.SetupAnswers{Level: x.level, Chips: []string{}}
	locked := map[string]protocol.SetupLock{}
	// An answer shows while its rule is on; one the member turned off in
	// Settings > Rules is not the setup's to bring back. A rule they kept
	// as a restriction or edited there shows locked: Rules changes it.
	x.seen = map[string]store.RuleSeen{}
	if x.record != nil && x.wiring.RulesLive() {
		for _, key := range slices.Sorted(maps.Keys(x.record.RuleIDs)) {
			id := x.record.RuleIDs[key]
			r, err := x.wiring.RuleState(ctx, member, id)
			if err != nil {
				return a, nil, fmt.Errorf("read rule %s: %w", key, err)
			}
			x.seen[id] = r
			switch {
			case r.State == "superseded":
				locked[key] = protocol.SetupLock{Rule: id, Why: protocol.SetupLockEdited}
				continue
			case r.State != "active":
				continue
			case r.Held:
				locked[key] = protocol.SetupLock{Rule: id, Why: protocol.SetupLockKept}
			}
			if key == setup.TypedKey {
				a.Typed = r.Words
			} else {
				a.Chips = append(a.Chips, key)
			}
		}
	}
	if a.Level != "" {
		return a, locked, nil
	}
	a.Level = setup.DefaultLevel
	if x.existing {
		grant, err := x.st.SetupAnswersGrant(ctx, member, time.Now())
		switch {
		case err != nil:
			return a, nil, err
		case x.status != nil && x.status.AutoApprove:
			a.Level = setup.LevelMoving
		case grant:
			a.Level = setup.LevelRoutine
		default:
			a.Level = setup.LevelAsk
		}
	}
	if setup.Disabled(x.form, a.Level) {
		a.Level = allowedLevel(x.form)
	}
	return a, locked, nil
}

// unlocked is a without its locked answers, which a save leaves as they
// are.
func unlocked(a protocol.SetupAnswers, locked map[string]protocol.SetupLock) protocol.SetupAnswers {
	a.Chips = slices.DeleteFunc(slices.Clone(a.Chips), func(key string) bool { _, ok := locked[key]; return ok })
	if _, ok := locked[setup.TypedKey]; ok {
		a.Typed = ""
	}
	return a
}

// rulesDigest is the digest of the rules a form shows; a save against
// another one is a conflict, so a rule changed in Settings > Rules while
// the form was open is never undone.
func rulesDigest(a protocol.SetupAnswers, locked map[string]protocol.SetupLock) string {
	b, _ := json.Marshal(struct {
		C []string
		T string
		L map[string]protocol.SetupLock
	}{slices.Sorted(slices.Values(a.Chips)), a.Typed, locked})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// sameAnswers reports whether rules are the answers the form showed, so
// the save changes no rule.
func sameAnswers(rules []store.SetupRule, shown protocol.SetupAnswers) bool {
	var keys []string
	typed := ""
	for _, r := range rules {
		if r.Key == setup.TypedKey {
			typed = r.Words
		} else {
			keys = append(keys, r.Key)
		}
	}
	slices.Sort(keys)
	return slices.Equal(keys, slices.Sorted(slices.Values(shown.Chips))) && typed == shown.Typed
}

func setupRecord(r *store.SetupRecord, level string) protocol.SetupRecord {
	out := protocol.SetupRecord{Version: r.Version, FormVersion: r.FormVersion, Path: r.Path, Outcome: r.Outcome, Level: level,
		Chips: r.Chips, Offers: r.Offers, Via: r.Via, Device: r.Device,
		ShownAt: r.ShownAt.UTC().Format(time.RFC3339), ChangedAt: r.ChangedAt.UTC().Format(time.RFC3339)}
	if r.AnsweredAt != nil {
		out.AnsweredAt = r.AnsweredAt.UTC().Format(time.RFC3339)
	}
	return out
}

func (s *Server) assistantSetupGet(ctx context.Context, member domain.MemberID, _ json.RawMessage) (any, *protocol.Error) {
	x, perr := s.readSetup(ctx, member, protocol.MethodAssistantSetupGet)
	if perr != nil {
		return nil, perr
	}
	return x.form, nil
}

// setupOutcomeFits reports whether outcome may follow the member's record
// on their path.
func setupOutcomeFits(outcome, path string, r *store.SetupRecord) bool {
	switch outcome {
	case protocol.SetupAnswered:
		return true
	case protocol.SetupShown, protocol.SetupDefaults:
		return path == store.SetupPathNew && (r == nil && outcome == protocol.SetupShown ||
			r != nil && (r.Outcome == protocol.SetupShown || r.Outcome == protocol.SetupDefaults))
	case protocol.SetupCardShown:
		return path == store.SetupPathExisting && r == nil
	case protocol.SetupKept:
		return path == store.SetupPathExisting && (r == nil || r.Outcome == protocol.SetupCardShown || r.Outcome == protocol.SetupKept)
	}
	return false
}

func (s *Server) assistantSetupSave(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodAssistantSetupSave
	if !s.cfg.CarryAnswers {
		return nil, setupOff(method)
	}
	if perr := s.setupDevice(ctx, method); perr != nil {
		return nil, perr
	}
	p, perr := decodeLaunchParams[protocol.SetupSaveParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.FormVersion != setup.FormVersion {
		return nil, invalidParams(fmt.Sprintf("%s: form version %d is not offered; reload the setup questions", method, p.FormVersion))
	}
	x, perr := s.readSetup(ctx, member, method)
	if perr != nil {
		return nil, perr
	}
	path := store.SetupPathNew
	if x.existing {
		path = store.SetupPathExisting
	}
	if !setupOutcomeFits(p.Outcome, path, x.record) {
		return nil, invalidParams(fmt.Sprintf("%s: %s does not apply to this member's setup", method, p.Outcome))
	}
	save := store.SetupSave{Member: member, BaseVersion: p.BaseVersion, FormVersion: setup.FormVersion, Path: path, Outcome: p.Outcome,
		Wording: setup.Wording(x.form), Digest: x.form.Digest, Writer: grantWriter(ctx, member), At: time.Now()}
	switch p.Outcome {
	case protocol.SetupAnswered:
		if p.Answers == nil {
			return nil, invalidParams(method + ": answers are required to save the setup")
		}
		if p.RulesDigest != x.form.RulesDigest {
			return protocol.SetupSaveResult{State: protocol.SetupStateConflict, Record: recordOrEmpty(x), Form: &x.form}, nil
		}
		answers := unlocked(*p.Answers, x.form.Locked)
		rules, err := setup.Rules(answers)
		if err != nil {
			return nil, invalidParams(method + ": " + err.Error())
		}
		if !x.wiring.RulesLive() {
			if len(rules) > 0 {
				return nil, invalidParams(method + ": this server does not check Ask me first rules, so none can be saved")
			}
			rules = nil
		}
		same := sameAnswers(rules, unlocked(x.form.Prefill, x.form.Locked))
		if !same && x.wiring.RulesLive() && !x.wiring.RulesWritable() {
			return nil, invalidParams(method + ": " + errMemoryOff.Error())
		}
		if same {
			rules = nil
		} else {
			save.Seen = x.seen
		}
		save.Locked = map[string]string{}
		for key, l := range x.form.Locked {
			save.Locked[key] = l.Rule
			if key != setup.TypedKey && l.Why == protocol.SetupLockKept {
				save.Chips = append(save.Chips, key)
			}
		}
		// A level the member already has is not applied again: applying
		// rewrites each workspace's grant, one set another way included.
		if p.Answers.Level != x.level {
			l := setup.Level(p.Answers.Level, p.LevelVersion, x.form.Steps, "setup", fmt.Sprintf("setup:v%d:q2", setup.FormVersion))
			save.Level = &l
		}
		save.Rules = rules
		for _, r := range rules {
			if r.Key != setup.TypedKey {
				save.Chips = append(save.Chips, r.Key)
			}
		}
	case protocol.SetupShown:
		// The default applies only to a member with no level: one set in
		// Settings before the first show stays.
		if x.record == nil && x.level == "" {
			l := setup.Level(x.form.Prefill.Level, p.LevelVersion, x.form.Steps, "setup_defaults", fmt.Sprintf("setup:v%d:q2", setup.FormVersion))
			save.Level = &l
		}
	}
	if p.Digest != x.form.Digest {
		return protocol.SetupSaveResult{State: protocol.SetupStateFormChanged, Record: recordOrEmpty(x), Form: &x.form}, nil
	}
	if save.Level != nil && p.LevelVersion != x.levelVer {
		return protocol.SetupSaveResult{State: protocol.SetupStateConflict, Record: recordOrEmpty(x), Form: &x.form}, nil
	}
	saved, err := x.st.SaveAssistantSetup(ctx, x.wiring, save)
	if errors.Is(err, store.ErrSetupConflict) {
		again, perr := s.readSetup(ctx, member, method)
		if perr != nil {
			return nil, perr
		}
		return protocol.SetupSaveResult{State: protocol.SetupStateConflict, Record: recordOrEmpty(again), Form: &again.form}, nil
	}
	if err != nil {
		return nil, rpcError(fmt.Errorf("%s: %w", method, err))
	}
	level := x.level
	if save.Level != nil {
		level = save.Level.Level
	}
	return protocol.SetupSaveResult{State: protocol.SetupStateSaved, Record: setupRecord(saved, level)}, nil
}

func recordOrEmpty(x *setupState) protocol.SetupRecord {
	if x.form.Record != nil {
		return *x.form.Record
	}
	return protocol.SetupRecord{Chips: []string{}}
}

// allowedLevel is the highest level the form leaves enabled.
func allowedLevel(f protocol.SetupForm) string {
	for _, l := range []string{setup.LevelCarry, setup.LevelMoving, setup.LevelRoutine} {
		if !setup.Disabled(f, l) {
			return l
		}
	}
	return setup.LevelAsk
}
