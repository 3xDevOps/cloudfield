package grant

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

var now = time.Date(2026, 12, 5, 3, 20, 0, 0, time.UTC)

type fakeStore struct {
	authority *store.Authority
	// revokedIn are workspaces whose grant is revoked, whatever authority
	// says for the others.
	revokedIn []domain.WorkspaceID
	authErr   error
	// goneIn are workspaces that no longer exist.
	goneIn   []domain.WorkspaceID
	engaged  bool
	pause    *store.Pause
	run      *domain.Run
	question *store.Question
	reads    int
	// engagedErr is DelegateEngaged's fault.
	engagedErr error
	// scopeErr is GetScopePause's fault.
	scopeErr error
	// heldSince is the member's hold, and settingsErr AssistantSettings's
	// fault.
	heldSince   *time.Time
	settingsErr error
	// pausedIn are workspaces whose own Pause holds.
	pausedIn map[domain.WorkspaceID]*store.ScopedPause
	watch    *store.Watch
	// tree is the carried tree row of run-1 for m1, in the carry scope
	// when set; treeErr is its read's fault, and treeReads counts its reads.
	tree      *store.CarriedTree
	treeErr   error
	treeReads int
}

func (f *fakeStore) InCarryScope(run domain.RunID) bool {
	return (f.tree != nil || f.treeErr != nil) && run == "run-1"
}

func (f *fakeStore) CarriedTreeOf(_ context.Context, member domain.MemberID, run domain.RunID) (*store.CarriedTree, error) {
	f.treeReads++
	if f.treeErr != nil {
		return nil, f.treeErr
	}
	if f.tree == nil || member != "m1" || run != "run-1" {
		return nil, store.ErrNotFound
	}
	return f.tree, nil
}

func (f *fakeStore) GetWatch(_ context.Context, id string) (*store.Watch, error) {
	f.reads++
	if f.watch == nil || f.watch.ID != id {
		return nil, store.ErrNotFound
	}
	return f.watch, nil
}

func (f *fakeStore) AssistantSettings(context.Context, domain.MemberID) (store.AssistantSettings, error) {
	return store.AssistantSettings{HeldSince: f.heldSince}, f.settingsErr
}

// GetScopePause returns the server's Pause the authority holds.
func (f *fakeStore) GetScopePause(_ context.Context, scope string) (*store.ScopedPause, error) {
	f.reads++
	if f.scopeErr != nil || scope != store.ServerScope || f.authority == nil {
		return nil, f.scopeErr
	}
	return f.authority.ServerPause, nil
}

func (f *fakeStore) DelegateEngaged(context.Context, domain.MemberID) (bool, error) {
	f.reads++
	return f.engaged || f.pause != nil, f.engagedErr
}

func (f *fakeStore) GetPause(context.Context, domain.MemberID) (*store.Pause, error) {
	f.reads++
	return f.pause, nil
}

func (f *fakeStore) DelegateAuthority(_ context.Context, _ domain.MemberID, ws domain.WorkspaceID) (*store.Authority, error) {
	f.reads++
	if f.authErr != nil {
		return nil, f.authErr
	}
	if slices.Contains(f.goneIn, ws) {
		return nil, store.ErrNotFound
	}
	if slices.Contains(f.revokedIn, ws) {
		return &store.Authority{Grant: &store.Grant{ID: "grant-" + string(ws), Version: 3, Revoked: true}, Ceiling: f.authority.Ceiling}, nil
	}
	if p := f.pausedIn[ws]; p != nil {
		a := *f.authority
		a.WorkspacePause = p
		return &a, nil
	}
	return f.authority, nil
}

func (f *fakeStore) GetRun(_ context.Context, id domain.RunID) (*domain.Run, error) {
	f.reads++
	if f.run == nil || f.run.ID != id {
		return nil, store.ErrNotFound
	}
	return f.run, nil
}

func (f *fakeStore) QuestionByID(_ context.Context, id string) (*store.Question, error) {
	f.reads++
	if f.question == nil || f.question.ID != id {
		return nil, store.ErrNotFound
	}
	return f.question, nil
}

