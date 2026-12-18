package server

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/peer"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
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
		{Config{AssistantTeamResponder: true, AssistantTeam: true, AssistantMemory: true, AssistantSandbox: true}, "server: -assistant-team requires active Assistant context checks"},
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

func teamDevice(t *testing.T, db *store.DB, member domain.MemberID) peer.Device {
	t.Helper()
	ctx, subject := t.Context(), string(member)
	if err := db.BindIdentity(ctx, &domain.Identity{Member: member, Provider: "github", Subject: subject, Login: subject}); err != nil {
		t.Fatal(err)
	}
	dev := &domain.Device{Member: member, Provider: "github", Subject: subject, Credential: "made-up-" + subject, Label: "laptop", Status: domain.DeviceApproved}
	if err := db.RegisterDevice(ctx, dev); err != nil {
		t.Fatal(err)
	}
	return peer.Device{Member: member, ID: dev.ID}
}

func TestTeamParticipationRequiresFirstPromptAndEnrollment(t *testing.T) {
	s, root, owner, ws := newWorkspaceDeletionServer(t)
	db, ctx := s.db, t.Context()
	db.SetAssistantMemory(true)
	if err := db.EnableAssistantTeam(ctx); err != nil {
		t.Fatal(err)
	}
	member := memoryMember(t, s, "Blair")
	if err := db.GrantWorkspace(ctx, ws.ID, member, owner.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []domain.MemberID{owner.ID, member} {
		if err := db.PutAssistantSession(ctx, &store.AssistantSession{MemberID: id, Agent: "mock", HarnessSessionID: "synthetic-" + string(id)}); err != nil {
			t.Fatal(err)
		}
	}
	device := teamDevice(t, db, member)
	var checks []domain.MemberID
	policy := store.PeerPolicyStore{DB: db, Now: time.Now, SignedIn: teamSignIn(func(id domain.MemberID, agent string) (bool, error) {
		checks = append(checks, id)
		return agent == "mock", nil
	})}
	if err := db.MarkAssistantFirstPrompt(ctx, owner.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := policy.Enroll(ctx, teamDevice(t, db, owner.ID), ws.ID); err != nil {
		t.Fatal(err)
	}
	if err := policy.Enroll(ctx, device, ws.ID); !errors.Is(err, peer.ErrUnavailable) || slices.Contains(checks, member) {
		t.Fatalf("before first prompt, enrollment = %v, sign-in checks = %v", err, checks)
	}
	checkUnenrolled := func(from, to domain.MemberID) {
		t.Helper()
		if p, err := policy.Member(ctx, device, ws.ID); err != nil || p != (peer.MemberPolicy{}) {
			t.Fatalf("before enrollment, policy = %+v, %v", p, err)
		}
		b := peer.Binding{Member: from, Turn: "turn"}
		r := peer.Request{Workspace: ws.ID, To: to, Kind: "preference", Topic: "queue", Key: "ask"}
		got, err := policy.AskShared(ctx, b, r, func(context.Context, *sql.Tx, peer.Binding, peer.Record, permissions.Actor, permissions.Actor, []peer.Read) error {
			return nil
		})
		if err != nil || got.ID == "" || got.State != "unavailable" || got.Answer != nil || slices.Contains(checks, member) {
			t.Fatalf("before enrollment, lookup = %+v, %v, sign-in checks = %v", got, err, checks)
		}
	}
	checkUnenrolled(owner.ID, member)
	if err := db.MarkAssistantFirstPrompt(ctx, member, time.Now()); err != nil {
		t.Fatal(err)
	}
	checkUnenrolled(member, owner.ID)
	raw, err := sql.Open("sqlite", StorePath(root))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	var reads int
	if err := raw.QueryRowContext(ctx, "SELECT count(*) FROM peer_read").Scan(&reads); err != nil || reads != 0 {
		t.Fatalf("before enrollment, reads = %d, %v", reads, err)
	}
	if err := policy.Enroll(ctx, device, ws.ID); err != nil || !slices.Contains(checks, member) {
		t.Fatalf("after first prompt, enrollment = %v, sign-in checks = %v", err, checks)
	}
	if p, err := policy.Member(ctx, device, ws.ID); err != nil || p.EnrolledAt.IsZero() {
		t.Fatalf("after enrollment, policy = %+v, %v", p, err)
	}
}

func TestPeerPreviewUsesSignedInOwnerAndSharedVersion(t *testing.T) {
	s, _, m, ws := newWorkspaceDeletionServer(t)
	db, ctx := s.db, t.Context()
	db.SetAssistantMemory(true)
	if err := db.EnableAssistantTeam(ctx); err != nil {
		t.Fatal(err)
	}
	device := teamDevice(t, db, m.ID)
	signed := true
	policy := store.PeerPolicyStore{DB: db, Now: time.Now, SignedIn: teamSignIn(func(id domain.MemberID, agent string) (bool, error) {
		if id != m.ID || agent != "mock" {
			t.Fatal("unexpected member or agent")
		}
		return signed, nil
	})}
	if err := policy.Enroll(ctx, device, ws.ID); !errors.Is(err, peer.ErrUnavailable) {
		t.Fatalf("enrollment before setup: %v", err)
	}
	if err := db.PutAssistantSession(ctx, &store.AssistantSession{MemberID: m.ID, Agent: "mock", HarnessSessionID: "synthetic"}); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkAssistantFirstPrompt(ctx, m.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := policy.Enroll(ctx, device, ws.ID); err != nil {
		t.Fatal(err)
	}
	entry, err := db.PutMemoryEntry(ctx, m.ID, memstore.Write{Kind: memstore.KindContext, Slug: "queue", WorkspaceID: ws.ID, Body: "Use the queue.", WrittenBy: memstore.ByPerson, SourceKind: memstore.SourceSettings, Trust: memstore.LevelPerson})
	if err != nil {
		t.Fatal(err)
	}
	entry, err = db.SetMemoryShare(ctx, m.ID, entry.ID, memstore.ShareShareable, entry.Version, string(device.ID))
	if err != nil {
		t.Fatal(err)
	}
	preview := teamPreview(policy)
	got, err := preview(ctx, device, ws.ID, entry.ID, entry.Version)
	if err != nil || got == nil || got.ID != entry.ID || got.Version != entry.Version || got.Body != entry.Body || got.SourceKind != entry.SourceKind || got.WrittenBy != entry.WrittenBy || !got.UpdatedAt.Equal(entry.UpdatedAt) {
		t.Fatalf("projection %+v, %v", got, err)
	}
	signed = false
	if q, err := preview(ctx, device, ws.ID, entry.ID, entry.Version); q != nil || !errors.Is(err, peer.ErrUnavailable) {
		t.Fatalf("signed out = %+v, %v", q, err)
	}
}

func TestTeamRestartClosesPendingLookups(t *testing.T) {
	s, root, owner, ws := newWorkspaceDeletionServer(t)
	ctx := t.Context()
	to := memoryMember(t, s, "Blair")
	if err := s.db.GrantWorkspace(ctx, ws.ID, to, owner.ID); err != nil {
		t.Fatal(err)
	}
	// Keep the request clock fixed so a slow restart cannot expire it in Result.
	now := time.Now().UTC()
	db := store.PeerStore{DB: s.db, Now: func() time.Time { return now }, Check: func(_ context.Context, _ *sql.Tx, _ peer.Binding, _ peer.Record, _, _ permissions.Actor, _ []peer.Read) error {
		return nil
	}}
	b := peer.Binding{Member: owner.ID, Turn: "turn-a"}
	r := peer.Request{Workspace: ws.ID, To: to, Kind: "preference", Topic: "queue", Key: "ask-1"}
	got, fresh, err := db.Reserve(ctx, b, r)
	if err != nil || !fresh || got.State != "pending" {
		t.Fatalf("reserve %+v, %v", got, err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := memoryServer(t, root, true)
	t.Cleanup(func() { _ = restarted.Close() })
	db.DB = restarted.db
	receipt, err := db.Result(ctx, b, got.ID)
	if err != nil || receipt.State != "unavailable" || receipt.ExpiresAt != nil || receipt.Answer != nil {
		t.Fatalf("restart %+v, %v", receipt, err)
	}
}

func TestTeamSignInAfterNewConversation(t *testing.T) {
	s, _, owner, ws := newWorkspaceDeletionServer(t)
	db, ctx := s.db, t.Context()
	db.SetAssistantMemory(true)
	if err := db.EnableAssistantTeam(ctx); err != nil {
		t.Fatal(err)
	}
	device := teamDevice(t, db, owner.ID)
	if err := db.PutAssistantSession(ctx, &store.AssistantSession{MemberID: owner.ID, Agent: "codex", HarnessSessionID: "synthetic"}); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkAssistantFirstPrompt(ctx, owner.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ResetAssistantSession(ctx, owner.ID); err != nil {
		t.Fatal(err)
	}
	ready := false
	policy := store.PeerPolicyStore{DB: db, Now: time.Now, SignedIn: teamSignIn(func(id domain.MemberID, agent string) (bool, error) {
		return ready && id == owner.ID && agent == "codex", nil
	})}
	if err := policy.Enroll(ctx, device, ws.ID); !errors.Is(err, peer.ErrUnavailable) {
		t.Fatalf("no ready agent: %v", err)
	}
	ready = true
	if err := policy.Enroll(ctx, device, ws.ID); err != nil {
		t.Fatal(err)
	}
}

func TestTeamSweepRetiresStoredRequests(t *testing.T) {
	s, _, owner, ws := newWorkspaceDeletionServer(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	to := memoryMember(t, s, "Blair")
	if err := s.db.GrantWorkspace(ctx, ws.ID, to, owner.ID); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC()
	db := store.PeerStore{DB: s.db, Now: func() time.Time { return start }, Check: func(context.Context, *sql.Tx, peer.Binding, peer.Record, permissions.Actor, permissions.Actor, []peer.Read) error {
		return nil
	}}
	b := peer.Binding{Member: owner.ID, Turn: "turn-a"}
	r := peer.Request{Workspace: ws.ID, To: to, Kind: "preference", Topic: "queue", Key: "ask-1"}
	first, fresh, err := db.Reserve(ctx, b, r)
	if err != nil || !fresh || first.State != "pending" {
		t.Fatalf("reserve: %+v %v", first, err)
	}
	for _, age := range []time.Duration{time.Minute, 31 * 24 * time.Hour} {
		at := start.Add(age)
		tick := make(chan time.Time)
		done := make(chan struct{})
		run, stop := context.WithCancel(ctx)
		go func() { defer close(done); sweep(run, s.db, s.assistant, tick, func() time.Time { return at }) }()
		select {
		case tick <- at:
		case <-time.After(5 * time.Second):
			stop()
			t.Fatal("sweep deadline")
		}
		stop()
		<-done
		if age == time.Minute {
			got, resultErr := db.Result(ctx, b, first.ID)
			if resultErr != nil || got.State != "unavailable" || got.ExpiresAt != nil {
				t.Errorf("after expiry: %+v %v", got, resultErr)
			}
		}
	}
	db.Now = func() time.Time { return start.Add(31 * 24 * time.Hour) }
	again, fresh, err := db.Reserve(ctx, b, r)
	if err != nil || !fresh || again.ID == first.ID {
		t.Fatalf("after retention: %+v %v", again, err)
	}
}
