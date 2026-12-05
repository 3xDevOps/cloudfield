package grant

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

var now = time.Date(2026, 12, 5, 3, 20, 0, 0, time.UTC)

type fakeStore struct {
	authority *store.Authority
	authErr   error
	run       *domain.Run
	question  *store.Question
	reads     int
}

func (f *fakeStore) DelegateAuthority(_ context.Context, _ domain.MemberID, _ domain.WorkspaceID) (*store.Authority, error) {
	f.reads++
	if f.authErr != nil {
		return nil, f.authErr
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

func covered() *fakeStore {
	return &fakeStore{
		run:      &domain.Run{ID: "run-1", MemberID: "m1", HomeMemberID: "m1", WorkspaceID: "ws-1"},
		question: &store.Question{ID: "q-1", RunID: "run-1", WorkspaceID: "ws-1", OwnerMemberID: "m1"},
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
		{"person paused", person, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.authority.Pause = &store.Pause{PausedAt: now, Via: "dashboard"} }, Rules},
		{"connector paused", connector, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.authority.Pause = &store.Pause{PausedAt: now, Via: "dashboard"} }, Rules},
		{"person revoked", person, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.authority.Grant.Revoked = true }, Rules},
		{"connector revoked", connector, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.authority.Grant.Revoked = true }, Rules},
		{"expired now", person, protocol.MethodQuestionAnswer, answer, false, expires(now), Rules},
		{"expires a second from now", person, protocol.MethodQuestionAnswer, answer, false, expires(now.Add(time.Second)), Pass},
		{"ceiling lacks the capability", person, protocol.MethodQuestionAnswer, answer, false,
			func(f *fakeStore) { f.authority.Ceiling.Capabilities = []store.GrantCapability{store.CapObserve} }, Rules},
		{"grant lacks the capability", person, protocol.MethodQuestionAnswer, answer, false,
			func(f *fakeStore) { f.authority.Grant.Capabilities = []store.GrantCapability{store.CapObserve} }, Rules},
		{"capability of a later release", person, protocol.MethodRunLaunch, `{"workspace_id":"ws-1"}`, false, nil, Rules},
		{"session received by handoff", person, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.run.HomeMemberID = "m2" }, Rules},
		{"session from before homes were recorded", person, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.run.HomeMemberID = "" }, Rules},
		{"another member owns the session", person, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.run.MemberID = "m2" }, Rules},
		{"question for a person", person, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.question.InPerson = true }, Rules},
		{"answer in words", person, protocol.MethodQuestionAnswer, `{"question_id":"q-1","text":"yes"}`, false, nil, Rules},
		{"unknown question", person, protocol.MethodQuestionAnswer, `{"question_id":"q-2","option_id":"yes"}`, false, nil, Rules},
		{"missing workspace", person, protocol.MethodQuestionAnswer, answer, false, func(f *fakeStore) { f.authErr = store.ErrNotFound }, Rules},
		{"no running turn", Origin{Name: "dashboard"}, protocol.MethodQuestionAnswer, answer, false, nil, Rules},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := covered()
			if tc.change != nil {
				tc.change(f)
			}
			d := &Decider{Store: f, Scopes: scopes, Now: func() time.Time { return now }}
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

// TestDecideWithoutGrantsIsTodaysCheck: with no grant every call gets what
// the connector scope check gave it before grants, and only the one
// released capability reads the store.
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
			f := covered()
			f.authority = &store.Authority{}
			d := &Decider{Store: f, Scopes: scopes, Now: func() time.Time { return now }}
			for _, confirmed := range []bool{true, false} {
				got, err := d.Decide(t.Context(), Call{Origin: origin, Member: "m1", Method: method, Params: json.RawMessage(answer), Confirmed: confirmed})
				want := Rules
				if origin.Connector && !slices.ContainsFunc(scopes(method), func(s string) bool { return slices.Contains(origin.Scopes, s) }) {
					want = CardOnly
				}
				if err != nil || got.Kind != want {
					t.Fatalf("%s from %+v = %+v, %v; want kind %d", method, origin, got, err, want)
				}
			}
			if method != protocol.MethodQuestionAnswer && f.reads != 0 {
				t.Fatalf("%s read the store %d times", method, f.reads)
			}
		}
	}
}

func TestDecideStoreFaultPassesNothing(t *testing.T) {
	t.Parallel()
	f := covered()
	f.authErr = errors.New("disk I/O error")
	d := &Decider{Store: f, Scopes: scopes, Now: func() time.Time { return now }}
	got, err := d.Decide(t.Context(), Call{Origin: Origin{Running: true}, Member: "m1", Method: protocol.MethodQuestionAnswer,
		Params: json.RawMessage(answer), Confirmed: true})
	if err == nil || got.Kind != Rules {
		t.Fatalf("Decide with a store fault = %+v, %v; want Rules and the error", got, err)
	}
}