func scopes(method string) []string {
	return map[string][]string{
		protocol.MethodQuestionAnswer: {"write", "control"},
		protocol.MethodRunKill:        {"control"},
		protocol.MethodEnvSave:        {"write"},
	}[method]
}

// questionScopes stands in for sshd.QuestionAnswerScopes: control for a
// blocking question.
func questionScopes(q *store.Question) []string {
	if q.Urgency == protocol.QuestionUrgencyBlocking {
		return []string{"control"}
	}
	return []string{"write"}
}

func decider(f *fakeStore) *Decider {
	return &Decider{Store: f, Scopes: scopes, QuestionScopes: questionScopes, Now: func() time.Time { return now }, Holds: true}
}

func covered() *fakeStore {
	return &fakeStore{
		run: &domain.Run{ID: "run-1", MemberID: "m1", HomeMemberID: "m1", WorkspaceID: "ws-1"},
		question: &store.Question{ID: "q-1", RunID: "run-1", WorkspaceID: "ws-1", OwnerMemberID: "m1", State: protocol.QuestionOpen,
			Options: []store.QuestionOption{{ID: "yes", Label: "Yes"}, {ID: "no", Label: "No"}}},
		authority: &store.Authority{
			Grant:   &store.Grant{ID: "grant-1", Version: 2, Capabilities: []store.GrantCapability{store.CapAnswerQuestions, store.CapActLaunch}},
			Ceiling: &store.Ceiling{Capabilities: store.DefaultCeiling()},
		},
	}
}

const answer = `{"question_id":"q-1","option_id":"yes"}`

