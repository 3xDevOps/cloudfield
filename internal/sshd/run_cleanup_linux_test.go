package sshd

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

func init() {
	readsSessionText[protocol.MethodRunCleanupList] = "runCleanupList: cleanupSource requires the owner in person to read a title, task or subsession purpose"
	noSessionText[protocol.MethodRunCleanupEstimate] = "only session IDs and the estimated byte count"
}

type fakeCleanupRuns struct {
	*fakeRuns
	objects *artifact.Folder
}

func (f *fakeCleanupRuns) CleanupObjects() *artifact.Folder { return f.objects }

func (f *fakeCleanupRuns) CleanupEvidence(context.Context, domain.MemberID, domain.RunID) store.CleanupEvidence {
	return store.CleanupEvidence{Authorized: true, HoldsClear: true, Unpinned: true, RecoverableElsewhere: true, Published: true}
}

func TestRunCleanupPreview(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := storetest.OpenDurable(dir + "/sessions.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	bus, err := events.NewInProc(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bus.Close() }()
	runs := &fakeCleanupRuns{fakeRuns: &fakeRuns{rows: db}}
	s, err := New(Config{Store: db, Bus: bus, Runs: runs, Git: &fakeGit{}, PTY: &fakePTY{}, HostKeyPath: dir + "/host"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	ws := &domain.Workspace{Name: "test", BaseBranch: "main"}
	if createErr := db.CreateWorkspace(ctx, ws); createErr != nil {
		t.Fatal(createErr)
	}
	create := func(name string) *domain.Run {
		t.Helper()
		m := &domain.Member{DisplayName: name, Role: domain.RoleSuperAdmin}
		if createErr := db.CreateMember(ctx, m); createErr != nil {
			t.Fatal(createErr)
		}
		r := &domain.Run{WorkspaceID: ws.ID, MemberID: m.ID, Task: name + "\nMore context", Status: domain.RunCompleted, Mode: domain.LaunchTUI, Harness: "claude"}
		if createErr := db.CreateRun(ctx, r); createErr != nil {
			t.Fatal(createErr)
		}
		return r
	}
	own, other := create("First"), create("Second")
	caller := s.Local(own.MemberID)
	advertised := func() bool {
		t.Helper()
		raw, perr := caller.Call(ctx, protocol.MethodServerInfo, nil)
		var info protocol.ServerInfoResult
		if perr != nil || json.Unmarshal(raw, &info) != nil {
			t.Fatalf("server.info: %s, %v", raw, perr)
		}
		return slices.Contains(info.Features, protocol.FeatureSessionCleanupPreview)
	}
	if advertised() {
		t.Fatal("preview advertised without recovery storage")
	}
	runs.objects, err = artifact.OpenLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !advertised() {
		t.Fatal("preview missing with recovery storage")
	}
	if _, err = db.CaptureState(ctx, runs.objects, artifact.Capture{Run: own.ID, At: time.Now()}, []string{"state"}, strings.NewReader("sample")); err != nil {
		t.Fatal(err)
	}
	list := func() string {
		t.Helper()
		raw, perr := caller.Call(ctx, protocol.MethodRunCleanupList, nil)
		var result protocol.RunCleanupList
		if perr != nil || json.Unmarshal(raw, &result) != nil || result.Revision == "" || len(result.Sessions) != 1 {
			t.Fatalf("cleanup list: %s, %v", raw, perr)
		}
		if row := result.Sessions[0]; row.ID != string(own.ID) || row.Title != "First" || row.LastUsed.IsZero() || row.HeldReason != "" {
			t.Fatalf("expected only the caller's eligible session, got %+v", row)
		}
		return result.Revision
	}
	ids := []string{string(own.ID)}
	selection := func(revision string, ids []string) json.RawMessage {
		return repoParams(t, protocol.RunCleanupEstimateParams{Revision: revision, IDs: ids})
	}
	refuse := func(who *Local, params json.RawMessage) {
		t.Helper()
		if raw, perr := who.Call(ctx, protocol.MethodRunCleanupEstimate, params); perr == nil {
			t.Fatalf("accepted %s: %s", params, raw)
		}
	}
	if _, callErr := s.AssistantLocal(own.MemberID).Call(ctx, protocol.MethodRunCleanupList, nil); callErr == nil {
		t.Fatal("expected a member in person")
	}
	if _, callErr := caller.Call(domain.WithVia(ctx, "sample"), protocol.MethodRunCleanupList, nil); callErr == nil {
		t.Fatal("expected a direct request")
	}
	first, current := list(), list()
	selected := selection(current, ids)
	refuse(caller, selection(first, ids))
	refuse(s.Local(other.MemberID), selected)
	refuse(caller, selection(current, []string{string(other.ID)}))
	refuse(s.AssistantLocal(own.MemberID), selected)
	target := repoParams(t, protocol.RunCleanupEstimateParams{Revision: current, TargetBytes: 1})
	for _, params := range []json.RawMessage{selected, target} {
		raw, perr := caller.Call(ctx, protocol.MethodRunCleanupEstimate, params)
		var result protocol.RunCleanupEstimate
		if perr != nil || json.Unmarshal(raw, &result) != nil || !slices.Equal(result.IDs, ids) || result.ReclaimableBytes <= 0 {
			t.Fatalf("estimate %s: %s, %v", params, raw, perr)
		}
	}
	if _, err = db.UpdateRunStatus(ctx, own.ID, domain.RunRunning, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	refuse(caller, selected)
	refuse(caller, target)
	for method := range methodHandlers {
		if strings.HasPrefix(method, "run.cleanup.") && method != protocol.MethodRunCleanupList && method != protocol.MethodRunCleanupEstimate {
			t.Errorf("unexpected cleanup method %q", method)
		}
	}
	child, _, err := db.ReserveChild(ctx, &domain.ChildReservation{
		ParentRunID: own.ID, RootRunID: own.ID, TreeKey: string(own.ID), WorkspaceID: ws.ID,
		OwnerID: own.MemberID, AccountID: own.MemberID, Harness: "claude", Mode: domain.LaunchTUI,
		Purpose: "Review changes", Task: "Read the diff", IdempotencyKey: "child", RequestHash: "child",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.CreateRunWithID(ctx, &domain.Run{ID: child.RunID, WorkspaceID: ws.ID, MemberID: own.MemberID,
		Title: "Branch summary", Task: "Read the diff", Status: domain.RunCompleted, Harness: "claude", Mode: domain.LaunchTUI}); err != nil {
		t.Fatal(err)
	}
	if err = db.SetChildState(ctx, child.RunID, domain.ChildStarted, "", domain.ChildQueued, domain.ChildLaunching); err != nil {
		t.Fatal(err)
	}
	raw, perr := caller.Call(ctx, protocol.MethodRunCleanupList, nil)
	var family protocol.RunCleanupList
	if perr != nil || json.Unmarshal(raw, &family) != nil || !slices.ContainsFunc(family.Sessions, func(row protocol.RunCleanupSession) bool {
		return row.ID == string(child.RunID) && row.Title == "Review changes"
	}) {
		t.Fatalf("expected subsession purpose in preview: %s, %v", raw, perr)
	}
	if calls := runs.Calls(); len(calls) != 0 {
		t.Fatalf("preview acted on sessions: %v", calls)
	}
}
