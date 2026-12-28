package overlap

import (
	"context"
	"maps"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

func TestTransientFailureDoesNotHideAConflictUntilAnotherEdit(t *testing.T) {
	idx := NewIndex(nil, oneWorkspace, nil)
	for _, run := range []domain.RunID{"a", "b"} {
		idx.apply(events.Event{WorkspaceID: "shop", RunID: run, Payload: events.RunDiffPayload{
			Base: "base", Tree: string(run), Files: []events.FileDiffStat{{Path: "shared"}},
		}})
	}
	first := true
	checker := NewChecker(idx, func(context.Context, domain.RunID, domain.RunID, string, string, string, []string) (map[string]string, error) {
		if first {
			first = false
			return nil, context.DeadlineExceeded
		}
		return map[string]string{"shared": "conflict"}, nil
	})
	if got := checker.Risks(t.Context(), "a", "b"); got != nil {
		t.Fatalf("deadline was treated as a verdict: %v", got)
	}
	if got := checker.Risks(t.Context(), "a", "b"); got["shared"] != "conflict" {
		t.Fatalf("same snapshots were not checked again: %v", got)
	}
}

func TestRiskSharesInFlightCheckPastCallerDeadline(t *testing.T) {
	idx := NewIndex(nil, oneWorkspace, nil)
	for _, run := range []domain.RunID{"a", "b"} {
		idx.apply(events.Event{WorkspaceID: "shop", RunID: run, Payload: events.RunDiffPayload{
			Base: "base", Tree: string(run), Files: []events.FileDiffStat{{Path: "shared"}},
		}})
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	release := make(chan struct{})
	calls := 0
	checker := NewChecker(idx, func(ctx context.Context, _, _ domain.RunID, _, _, _ string, _ []string) (map[string]string, error) {
		calls++
		cancel()
		select {
		case <-release:
			return map[string]string{"shared": "conflict"}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	first := checker.Risks(ctx, "a", "b")
	close(release)
	got := checker.Risks(t.Context(), "b", "a")
	if first != nil || !maps.Equal(got, map[string]string{"shared": "conflict"}) || calls != 1 {
		t.Fatalf("first %v, second %v after %d comparisons", first, got, calls)
	}
}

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
	if got := checker.Risks(ctx, "a", "b"); len(got) != 0 || calls != 0 {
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
	if got := checker.Risks(ctx, "a", "b"); calls != 3 || got["a.go"] != "conflict" {
		t.Fatalf("same tree but changed file stats reused stale evidence: %v (%d checks)", got, calls)
	}
	idx.clear("b")
	if got := checker.Risks(ctx, "a", "b"); len(got) != 0 {
		t.Fatalf("stale snapshot: %v", got)
	}
}