// TestDecideComposition is the plan's composition table for the turns that
// exist in this release: a turn the person started and a connector turn.
func TestDecideComposition(t *testing.T) {
	t.Parallel()
	person := Origin{Name: "phone", Running: true}
	connector := Origin{Name: "connector:ChatGPT con-1", Connector: true, Scopes: []string{"read", "write"}, Running: true}
	readOnly := Origin{Name: "connector:ChatGPT con-1", Connector: true, Scopes: []string{"read"}, Running: true}
	expires := func(at time.Time) func(*fakeStore) { return func(f *fakeStore) { f.authority.Grant.ExpiresAt = &at } }
	for _, tc := range []struct {
		name   string
		origin Origin
		method string
		params string
		other  bool
		change func(*fakeStore)
		want   Kind
	}{
		{"person restricted", person, protocol.MethodEnvSave, `{}`, false, nil, Rules},
		{"connector restricted", connector, protocol.MethodEnvSave, `{}`, false, nil, Rules},
		{"person another member's session", person, protocol.MethodQuestionAnswer, answer, true, nil, Rules},
		{"connector another member's session", connector, protocol.MethodQuestionAnswer, answer, true, nil, Rules},
		{"person grant covers", person, protocol.MethodQuestionAnswer, answer, false, nil, Pass},
		{"connector grant and scopes cover", connector, protocol.MethodQuestionAnswer, answer, false, nil, Pass},
		{"connector grant covers, scopes do not", readOnly, protocol.MethodQuestionAnswer, answer, false, nil, CardOnly},
		{"person rule may cover", person, protocol.MethodRunKill, `{"run_id":"run-1"}`, false, nil, Rules},
		{"connector rule may cover, scopes do not", connector, protocol.MethodRunKill, `{"run_id":"run-1"}`, false, nil, CardOnly},
		{"person nothing covers", person, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.authority = &store.Authority{} }, Rules},
		{"connector nothing covers", connector, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.authority = &store.Authority{} }, Rules},
		{"person paused", person, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.authority.Pause = &store.Pause{PausedAt: now, Via: "dashboard"} }, CardOnly},
		{"connector paused", connector, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.authority.Pause = &store.Pause{PausedAt: now, Via: "dashboard"} }, CardOnly},
		{"person revoked", person, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.authority.Grant.Revoked = true }, CardOnly},
		{"connector revoked", connector, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.authority.Grant.Revoked = true }, CardOnly},
		{"expired now", person, protocol.MethodQuestionAnswer, answer, false, expires(now), Rules},
		{"expires a second from now", person, protocol.MethodQuestionAnswer, answer, false, expires(now.Add(time.Second)), Pass},
		{"ceiling lacks the capability", person, protocol.MethodQuestionAnswer, answer, false,
			func(f *fakeStore) { f.authority.Ceiling.Capabilities = []store.GrantCapability{store.CapObserve} }, Rules},
		{"grant lacks the capability", person, protocol.MethodQuestionAnswer, answer, false,
			func(f *fakeStore) { f.authority.Grant.Capabilities = []store.GrantCapability{store.CapObserve} }, Rules},
		{"capability of a later release", person, protocol.MethodRunLaunch, `{"workspace_id":"ws-1"}`, false, nil, Rules},
		{"session received by handoff", person, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.run.AdoptionNeeded = true }, Rules},
		{"session received and adopted", person, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.run.HomeMemberID = "m2" }, Pass},
		{"another member owns the session", person, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.run.MemberID = "m2" }, Rules},
		{"question for a person", person, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.question.InPerson = true }, Rules},
		{"question took its default", person, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.question.State = protocol.QuestionDefaulted }, Rules},
		{"answer in words", person, protocol.MethodQuestionAnswer, `{"question_id":"q-1","text":"yes"}`, false, nil, Rules},
		{"unknown question", person, protocol.MethodQuestionAnswer, `{"question_id":"q-2","option_id":"yes"}`, false, nil, Rules},
		{"missing workspace", person, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.authErr = store.ErrNotFound }, Rules},
		{"no running turn", Origin{Name: "dashboard"}, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.engaged = true }, Park},
		{"unknown option", person, protocol.MethodQuestionAnswer, `{"question_id":"q-1","option_id":"maybe"}`, false, nil, Rules},
		{"connector write answers a blocking question", connector, protocol.MethodQuestionAnswer, answer, false,
			func(f *fakeStore) { f.question.Urgency = protocol.QuestionUrgencyBlocking }, CardOnly},
		{"connector control answers a blocking question", Origin{Name: "connector:con-1", Connector: true, Scopes: []string{"control"}, Running: true},
			protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.question.Urgency = protocol.QuestionUrgencyBlocking }, Pass},
		{"person paused, auto-approval could pass", person, protocol.MethodRunKill, `{"run_id":"run-1"}`, false,
			func(f *fakeStore) {
				f.authority = &store.Authority{}
				f.pause = &store.Pause{PausedAt: now, Via: "dashboard"}
			}, CardOnly},
		{"connector paused, auto-approval could pass", Origin{Connector: true, Scopes: []string{"control"}, Running: true}, protocol.MethodRunKill,
			`{"run_id":"run-1"}`, false, func(f *fakeStore) { f.pause = &store.Pause{PausedAt: now, Via: "dashboard"} }, CardOnly},
		{"paused with no turn, env.save", Origin{}, protocol.MethodEnvSave, `{}`, false,
			func(f *fakeStore) { f.pause = &store.Pause{PausedAt: now, Via: "dashboard"} }, Refuse},
		{"revoked in the launch's workspace", person, protocol.MethodRunLaunch, `{"workspace_id":"ws-1"}`, false,
			func(f *fakeStore) { f.engaged = true; f.authority.Grant.Revoked = true }, CardOnly},
		{"revoked in the session's workspace", person, protocol.MethodRunInject, `{"run_id":"run-1"}`, false,
			func(f *fakeStore) { f.engaged = true; f.authority.Grant.Revoked = true }, CardOnly},
		{"launch with a revoked extra workspace", person, protocol.MethodRunLaunch, `{"workspace_id":"ws-1","extra_workspace_ids":["ws-2"]}`, false,
			func(f *fakeStore) { f.engaged = true; f.revokedIn = []domain.WorkspaceID{"ws-2"} }, CardOnly},
		{"kill a session whose extra workspace is revoked", person, protocol.MethodRunKill, `{"run_id":"run-1"}`, false, func(f *fakeStore) {
			f.engaged = true
			f.run.Extras = []domain.RunRepo{{WorkspaceID: "ws-2"}}
			f.revokedIn = []domain.WorkspaceID{"ws-2"}
		}, CardOnly},
		{"inject into a session whose extra workspace is revoked", person, protocol.MethodRunInject, `{"run_id":"run-1"}`, false, func(f *fakeStore) {
			f.engaged = true
			f.run.Extras = []domain.RunRepo{{WorkspaceID: "ws-2"}}
			f.revokedIn = []domain.WorkspaceID{"ws-2"}
		}, CardOnly},
		{"launch whose extra workspace's grant stands", person, protocol.MethodRunLaunch, `{"workspace_id":"ws-1","extra_workspace_ids":["ws-2"]}`, false,
			func(f *fakeStore) { f.engaged = true; f.revokedIn = []domain.WorkspaceID{"ws-3"} }, Rules},
		{"engaged, grant not revoked, rule may cover", person, protocol.MethodRunInject, `{"run_id":"run-1"}`, false,
			func(f *fakeStore) { f.engaged = true }, Rules},
		{"engaged, no grant in the session's workspace", person, protocol.MethodRunKill, `{"run_id":"run-1"}`, false,
			func(f *fakeStore) { f.engaged = true; f.authority = &store.Authority{} }, Rules},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := covered()
			if tc.change != nil {
				tc.change(f)
			}
			d := decider(f)
			got, err := d.Decide(t.Context(), Call{Origin: tc.origin, Member: "m1", Method: tc.method, Params: json.RawMessage(tc.params),
				Confirmed: true, OtherMember: tc.other})
			if err != nil || got.Kind != tc.want {
				t.Fatalf("Decide = %+v, %v; want kind %d", got, err, tc.want)
			}
			if got.Kind == Pass && (got.GrantID != "grant-1" || got.GrantVersion != 2 || got.NeedKey != "question:q-1" ||
				got.Capability != store.CapAnswerQuestions) {
				t.Fatalf("pass = %+v", got)
			}
		})
	}
}

