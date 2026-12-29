package grant

import (
	"encoding/json"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A watch change no person confirmed is refused under the Pause of the
// watched session's workspace, or of a stored watch's own workspace.
func TestAWatchChangeIsRefusedUnderItsWorkspacePause(t *testing.T) {
	t.Parallel()
	turn := Origin{Name: "phone", Running: true}
	for _, tc := range []struct {
		name, method, params string
		watch                *store.Watch
		paused               domain.WorkspaceID
	}{
		{"create on a session", protocol.MethodWatchCreate, `{"target":{"kind":"run","run_id":"run-1"}}`, nil, "ws-1"},
		{"create on a pull request of a session", protocol.MethodWatchCreate,
			`{"target":{"kind":"pr","run_id":"run-1","repo":"acme/app","number":7}}`, nil, "ws-1"},
		{"resume a session's watch", protocol.MethodWatchUpdate, `{"watch_id":"w-1","paused":false}`,
			&store.Watch{ID: "w-1", WorkspaceID: "ws-1", RunID: "run-1"}, "ws-1"},
		{"delete a watch of another workspace", protocol.MethodWatchDelete, `{"watch_id":"w-2"}`,
			&store.Watch{ID: "w-2", WorkspaceID: "ws-2", TargetKind: protocol.WatchTargetPR, Repo: "acme/app", Number: 7}, "ws-2"},
	} {
		for _, paused := range []domain.WorkspaceID{"", tc.paused} {
			f := covered()
			f.watch = tc.watch
			if paused != "" {
				f.pausedIn = map[domain.WorkspaceID]*store.ScopedPause{paused: pauseIn(paused)}
			}
			got, err := decider(f).Decide(t.Context(), Call{Origin: turn, Member: "m1", Method: tc.method, Params: json.RawMessage(tc.params)})
			if refused := got.Kind == Refuse; err != nil || refused != (paused != "") {
				t.Errorf("%s with %q paused = %+v, %v; want refused %v", tc.name, paused, got, err, paused != "")
			}
		}
	}
}
