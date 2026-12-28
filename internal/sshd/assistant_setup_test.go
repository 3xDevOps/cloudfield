package sshd

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/setup"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/push"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// fakeSetupTx stands in for the level store and the rules store. Its
// writes are audit entries in the caller's transaction, so a rollback
// takes them back and its reads see only what committed.
type fakeSetupTx struct {
	db                  *store.DB
	levelErr, ruleErr   error
	offErr              error
	workspaces          int
	caps                []setup.WorkspaceCap
	words               map[string]string
	levelCalls, ruleIDs []string
	levelWords          []string
	carry               map[string]carryCheck
	carryCalls          int
	// memoryOff is a server that checks rules but takes no new ones.
	memoryOff bool
	// offRules are rules turned off, by the setup or in Settings > Rules.
	offRules map[string]bool
	// keptRules are restrictions the member kept.
	keptRules map[string]bool
	// editedRules are rules the member edited in Settings > Rules.
	editedRules map[string]bool
	// outside is a level version written outside the setup, as from
	// Settings; 0 for none.
	outside int
}

func (f *fakeSetupTx) ApplyLevel(ctx context.Context, tx *sql.Tx, m domain.MemberID, l store.SetupLevel, w store.GrantWriter) (int, error) {
	f.levelCalls = append(f.levelCalls, l.Level)
	f.levelWords = append(f.levelWords, l.Words)
	if f.levelErr != nil {
		return 0, f.levelErr
	}
	_, version, err := f.MemberLevel(ctx, m)
	if err != nil {
		return 0, err
	}
	// As SetupTx.ApplyLevel requires: base 0 is a first save, refused once a
	// level is saved.
	if l.BaseVersion != version {
		return 0, store.ErrConflict
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit (ts, member_id, via, method, target, code, security, grant_version) VALUES (?, ?, ?, 'fake.level', ?, 0, 0, ?)`,
		time.Now().UnixNano(), m, w.Via, l.Level, version+1)
	return version + 1, err
}

func (f *fakeSetupTx) AddRule(ctx context.Context, tx *sql.Tx, m domain.MemberID, r store.SetupRule, w store.GrantWriter) (string, error) {
	if f.ruleErr != nil {
		return "", f.ruleErr
	}
	id := "rule-" + r.Key + "-" + r.Words
	f.words[id] = r.Words
	f.ruleIDs = append(f.ruleIDs, id)
	_, err := tx.ExecContext(ctx, `INSERT INTO audit (ts, member_id, via, method, target, code, security) VALUES (?, ?, ?, 'fake.rule', ?, 0, 0)`, time.Now().UnixNano(), m, w.Via, id)
	return id, err
}

func (f *fakeSetupTx) RuleOff(ctx context.Context, tx *sql.Tx, m domain.MemberID, id string, w store.GrantWriter) error {
	if f.offErr != nil {
		return f.offErr
	}
	f.offRules[id] = true
	_, err := tx.ExecContext(ctx, `INSERT INTO audit (ts, member_id, via, method, target, code, security) VALUES (?, ?, ?, 'fake.rule_off', ?, 0, 0)`, time.Now().UnixNano(), m, w.Via, id)
	return err
}

func (f *fakeSetupTx) MemberLevel(ctx context.Context, m domain.MemberID) (string, int, error) {
	entries, err := f.db.ListAudit(ctx, store.AuditQuery{Member: m, Method: "fake.level", Limit: 1})
	if err != nil || len(entries) == 0 && f.outside == 0 {
		return "", 0, err
	}
	if f.outside > 0 {
		return setup.LevelRoutine, f.outside, nil
	}
	return entries[0].Target, entries[0].GrantVersion, nil
}

func (f *fakeSetupTx) RuleState(_ context.Context, _ domain.MemberID, id string) (store.RuleSeen, error) {
	state := "active"
	switch {
	case f.editedRules[id]:
		state = "superseded"
	case f.offRules[id]:
		state = "off"
	}
	return store.RuleSeen{Words: f.words[id], State: state, Held: f.keptRules[id]}, nil
}

func (f *fakeSetupTx) RuleSeen(ctx context.Context, _ *sql.Tx, m domain.MemberID, id string) (store.RuleSeen, error) {
	return f.RuleState(ctx, m, id)
}

func (f *fakeSetupTx) SetupCaps(context.Context, domain.MemberID) (int, []setup.WorkspaceCap, error) {
	return f.workspaces, f.caps, nil
}

func (f *fakeSetupTx) AnswersPerDay(context.Context, domain.MemberID) (int, error) { return 40, nil }

// carryCheck is what the fake check answers for one agent.
type carryCheck struct {
	reason reason.Reason
	detail string
	err    error
}

func (f *fakeSetupTx) RulesWritable() bool { return !f.memoryOff }

func (f *fakeSetupTx) CarryReason(_ context.Context, _ domain.MemberID, agent string) (reason.Reason, string, error) {
	f.carryCalls++
	c := f.carry[agent]
	return c.reason, c.detail, c.err
}

// setupAssistant is a signed-in Assistant whose status the test sets.
type setupAssistant struct {
	AssistantService
	status *protocol.AssistantStatus
}

func (a setupAssistant) Status(context.Context, domain.MemberID) (protocol.AssistantStatus, error) {
	return *a.status, nil
}

// countingPush fails nothing and counts every notice the server informs.
type countingPush struct {
	PushService
	informed *int
}

func (p countingPush) Inform(context.Context, domain.MemberID, string, push.Notice) (error, error) {
	*p.informed++
	return nil, nil
}

func (countingPush) Active(domain.MemberID) {}

type setupEnv struct {
	e        *testEnv
	fake     *fakeSetupTx
	status   *protocol.AssistantStatus
	informed *int
	dev      domain.DeviceID
}

func newSetupEnv(t *testing.T, on bool) *setupEnv {
	t.Helper()
	return newSetupEnvWith(t, on, nil)
}

func newSetupEnvWith(t *testing.T, on bool, mod func(*Config)) *setupEnv {
	t.Helper()
	se := &setupEnv{status: &protocol.AssistantStatus{State: protocol.AssistantStateIdle, UseAssistant: true}, informed: new(int)}
	se.fake = &fakeSetupTx{workspaces: 1, words: map[string]string{}, offRules: map[string]bool{}, keptRules: map[string]bool{}, editedRules: map[string]bool{}}
	se.e = newTestEnv(t, func(c *Config) {
		if mod != nil {
			mod(c)
		}
		c.CarryAnswers = on
		c.Setup = se.fake
		c.Services.Assistant = setupAssistant{status: se.status}
		c.Services.Push = countingPush{informed: se.informed}
	})
	se.fake.db = se.e.db
	se.dev = registerSetupDevice(t, se.e, se.e.member.ID)
	return se
}

// registerSetupDevice signs a made-up device in for m and returns its id.
func registerSetupDevice(t *testing.T, e *testEnv, m domain.MemberID) domain.DeviceID {
	t.Helper()
	const label = "laptop"
	ctx := context.Background()
	ids := identities(t, e)
	subject := "setup-" + label + "-" + string(m)
	if err := ids.BindIdentity(ctx, &domain.Identity{Member: m, Provider: "github", Subject: subject, Login: "ada-" + label}); err != nil {
		t.Fatal(err)
	}
	dev := &domain.Device{Member: m, Provider: "github", Subject: subject, Credential: edgeproto.DeviceKeyLine(newSigner(t).PublicKey()),
		Label: label, Status: domain.DeviceApproved}
	if err := ids.RegisterDevice(ctx, dev); err != nil {
		t.Fatal(err)
	}
	return dev.ID
}

// device is a call from the member's own signed-in device.
func (se *setupEnv) device(m domain.MemberID) context.Context {
	return context.WithValue(context.Background(), connIdentityKey{}, connIdentity{member: m, device: se.dev})
}

func (se *setupEnv) get(t *testing.T, m domain.MemberID) protocol.SetupForm {
	t.Helper()
	raw, perr := se.e.srv.dispatch(se.device(m), m, protocol.MethodAssistantSetupGet, nil)
	if perr != nil {
		t.Fatalf("assistant.setup.get: %v", perr)
	}
	var f protocol.SetupForm
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func (se *setupEnv) save(ctx context.Context, m domain.MemberID, params string) (protocol.SetupSaveResult, *protocol.Error) {
	raw, perr := se.e.srv.dispatch(ctx, m, protocol.MethodAssistantSetupSave, json.RawMessage(params))
	var res protocol.SetupSaveResult
	if perr == nil {
		_ = json.Unmarshal(raw, &res)
	}
	return res, perr
}

func saveParams(f protocol.SetupForm, base int, outcome string, answers *protocol.SetupAnswers) string {
	b, _ := json.Marshal(protocol.SetupSaveParams{FormVersion: f.FormVersion, Digest: f.Digest, BaseVersion: base,
		LevelVersion: f.LevelVersion, Outcome: outcome, Answers: answers, RulesDigest: f.RulesDigest})
	return string(b)
}

// written is everything the setup wrote for m: its record and the fake
// writers' entries.
func (se *setupEnv) written(t *testing.T, m domain.MemberID) string {
	t.Helper()
	ctx := context.Background()
	var out []string
	if r, err := se.e.db.AssistantSetup(ctx, m); err == nil {
		out = append(out, "record "+r.Outcome)
	} else if !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	entries, err := se.e.db.ListAudit(ctx, store.AuditQuery{Member: m, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		// The refusal of a call is audited too, with its code; only the
		// store's own entry names a save's outcome.
		if strings.HasPrefix(e.Method, "fake.") || e.Method == store.AuditSetupSave && e.Code == 0 {
			out = append(out, e.Method+" "+strings.TrimSuffix(e.Target, " device "+string(se.dev)))
		}
	}
	return strings.Join(out, "; ")
}

func (se *setupEnv) attention(t *testing.T, m domain.MemberID) string {
	t.Helper()
	raw, perr := se.e.srv.dispatch(se.device(m), m, protocol.MethodAttentionList, nil)
	if perr != nil {
		t.Fatalf("attention.list: %v", perr)
	}
	return string(raw)
}

func existingMember(t *testing.T, se *setupEnv, m domain.MemberID) {
	t.Helper()
	ctx := context.Background()
	settings, err := se.e.db.AssistantSettings(ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	settings.ApprovalChosen = true
	if err := se.e.db.PutAssistantSettings(ctx, m, settings); err != nil {
		t.Fatal(err)
	}
}

// TestSetupSaveGateWalk walks every outcome of assistant.setup.save: what
// it writes (nothing on every outcome but saved), what it returns, and
// that no outcome raises a push or a Needs you item.
func TestSetupSaveGateWalk(t *testing.T) {
	t.Parallel()
	carry := &protocol.SetupAnswers{Level: setup.LevelCarry, Chips: []string{"ci"}}
	type outcome struct {
		name    string
		off     bool
		prepare func(t *testing.T, se *setupEnv, m domain.MemberID) (context.Context, string)
		state   string // saved, conflict, form_changed; "" for a refusal
		code    int
		message string
		writes  string
	}
	fresh := func(outcome string, answers *protocol.SetupAnswers) func(*testing.T, *setupEnv, domain.MemberID) (context.Context, string) {
		return func(t *testing.T, se *setupEnv, m domain.MemberID) (context.Context, string) {
			return se.device(m), saveParams(se.get(t, m), 0, outcome, answers)
		}
	}
	for _, tc := range []outcome{
		{name: "saved: new member's first show records the offer and no level", prepare: fresh("shown", nil), state: "saved",
			writes: "record shown; assistant.setup.save shown"},
		{name: "saved: new member answers", prepare: fresh("answered", carry), state: "saved",
			writes: "record answered; assistant.setup.save answered carry rules [rule-ci-Ask me first about CI changes]; fake.rule rule-ci-Ask me first about CI changes; fake.level carry"},
		{name: "saved: existing member sees the card", prepare: func(t *testing.T, se *setupEnv, m domain.MemberID) (context.Context, string) {
			existingMember(t, se, m)
			return se.device(m), saveParams(se.get(t, m), 0, "card_shown", nil)
		}, state: "saved", writes: "record card_shown; assistant.setup.save card_shown"},
		{name: "saved: existing member keeps settings", prepare: func(t *testing.T, se *setupEnv, m domain.MemberID) (context.Context, string) {
			existingMember(t, se, m)
			return se.device(m), saveParams(se.get(t, m), 0, "kept", nil)
		}, state: "saved", writes: "record kept; assistant.setup.save kept"},
		{name: "saved: existing member answers", prepare: func(t *testing.T, se *setupEnv, m domain.MemberID) (context.Context, string) {
			existingMember(t, se, m)
			return se.device(m), saveParams(se.get(t, m), 0, "answered", &protocol.SetupAnswers{Level: setup.LevelAsk})
		}, state: "saved", writes: "record answered; assistant.setup.save answered ask_everything; fake.level ask_everything"},
		{name: "held: saved while the Assistant is off", prepare: func(t *testing.T, se *setupEnv, m domain.MemberID) (context.Context, string) {
			se.status.UseAssistant = false
			f := se.get(t, m)
			if !f.AssistantOff {
				t.Fatal("form with the Assistant off: assistant_off unset")
			}
			return se.device(m), saveParams(f, 0, "answered", carry)
		}, state: "saved",
			writes: "record answered; assistant.setup.save answered carry rules [rule-ci-Ask me first about CI changes]; fake.rule rule-ci-Ask me first about CI changes; fake.level carry"},
		{name: "conflict: setup version", prepare: func(t *testing.T, se *setupEnv, m domain.MemberID) (context.Context, string) {
			f := se.get(t, m)
			if _, perr := se.save(se.device(m), m, saveParams(f, 0, "shown", nil)); perr != nil {
				t.Fatal(perr)
			}
			return se.device(m), saveParams(f, 0, "answered", carry)
		}, state: "conflict", writes: "record shown; assistant.setup.save shown"},
		{name: "conflict: level version", prepare: func(t *testing.T, se *setupEnv, m domain.MemberID) (context.Context, string) {
			if _, perr := se.save(se.device(m), m, saveParams(se.get(t, m), 0, "shown", nil)); perr != nil {
				t.Fatal(perr)
			}
			f := se.get(t, m)
			se.fake.outside = 2 // the level changed from Settings since the form was read
			return se.device(m), saveParams(f, 1, "answered", carry)
		}, state: "conflict", writes: "record shown; assistant.setup.save shown"},
		{name: "conflict: a level saved in Settings before the first save", prepare: func(t *testing.T, se *setupEnv, m domain.MemberID) (context.Context, string) {
			f := se.get(t, m)
			se.fake.outside = 1
			return se.device(m), saveParams(f, 0, "answered", carry)
		}, state: "conflict"},
		{name: "saved: defaults after the first show", prepare: func(t *testing.T, se *setupEnv, m domain.MemberID) (context.Context, string) {
			if _, perr := se.save(se.device(m), m, saveParams(se.get(t, m), 0, "shown", nil)); perr != nil {
				t.Fatal(perr)
			}
			return se.device(m), saveParams(se.get(t, m), 1, "defaults", nil)
		}, state: "saved", writes: "record defaults; assistant.setup.save defaults carry; fake.level carry; assistant.setup.save shown"},
		{name: "saved: an unticked chip turns its rule off", prepare: func(t *testing.T, se *setupEnv, m domain.MemberID) (context.Context, string) {
			if _, perr := se.save(se.device(m), m, saveParams(se.get(t, m), 0, "answered", carry)); perr != nil {
				t.Fatal(perr)
			}
			return se.device(m), saveParams(se.get(t, m), 1, "answered", &protocol.SetupAnswers{Level: setup.LevelCarry, Chips: []string{}})
		}, state: "saved", writes: "record answered; assistant.setup.save answered; fake.rule_off rule-ci-Ask me first about CI changes; " +
			"assistant.setup.save answered carry rules [rule-ci-Ask me first about CI changes]; fake.rule rule-ci-Ask me first about CI changes; fake.level carry"},
		{name: "error: turning a rule off fails", prepare: func(t *testing.T, se *setupEnv, m domain.MemberID) (context.Context, string) {
			if _, perr := se.save(se.device(m), m, saveParams(se.get(t, m), 0, "answered", carry)); perr != nil {
				t.Fatal(perr)
			}
			se.fake.offErr = errors.New("rule store down")
			return se.device(m), saveParams(se.get(t, m), 1, "answered", &protocol.SetupAnswers{Level: setup.LevelCarry, Chips: []string{}})
		}, code: protocol.CodeInternal, message: "rule store down"},
		{name: "form_changed: a cap set while the form was open", prepare: func(t *testing.T, se *setupEnv, m domain.MemberID) (context.Context, string) {
			f := se.get(t, m)
			se.fake.workspaces = 2
			se.fake.caps = []setup.WorkspaceCap{{Workspace: "web", Level: setup.LevelRoutine, By: "Mara", Admins: []string{"Mara"}}}
			return se.device(m), saveParams(f, 0, "answered", carry)
		}, state: "form_changed"},
		{name: "refused: the Assistant's socket", prepare: fresh("answered", carry), code: protocol.CodeDenied, message: "only you can change"},
		{name: "refused: a connector", prepare: fresh("answered", carry), code: protocol.CodeDenied},
		{name: "saved: a level above the team's limit in every workspace", prepare: func(t *testing.T, se *setupEnv, m domain.MemberID) (context.Context, string) {
			se.fake.caps = []setup.WorkspaceCap{{Workspace: "web", Level: setup.LevelRoutine, By: "Mara", Admins: []string{"Mara"}}}
			return se.device(m), saveParams(se.get(t, m), 0, "answered", carry)
		}, state: "saved", writes: "record answered; assistant.setup.save answered carry rules [rule-ci-Ask me first about CI changes]; fake.rule rule-ci-Ask me first about CI changes; fake.level carry"},
		{name: "refused: unknown option", prepare: fresh("answered", &protocol.SetupAnswers{Level: setup.LevelCarry, Chips: []string{"docs"}}),
			code: protocol.CodeInvalidParams, message: "assistant.setup.save: unknown option docs for question q3"},
		{name: "refused: outcome for path", prepare: fresh("kept", nil), code: protocol.CodeInvalidParams,
			message: "assistant.setup.save: kept does not apply to this member's setup"},
		{name: "refused: form version", prepare: func(t *testing.T, se *setupEnv, m domain.MemberID) (context.Context, string) {
			f := se.get(t, m)
			f.FormVersion = 2
			return se.device(m), saveParams(f, 0, "answered", carry)
		}, code: protocol.CodeInvalidParams, message: "assistant.setup.save: form version 2 is not offered; reload the setup questions"},
		{name: "refused: unknown field", prepare: func(t *testing.T, se *setupEnv, m domain.MemberID) (context.Context, string) {
			p := saveParams(se.get(t, m), 0, "answered", carry)
			return se.device(m), strings.TrimSuffix(p, "}") + `,"step":2}`
		}, code: protocol.CodeInvalidParams, message: "step"},
		{name: "error: the level writer fails", prepare: func(t *testing.T, se *setupEnv, m domain.MemberID) (context.Context, string) {
			se.fake.levelErr = errors.New("level store down")
			return se.device(m), saveParams(se.get(t, m), 0, "answered", carry)
		}, code: protocol.CodeInternal, message: "level store down"},
		{name: "error: the rule writer fails after the level", prepare: func(t *testing.T, se *setupEnv, m domain.MemberID) (context.Context, string) {
			se.fake.ruleErr = errors.New("rule store down")
			return se.device(m), saveParams(se.get(t, m), 0, "answered", carry)
		}, code: protocol.CodeInternal, message: "rule store down"},
		{name: "switched off", off: true, prepare: func(t *testing.T, se *setupEnv, m domain.MemberID) (context.Context, string) {
			return se.device(m), `{"form_version":1,"outcome":"answered","answers":{"level":"carry","chips":[]}}`
		}, code: protocol.CodeUnavailable, message: "assistant.setup.save: the setup questions are off on this server (assistant-carry-answers)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			se := newSetupEnv(t, !tc.off)
			m := se.e.member.ID
			before := se.attention(t, m)
			ctx, params := tc.prepare(t, se, m)
			wroteBefore := se.written(t, m)
			var (
				res  protocol.SetupSaveResult
				perr *protocol.Error
			)
			switch {
			case strings.HasPrefix(tc.name, "refused: the Assistant"):
				var raw json.RawMessage
				raw, perr = se.e.srv.AssistantLocal(m).Call(context.Background(), protocol.MethodAssistantSetupSave, json.RawMessage(params))
				_ = json.Unmarshal(raw, &res)
			case strings.HasPrefix(tc.name, "refused: a connector"):
				var raw json.RawMessage
				raw, perr = se.e.srv.ConnectorLocal(ConnectorGrant{Member: m, Device: se.dev}, "conn-1", "client-1", nil).
					Call(context.Background(), protocol.MethodAssistantSetupSave, json.RawMessage(params))
				_ = json.Unmarshal(raw, &res)
			default:
				res, perr = se.save(ctx, m, params)
			}
			if tc.state == "" {
				if perr == nil || perr.Code != tc.code || !strings.Contains(perr.Message, tc.message) {
					t.Fatalf("save = %+v, %v; want code %d with %q", res, perr, tc.code, tc.message)
				}
			} else if perr != nil || res.State != tc.state {
				t.Fatalf("save = %+v, %v; want state %s", res, perr, tc.state)
			}
			wrote := se.written(t, m)
			if tc.state == "saved" {
				if wrote != tc.writes {
					t.Fatalf("written = %q\nwant      %q", wrote, tc.writes)
				}
			} else if wrote != wroteBefore {
				t.Fatalf("written = %q, want unchanged %q", wrote, wroteBefore)
			}
			if tc.state == "conflict" && (res.Form == nil || res.Form.Record != nil && res.Record.Outcome != res.Form.Record.Outcome) {
				t.Fatalf("conflict = %+v, want the stored record and the current form", res)
			}
			if tc.state == "form_changed" && (res.Form == nil || res.Form.Questions[0].Options[0].Cap == nil) {
				t.Fatalf("form_changed = %+v, want the new form with the cap", res)
			}
			if strings.HasPrefix(tc.name, "held") && (se.status.UseAssistant || !se.get(t, m).AssistantOff) {
				t.Fatal("a save while the Assistant is off turned it on")
			}
			if *se.informed != 0 {
				t.Fatalf("pushes = %d, want none", *se.informed)
			}
			if after := se.attention(t, m); after != before {
				t.Fatalf("attention.list changed:\n%s\n%s", before, after)
			}
		})
	}
}

// TestDeviceLessSetupCannotWiden: a save with no signed-in device behind
// it, as from the tailnet dashboard's in-process client, writes nothing.
func TestDeviceLessSetupCannotWiden(t *testing.T) {
	t.Parallel()
	se := newSetupEnv(t, true)
	m := se.e.member.ID
	f := se.get(t, m)
	for _, ctx := range []context.Context{
		context.Background(),
		context.WithValue(context.Background(), connIdentityKey{}, connIdentity{member: m}),
		context.WithValue(context.Background(), connIdentityKey{}, connIdentity{member: m, device: se.dev, edgeSignIn: true}),
	} {
		for _, outcome := range []string{"shown", "defaults", "answered"} {
			_, perr := se.save(ctx, m, saveParams(f, 0, outcome, &protocol.SetupAnswers{Level: setup.LevelCarry}))
			if perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "signed-in device") {
				t.Fatalf("%s without a device = %v, want refused", outcome, perr)
			}
		}
	}
	if got := se.written(t, m); got != "" {
		t.Fatalf("written = %q, want nothing", got)
	}
	raw, perr := se.e.srv.dispatch(context.Background(), m, protocol.MethodAssistantSetupGet, nil)
	var offered protocol.SetupForm
	if perr != nil || json.Unmarshal(raw, &offered) != nil || offered.Offer != protocol.SetupOfferNone {
		t.Fatalf("get without a device = %s, %v; want offer none, so the panel shows no form it cannot save", raw, perr)
	}
}

// TestSetupStaleLevelVersionIsAConflict: a level saved in Settings after
// the form was read turns the form's save into a conflict, even from a
// form that showed no level.
func TestSetupStaleLevelVersionIsAConflict(t *testing.T) {
	t.Parallel()
	se := newSetupEnv(t, true)
	m := se.e.member.ID
	existingMember(t, se, m)
	f := se.get(t, m)
	if f.LevelVersion != 0 || f.Offer != protocol.SetupOfferCard {
		t.Fatalf("form = %+v, want the card with no level", f)
	}
	se.fake.outside = 1
	res, perr := se.save(se.device(m), m, saveParams(f, 0, "answered", &protocol.SetupAnswers{Level: setup.LevelMoving}))
	if perr != nil || res.State != protocol.SetupStateConflict {
		t.Fatalf("save on a stale level version = %+v, %v; want a conflict", res, perr)
	}
	if got := se.written(t, m); got != "" || len(se.fake.levelCalls) != 0 {
		t.Fatalf("written = %q, levels %v; want nothing", got, se.fake.levelCalls)
	}
}

// TestSetupDefaultsKeepsALevelSetInSettings: Use defaults applies the
// default only to a member with no level.
func TestSetupDefaultsKeepsALevelSetInSettings(t *testing.T) {
	t.Parallel()
	se := newSetupEnv(t, true)
	m := se.e.member.ID
	se.fake.outside = 1
	f := se.get(t, m)
	res, perr := se.save(se.device(m), m, saveParams(f, 0, "shown", nil))
	if perr != nil || res.State != protocol.SetupStateSaved || res.Record.Outcome != protocol.SetupShown {
		t.Fatalf("shown = %+v, %v", res, perr)
	}
	f = se.get(t, m)
	if res, perr = se.save(se.device(m), m, saveParams(f, 1, "defaults", nil)); perr != nil || res.State != protocol.SetupStateSaved {
		t.Fatalf("defaults = %+v, %v", res, perr)
	}
	if len(se.fake.levelCalls) != 0 {
		t.Fatalf("levels applied = %v, want the Settings level kept", se.fake.levelCalls)
	}
}

// TestSetupDefaultsAppliesDefaultLevel: a show records the offer and
// changes no level or setup time; Use defaults sets both, applies the default level with the steps
// on, a second show leaves it, and the form is offered twice, then never
// by itself again.
func TestSetupDefaultsAppliesDefaultLevel(t *testing.T) {
	t.Parallel()
	se := newSetupEnv(t, true)
	m := se.e.member.ID
	f := se.get(t, m)
	if f.Offer != protocol.SetupOfferForm || f.Prefill.Level != setup.LevelCarry || len(f.Summary) != 1 {
		t.Fatalf("first form = %+v", f)
	}
	res, perr := se.save(se.device(m), m, saveParams(f, 0, "shown", nil))
	if perr != nil || res.State != "saved" || res.Record.Level != "" || res.Record.Offers != 1 || res.Record.SetUpAt != "" || len(se.fake.levelCalls) != 0 {
		t.Fatalf("shown = %+v, %v, levels %v; want the offer recorded and no level", res, perr, se.fake.levelCalls)
	}
	f = se.get(t, m)
	if res, perr = se.save(se.device(m), m, saveParams(f, 1, "defaults", nil)); perr != nil || res.Record.Outcome != "defaults" || res.Record.Level != setup.LevelCarry || res.Record.SetUpAt == "" {
		t.Fatalf("defaults = %+v, %v", res, perr)
	}
	if f = se.get(t, m); f.Offer != protocol.SetupOfferForm || f.Record.Outcome != "defaults" {
		t.Fatalf("second visit offer = %q, want the form once more", f.Offer)
	}
	if res, perr = se.save(se.device(m), m, saveParams(f, 2, "shown", nil)); perr != nil || res.Record.Offers != 2 {
		t.Fatalf("second shown = %+v, %v", res, perr)
	}
	if f = se.get(t, m); f.Offer != protocol.SetupOfferNone {
		t.Fatalf("third visit offer = %q, want none", f.Offer)
	}
	if strings.Join(se.fake.levelCalls, ",") != "carry" {
		t.Fatalf("levels applied = %v, want the default once", se.fake.levelCalls)
	}
}

// TestSetupExistingMemberKeepsSettings: a member who used the Assistant
// before gets the card with a prefill from their settings; keep writes
// only the record, no level and no rule.
func TestSetupExistingMemberKeepsSettings(t *testing.T) {
	t.Parallel()
	se := newSetupEnv(t, true)
	m := se.e.member.ID
	existingMember(t, se, m)
	se.status.AutoApprove = true
	f := se.get(t, m)
	if f.Offer != protocol.SetupOfferCard || f.Prefill.Level != setup.LevelMoving {
		t.Fatalf("existing member's form = offer %q, prefill %+v; want the card and moving", f.Offer, f.Prefill)
	}
	if _, perr := se.save(se.device(m), m, saveParams(f, 0, "card_shown", nil)); perr != nil {
		t.Fatal(perr)
	}
	if res, perr := se.save(se.device(m), m, saveParams(se.get(t, m), 1, "kept", nil)); perr != nil || res.Record.Outcome != "kept" {
		t.Fatalf("kept = %+v, %v", res, perr)
	}
	if got := se.written(t, m); got != "record kept; assistant.setup.save kept; assistant.setup.save card_shown" {
		t.Fatalf("written = %q, want the record alone", got)
	}
	if f = se.get(t, m); f.Offer != protocol.SetupOfferNone {
		t.Fatalf("offer after kept = %q", f.Offer)
	}
}

// TestSetupNeverOpenedMemberHasNoChange: with the option on, a member who
// never calls an assistant method has no record, no level, and the same
// attention list as with it off.
func TestSetupNeverOpenedMemberHasNoChange(t *testing.T) {
	t.Parallel()
	on, off := newSetupEnv(t, true), newSetupEnv(t, false)
	for _, se := range []*setupEnv{on, off} {
		m := se.e.member.ID
		if got := se.written(t, m); got != "" {
			t.Fatalf("written = %q, want nothing", got)
		}
		if lv, ver, err := se.fake.MemberLevel(context.Background(), m); err != nil || lv != "" || ver != 0 {
			t.Fatalf("level = %q %d %v, want none", lv, ver, err)
		}
	}
	var a, b protocol.AttentionListResult
	if err := json.Unmarshal([]byte(on.attention(t, on.e.member.ID)), &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(off.attention(t, off.e.member.ID)), &b); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a.Items, b.Items) {
		t.Fatalf("attention with the option on = %+v, off = %+v", a.Items, b.Items)
	}
	// The same store served again with the option on, as after a restart
	// that turns it on: still nothing for a member who never opens it.
	before := off.attention(t, off.e.member.ID)
	off.e.srv.cfg.CarryAnswers = true
	if got := off.written(t, off.e.member.ID); got != "" {
		t.Fatalf("written after the option came on = %q, want nothing", got)
	}
	if after := off.attention(t, off.e.member.ID); after != before {
		t.Fatalf("attention.list changed when the option came on:\n%s\n%s", before, after)
	}
	off.e.srv.cfg.CarryAnswers = false
	if _, perr := off.e.srv.dispatch(off.device(off.e.member.ID), off.e.member.ID, protocol.MethodAssistantSetupGet, nil); perr == nil ||
		perr.Code != protocol.CodeUnavailable {
		t.Fatalf("assistant.setup.get with the option off = %v, want refused", perr)
	}
}

// TestCarryAnswersFeatureInServerInfo: server.info lists the feature only
// while the option is on.
func TestCarryAnswersFeatureInServerInfo(t *testing.T) {
	t.Parallel()
	for _, on := range []bool{true, false} {
		se := newSetupEnv(t, on)
		raw, perr := se.e.srv.dispatch(context.Background(), se.e.member.ID, protocol.MethodServerInfo, nil)
		var info protocol.ServerInfoResult
		if perr != nil || json.Unmarshal(raw, &info) != nil {
			t.Fatalf("server.info: %v", perr)
		}
		if got := strings.Contains(strings.Join(info.Features, " "), protocol.FeatureCarryAnswers); got != on {
			t.Fatalf("feature listed = %t with the option %t", got, on)
		}
	}
}

// TestSetupDeviceIsReadAgain: the device behind a save is read again at
// the call, so one revoked, or a direct one whose lease ran out, saves
// nothing and is offered nothing.
func TestSetupDeviceIsReadAgain(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		direct bool
		spoil  func(t *testing.T, se *setupEnv)
	}{
		{name: "revoked", spoil: func(t *testing.T, se *setupEnv) {
			if err := identities(t, se.e).RevokeDevice(context.Background(), se.dev, domain.DeviceApproved); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "lease ran out", direct: true, spoil: func(t *testing.T, se *setupEnv) {
			if err := se.e.db.TouchDevice(context.Background(), se.dev, time.Now().Add(-2*deviceLease)); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			se := newSetupEnv(t, true)
			m := se.e.member.ID
			ctx := context.WithValue(context.Background(), connIdentityKey{}, connIdentity{member: m, device: se.dev, direct: tc.direct})
			f := se.get(t, m)
			if f.Offer != protocol.SetupOfferForm {
				t.Fatalf("offer from a live device = %q, want form", f.Offer)
			}
			tc.spoil(t, se)
			_, perr := se.save(ctx, m, saveParams(f, 0, "answered", &protocol.SetupAnswers{Level: setup.LevelCarry}))
			if perr == nil || perr.Code != protocol.CodeDenied {
				t.Fatalf("save = %v, want refused", perr)
			}
			raw, perr := se.e.srv.dispatch(ctx, m, protocol.MethodAssistantSetupGet, nil)
			var again protocol.SetupForm
			if perr != nil || json.Unmarshal(raw, &again) != nil || again.Offer != protocol.SetupOfferNone {
				t.Fatalf("get = %s, %v; want offer none", raw, perr)
			}
			if got := se.written(t, m); got != "" {
				t.Fatalf("written = %q, want nothing", got)
			}
		})
	}
}

// TestSetupTypedLineRoundTrip: the member's own line comes back as their
// words, never as a chip, so the form saves again as read, with the line
// edited, and with it cleared.
func TestSetupTypedLineRoundTrip(t *testing.T) {
	t.Parallel()
	se := newSetupEnv(t, true)
	m := se.e.member.ID
	answers := &protocol.SetupAnswers{Level: setup.LevelCarry, Chips: []string{"ci"}, Typed: "Ask me first about billing"}
	if res, perr := se.save(se.device(m), m, saveParams(se.get(t, m), 0, "answered", answers)); perr != nil || res.State != protocol.SetupStateSaved {
		t.Fatalf("first save = %+v, %v", res, perr)
	}
	for i, typed := range []string{"Ask me first about billing", "Ask me first about invoices", ""} {
		f := se.get(t, m)
		if strings.Join(f.Prefill.Chips, ",") != "ci" || f.Record == nil || strings.Join(f.Record.Chips, ",") != "ci" {
			t.Fatalf("prefill %+v, record %+v; want the CI chip alone", f.Prefill, f.Record)
		}
		next := f.Prefill
		next.Typed = typed
		res, perr := se.save(se.device(m), m, saveParams(f, i+1, "answered", &next))
		if perr != nil || res.State != protocol.SetupStateSaved {
			t.Fatalf("save %d with typed %q = %+v, %v", i+2, typed, res, perr)
		}
	}
	if f := se.get(t, m); f.Prefill.Typed != "" {
		t.Fatalf("typed after clearing = %q", f.Prefill.Typed)
	}
	if got := se.written(t, m); !strings.Contains(got, "fake.rule_off rule-typed-Ask me first about invoices") {
		t.Fatalf("written = %q, want the cleared line's rule off", got)
	}
}

// TestSetupDefaultUnderCaps: with every workspace capped below the
// default, the form preselects the highest allowed level and the first
// show applies it with its own words.
func TestSetupDefaultUnderCaps(t *testing.T) {
	t.Parallel()
	se := newSetupEnv(t, true)
	m := se.e.member.ID
	se.fake.caps = []setup.WorkspaceCap{{Workspace: "web", Level: setup.LevelAsk, By: "Mara", Admins: []string{"Mara"}}}
	f := se.get(t, m)
	if f.Prefill.Level != setup.LevelAsk {
		t.Fatalf("prefill = %+v, want ask_everything", f.Prefill)
	}
	if _, perr := se.save(se.device(m), m, saveParams(f, 0, "shown", nil)); perr != nil {
		t.Fatal(perr)
	}
	if _, perr := se.save(se.device(m), m, saveParams(se.get(t, m), 1, "defaults", nil)); perr != nil {
		t.Fatal(perr)
	}
	if strings.Join(se.fake.levelCalls, ",") != setup.LevelAsk || !strings.HasSuffix(se.fake.levelWords[0], store.LevelNames[store.LevelAskEverything]) {
		t.Fatalf("level applied = %v %q, want ask_everything in its own words", se.fake.levelCalls, se.fake.levelWords)
	}
}

// deviceReadFails is a store whose device read fails for a reason other
// than a missing device.
type deviceReadFails struct{ storetest.Unscoped }

func (deviceReadFails) GetDevice(context.Context, domain.DeviceID) (*domain.Device, error) {
	return nil, errors.New("database is locked")
}

// TestSetupGetReportsADeviceReadError: a device that cannot be read is an
// error of the call, not an offer of nothing.
func TestSetupGetReportsADeviceReadError(t *testing.T) {
	t.Parallel()
	se := newSetupEnvWith(t, true, func(c *Config) { c.Store = deviceReadFails{c.Store.(storetest.Unscoped)} })
	m := se.e.member.ID
	_, perr := se.e.srv.dispatch(se.device(m), m, protocol.MethodAssistantSetupGet, nil)
	if perr == nil || perr.Code == protocol.CodeDenied || !strings.Contains(perr.Message, "database is locked") {
		t.Fatalf("get with the device read failing = %v, want the error", perr)
	}
}

// TestSetupNamesAgentsThatAreNotCarried: the form names each of the
// member's agents whose sessions start as ordinary sessions, with the
// reason in words, and one the check could not answer for; the list is
// outside the digest, so a change to it never turns a save into
// form_changed.
func TestSetupNamesAgentsThatAreNotCarried(t *testing.T) {
	t.Parallel()
	se := newSetupEnv(t, true)
	m := se.e.member.ID
	ctx := context.Background()
	for i, agent := range []string{"claude", "codex", "opencode"} {
		if _, err := se.e.db.AddAgentLogin(ctx, domain.AgentLogin{MemberID: m, Agent: agent, ID: domain.LoginID(fmt.Sprintf("lgn-setup%05d", i)),
			Name: "work", CreatedAt: time.Now()}, ""); err != nil {
			t.Fatal(err)
		}
	}
	carried := se.get(t, m)
	if len(carried.Ordinary) != 0 {
		t.Fatalf("ordinary with every agent carried = %+v, want none", carried.Ordinary)
	}
	se.fake.carry = map[string]carryCheck{
		"codex":    {reason: reason.HomeLinks, detail: "File: ~/.codex/auth.json"},
		"opencode": {err: errors.New("read login: file too large")},
	}
	f := se.get(t, m)
	if f.Digest != carried.Digest {
		t.Fatal("digest changed with the ordinary agents")
	}
	if len(f.Ordinary) != 2 || f.Ordinary[0].Agent != "codex" || f.Ordinary[0].Reason != "home_links" ||
		!strings.HasSuffix(f.Ordinary[0].Line, "with your GitHub login: a login file of its agent is a link.") ||
		f.Ordinary[0].Detail != "File: ~/.codex/auth.json" ||
		f.Ordinary[1].Agent != "opencode" || !strings.HasSuffix(f.Ordinary[1].Line, "start as carried sessions: read login: file too large") {
		t.Fatalf("ordinary = %+v", f.Ordinary)
	}
	before := se.fake.carryCalls
	if res, perr := se.save(se.device(m), m, saveParams(carried, 0, "answered", &protocol.SetupAnswers{Level: setup.LevelCarry})); perr != nil ||
		res.State != protocol.SetupStateSaved {
		t.Fatalf("save on the form read before the list changed = %+v, %v; want saved", res, perr)
	}
	if se.fake.carryCalls != before {
		t.Fatalf("a save ran %d carry checks, want none", se.fake.carryCalls-before)
	}
}

// TestSetupOrdinaryLineOnAnotherMembersAccount: a launch default on another
// member's account is named with the account its sessions start on.
func TestSetupOrdinaryLineOnAnotherMembersAccount(t *testing.T) {
	t.Skip("needs the real CarryReason wiring of SetupWiring, which is not built yet")
}

// TestSetupPrefillFollowsTheRules: the form ticks a chip only while its
// rule is on, so a rule the member turned off in Settings > Rules shows
// unticked, and saving the answers as shown changes no rule.
func TestSetupPrefillFollowsTheRules(t *testing.T) {
	t.Parallel()
	se := newSetupEnv(t, true)
	m := se.e.member.ID
	f := se.get(t, m)
	res, perr := se.save(se.device(m), m, saveParams(f, 0, "answered", &protocol.SetupAnswers{Level: setup.LevelCarry, Chips: []string{"ci", "migrations"}, Typed: "Ask me before touching billing"}))
	if perr != nil || res.State != protocol.SetupStateSaved {
		t.Fatalf("first save = %+v, %v", res, perr)
	}
	se.fake.offRules["rule-ci-Ask me first about CI changes"] = true
	se.fake.offRules["rule-typed-Ask me before touching billing"] = true
	f = se.get(t, m)
	if !slices.Equal(f.Prefill.Chips, []string{"migrations"}) || f.Prefill.Typed != "" {
		t.Fatalf("prefill = %+v, want migrations alone: the CI rule and the typed line are off", f.Prefill)
	}
	ctx := context.Background()
	count := func(method string) int {
		entries, err := se.e.db.ListAudit(ctx, store.AuditQuery{Member: m, Method: method, Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}
	added, off := count("fake.rule"), count("fake.rule_off")
	res, perr = se.save(se.device(m), m, saveParams(f, res.Record.Version, "answered", &protocol.SetupAnswers{Level: setup.LevelRoutine, Chips: f.Prefill.Chips}))
	if perr != nil || res.State != protocol.SetupStateSaved {
		t.Fatalf("level-only save = %+v, %v", res, perr)
	}
	if count("fake.rule") != added || count("fake.rule_off") != off {
		t.Fatal("a save with the answers as shown changed a rule")
	}
	if !se.fake.offRules["rule-ci-Ask me first about CI changes"] {
		t.Fatal("the CI rule the member turned off came back on")
	}
}

// TestSetupLeavesLockedAnswers: a chip or typed line whose rule the
// member kept as a restriction or edited in Settings > Rules is listed
// with its rule and why, a kept one ticked and an edited one not, and a
// save leaves it as it is whatever the answers say about it.
func TestSetupLeavesLockedAnswers(t *testing.T) {
	t.Parallel()
	const (
		ci    = "rule-ci-Ask me first about CI changes"
		typed = "rule-typed-Ask me before touching billing"
	)
	for _, tc := range []struct {
		why    string
		mark   func(f *fakeSetupTx)
		ticked []string
		lock   string
	}{
		{why: "kept", mark: func(f *fakeSetupTx) { f.keptRules[ci], f.keptRules[typed] = true, true },
			ticked: []string{"ci", "migrations"}, lock: protocol.SetupLockKept},
		{why: "edited", mark: func(f *fakeSetupTx) { f.editedRules[ci], f.editedRules[typed] = true, true },
			ticked: []string{"migrations"}, lock: protocol.SetupLockEdited},
	} {
		t.Run(tc.why, func(t *testing.T) {
			t.Parallel()
			se := newSetupEnv(t, true)
			m := se.e.member.ID
			f := se.get(t, m)
			res, perr := se.save(se.device(m), m, saveParams(f, 0, "answered", &protocol.SetupAnswers{Level: setup.LevelCarry, Chips: []string{"ci", "migrations"}, Typed: "Ask me before touching billing"}))
			if perr != nil || res.State != protocol.SetupStateSaved {
				t.Fatalf("first save = %+v, %v", res, perr)
			}
			tc.mark(se.fake)
			f = se.get(t, m)
			want := map[string]protocol.SetupLock{"ci": {Rule: ci, Why: tc.lock}, setup.TypedKey: {Rule: typed, Why: tc.lock}}
			if !maps.Equal(f.Locked, want) || !slices.Equal(f.Prefill.Chips, tc.ticked) {
				t.Fatalf("locked = %v, prefill = %+v; want %v with %v ticked", f.Locked, f.Prefill, want, tc.ticked)
			}
			ruleCount := len(se.fake.words)
			res, perr = se.save(se.device(m), m, saveParams(f, res.Record.Version, "answered", &protocol.SetupAnswers{Level: setup.LevelRoutine, Chips: []string{"ci"}, Typed: "Ask me before deploys"}))
			if perr != nil || res.State != protocol.SetupStateSaved {
				t.Fatalf("save that changes the locked answers = %+v, %v", res, perr)
			}
			wantChips := map[string][]string{protocol.SetupLockKept: {"ci"}, protocol.SetupLockEdited: nil}[tc.lock]
			if !slices.Equal(res.Record.Chips, wantChips) || se.fake.offRules[ci] || se.fake.offRules[typed] || !se.fake.offRules["rule-migrations-Ask me first about database migrations"] {
				t.Fatalf("record chips = %v, off = %v; want %v, the locked rules as they were and migrations off", res.Record.Chips, se.fake.offRules, wantChips)
			}
			if added := len(se.fake.words) - ruleCount; added != 0 {
				t.Fatalf("rules added = %d; a locked answer takes no new rule", added)
			}
		})
	}
}

// TestSetupSaveAfterARuleChangeIsAConflict: a rule turned off in Settings
// > Rules while the form was open makes the save a conflict that writes
// nothing and returns the form as it now is.
func TestSetupSaveAfterARuleChangeIsAConflict(t *testing.T) {
	t.Parallel()
	se := newSetupEnv(t, true)
	m := se.e.member.ID
	f := se.get(t, m)
	res, perr := se.save(se.device(m), m, saveParams(f, 0, "answered", &protocol.SetupAnswers{Level: setup.LevelCarry, Chips: []string{"ci"}}))
	if perr != nil || res.State != protocol.SetupStateSaved {
		t.Fatalf("first save = %+v, %v", res, perr)
	}
	f = se.get(t, m)
	const ci = "rule-ci-Ask me first about CI changes"
	se.fake.offRules[ci] = true
	before := se.written(t, m)
	res, perr = se.save(se.device(m), m, saveParams(f, res.Record.Version, "answered", &protocol.SetupAnswers{Level: setup.LevelRoutine, Chips: f.Prefill.Chips}))
	if perr != nil || res.State != protocol.SetupStateConflict || res.Form == nil || len(res.Form.Prefill.Chips) != 0 {
		t.Fatalf("save after the rule was turned off = %+v, %v; want a conflict showing it off", res, perr)
	}
	if se.written(t, m) != before || !se.fake.offRules[ci] {
		t.Fatal("a conflict wrote something")
	}
}

// TestSetupRulesReadOnlyWhileMemoryIsOff: with rules checked but the
// Assistant's memory off, the third question shows the saved answers
// read-only, a save that changes them is refused with nothing written,
// and a level change keeps every rule.
func TestSetupRulesReadOnlyWhileMemoryIsOff(t *testing.T) {
	t.Parallel()
	se := newSetupEnv(t, true)
	m := se.e.member.ID
	f := se.get(t, m)
	res, perr := se.save(se.device(m), m, saveParams(f, 0, "answered", &protocol.SetupAnswers{Level: setup.LevelCarry, Chips: []string{"ci"}}))
	if perr != nil || res.State != protocol.SetupStateSaved {
		t.Fatalf("save with memory on = %+v, %v", res, perr)
	}
	se.fake.memoryOff = true
	f = se.get(t, m)
	if len(f.Questions) != 2 || !f.Questions[1].ReadOnly || !slices.Equal(f.Prefill.Chips, []string{"ci"}) {
		t.Fatalf("form with memory off = %+v, prefill %+v; want the third question read-only with CI ticked", f.Questions, f.Prefill)
	}
	before := se.written(t, m)
	for _, answers := range []protocol.SetupAnswers{{Level: setup.LevelCarry, Chips: []string{"ci", "migrations"}}, {Level: setup.LevelCarry, Chips: []string{}}} {
		if _, perr = se.save(se.device(m), m, saveParams(f, res.Record.Version, "answered", &answers)); perr == nil ||
			perr.Message != "assistant.setup.save: the Assistant's memory is not switched on on this server" {
			t.Fatalf("save of chips %v with memory off = %v; want refused", answers.Chips, perr)
		}
	}
	if se.written(t, m) != before {
		t.Fatal("a refused save wrote something")
	}
	res, perr = se.save(se.device(m), m, saveParams(f, res.Record.Version, "answered", &protocol.SetupAnswers{Level: setup.LevelRoutine, Chips: []string{"ci"}}))
	if perr != nil || res.State != protocol.SetupStateSaved || !slices.Equal(res.Record.Chips, []string{"ci"}) || se.fake.offRules["rule-ci-Ask me first about CI changes"] {
		t.Fatalf("level change with memory off = %+v, %v; want saved with the CI rule kept", res, perr)
	}
}

// TestSetupShownCarriesNothingUntilAccepted: through the setup methods and
// the store, a show saves no level and no workspace grant, the two a launch
// needs to be carried; Use defaults saves both, and a later show keeps them.
func TestSetupShownCarriesNothingUntilAccepted(t *testing.T) {
	t.Parallel()
	se := newSetupEnv(t, true)
	se.e.srv.cfg.Setup = StoreSetup{DB: se.e.db, MemoryOn: true}
	m, ws := se.e.member.ID, se.e.run.WorkspaceID
	ctx := t.Context()
	if err := se.e.db.GrantWorkspace(ctx, ws, m, ""); err != nil {
		t.Fatal(err)
	}
	carries := func() bool {
		t.Helper()
		level, err := se.e.db.MemberLevel(ctx, m)
		if err != nil {
			t.Fatal(err)
		}
		g, err := se.e.db.GetGrant(ctx, m, ws)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			t.Fatal(err)
		}
		return level != nil && g != nil && !g.Revoked && slices.Contains(g.Capabilities, store.CapAnswerQuestions)
	}
	if _, perr := se.save(se.device(m), m, saveParams(se.get(t, m), 0, "shown", nil)); perr != nil {
		t.Fatal(perr)
	}
	if carries() {
		t.Fatal("a shown setup saved a level and a grant that carry a launch")
	}
	if _, perr := se.save(se.device(m), m, saveParams(se.get(t, m), 1, "defaults", nil)); perr != nil {
		t.Fatal(perr)
	}
	if !carries() {
		t.Fatal("Use defaults saved no level or grant to carry a launch")
	}
	before, err := se.e.db.MemberLevel(ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	if _, perr := se.save(se.device(m), m, saveParams(se.get(t, m), 2, "shown", nil)); perr != nil {
		t.Fatal(perr)
	}
	if after, aerr := se.e.db.MemberLevel(ctx, m); aerr != nil || after.Version != before.Version || after.Level != before.Level || !carries() {
		t.Fatalf("level after a second show = %+v, %v; want %+v kept", after, aerr, before)
	}
}
