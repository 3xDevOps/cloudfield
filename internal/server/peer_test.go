package server

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestTeamSwitchMatrix(t *testing.T) {
	for _, tc := range []struct {
		cfg  Config
		want string
	}{
		{Config{AssistantTeam: true}, "server: -assistant-team requires -assistant-memory"},
		{Config{AssistantTeam: true, AssistantMemory: true}, "server: -assistant-team requires active Assistant context checks"},
		{Config{AssistantTeamResponder: true}, "server: -assistant-team-responder requires -assistant-team"},
		{Config{AssistantTeamResponder: true, AssistantMemory: true}, "server: -assistant-team-responder requires -assistant-team"},
		{Config{AssistantTeamResponder: true, AssistantTeam: true}, "server: -assistant-team requires -assistant-memory"},
		{Config{AssistantTeamResponder: true, AssistantTeam: true, AssistantMemory: true}, "server: -assistant-team-responder requires the Assistant sandbox"},
	} {
		cfg := tc.cfg
		cfg.DataDir = filepath.Join(t.TempDir(), "data")
		cfg.Runtime = workspaceDeletionRuntime{}
		s, err := New(t.Context(), cfg)
		if s != nil {
			_ = s.Close()
			t.Fatalf("server started, want %q", tc.want)
		}
		if err == nil || err.Error() != tc.want {
			t.Errorf("startup error = %v, want %q", err, tc.want)
		}
		if _, err := os.Stat(cfg.DataDir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("data directory after refusal: %v, want absent", err)
		}
	}
}

func TestTeamOffPreservesNonparticipant(t *testing.T) {
	s, root, admin, ws := newWorkspaceDeletionServer(t)
	ctx := t.Context()
	member := memoryMember(t, s, "Ada")
	if err := s.db.GrantWorkspace(ctx, ws.ID, member, admin.ID); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: ws.ID, MemberID: member, Task: "choose a database", Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := s.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.UpdateRunStatus(ctx, run.ID, domain.RunNeedsAttention, "needs input: which database?", domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatal(err)
	}
	check := func(s *Server, memory bool) {
		t.Helper()
		if got := slices.Contains(memoryFeatures(t, s, member), protocol.FeatureAssistantMemory); got != memory {
			t.Errorf("memory feature = %t, want %t", got, memory)
		}
		var board protocol.RunListResult
		if err := memoryCall(t, s, member, protocol.MethodRunList, protocol.RunListParams{}, &board); err != nil {
			t.Fatal(err)
		}
		if len(board.Runs) != 1 || board.Runs[0].ID != string(run.ID) || board.Runs[0].Activity != string(domain.ActivityNeedsYou) {
			t.Fatalf("board = %+v, want the member's session", board.Runs)
		}
		var needs protocol.AttentionListResult
		if err := memoryCall(t, s, member, protocol.MethodAttentionList, protocol.AttentionListParams{}, &needs); err != nil {
			t.Fatal(err)
		}
		if len(needs.Items) != 1 || needs.Items[0].RunID != string(run.ID) || needs.Items[0].Kind != protocol.AttentionKindNeedsInput {
			t.Fatalf("Needs you = %+v, want the session's question", needs.Items)
		}
	}
	check(s, false)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = memoryServer(t, root, true)
	t.Cleanup(func() { _ = s.Close() })
	check(s, true)
}