// TestOnlyACardAnswersALaterQuestionVersion: with assistant-actions on, a
// grant never passes an answer to a question past version 1, or one naming
// such a version; it runs only from a card a person approves. With the
// option off the grant decides it as any other answer.
func TestOnlyACardAnswersALaterQuestionVersion(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		version int
		params  string
	}{
		"replaced question":     {2, answer},
		"answer naming version": {1, `{"question_id":"q-1","option_id":"yes","version":2}`},
	} {
		f := covered()
		f.question.Version = tc.version
		call := Call{Origin: Origin{Name: "phone", Running: true}, Member: "m1", Method: protocol.MethodQuestionAnswer,
			Params: json.RawMessage(tc.params), Confirmed: true}
		on := decider(f)
		on.Actions = true
		got, err := on.Decide(t.Context(), call)
		if err != nil || got.Kind != CardOnly || !strings.Contains(got.Reason, "runs only from a card you approve") {
			t.Fatalf("%s: Decide = %+v, %v; want card only", name, got, err)
		}
		if got, err := decider(f).Decide(t.Context(), call); err != nil || got.Kind != Pass {
			t.Fatalf("%s with assistant-actions off: Decide = %+v, %v; want the grant's pass, which the answer's own checks then refuse", name, got, err)
		}
	}
}

