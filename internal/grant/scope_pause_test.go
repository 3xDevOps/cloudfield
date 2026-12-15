package grant

import (
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func workspacePause() *store.ScopedPause {
	return &store.ScopedPause{Scope: store.WorkspaceScope("ws-1"), Workspace: "ws-1", PausedAt: now, PausedBy: "m-admin", Via: "dashboard"}
}

func serverPause() *store.ScopedPause {
	return &store.ScopedPause{Scope: store.ServerScope, PausedAt: now, PausedBy: "m-super", Via: "cli"}
}

// TestScopedPauseStopsEveryPass: under the member's, the workspace's or the
// server's Pause, a grant holding every capability under a ceiling of every
// capability passes none of them and observes nothing.
func TestScopedPauseStopsEveryPass(t *testing.T) {
	t.Parallel()
	full := func() *store.Authority {
		return &store.Authority{Grant: &store.Grant{ID: "grant-1", Version: 1, Capabilities: store.GrantCapabilities},
			Ceiling: &store.Ceiling{Capabilities: store.GrantCapabilities}}
	}
	if got := Holds(full(), "ws-1", store.CapAnswerQuestions, now); got.Kind != Pass {
		t.Fatalf("Holds with no Pause = %+v; want a pass", got)
	}
	for name, pause := range map[string]func(*store.Authority){
		"member":    func(a *store.Authority) { a.Pause = &store.Pause{PausedAt: now, Via: "dashboard"} },
		"workspace": func(a *store.Authority) { a.WorkspacePause = workspacePause() },
		"server":    func(a *store.Authority) { a.ServerPause = serverPause() },
	} {
		a := full()
		pause(a)
		for _, c := range store.GrantCapabilities {
			if got := Holds(a, "ws-1", c, now); got.Kind == Pass {
				t.Errorf("%s Pause: Holds(%s) = %+v; want no pass", name, c, got)
			}
		}
		if Observes(a, now) {
			t.Errorf("%s Pause: Observes = true", name)
		}
		if got := Holds(a, "ws-1", store.CapAnswerQuestions, now); got.Kind != CardOnly {
			t.Errorf("%s Pause: Holds(answer.questions) = %+v; want CardOnly", name, got)
		}
	}
	a := full()
	a.WorkspacePause, a.ServerPause = workspacePause(), serverPause()
	if got := Holds(a, "ws-1", store.CapAnswerQuestions, now); got.Reason[:len("server_paused")] != "server_paused" {
		t.Errorf("Holds under both Pauses = %+v; want the server's named first", got)
	}
}

// TestWorkspacePauseStopsAGrantedAnswer: an answer the grant alone passes
// is left to a card while its workspace is paused, and so is a call a rule
// could pass; with no running turn it is refused, and so is a relay.
func TestWorkspacePauseStopsAGrantedAnswer(t *testing.T) {
	t.Parallel()
	scopedPauseStops(t, func(a *store.Authority) { a.WorkspacePause = workspacePause() }, "workspace_paused")
}

// TestServerPauseStopsAGrantedAnswer is the same for the server's Pause.
func TestServerPauseStopsAGrantedAnswer(t *testing.T) {
	t.Parallel()
	scopedPauseStops(t, func(a *store.Authority) { a.ServerPause = serverPause() }, "server_paused")
}

func scopedPauseStops(t *testing.T, pause func(*store.Authority), code string) {
	t.Helper()
	person := Origin{Name: "dashboard", Running: true}
	f := covered()
	if got, err := decider(f).Decide(t.Context(), Call{Origin: person, Member: "m1", Method: protocol.MethodQuestionAnswer, Params: []byte(answer)}); err != nil ||
		got.Kind != Pass {
		t.Fatalf("Decide with no Pause = %+v, %v; want a pass", got, err)
	}
	pause(f.authority)
	got, err := decider(f).Decide(t.Context(), Call{Origin: person, Member: "m1", Method: protocol.MethodQuestionAnswer, Params: []byte(answer)})
	if err != nil || got.Kind != CardOnly || len(got.Reason) < len(code) || got.Reason[:len(code)] != code {
		t.Fatalf("Decide under the Pause = %+v, %v; want CardOnly %s", got, err, code)
	}

	f.engaged = true
	kill := []byte(`{"run_id":"run-1"}`)
	if got, err = decider(f).Decide(t.Context(), Call{Origin: person, Member: "m1", Method: protocol.MethodRunKill, Params: kill, Confirmed: true}); err != nil ||
		got.Kind != CardOnly {
		t.Fatalf("a rule's call under the Pause = %+v, %v; want CardOnly", got, err)
	}
	if got, err = decider(f).Decide(t.Context(), Call{Origin: Origin{Name: "wake"}, Member: "m1", Method: protocol.MethodQuestionAnswer,
		Params: []byte(answer)}); err != nil || got.Kind != Refuse {
		t.Fatalf("a call with no running turn under the Pause = %+v, %v; want Refuse", got, err)
	}
	if got, err = decider(f).Relay(t.Context(), "m1", &domain.Run{ID: "run-1", MemberID: "m1", WorkspaceID: "ws-1"}); err != nil || got.Kind != Refuse {
		t.Fatalf("a relay under the Pause = %+v, %v; want Refuse", got, err)
	}
}
