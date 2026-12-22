package overlap

import (
	"context"
	"maps"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

func TestRiskTracksSnapshotsEvenWhenPathsDoNotChange(t *testing.T) {
	idx := NewIndex(nil, oneWorkspace, nil)
	diff := func(run domain.RunID, base, tree, kind string) {
		idx.apply(events.Event{WorkspaceID: "shop", RunID: run, Payload: events.RunDiffPayload{Base: base, Tree: tree,
			Files: []events.FileDiffStat{{Path: "a.go", Status: kind}, {Path: "new.go", Status: "added"}}}})
	}
	diff("a", "base", "a1", "modified")
	diff("b", "other", "b1", "deleted")
	calls := 0
	checker := NewChecker(idx, func(_ context.Context, _, _ domain.RunID, _, _, right string, _ []string) (map[string]string, error) {
		calls++
		if right == "b1" {
			return map[string]string{"a.go": "info"}, nil
		}
		return map[string]string{"a.go": "conflict"}, nil
	})
	ctx := t.Context()
	if got := checker.Risks(ctx, "a", "b"); !maps.Equal(got, map[string]string{"a.go": "warning", "new.go": "warning"}) || calls != 0 {
		t.Fatalf("incomparable snapshots: %v, checks %d", got, calls)
	}
	diff("b", "other", "b1", "modified")
	if got := checker.Risks(ctx, "a", "b"); got["a.go"] != "" || calls != 0 {
		t.Fatalf("unrelated line coordinates reported a verdict: %v", got)
	}
	diff("b", "base", "b1", "modified")
	if checker.Risks(ctx, "a", "b")["a.go"] != "info" || checker.Risks(ctx, "b", "a")["a.go"] != "info" || calls != 1 {
		t.Fatal("same snapshot pair must share a single comparison")
	}
	diff("b", "base", "b2", "modified")
	if checker.Risks(ctx, "a", "b")["a.go"] != "conflict" {
		t.Fatal("later edits to the same file did not escalate")
	}
	diff("b", "base", "b2", "deleted")
	if got := checker.Risks(ctx, "a", "b"); calls != 3 || got["new.go"] != "warning" {
		t.Fatalf("same tree but changed file stats reused stale evidence: %v (%d checks)", got, calls)
	}
	idx.clear("b")
	if got := checker.Risks(ctx, "a", "b"); len(got) != 0 {
		t.Fatalf("stale snapshot: %v", got)
	}
}
