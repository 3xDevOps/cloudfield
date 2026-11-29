package sshd

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A permission request is listed with when it opened, on attention.list and
// on the session's record, whatever the session's status did since: a
// request that opens during a running turn moves no status, and a quiet
// turn's parking moves it later.
func TestAttentionSinceIsWhenTheRequestOpened(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.Control = control.New(control.Config{}) })
	ctx := t.Context()
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "fix the build", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	opened := time.Now().UTC().Add(-45 * time.Minute).Truncate(time.Millisecond)
	older := opened.Add(-10 * time.Minute)
	e.runs.mu.Lock()
	e.runs.acpPending = map[domain.RunID][]acphost.Request{run.ID: {{ID: "req-1", Kind: acphost.RequestPermission, Title: "Run npm test"}}}
	e.runs.opened = map[domain.RunID]map[string]time.Time{run.ID: {"req-1": opened, "req-0": older}}
	e.runs.mu.Unlock()
	want := opened.Format(time.RFC3339Nano)
	for _, parked := range []bool{false, true} {
		status, reason := domain.RunRunning, "agent resumed"
		if parked {
			status, reason = domain.RunNeedsAttention, "stalled: no output or file changes for 10m"
		}
		if _, err := e.store.UpdateRunStatus(ctx, run.ID, status, reason, domain.ActivityNeedsYou, nil, nil); err != nil {
			t.Fatal(err)
		}
		item, ok := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[run.ID]
		if !ok || item.Kind != protocol.AttentionKindPermission || item.Since != want {
			t.Fatalf("parked %v: item %+v, want the permission request since %s", parked, item, want)
		}
		row, err := e.store.GetRun(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		// The record carries the oldest request still open.
		if record := e.srv.runSnapshot(row); record.NeedsYouSince == nil || *record.NeedsYouSince != older.Format(time.RFC3339Nano) {
			t.Fatalf("parked %v: needs_you_since = %v, want %s", parked, record.NeedsYouSince, older.Format(time.RFC3339Nano))
		}
	}

	e.runs.mu.Lock()
	e.runs.acpPending, e.runs.opened = nil, nil
	e.runs.mu.Unlock()
	if _, err := e.store.UpdateRunStatus(ctx, run.ID, domain.RunRunning, "agent resumed", domain.ActivityWorking, nil, nil); err != nil {
		t.Fatal(err)
	}
	row, err := e.store.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if record := e.srv.runSnapshot(row); record.NeedsYouSince != nil {
		t.Fatalf("needs_you_since = %s on a working session", *record.NeedsYouSince)
	}
}