// TestDecideWithoutGrantsIsTodaysCheck: with no grant and no Pause every
// call gets what the connector scope check gave it before grants. A call a
// rule or auto-approval could pass, and one with no running turn, reads
// whether grants apply and the Pauses where it acts; so does a call in a
// running turn that acts with no person's confirmation. Other calls but
// question.answer read nothing.
func TestDecideWithoutGrantsIsTodaysCheck(t *testing.T) {
	t.Parallel()
	methods := append(slices.Concat(restricted, []string{protocol.MethodMemoryAdd, "run.unknown"}), protocol.MethodQuestionAnswer)
	for m := range capabilities {
		methods = append(methods, m)
	}
	for _, origin := range []Origin{
		{Running: true}, {},
		{Connector: true, Scopes: []string{"read", "write"}, Running: true},
		{Connector: true, Scopes: []string{"control"}},
		{Connector: true, Running: true},
	} {
		for _, method := range methods {
			for _, confirmed := range []bool{true, false} {
				f := covered()
				f.authority = &store.Authority{}
				got, err := decider(f).Decide(t.Context(), Call{Origin: origin, Member: "m1", Method: method, Params: json.RawMessage(answer), Confirmed: confirmed})
				want, reads := Rules, !origin.Running
				if origin.Connector && !slices.ContainsFunc(scopes(method), func(s string) bool { return slices.Contains(origin.Scopes, s) }) {
					want = CardOnly
				} else if confirmed && slices.Contains(RuleMethods, method) {
					reads = true
				} else if capability, _, _ := Capability(method, false); origin.Running && !confirmed && Acts(method) && !slices.Contains(released, capability) {
					reads = true
				}
				if err != nil || got.Kind != want {
					t.Fatalf("%s from %+v = %+v, %v; want kind %d", method, origin, got, err, want)
				}
				if method != protocol.MethodQuestionAnswer && (f.reads > 0) != reads {
					t.Fatalf("%s (confirmed %v) from %+v read the store %d times, want reads %v", method, confirmed, origin, f.reads, reads)
				}
			}
		}
	}
}

func TestDecideStoreFaultPassesNothing(t *testing.T) {
	t.Parallel()
	f := covered()
	f.authErr = errors.New("disk I/O error")
	d := decider(f)
	got, err := d.Decide(t.Context(), Call{Origin: Origin{Running: true}, Member: "m1", Method: protocol.MethodQuestionAnswer,
		Params: json.RawMessage(answer), Confirmed: true})
	if err == nil || got.Kind != Rules {
		t.Fatalf("Decide with a store fault = %+v, %v; want Rules and the error", got, err)
	}
}

