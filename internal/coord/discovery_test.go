package coord

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/carrytest"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func discover(t *testing.T, h *coordHarness, p protocol.CoordStatusParams) protocol.CoordStatusResult {
	t.Helper()
	st, err := h.svc.ownStatus(t.Context(), h.run(0), p)
	if err != nil {
		t.Fatalf("status %+v: %v", p, err)
	}
	return st
}

func TestCompactStatusKeepsFamilyAndLiveOverlaps(t *testing.T) {
	h := newHarness(t, 40)
	ctx := t.Context()
	self, child, active, grace := h.run(0), h.run(1), h.run(2), h.run(3)
	h.svc.cfg.Children = familyOf{self, child, h.run(4)}
	h.peers.pair(self, grace, "old.go")
	discover(t, h, protocol.CoordStatusParams{Full: true})
	h.advance(radarRefreshInterval)
	h.peers.hub(self, []domain.RunID{child, active}, "a.go", "b.go", "c.go")
	h.runs[1].Task = "a" + strings.Repeat("é", 400)
	if err := h.db.UpdateRun(ctx, h.runs[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.UpdateRunStatus(ctx, child, domain.RunNeedsAttention, strings.Repeat("waiting ", 100), domain.ActivityWaitingCI, nil, nil); err != nil {
		t.Fatal(err)
	}
	msg, err := h.svc.Send(ctx, self, sendParams(child, "ping"))
	if err != nil {
		t.Fatal(err)
	}
	st := discover(t, h, protocol.CoordStatusParams{})
	if st.PeerTotal != 39 || !st.PeersTruncated || len(st.Peers) != 3 || st.Peers[1].RunID != string(h.run(4)) || st.Peers[2].RunID != string(active) {
		t.Fatalf("compact status = %+v; want two family peers then the live overlap", st)
	}
	p := st.Peers[0]
	if p.RunID != string(child) || p.State != protocol.CoordPeerLineage || p.Activity != string(domain.ActivityWaitingCI) || p.Reason != "" || p.Wait != "" ||
		p.LastSent == nil || p.LastSent.MessageID != msg.MessageID || !p.TaskTruncated || p.TaskBytes != 801 || len(p.Task) > 120 || !utf8.ValidString(p.Task) ||
		!slices.Equal(p.Files, []string{"a.go", "b.go"}) || p.FileTotal != 3 || !p.FilesTruncated {
		t.Fatalf("compact child = %+v", p)
	}
	if wire, err := json.Marshal(st); err != nil || len(wire) > 2048 {
		t.Fatalf("compact status = %d bytes, %v; want <= 2 KiB for three peers", len(wire), err)
	}
	full := discover(t, h, protocol.CoordStatusParams{Full: true})
	if !slices.Equal(st.Capabilities, full.Capabilities) || !slices.ContainsFunc(full.Peers, func(p protocol.CoordPeer) bool {
		return p.RunID == string(grace) && p.State == protocol.CoordPeerGrace
	}) {
		t.Fatalf("full status missing grace or capabilities differ: %+v", full)
	}
}

func TestDiscoveryLooksPastFullStatusBeforeEditing(t *testing.T) {
	h := newHarness(t, protocol.CoordMaxStatusPeers+2)
	ctx := t.Context()
	self, target := h.run(0), h.run(1)
	family := familyOf{self}
	for _, r := range h.runs[2:] {
		family = append(family, r.ID)
	}
	h.svc.cfg.Children = family
	h.runs[1].Task = strings.Repeat("a", 600) + " rotation"
	if err := h.db.UpdateRun(ctx, h.runs[1]); err != nil {
		t.Fatal(err)
	}
	if err := h.db.SetRunTitle(ctx, target, "Rotate tokens"); err != nil {
		t.Fatal(err)
	}
	if err := h.db.SetRunBranch(ctx, target, "fix/logout", domain.BranchByAgent); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.UpdateRunStatus(ctx, target, domain.RunNeedsAttention, "waiting for CI", domain.ActivityWaitingCI, nil, nil); err != nil {
		t.Fatal(err)
	}
	msg, err := h.svc.Send(ctx, self, sendParams(target, "ping"))
	if err != nil {
		t.Fatal(err)
	}
	const path = "src/login.go"
	h.svc.cfg.PeerFiles = func(ws domain.WorkspaceID, file string, words []string) map[domain.RunID][]string {
		if ws == h.workspace && (file == path || slices.Contains(words, "login")) {
			return map[domain.RunID][]string{target: {path}}
		}
		return nil
	}
	full := discover(t, h, protocol.CoordStatusParams{Full: true})
	if slices.ContainsFunc(full.Peers, func(p protocol.CoordPeer) bool { return p.RunID == string(target) }) {
		t.Fatal("expected target beyond full status window")
	}
	for _, query := range []protocol.CoordStatusParams{{Peer: string(target)}, {File: path}, {Search: "TOKENS"}, {Search: "rotation"}, {Search: "logout"}, {Search: "LOGIN"}} {
		st := discover(t, h, query)
		if st.PeerTotal != len(h.runs)-1 || st.MatchTotal != 1 || len(st.Peers) != 1 || st.Peers[0].RunID != string(target) {
			t.Fatalf("lookup %+v = %+v", query, st)
		}
		p := st.Peers[0]
		if p.Match == "" || len(p.Files) != 0 || p.State != protocol.CoordPeerWorkspace || p.LastSent == nil || p.LastSent.MessageID != msg.MessageID {
			t.Fatalf("lookup %+v gave wrong relationship, match or receipt: %+v", query, p)
		}
		if query.Peer != "" && (p.Reason != "waiting for CI" || len(p.Task) != protocol.CoordMaxStatusTaskBytes) {
			t.Fatalf("exact peer lacks detail: %+v", p)
		}
	}
	for _, query := range []protocol.CoordStatusParams{{Peer: string(target) + "x"}, {Peer: string(self)}, {File: "login.go"}, {Search: "missing"}} {
		if st := discover(t, h, query); len(st.Peers) != 0 || st.MatchTotal != 0 {
			t.Fatalf("lookup %+v returned filler peers: %+v", query, st)
		}
	}
}

func TestDiscoveryRanksCoverageThenRelationshipAndRecency(t *testing.T) {
	h := newHarness(t, 8)
	ctx := t.Context()
	h.svc.cfg.Children = familyOf{h.run(0), h.run(1)}
	h.peers.pair(h.run(0), h.run(2), "shared.go")
	if err := h.db.SetRunTitle(ctx, h.run(3), "deploy"); err != nil {
		t.Fatal(err)
	}
	recent := &domain.Run{WorkspaceID: h.workspace, MemberID: h.runs[0].MemberID, Task: "task", Harness: "claude",
		Mode: domain.LaunchTUI, Status: domain.RunRunning, CreatedAt: h.runs[7].CreatedAt.Add(time.Hour)}
	if err := h.db.CreateRun(ctx, recent); err != nil {
		t.Fatal(err)
	}
	st := discover(t, h, protocol.CoordStatusParams{Search: "task DEPLOY task"})
	if len(st.Peers) != 5 || st.MatchTotal != 8 || st.PeerTotal != 8 || !st.PeersTruncated {
		t.Fatalf("ranked search = %+v", st)
	}
	for i, run := range []domain.RunID{h.run(3), h.run(1), h.run(2), recent.ID} {
		if st.Peers[i].RunID != string(run) {
			t.Fatalf("rank %d: want %s, got %+v", i, run, st.Peers)
		}
	}
}

func TestDiscoveryHonorsOutboundMailRestrictions(t *testing.T) {
	carried := &fakeCarryMail{confined: map[domain.RunID]bool{}}
	h := newHarness(t, 3, func(c *Config) { c.CarryMail = carried })
	carried.confined[h.run(0)], carried.confined[h.run(1)] = true, true
	h.peers.pair(h.run(0), h.run(2), "secret.go")
	for _, p := range []protocol.CoordStatusParams{{Full: true}, {Search: "task"}, {Peer: string(h.run(2))}} {
		st := discover(t, h, p)
		if st.PeerTotal != 1 || p.Peer != "" && len(st.Peers) != 0 || p.Peer == "" && (len(st.Peers) != 1 || st.Peers[0].RunID != string(h.run(1))) {
			t.Fatalf("confined lookup %+v: %+v", p, st)
		}
	}
	if len(carried.asked) != 0 {
		t.Fatal("read-only status recorded a refusal")
	}
	isolated := *h.runs[0]
	isolated.ID, isolated.Permission = "", domain.PermissionIsolated
	if err := h.db.CreateRun(t.Context(), &isolated); err != nil {
		t.Fatal(err)
	}
	st, err := h.svc.ownStatus(t.Context(), isolated.ID, protocol.CoordStatusParams{Search: "task"})
	if err != nil || st.PeerTotal != 0 || st.MatchTotal != 0 || len(st.Peers) != 0 {
		t.Fatalf("isolated lookup: %+v, %v", st, err)
	}
}

func TestCompactStatusChecksPersonTitleBeforeShortening(t *testing.T) {
	h := newHarness(t, 2)
	ctx := t.Context()
	r := h.runs[1]
	r.Task = ""
	if err := h.db.UpdateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	h.svc.cfg.CarriedReads = carry.NewService(h.db, &carrytest.Marks{}, nil)
	if _, err := h.db.AdoptCarriedTrees(ctx, r.MemberID, []domain.RunID{r.ID}, "dev-test", time.Now()); err != nil {
		t.Fatal(err)
	}
	title := strings.Repeat("é", 120)
	if err := h.db.CreateRoomMessage(ctx, &store.RoomMessage{WorkspaceID: h.workspace, RunID: r.ID, ActorID: r.MemberID,
		Kind: store.RoomMessageComment, Body: title + " continued", IdempotencyKey: "title"}); err != nil {
		t.Fatal(err)
	}
	if err := h.db.SetRunTitle(ctx, r.ID, title+"…"); err != nil {
		t.Fatal(err)
	}
	h.peers.pair(h.run(0), r.ID, "shared.go")
	got := discover(t, h, protocol.CoordStatusParams{}).Peers
	if len(got) != 1 || got[0].TaskRedacted || !got[0].TaskTruncated || got[0].Task != title[:120] {
		t.Fatalf("person-written title: %+v", got)
	}
}

func TestDiscoveryExcludesUnreachableAndHiddenMatches(t *testing.T) {
	h := newHarness(t, 6, func(c *Config) { c.Store = c.Mail.(*store.DB) })
	ctx := t.Context()
	self, carried, child, extra, protected, finished := h.run(0), h.run(1), h.run(2), h.run(3), h.run(4), h.run(5)
	owner := h.runs[0].MemberID
	if err := h.db.GrantWorkspace(ctx, h.workspace, owner, ""); err != nil {
		t.Fatal(err)
	}
	foreign := &domain.Workspace{Name: "foreign", BaseBranch: domain.DefaultBaseBranch}
	if err := h.db.CreateWorkspace(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	if err := h.db.SetRunRepos(ctx, extra, []domain.RunRepo{{WorkspaceID: foreign.ID, Name: "foreign", Path: "/repos/foreign", Branch: "b", BaseBranch: "main"}}); err != nil {
		t.Fatal(err)
	}
	h.isolate(4)
	if _, err := h.db.UpdateRunStatus(ctx, finished, domain.RunFailed, "failed", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.db.ReserveChild(ctx, &domain.ChildReservation{
		RunID: child, ParentRunID: carried, RootRunID: carried, TreeKey: string(carried), WorkspaceID: h.workspace, OwnerID: owner, AccountID: owner,
		Harness: "claude", Mode: domain.LaunchTUI, Task: "secret assignment", IdempotencyKey: "child",
	}); err != nil {
		t.Fatal(err)
	}
	h.runs[2].Task = "secret assignment"
	if err := h.db.UpdateRun(ctx, h.runs[2]); err != nil {
		t.Fatal(err)
	}
	if err := h.db.SetRunTitle(ctx, carried, "secret title"); err != nil {
		t.Fatal(err)
	}
	if err := h.db.SetRunBranch(ctx, carried, "secret-branch", domain.BranchByAgent); err != nil {
		t.Fatal(err)
	}
	h.svc.cfg.CarriedReads = carry.NewService(h.db, &carrytest.Marks{}, nil)
	if _, err := h.db.AdoptCarriedTrees(ctx, owner, []domain.RunID{carried}, "dev-test", time.Now()); err != nil {
		t.Fatal(err)
	}
	h.peers.hub(self, []domain.RunID{carried, extra}, "secret.go")
	h.svc.cfg.PeerFiles = func(domain.WorkspaceID, string, []string) map[domain.RunID][]string {
		return map[domain.RunID][]string{carried: {"secret.go"}, extra: {"secret.go"}, protected: {"secret.go"}, finished: {"secret.go"}}
	}
	for _, query := range []protocol.CoordStatusParams{{Search: "secret"}, {File: "secret.go"}, {Peer: string(extra)}, {Peer: string(protected)}, {Peer: string(finished)}} {
		if st := discover(t, h, query); st.PeerTotal != 2 || st.MatchTotal != 0 || len(st.Peers) != 0 {
			t.Fatalf("lookup %+v leaked inaccessible matches: %+v", query, st)
		}
	}
	if st := discover(t, h, protocol.CoordStatusParams{Peer: string(child)}); len(st.Peers) != 1 || !st.Peers[0].TaskRedacted || st.Peers[0].TaskBytes != 0 {
		t.Fatalf("child task not redacted: %+v", st)
	}
	if st := discover(t, h, protocol.CoordStatusParams{Search: "task"}); st.MatchTotal != 1 || len(st.Peers) != 1 || st.Peers[0].RunID != string(carried) || len(st.Peers[0].Files) != 0 {
		t.Fatalf("expected only the person-authored root task, no paths: %+v", st)
	}
}
