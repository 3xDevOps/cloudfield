package sshd

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A permission request that opens during a running turn is listed with when
// it opened, not with the turn's start, on attention.list and on the
// session's record.
func TestAttentionSinceIsWhenTheRequestOpened(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.Control = control.New(control.Config{}) })
	ctx := t.Context()
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "fix the build", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.UpdateRunStatus(ctx, run.ID, domain.RunRunning, "agent resumed", domain.ActivityWorking, nil, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	opened := time.Now().UTC()
	if _, err := e.store.UpdateRunStatus(ctx, run.ID, domain.RunRunning, "agent resumed", domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatal(err)
	}
	e.runs.mu.Lock()
	e.runs.acpPending = map[domain.RunID][]acphost.Request{run.ID: {{ID: "req-1", Kind: acphost.RequestPermission, Title: "Run npm test"}}}
	e.runs.mu.Unlock()
	row, err := e.store.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.StatusChangedAt == nil || !row.StatusChangedAt.Before(opened) {
		t.Fatalf("status_changed_at = %v, want the turn's start, before %v", row.StatusChangedAt, opened)
	}

	item, ok := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[run.ID]
	if !ok || item.Kind != protocol.AttentionKindPermission {
		t.Fatalf("item = %+v, want the permission request", item)
	}
	since, err := time.Parse(time.RFC3339Nano, item.Since)
	if err != nil || since.Before(opened.Add(-10*time.Millisecond)) {
		t.Fatalf("since = %q (%v), want when the request opened, about %v", item.Since, err, opened)
	}
	record := e.srv.runSnapshot(row)
	if record.NeedsYouSince == nil || *record.NeedsYouSince != item.Since {
		t.Fatalf("needs_you_since = %v, want %s", record.NeedsYouSince, item.Since)
	}

	if _, err := e.store.UpdateRunStatus(ctx, run.ID, domain.RunRunning, "agent resumed", domain.ActivityWorking, nil, nil); err != nil {
		t.Fatal(err)
	}
	if row, err = e.store.GetRun(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	if record = e.srv.runSnapshot(row); record.NeedsYouSince != nil {
		t.Fatalf("needs_you_since = %s on a working session", *record.NeedsYouSince)
	}
}