// TestDecideUnattended is the plan's Unattended column for a call no
// running turn vouches for, of a member who uses grants. Until wake turns
// vouch for calls, a covering grant parks the call too.
func TestDecideUnattended(t *testing.T) {
	t.Parallel()
	own := `{"run_id":"run-1"}`
	expired := func(f *fakeStore) { at := now; f.authority.Grant.ExpiresAt = &at }
	for _, tc := range []struct {
		name   string
		method string
		params string
		other  bool
		change func(*fakeStore)
		want   Kind
		reason string
	}{
		{"restricted", protocol.MethodEnvSave, `{"workspace_id":"ws-1"}`, false, nil, Refuse, "env.save is never granted"},
		{"another member's session by the card", protocol.MethodQuestionAnswer, answer, true, nil, Refuse, "another member's session"},
		{"another member's session by its owner", protocol.MethodRunKill, own, false, func(f *fakeStore) { f.run.MemberID = "m2" }, Refuse, "session run-1 is another member's"},
		{"session received and not adopted", protocol.MethodRunKill, own, false, func(f *fakeStore) { f.run.AdoptionNeeded = true }, Park, "no running turn"},
		{"paused", protocol.MethodQuestionAnswer, answer, false,
			func(f *fakeStore) { f.pause = &store.Pause{PausedAt: now, Via: "phone"} }, Refuse, "paused at 2026-12-05T03:20:00Z from phone"},
		{"revoked", protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.authority.Grant.Revoked = true }, Refuse, "is revoked"},
		{"launch with a revoked extra workspace", protocol.MethodRunLaunch, `{"workspace_id":"ws-1","extra_workspace_ids":["ws-2"]}`, false,
			func(f *fakeStore) { f.revokedIn = []domain.WorkspaceID{"ws-2"} }, Refuse, "your grant in workspace ws-2 is revoked"},
		{"launch naming a session as well", protocol.MethodRunLaunch, `{"workspace_id":"ws-2","run_id":"run-1","question_id":"q-1"}`, false,
			func(f *fakeStore) { f.revokedIn = []domain.WorkspaceID{"ws-2"} }, Refuse, "your grant in workspace ws-2 is revoked"},
		{"session whose extra workspace is revoked", protocol.MethodRunInject, own, false, func(f *fakeStore) {
			f.run.Extras = []domain.RunRepo{{WorkspaceID: "ws-2"}}
			f.revokedIn = []domain.WorkspaceID{"ws-2"}
		}, Refuse, "your grant in workspace ws-2 is revoked"},
		{"session whose extra workspace was deleted", protocol.MethodRunInject, own, false, func(f *fakeStore) {
			f.run.Extras = []domain.RunRepo{{WorkspaceID: "ws-2"}}
			f.goneIn = []domain.WorkspaceID{"ws-2"}
		}, Park, "no running turn"},
		{"grant covers", protocol.MethodQuestionAnswer, answer, false, nil, Park, "no running turn"},
		{"rule may cover", protocol.MethodRunKill, own, false, nil, Park, "no running turn"},
		{"nothing covers", protocol.MethodRunLaunch, `{"workspace_id":"ws-1"}`, false, func(f *fakeStore) { f.authority = &store.Authority{} }, Park, "no running turn"},
		{"expired", protocol.MethodQuestionAnswer, answer, false, expired, Park, "no running turn"},
		{"names no session or workspace", protocol.MethodWatchDelete, `{"watch_id":"w-1"}`, false, func(f *fakeStore) { f.watch = &store.Watch{ID: "w-1"} }, Park, "no running turn"},
		{"unknown watch", protocol.MethodWatchDelete, `{"watch_id":"w-9"}`, false, nil, Refuse, "watch w-9"},
		{"ungranted", protocol.MethodMemoryAdd, `{"workspace_id":"ws-1"}`, false, nil, Park, "no running turn"},
		{"unknown session", protocol.MethodRunKill, `{"run_id":"run-9"}`, false, nil, Refuse, "session run-9"},
		{"unknown question", protocol.MethodQuestionAnswer, `{"question_id":"q-9","option_id":"yes"}`, false, nil, Refuse, "question q-9"},
		{"missing workspace", protocol.MethodRunLaunch, `{"workspace_id":"ws-9"}`, false, func(f *fakeStore) { f.authErr = store.ErrNotFound }, Refuse, "workspace ws-9 not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := covered()
			f.engaged = true
			if tc.change != nil {
				tc.change(f)
			}
			d := decider(f)
			for _, confirmed := range []bool{true, false} {
				got, err := d.Decide(t.Context(), Call{Origin: Origin{Name: "dashboard"}, Member: "m1", Method: tc.method,
					Params: json.RawMessage(tc.params), Confirmed: confirmed, OtherMember: tc.other})
				if err != nil || got.Kind != tc.want || !strings.Contains(got.Reason, tc.reason) {
					t.Fatalf("Decide = %+v, %v; want kind %d with %q", got, err, tc.want, tc.reason)
				}
			}
		})
	}
}

func TestDecideUnattendedStoreFaultRefuses(t *testing.T) {
	t.Parallel()
	for _, f := range []*fakeStore{{engagedErr: errors.New("disk I/O error")}, {engaged: true, authErr: errors.New("disk I/O error")}} {
		d := decider(f)
		got, err := d.Decide(t.Context(), Call{Member: "m1", Method: protocol.MethodRunLaunch, Params: json.RawMessage(`{"workspace_id":"ws-1"}`)})
		if err == nil || got.Kind != Refuse {
			t.Fatalf("Decide with a store fault = %+v, %v; want Refuse and the error", got, err)
		}
	}
}

