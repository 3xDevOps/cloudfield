package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// needsYou answers attention.list with n items and workspace.list with
// reach.
type needsYou struct {
	n     int
	reach []domain.WorkspaceID
}

func (c needsYou) Call(_ context.Context, method string, _ json.RawMessage) (json.RawMessage, *protocol.Error) {
	var res any
	switch method {
	case protocol.MethodAttentionList:
		res = protocol.AttentionListResult{Items: make([]protocol.AttentionItem, c.n)}
	case protocol.MethodWorkspaceList:
		list := protocol.WorkspaceListResult{Workspaces: []protocol.Workspace{}}
		for _, id := range c.reach {
			list.Workspaces = append(list.Workspaces, protocol.Workspace{ID: string(id)})
		}
		res = list
	default:
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "needsYou: no " + method}
	}
	b, _ := json.Marshal(res)
	return b, nil
}

type briefWorld struct {
	db     *store.DB
	svc    *Service
	member domain.MemberID
	ws     domain.WorkspaceID
	now    time.Time
	runs   map[string]domain.RunID
}

func newBriefWorld(t *testing.T, wake bool) *briefWorld {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	db, err := storetest.Open(filepath.Join(dir, "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ws := &domain.Workspace{Name: "proj"}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	ada := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.com", Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err = db.CreateMember(ctx, ada); err != nil {
		t.Fatal(err)
	}
	w := &briefWorld{db: db, member: ada.ID, ws: ws.ID, now: time.Now().UTC().Truncate(time.Second), runs: map[string]domain.RunID{}}
	w.svc = New(Config{Dir: filepath.Join(dir, "assistant"), Store: db, Host: &fakeHost{}, Wake: wake,
		Caller: func(domain.MemberID) tools.Caller { return needsYou{n: 2, reach: []domain.WorkspaceID{ws.ID}} }})
	t.Cleanup(func() { _ = w.svc.Close() })
	return w
}

// run adds a session of the member with status and reason, finished at
// finished when that is set.
func (w *briefWorld) run(t *testing.T, name string, status domain.RunStatus, reason string, finished time.Time) {
	t.Helper()
	w.runIn(t, name, w.member, w.ws, status, reason, finished)
}

func (w *briefWorld) runIn(t *testing.T, name string, member domain.MemberID, ws domain.WorkspaceID, status domain.RunStatus, reason string, finished time.Time) {
	t.Helper()
	r := &domain.Run{WorkspaceID: ws, MemberID: member, Task: name, Harness: "claude", Mode: domain.LaunchACP, Status: status, Reason: reason, Title: "title " + name}
	if !finished.IsZero() {
		r.FinishedAt = &finished
	}
	if err := w.db.CreateRun(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	w.runs[name] = r.ID
}

func TestBriefCountsFromRecords(t *testing.T) {
	w := newBriefWorld(t, true)
	w.run(t, "done", domain.RunCompleted, "", w.now.Add(-time.Hour))
	w.run(t, "merged", domain.RunMerged, "", w.now.Add(-2*time.Hour))
	w.run(t, "failed", domain.RunFailed, "", w.now.Add(-2*time.Hour))
	w.run(t, "old", domain.RunCompleted, "", w.now.Add(-48*time.Hour))
	w.run(t, "limited", domain.RunNeedsAttention, domain.UsageLimitReasonPrefix+"claude", time.Time{})
	w.run(t, "working", domain.RunRunning, "", time.Time{})
	b, err := w.svc.Brief(t.Context(), w.member, w.now)
	if err != nil {
		t.Fatal(err)
	}
	if b.V != protocol.AssistantBriefVersion || !b.Since.Equal(w.now.Add(-24*time.Hour)) {
		t.Fatalf("brief v%d since %v, want v1 since 24 hours ago", b.V, b.Since)
	}
	if b.Finished != 2 || b.Waiting != 2 || b.AtLimit != 1 || b.Handled != 0 || b.Prepared != 0 {
		t.Fatalf("brief = %+v, want 2 finished, 2 waiting, 1 at its limit", b)
	}
	if err = w.svc.BriefSeen(t.Context(), w.member, w.now.Add(-90*time.Minute), w.now); err != nil {
		t.Fatal(err)
	}
	if b, err = w.svc.Brief(t.Context(), w.member, w.now); err != nil || b.Finished != 1 || !b.Since.Equal(w.now.Add(-90*time.Minute)) {
		t.Fatalf("brief after seen = %+v %v, want 1 finished since then", b, err)
	}
}

func TestBriefWorksWithAssistantOff(t *testing.T) {
	w := newBriefWorld(t, true)
	if err := w.db.PutAssistantSettings(t.Context(), w.member, store.AssistantSettings{Off: true, ShareView: true, PreferencesEnabled: true}); err != nil {
		t.Fatal(err)
	}
	w.run(t, "done", domain.RunCompleted, "", w.now.Add(-time.Hour))
	if b, err := w.svc.Brief(t.Context(), w.member, w.now); err != nil || b.Finished != 1 || b.Waiting != 2 {
		t.Fatalf("brief with the Assistant off = %+v %v", b, err)
	}
	off := newBriefWorld(t, false)
	if _, err := off.svc.Brief(t.Context(), off.member, off.now); err == nil || err.Error() != "assistant: the brief is off on this server" {
		t.Fatalf("brief with the option off = %v", err)
	}
	if err := off.svc.BriefSeen(t.Context(), off.member, off.now.Add(-time.Minute), off.now); !errors.Is(err, ErrBriefOff) {
		t.Fatalf("seen with the option off = %v; want ErrBriefOff", err)
	}
	if seen, err := off.db.AssistantBriefSeen(t.Context(), off.member); err != nil || !seen.IsZero() {
		t.Fatalf("stored seen after a refused seen = %v, %v; want never", seen, err)
	}
}

func TestBriefSeenBefore1970KeepsTheDefaultWindow(t *testing.T) {
	early := time.Date(1500, 1, 1, 0, 0, 0, 0, time.UTC)
	fresh := newBriefWorld(t, true)
	stored := newBriefWorld(t, true)
	if err := stored.db.PutAssistantSettings(t.Context(), stored.member, store.AssistantSettings{ShareView: true}); err != nil {
		t.Fatal(err)
	}
	for _, w := range []*briefWorld{fresh, stored} {
		if err := w.svc.BriefSeen(t.Context(), w.member, early, w.now); err != nil {
			t.Fatal(err)
		}
		if seen, err := w.db.AssistantBriefSeen(t.Context(), w.member); err != nil || !seen.IsZero() {
			t.Fatalf("stored seen = %v, %v; want never", seen, err)
		}
		if b, err := w.svc.Brief(t.Context(), w.member, w.now); err != nil || !b.Since.Equal(w.now.Add(-briefWindow)) {
			t.Fatalf("brief since = %v, %v; want the default window", b.Since, err)
		}
	}
}

func TestBriefCountsOnlySessionsInReach(t *testing.T) {
	w := newBriefWorld(t, true)
	ctx := t.Context()
	gone := &domain.Workspace{Name: "gone"}
	if err := w.db.CreateWorkspace(ctx, gone); err != nil {
		t.Fatal(err)
	}
	bo := &domain.Member{DisplayName: "Bo", TailnetLogin: "bo@example.com", Color: "#4363d8", Role: domain.RoleCollaborator}
	if err := w.db.CreateMember(ctx, bo); err != nil {
		t.Fatal(err)
	}
	done := w.now.Add(-time.Hour)
	limit := domain.UsageLimitReasonPrefix + "claude"
	w.run(t, "reached", domain.RunCompleted, "", done)
	w.runIn(t, "primary gone", w.member, gone.ID, domain.RunCompleted, "", done)
	w.runIn(t, "limited gone", w.member, gone.ID, domain.RunNeedsAttention, limit, time.Time{})
	w.run(t, "extra gone", domain.RunCompleted, "", done)
	w.run(t, "limited extra gone", domain.RunNeedsAttention, limit, time.Time{})
	for _, name := range []string{"extra gone", "limited extra gone"} {
		if err := w.db.SetRunRepos(ctx, w.runs[name], []domain.RunRepo{{WorkspaceID: gone.ID, Name: "lib", Path: "/lib", BaseBranch: "main", BaseCommit: "c0"}}); err != nil {
			t.Fatal(err)
		}
	}
	w.runIn(t, "bo's", bo.ID, w.ws, domain.RunCompleted, "", done)
	b, err := w.svc.Brief(ctx, w.member, w.now)
	if err != nil {
		t.Fatal(err)
	}
	if b.Finished != 1 || b.AtLimit != 0 {
		t.Fatalf("brief = %+v; want 1 finished and none at a limit, of the sessions in reach", b)
	}
}

func TestBriefSeenNeverMovesBack(t *testing.T) {
	w := newBriefWorld(t, true)
	ctx := t.Context()
	seen := w.now.Add(-time.Hour)
	for _, at := range []time.Time{seen, seen.Add(-time.Hour)} {
		if err := w.svc.BriefSeen(ctx, w.member, at, w.now); err != nil {
			t.Fatal(err)
		}
	}
	if b, err := w.svc.Brief(ctx, w.member, w.now); err != nil || !b.Since.Equal(seen) {
		t.Fatalf("since = %v %v, want %v kept", b.Since, err, seen)
	}
	err := w.svc.BriefSeen(ctx, w.member, w.now.Add(time.Minute), w.now)
	if err == nil || err.Error() != "assistant.brief.seen: at is after the server's time" {
		t.Fatalf("seen in the future = %v", err)
	}
}

func TestBriefListsNameTheirRoutes(t *testing.T) {
	w := newBriefWorld(t, true)
	w.run(t, "done", domain.RunCompleted, "", w.now.Add(-time.Hour))
	w.run(t, "limited", domain.RunNeedsAttention, domain.UsageLimitReasonPrefix+"claude", time.Time{})
	b, err := w.svc.Brief(t.Context(), w.member, w.now)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]protocol.AssistantRoute{
		protocol.AssistantBriefFinished: {Page: "timeline"},
		protocol.AssistantBriefWaiting:  {Page: "needs-you"},
		protocol.AssistantBriefAtLimit:  {Page: "run", Run: string(w.runs["limited"])},
	}
	if len(b.Lists) != len(want) {
		t.Fatalf("lists = %+v, want %+v", b.Lists, want)
	}
	for name, route := range want {
		if b.Lists[name] != route {
			t.Fatalf("lists = %+v, want %+v", b.Lists, want)
		}
	}
}

func TestBriefAddsRegisteredCounts(t *testing.T) {
	w := newBriefWorld(t, true)
	t.Cleanup(func() {
		briefCounts.mu.Lock()
		defer briefCounts.mu.Unlock()
		briefCounts.counts = nil
	})
	RegisterBriefCount(protocol.AssistantBriefHandled, func(context.Context, domain.MemberID, time.Time) (int, error) { return 3, nil })
	RegisterBriefCount(protocol.AssistantBriefAtLimit, func(context.Context, domain.MemberID, time.Time) (int, error) { return 1, nil })
	b, err := w.svc.Brief(t.Context(), w.member, w.now)
	if err != nil {
		t.Fatal(err)
	}
	if b.Handled != 3 || b.AtLimit != 1 || b.Lists[protocol.AssistantBriefHandled] != (protocol.AssistantRoute{Page: "timeline", Tab: "handled"}) {
		t.Fatalf("brief = %+v", b)
	}
	RegisterBriefCount(protocol.AssistantBriefPrepared, func(context.Context, domain.MemberID, time.Time) (int, error) { return 0, errors.New("no picks") })
	if _, err = w.svc.Brief(t.Context(), w.member, w.now); err == nil || err.Error() != "assistant: count prepared for the brief: no picks" {
		t.Fatalf("a failing count = %v", err)
	}
}

func (*memStore) AssistantBriefSeen(context.Context, domain.MemberID) (time.Time, error) {
	return time.Time{}, nil
}

func (*memStore) SetAssistantBriefSeen(context.Context, domain.MemberID, time.Time) error { return nil }

func (*memStore) AssistantBriefRuns(context.Context, domain.MemberID, time.Time, []domain.WorkspaceID) (int, []domain.RunID, error) {
	return 0, nil, nil
}
