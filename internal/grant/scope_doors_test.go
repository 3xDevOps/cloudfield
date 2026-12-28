package grant

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func pauseIn(ws domain.WorkspaceID) *store.ScopedPause {
	return &store.ScopedPause{Scope: store.WorkspaceScope(ws), Workspace: ws, PausedAt: now, PausedBy: "m9", Via: "cli"}
}

// The Pause of any workspace a session reaches stops each door that acts on
// it: an answer in a turn, a call no person confirmed, a call with no turn
// and a watch relay.
func TestAPauseOfAnyWorkspaceTheSessionReachesStopsEachDoor(t *testing.T) {
	t.Parallel()
	turn := Origin{Name: "phone", Running: true}
	doors := []struct {
		name   string
		decide func(*Decider, *fakeStore) (Decision, error)
		free   Kind
		held   Kind
	}{
		{"an answer in a turn", func(d *Decider, _ *fakeStore) (Decision, error) {
			return d.Decide(t.Context(), Call{Origin: turn, Member: "m1", Method: protocol.MethodQuestionAnswer, Params: json.RawMessage(answer), Confirmed: true})
		}, Pass, CardOnly},
		{"a call no person confirmed", func(d *Decider, _ *fakeStore) (Decision, error) {
			return d.Decide(t.Context(), Call{Origin: turn, Member: "m1", Method: protocol.MethodRunKill, Params: json.RawMessage(`{"run_id":"run-1"}`)})
		}, Rules, Refuse},
		{"a call with no turn", func(d *Decider, f *fakeStore) (Decision, error) {
			f.engaged = true
			return d.Decide(t.Context(), Call{Origin: Origin{Name: "dashboard"}, Member: "m1", Method: protocol.MethodQuestionAnswer, Params: json.RawMessage(answer)})
		}, Park, Refuse},
		{"a watch relay", func(d *Decider, f *fakeStore) (Decision, error) {
			f.engaged = true
			return d.Relay(t.Context(), "m1", f.run)
		}, Rules, Refuse},
	}
	for _, door := range doors {
		for _, paused := range []domain.WorkspaceID{"", "ws-1", "ws-2"} {
			f := covered()
			f.run.Extras = []domain.RunRepo{{WorkspaceID: "ws-2"}}
			if paused != "" {
				f.pausedIn = map[domain.WorkspaceID]*store.ScopedPause{paused: pauseIn(paused)}
			}
			got, err := door.decide(decider(f), f)
			want := door.free
			if paused != "" {
				want = door.held
			}
			if err != nil || got.Kind != want || paused != "" && !strings.Contains(got.Reason, "workspace "+string(paused)+" is paused") {
				t.Errorf("%s with %q paused = %+v, %v; want kind %d", door.name, paused, got, err, want)
			}
		}
	}
}