func TestDecideRelay(t *testing.T) {
	t.Parallel()
	own := &domain.Run{ID: "run-1", MemberID: "m1"}
	for _, tc := range []struct {
		name string
		f    *fakeStore
		run  *domain.Run
		want Kind
	}{
		{"no grants", &fakeStore{}, &domain.Run{ID: "run-2", MemberID: "m2"}, Rules},
		{"own session", &fakeStore{engaged: true}, own, Rules},
		{"paused", &fakeStore{engaged: true, pause: &store.Pause{PausedAt: now, Via: "phone"}}, own, Refuse},
		{"another member's session", &fakeStore{engaged: true}, &domain.Run{ID: "run-2", MemberID: "m2"}, Refuse},
	} {
		d := &Decider{Store: tc.f, Now: func() time.Time { return now }}
		if got, err := d.Relay(t.Context(), "m1", tc.run); err != nil || got.Kind != tc.want {
			t.Fatalf("%s: Relay = %+v, %v; want kind %d", tc.name, got, err, tc.want)
		}
	}
}

// A grant reads the reopening of an ended session as a launch, and the
// resume of an open one as steering.
func TestResumeOfAnEndedSessionNeedsTheLaunchCapability(t *testing.T) {
	t.Parallel()
	for status, want := range map[domain.RunStatus]store.GrantCapability{
		domain.RunRunning:   store.CapActSteer,
		domain.RunAbandoned: store.CapActLaunch,
	} {
		f := covered()
		f.run.Status = status
		got, err := decider(f).Decide(t.Context(), Call{Origin: Origin{Running: true}, Member: "m1", Method: protocol.MethodRunResume, Params: json.RawMessage(`{"run_id":"run-1"}`)})
		if reason := string(want) + " is not granted in this release"; err != nil || got.Kind != Rules || got.Reason != reason {
			t.Errorf("run.resume of a %s session = %+v, %v; want Rules with %q", status, got, err, reason)
		}
	}
}

// TestHeldCallsGetACard: while the hold that turning the Assistant off
// wrote stands, a confirmed call from a running turn gets a card whatever
// rule, grant or auto-approval covers it; an unconfirmed call is decided as
// before, and a hold that cannot be read passes nothing.
func TestHeldCallsGetACard(t *testing.T) {
	t.Parallel()
	since := now.Add(-time.Hour)
	person := Origin{Name: "person", Running: true}
	for _, c := range []Call{
		{Origin: person, Member: "m1", Method: protocol.MethodRunLaunch, Params: json.RawMessage(`{"workspace_id":"ws-1"}`), Confirmed: true},
		{Origin: person, Member: "m1", Method: protocol.MethodQuestionAnswer, Params: json.RawMessage(answer), Confirmed: true},
	} {
		f := covered()
		before, err := decider(f).Decide(t.Context(), c)
		if err != nil || before.Kind == CardOnly {
			t.Fatalf("%s unheld = %+v, %v; want it decided without the hold", c.Method, before, err)
		}
		f.heldSince = &since
		got, err := decider(f).Decide(t.Context(), c)
		if err != nil || got.Kind != CardOnly || !strings.HasPrefix(got.Reason, "held since "+since.UTC().Format(time.RFC3339)+": ") {
			t.Fatalf("%s held = %+v, %v; want a card with the hold time", c.Method, got, err)
		}
		unconfirmed := c
		unconfirmed.Confirmed = false
		f.heldSince = nil
		want, _ := decider(f).Decide(t.Context(), unconfirmed)
		f.heldSince = &since
		if got, _ = decider(f).Decide(t.Context(), unconfirmed); got.Kind != want.Kind {
			t.Fatalf("%s unconfirmed held = %+v, want %+v as unheld", c.Method, got, want)
		}
		off := decider(f)
		off.Holds = false
		if got, err = off.Decide(t.Context(), c); err != nil || got != before {
			t.Fatalf("%s held with assistant-wake off = %+v, %v; want %+v, as unheld", c.Method, got, err, before)
		}
		f.settingsErr = errors.New("disk I/O error")
		if got, err = decider(f).Decide(t.Context(), c); err == nil || got.Kind != CardOnly {
			t.Fatalf("%s with an unreadable hold = %+v, %v; want a card and the error", c.Method, got, err)
		}
	}
}
