package sshd

import (
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// A permission request is listed with when it opened, on attention.list and
// on the session's record, whatever the session's status did since: a
// request that opens during a running turn moves no status, and a quiet
// turn's parking moves it later. Each item keeps its own age; the session
// record carries the oldest's.
func TestAttentionSinceIsWhenTheRequestOpened(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.Control = control.New(control.Config{}) })
	ctx := t.Context()
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "fix the build", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	older := time.Now().UTC().Add(-45 * time.Minute).Truncate(time.Millisecond)
	younger := older.Add(40 * time.Minute)
	e.runs.mu.Lock()
	e.runs.acpPending = map[domain.RunID][]acphost.Request{run.ID: {
		{ID: "req-a", Kind: acphost.RequestPermission, Title: "Run npm install"},
		{ID: "req-b", Kind: acphost.RequestPermission, Title: "Run npm test"},
	}}
	e.runs.opened = map[domain.RunID]map[domain.RunInputRequest]time.Time{run.ID: {
		{ID: "req-a", SessionID: "s1", Kind: "permission"}: younger,
		{ID: "req-b", SessionID: "s1", Kind: "permission"}: older,
		// A request that closed after its time was read is not listed.
		{ID: "req-0", SessionID: "s1", Kind: "permission"}: older.Add(-time.Hour),
	}}
	e.runs.mu.Unlock()
	want, shown := older.Format(time.RFC3339Nano), younger.Format(time.RFC3339Nano)
	for _, parked := range []bool{false, true} {
		status, reason := domain.RunRunning, "agent resumed"
		if parked {
			status, reason = domain.RunNeedsAttention, "stalled: no output or file changes for 10m"
		}
		if _, err := e.store.UpdateRunStatus(ctx, run.ID, status, reason, domain.ActivityNeedsYou, nil, nil); err != nil {
			t.Fatal(err)
		}
		items := attentionResult(t, e, e.member.ID).Items
		if len(items) != 2 || items[0].Kind != protocol.AttentionKindPermission || items[1].Kind != protocol.AttentionKindPermission ||
			items[0].Request == nil || items[0].Request.ID != "req-b" || items[0].Since != want ||
			items[1].Request == nil || items[1].Request.ID != "req-a" || items[1].Since != shown {
			t.Fatalf("parked %v: items %+v, want req-b since %s and req-a since %s", parked, items, want, shown)
		}
		row, err := e.store.GetRun(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if record := e.srv.runSnapshot(t.Context(), e.member.ID, row); record.NeedsYouSince == nil || *record.NeedsYouSince != want {
			t.Fatalf("parked %v: needs_you_since = %v, want %s", parked, record.NeedsYouSince, want)
		}
		e.runs.setPaused(run.ID, true)
		if record := e.srv.runSnapshot(t.Context(), e.member.ID, row); record.NeedsYouSince != nil {
			t.Fatalf("parked %v: needs_you_since = %s on a paused session", parked, *record.NeedsYouSince)
		}
		e.runs.setPaused(run.ID, false)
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
	if record := e.srv.runSnapshot(t.Context(), e.member.ID, row); record.NeedsYouSince != nil {
		t.Fatalf("needs_you_since = %s on a working session", *record.NeedsYouSince)
	}
}

// A Background session has no terminal to answer a question in: its
// question waits on nobody, and its permission request does.
func TestABackgroundQuestionNeedsNobody(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "fix the build", Harness: "codex", Mode: domain.LaunchHeadless, Status: domain.RunRunning}
	if err := e.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	asked := time.Now().UTC().Add(-time.Hour).Truncate(time.Millisecond)
	set := func(kind, inputKind string) {
		e.runs.mu.Lock()
		e.runs.acpPending = map[domain.RunID][]acphost.Request{run.ID: {{ID: "req-1", Kind: kind}}}
		e.runs.opened = map[domain.RunID]map[domain.RunInputRequest]time.Time{run.ID: {{ID: "req-1", SessionID: "s1", Kind: inputKind}: asked}}
		e.runs.mu.Unlock()
	}
	row, err := e.store.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	set(acphost.RequestQuestion, "question")
	if record := e.srv.runSnapshot(t.Context(), e.member.ID, row); record.NeedsYouSince != nil {
		t.Fatalf("needs_you_since = %s for a question nobody can answer", *record.NeedsYouSince)
	}
	set(acphost.RequestPermission, "permission")
	if record := e.srv.runSnapshot(t.Context(), e.member.ID, row); record.NeedsYouSince == nil || *record.NeedsYouSince != asked.Format(time.RFC3339Nano) {
		t.Fatalf("needs_you_since = %v for a permission request, want %s", record.NeedsYouSince, asked.Format(time.RFC3339Nano))
	}
}
