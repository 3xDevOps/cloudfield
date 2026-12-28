package sshd

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A saved pull request event gives the link in the repository's own form:
// the run's recorded pull request of that number, and no link without one.
func TestSavedPullRequestEventGivesTheRepositorysLink(t *testing.T) {
	t.Parallel()
	e := newChangesEnv(t, "")
	if err := e.store.RecordRunPullRequest(t.Context(), &store.RunPullRequest{RunID: e.run.ID, Repository: "acme/app", Number: 7, URL: "https://github.com/acme/app/pull/7", State: "open", ObservedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	e.publish(t, e.ws.ID, e.run.ID, events.RunPRPayload{RunID: e.run.ID, Number: 7, URL: "https://github.example/acme/app/pull/7", State: "open"})
	e.publish(t, e.ws.ID, e.run.ID, events.RunPRPayload{RunID: e.run.ID, Number: 8, URL: "https://github.example/acme/app/pull/8", State: "open"})
	want := []string{"https://github.com/acme/app/pull/7", ""}

	c := controlClient(t, e.testEnv)
	changes, _ := pageAll(t, c, protocol.ChangesListParams{Cursor: "0", Kinds: []string{protocol.ChangeKindPR}})
	if len(changes) != 2 {
		t.Fatalf("changes = %+v", changes)
	}
	for i, change := range changes {
		if change.PR == nil || change.PR.URL != want[i] {
			t.Fatalf("change %d = %+v, want link %q", i, change.PR, want[i])
		}
	}

	var res protocol.WorkspaceTimelineResult
	if err := c.Call(protocol.MethodWorkspaceTimeline, protocol.WorkspaceTimelineParams{WorkspaceID: string(e.ws.ID), Types: []string{string(events.TypeRunPR)}}, &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 2 {
		t.Fatalf("timeline = %+v", res.Events)
	}
	for i, ev := range res.Events {
		var p events.RunPRPayload
		if err := json.Unmarshal(ev.Payload, &p); err != nil || p.URL != want[i] {
			t.Fatalf("timeline event %d = %s, %v; want link %q", i, ev.Payload, err, want[i])
		}
	}
}
