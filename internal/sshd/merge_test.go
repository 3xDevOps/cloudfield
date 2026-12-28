package sshd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/linear/api"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/signing"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// mergeEnv is a server whose seeded run is finished, with a tailnet resolver that answers only while tailnetDial
// dials.
func mergeEnv(t *testing.T, mod func(*Config)) (*testEnv, *fakeWhoIs) {
	t.Helper()
	whois := &fakeWhoIs{err: errors.New("not on the tailnet")}
	e := newTestEnv(t, func(c *Config) {
		c.WhoIs = whois
		if mod != nil {
			mod(c)
		}
	})
	asSuperAdmin(t, e)
	if _, err := e.store.UpdateRunStatus(context.Background(), e.run.ID, domain.RunCompleted, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	return e, whois
}

// tailnetDial connects as the tailnet login, a member the store already
// holds.
func tailnetDial(t *testing.T, e *testEnv, whois *fakeWhoIs, login string) *protocol.Client {
	t.Helper()
	return controlClientOn(t, tailnetConn(t, e, whois, login))
}

func tailnetConn(t *testing.T, e *testEnv, whois *fakeWhoIs, login string) *ssh.Client {
	t.Helper()
	whois.set(WhoIsIdentity{Login: login, NodeID: "node-" + login}, nil)
	defer whois.set(WhoIsIdentity{}, errors.New("not on the tailnet"))
	client, err := e.dialAs("tailnet", nil)
	if err != nil {
		t.Fatalf("tailnet dial as %s: %v", login, err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func addTailnetMember(t *testing.T, e *testEnv, login string, role domain.Role) *domain.Member {
	t.Helper()
	m := &domain.Member{DisplayName: login, TailnetLogin: login, Color: "#4363d8", Role: role}
	if err := e.store.CreateMember(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	return m
}

func mergeStart(t *testing.T, c *protocol.Client) string {
	t.Helper()
	var res protocol.MemberMergeStartResult
	if err := c.Call(protocol.MethodMemberMergeStart, struct{}{}, &res); err != nil {
		t.Fatalf("member.merge.start: %v", err)
	}
	return res.Code
}

func mergePreview(t *testing.T, c *protocol.Client, code string) protocol.MemberMergePlan {
	t.Helper()
	var plan protocol.MemberMergePlan
	if err := c.Call(protocol.MethodMemberMergePreview, protocol.MemberMergePreviewParams{Code: code}, &plan); err != nil {
		t.Fatalf("member.merge.preview: %v", err)
	}
	return plan
}

func mergePropose(c *protocol.Client, code, keep, digest string, keepAdmin bool) (protocol.MemberMergeProposal, error) {
	var res protocol.MemberMergeProposal
	err := c.Call(protocol.MethodMemberMergePropose, protocol.MemberMergeProposeParams{Code: code, KeepSettingsOf: keep,
		PlanDigest: digest, DiscardAck: true, KeepAdmin: keepAdmin}, &res)
	return res, err
}

func mustPropose(t *testing.T, c *protocol.Client, code, keep string) protocol.MemberMergeProposal {
	t.Helper()
	p, err := mergePropose(c, code, keep, mergePreview(t, c, code).PlanDigest, false)
	if err != nil {
		t.Fatalf("member.merge.propose: %v", err)
	}
	return p
}

func mergeAccept(c *protocol.Client, p protocol.MemberMergeProposal, keepAdmin bool) (protocol.MemberMergeAcceptResult, error) {
	var res protocol.MemberMergeAcceptResult
	err := c.Call(protocol.MethodMemberMergeAccept, protocol.MemberMergeAcceptParams{ProposalID: p.ID,
		PlanDigest: p.PlanDigest, KeepAdmin: keepAdmin}, &res)
	return res, err
}

func wantRefusal(t *testing.T, err error, contains string) {
	t.Helper()
	var pe *protocol.Error
	if !errors.As(err, &pe) || !strings.Contains(pe.Message, contains) {
		t.Fatalf("got %v, want a refusal containing %q", err, contains)
	}
}

// A person who reached the server through Tailscale and through the edge
// as two members merges them: the code minted on the tailnet sign-in, the
// merge proposed from the GitHub one and accepted on the tailnet one. The
// GitHub device then resolves to the survivor, the absorbed member's
// connection is closed, its home is archived, and a replay returns the
// recorded merge.
func TestMergeTailnetMemberWithEdgeMember(t *testing.T) {
	t.Parallel()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), filepath.Join(t.TempDir(), "caches"), nil)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := signing.New(t.TempDir(), t.TempDir(), homes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = signer.Close() })
	merged := filepath.Join(t.TempDir(), "merged")
	linearKeys := api.NewKeys(t.TempDir())
	e, whois := mergeEnv(t, func(c *Config) {
		c.Homes, c.Signing, c.MergedDir = homes, signer, merged
		c.Services.Linear = &api.Service{Keys: linearKeys}
	})
	ctx := context.Background()
	tina := addTailnetMember(t, e, "octo@example.com", domain.RoleCollaborator)
	tailnet := tailnetDial(t, e, whois, tina.TailnetLogin)

	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	laptop := newSigner(t)
	edgeConn := e.mustDialEdge(t, octo, laptop, "laptop")
	github := controlClientOn(t, edgeConn)
	gh := serverInfoMember(t, github)
	ghHome, err := homes.Path(domain.MemberID(gh.ID))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(ghHome, "notes.txt"), []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	agentDir, err := signer.Serve(domain.MemberID(gh.ID))
	if err != nil {
		t.Fatal(err)
	}

	if err = linearKeys.Put(domain.MemberID(gh.ID), "key-absorbed"); err != nil {
		t.Fatal(err)
	}

	code := mergeStart(t, tailnet)
	plan := mergePreview(t, github, code)
	if plan.Minted.ID != string(tina.ID) || plan.Proposer.ID != gh.ID || plan.Role != string(domain.RoleCollaborator) ||
		plan.RoleWithKeepAdmin != "" || len(plan.Choices) != 2 || plan.PlanDigest == "" {
		t.Fatalf("plan = %+v", plan)
	}
	if !slices.Contains(plan.SignIns, "tailnet login octo@example.com") || !slices.Contains(plan.SignIns, "github account octo at the edge") {
		t.Fatalf("sign-ins = %v", plan.SignIns)
	}
	if _, err = mergePropose(github, code, string(tina.ID), "0000", false); err == nil || !strings.Contains(err.Error(), "preview again") {
		t.Fatalf("propose with a stale digest = %v", err)
	}
	proposal, err := mergePropose(github, code, string(tina.ID), plan.PlanDigest, false)
	if err != nil {
		t.Fatalf("member.merge.propose: %v", err)
	}
	_, err = mergeAccept(github, proposal, false)
	wantRefusal(t, err, "only member "+string(tina.ID))
	if err = e.store.PutTerminal(ctx, &domain.Terminal{Member: tina.ID, ContainerID: "c1", Image: "img", StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	_, err = mergeAccept(tailnet, proposal, false)
	wantRefusal(t, err, "the Environment terminal of member "+string(tina.ID))
	if calls := e.runs.Calls(); slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, "terminal-stop:") }) {
		t.Fatalf("a refused accept stopped a terminal: %v", calls)
	}
	if err = e.store.DeleteTerminal(ctx, tina.ID); err != nil {
		t.Fatal(err)
	}

	var pending protocol.MemberMergePendingResult
	if err = tailnet.Call(protocol.MethodMemberMergePending, struct{}{}, &pending); err != nil || len(pending.Proposals) != 1 ||
		pending.Proposals[0].ID != proposal.ID || pending.Proposals[0].Plan == nil || pending.Proposals[0].Refusal != "" {
		t.Fatalf("member.merge.pending = %+v, %v", pending, err)
	}
	res, err := mergeAccept(tailnet, pending.Proposals[0], false)
	if err != nil {
		t.Fatalf("member.merge.accept: %v", err)
	}
	// Neither member's spare session, which nobody can stop, holds the merge up.
	if calls := e.runs.Calls(); !slices.Contains(calls, "drop-spares:"+string(tina.ID)+":true") || !slices.Contains(calls, "drop-spares:"+gh.ID+":true") {
		t.Fatalf("RunController calls = %v, want both members' spare sessions dropped and waited for", calls)
	}
	if res.Member.ID != string(tina.ID) || res.Merge.AbsorbedID != gh.ID || res.Merge.Discarded.DisplayName != "Octo Cat" ||
		res.Merge.ConfirmedByKind != "ssh" || res.Merge.ArchivePath != filepath.Join(merged, res.Merge.ID) {
		t.Fatalf("merge = %+v", res)
	}
	if _, kerr := linearKeys.Get(domain.MemberID(gh.ID)); !errors.Is(kerr, api.ErrNotConnected) {
		t.Fatalf("absorbed member's Linear key after the merge: %v, want it deleted", kerr)
	}
	if _, serr := os.Stat(agentDir); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("absorbed member's signing agent after the merge: stat = %v, want it stopped", serr)
	}
	if data, gerr := os.ReadFile(filepath.Join(res.Merge.ArchivePath, "home", "notes.txt")); gerr != nil || string(data) != "kept" {
		t.Fatalf("archived home: %q, %v", data, gerr)
	}
	waitClosed(t, edgeConn)

	if m := serverInfoMember(t, controlClientOn(t, e.mustDialEdge(t, octo, laptop, "laptop"))); m.ID != string(tina.ID) {
		t.Fatalf("the GitHub device reconnects as %s, want the survivor %s", m.ID, tina.ID)
	}
	if m := serverInfoMember(t, tailnetDial(t, e, whois, tina.TailnetLogin)); m.ID != string(tina.ID) {
		t.Fatalf("the tailnet login reconnects as %s", m.ID)
	}
	var members protocol.MemberListResult
	if err = tailnet.Call(protocol.MethodMemberList, struct{}{}, &members); err != nil || members.MergedInto[gh.ID] != string(tina.ID) {
		t.Fatalf("member.list = %+v, %v; want the absorbed member mapped to the survivor", members, err)
	}
	for _, call := range []struct {
		method string
		params any
	}{
		{protocol.MethodMemberRole, protocol.MemberRoleParams{MemberID: gh.ID, Role: string(domain.RoleViewer)}},
		{protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: gh.ID}},
	} {
		wantRefusal(t, controlClient(t, e).Call(call.method, call.params, nil), "was merged into "+string(tina.ID))
	}
	if m, _ := e.store.GetMember(ctx, tina.ID); m.Role != domain.RoleCollaborator {
		t.Fatalf("a call naming the absorbed member changed the survivor: %+v", m)
	}
	entries, gerr := e.srv.EdgeDirectory(ctx)
	entries = slices.DeleteFunc(entries, func(en edgeproto.DirectoryEntry) bool { return en.Subject == string(e.member.ID) })
	if gerr != nil || len(entries) != 1 || entries[0].Subject != octo.Subject {
		t.Fatalf("edge directory beside the seeded member = %+v, %v", entries, gerr)
	}
	replay, err := mergeAccept(tailnet, proposal, false)
	if err != nil || replay.Merge.ID != res.Merge.ID {
		t.Fatalf("replayed accept = %+v, %v", replay, err)
	}
	_, err = mergeAccept(controlClient(t, e), proposal, false)
	wantRefusal(t, err, "accepted already")
	var list protocol.MemberMergeListResult
	if err := tailnet.Call(protocol.MethodMemberMergeList, struct{}{}, &list); err != nil || len(list.Merges) != 1 || list.Merges[0].ID != res.Merge.ID {
		t.Fatalf("member.merge.list = %+v, %v", list, err)
	}
	asSuperAdmin(t, e)
	var audit protocol.AuditListResult
	if err := controlClient(t, e).Call(protocol.MethodAuditList, protocol.AuditListParams{}, &audit); err != nil {
		t.Fatal(err)
	}
	var accepts []string
	for _, a := range audit.Entries {
		if a.Method == protocol.MethodMemberMergeAccept {
			accepts = append(accepts, a.Outcome+" "+a.Target)
		}
	}
	refused, accepted := "error "+proposal.ID, "ok "+gh.ID
	if want := []string{refused, accepted, accepted, refused, refused}; !slices.Equal(accepts, want) {
		t.Fatalf("member.merge.accept audit entries = %q, want %q", accepts, want)
	}
}

// A merge that cannot delete the absorbed member's Linear key still
// commits, and says so once it has.
func TestMergeReportsALinearKeyItCannotDelete(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	e, whois := mergeEnv(t, func(c *Config) { c.Services.Linear = &api.Service{Keys: api.NewKeys(dir)} })
	tina := addTailnetMember(t, e, "tina@example.com", domain.RoleSuperAdmin)
	tc := tailnetDial(t, e, whois, tina.TailnetLogin)
	admin := controlClient(t, e)
	if err := os.MkdirAll(filepath.Join(dir, string(tina.ID)+".key", "stuck"), 0o700); err != nil {
		t.Fatal(err)
	}

	code := mergeStart(t, admin)
	proposal := mustPropose(t, tc, code, string(e.member.ID))
	_, err := mergeAccept(admin, proposal, false)
	wantRefusal(t, err, "the absorbed member's Linear key was not deleted")
	if _, gerr := e.store.GetMember(context.Background(), tina.ID); !errors.Is(gerr, store.ErrNotFound) {
		t.Errorf("absorbed member after the merge: %v, want it merged away", gerr)
	}
}

func TestMergeRefusals(t *testing.T) {
	t.Parallel()
	e, whois := mergeEnv(t, nil)
	ctx := context.Background()
	admin := controlClient(t, e)
	viewerKey, viewer := addMember(t, e, "Vi", domain.RoleViewer, false)
	vi := controlAs(t, e, viewerKey)

	wantRefusal(t, vi.Call(protocol.MethodMemberMergePreview, protocol.MemberMergePreviewParams{Code: mergeStart(t, vi)}, nil),
		"already the same member")

	pending := addTailnetMember(t, e, "pat@example.com", domain.RoleViewer)
	pending.Pending = true
	if err := e.store.UpdateMember(ctx, pending); err != nil {
		t.Fatal(err)
	}
	pat := tailnetDial(t, e, whois, pending.TailnetLogin)
	wantRefusal(t, pat.Call(protocol.MethodMemberMergeStart, struct{}{}, nil), "pending")

	tina := addTailnetMember(t, e, "tina@example.com", domain.RoleCollaborator)
	tc := tailnetDial(t, e, whois, tina.TailnetLogin)
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: viewer.ID, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	code := mergeStart(t, vi)
	wantRefusal(t, tc.Call(protocol.MethodMemberMergePreview, protocol.MemberMergePreviewParams{Code: code}, nil), string(run.ID))
	if _, err := e.store.UpdateRunStatus(ctx, run.ID, domain.RunFailed, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	plan := mergePreview(t, tc, code)
	if plan.Role != string(domain.RoleViewer) || plan.RoleWithKeepAdmin != "" {
		t.Fatalf("plan role = %s, keep-admin role %q", plan.Role, plan.RoleWithKeepAdmin)
	}
	_, err := mergePropose(tc, code, string(tina.ID), plan.PlanDigest, true)
	wantRefusal(t, err, "keep_admin is the admin's to ask for")
	proposal, err := mergePropose(tc, code, string(tina.ID), plan.PlanDigest, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = mergeAccept(vi, proposal, false); err != nil {
		t.Fatalf("accept: %v", err)
	}
	if m, _ := e.store.GetMember(ctx, tina.ID); m.Role != domain.RoleViewer || m.PublicKey != viewer.PublicKey {
		t.Fatalf("merged member = %+v", m)
	}

	hash, _ := mergeCodeHash("AAAA-BBBB-CCCC-DDDD")
	if err = e.store.(store.MergeStore).CreateMergeCode(ctx, e.member.ID, hash, time.Now().Add(-time.Hour), time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, tc.Call(protocol.MethodMemberMergePreview, protocol.MemberMergePreviewParams{Code: "aaaa bbbb cccc dddd"}, nil), "expired")
	wantRefusal(t, tc.Call(protocol.MethodMemberMergePreview, protocol.MemberMergePreviewParams{Code: "AAAA-BBBB-CCCC-EEEE"}, nil), "unknown")

	// A proposal is dropped by either side.
	code = mergeStart(t, admin)
	other := addTailnetMember(t, e, "otto@example.com", domain.RoleCollaborator)
	oc := tailnetDial(t, e, whois, other.TailnetLogin)
	proposal = mustPropose(t, oc, code, string(other.ID))
	var cancelled protocol.MemberMergeCancelResult
	if err = oc.Call(protocol.MethodMemberMergeCancel, protocol.MemberMergeCancelParams{}, &cancelled); err != nil || cancelled.Cancelled != 1 {
		t.Fatalf("member.merge.cancel = %+v, %v", cancelled, err)
	}
	_, err = mergeAccept(admin, proposal, false)
	wantRefusal(t, err, "is not open")
}

// An open session whose sandbox was released does not hold a merge back: it
// moves to the survivor and stays open. One that holds a sandbox does, and
// the refusal names the way to free it. The absorbed member accepts on a
// connection whose sign-in is checked every millisecond, and still gets
// the reply.
func TestMergeMovesOpenSessionsThatHoldNoSandbox(t *testing.T) {
	t.Parallel()
	e, whois := mergeEnv(t, func(c *Config) {
		c.revalidateInterval = time.Millisecond
		c.ownCloseLimit = time.Minute
	})
	ctx := context.Background()
	viewerKey, viewer := addMember(t, e, "Vi", domain.RoleViewer, false)
	vi := controlAs(t, e, viewerKey)
	tina := addTailnetMember(t, e, "tina@example.com", domain.RoleCollaborator)
	tc := tailnetDial(t, e, whois, tina.TailnetLogin)
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: viewer.ID, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunNeedsAttention}
	if err := e.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	code := mergeStart(t, vi)
	wantRefusal(t, tc.Call(protocol.MethodMemberMergePreview, protocol.MemberMergePreviewParams{Code: code}, nil), "cloudfield free <session-id>")
	if err := e.db.SetRunSandboxReleased(ctx, run.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := mergeAccept(vi, mustPropose(t, tc, code, string(tina.ID)), false); err != nil {
		t.Fatalf("accept: %v", err)
	}
	got, err := e.store.GetRun(ctx, run.ID)
	if err != nil || got.MemberID != tina.ID || got.HomeMember() != tina.ID || got.Status != domain.RunNeedsAttention || got.SandboxReleasedAt == nil {
		t.Fatalf("session after the merge = %+v, %v; want the survivor's, open, with no sandbox", got, err)
	}
}

// A merge ends the Always allow choices of the member it absorbs, who may
// steer nothing after it, before the merge's slow clean-up starts. The absorbed
// member's own setting ends on the sessions it covered too, so they do not
// answer under the survivor's setting once they are the survivor's.
func TestMergeEndsTheAbsorbedMembersAlwaysAllowChoices(t *testing.T) {
	t.Parallel()
	e, whois := mergeEnv(t, nil)
	ctx := context.Background()
	tina := addTailnetMember(t, e, "tina@example.com", domain.RoleCollaborator)
	tc := tailnetDial(t, e, whois, tina.TailnetLogin)
	admin := controlClient(t, e)
	// A merge waits for its members' own sessions to stop.
	_, zed := addMember(t, e, "Zed", domain.RoleCollaborator, false)
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: zed.ID, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := e.store.SetRunAutoAllow(ctx, store.AutoAllowRow{RunID: run.ID, On: true, SetBy: tina.ID, SetAt: time.Now(),
		Source: domain.AutoAllowSourceCard, Client: domain.AutoAllowClientDashboard}); err != nil {
		t.Fatal(err)
	}
	own := &domain.Run{WorkspaceID: e.ws.ID, MemberID: tina.ID, HomeMemberID: tina.ID, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunInterrupted}
	if err := e.store.CreateRun(ctx, own); err != nil {
		t.Fatal(err)
	}
	for _, m := range []domain.MemberID{tina.ID, e.member.ID} {
		if err := e.store.SetMemberAutoAllow(ctx, store.AutoAllowRow{SetBy: m, On: true, SetAt: time.Now(),
			Source: domain.AutoAllowSourceSettings, Client: domain.AutoAllowClientDashboard}); err != nil {
			t.Fatal(err)
		}
	}
	e.runs.whileForgettingOMPAccount = func(ctx context.Context) {
		if a, err := e.store.RunAutoAllow(ctx, run.ID); err != nil || a.On {
			t.Errorf("Tina's choice when the slow clean-up starts: %+v, %v", a, err)
		}
	}
	proposal := mustPropose(t, tc, mergeStart(t, admin), string(e.member.ID))
	if _, err := mergeAccept(admin, proposal, true); err != nil {
		t.Fatalf("member.merge.accept: %v", err)
	}
	if a, err := e.store.RunAutoAllow(ctx, run.ID); err != nil || a.On || a.From != domain.AutoAllowSession || a.SetBy != tina.ID || a.Source != domain.AutoAllowSourceSteerLost {
		t.Fatalf("after Tina was merged into %s, before any read: %+v, %v", e.member.ID, a, err)
	}
	if a, err := e.store.RunAutoAllow(ctx, own.ID); err != nil || a.On || a.From != domain.AutoAllowSession || a.SetBy != tina.ID || a.Source != domain.AutoAllowSourceSteerLost {
		t.Fatalf("Tina's own session her setting covered, now %s's whose setting is on: %+v, %v", e.member.ID, a, err)
	}
}

// A merge's clean-up finishes when the caller's connection closes: the
// absorbed member accepts, its connection closes before the slow clean-up
// goes on, and that clean-up still runs.
func TestMergeCleanUpFinishesWhenTheCallersConnectionCloses(t *testing.T) {
	t.Parallel()
	e, whois := mergeEnv(t, func(c *Config) { c.ownCloseLimit = time.Minute })
	ctx := context.Background()
	viKey, vi := addMember(t, e, "Vi", domain.RoleCollaborator, false)
	client := e.dialWithTest(t, viKey)
	forgotten := closeBeforeForgetting(t, e, client, vi.ID)
	vc := controlClientOn(t, client)
	tina := addTailnetMember(t, e, "tina@example.com", domain.RoleCollaborator)
	tc := tailnetDial(t, e, whois, tina.TailnetLogin)
	_, zed := addMember(t, e, "Zed", domain.RoleCollaborator, false)
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: zed.ID, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := e.store.SetRunAutoAllow(ctx, store.AutoAllowRow{RunID: run.ID, On: true, SetBy: vi.ID, SetAt: time.Now(),
		Source: domain.AutoAllowSourceCard, Client: domain.AutoAllowClientDashboard}); err != nil {
		t.Fatal(err)
	}
	_, _ = mergeAccept(vc, mustPropose(t, tc, mergeStart(t, vc), string(tina.ID)), false)
	select {
	case <-forgotten:
	case <-time.After(time.Minute):
		t.Fatal("the merge's clean-up did not reach ForgetOMPAccount within a minute")
	}
	if a, err := e.store.RunAutoAllow(ctx, run.ID); err != nil || a.On || a.SetBy != vi.ID || a.Source != domain.AutoAllowSourceSteerLost {
		t.Fatalf("Vi's Always allow choice after Vi was merged into Tina: %+v, %v", a, err)
	}
}

// The absorbed member's connection, whether it signed in with a device or
// on the tailnet, stays open for its accept's reply until the limit, and
// closes then though the reply is never written.
func TestMergeAbsorbedCallersConnectionClosesAtTheLimit(t *testing.T) {
	t.Parallel()
	// The limit starts before the commit, so it must outlast a stalled
	// test process until the clean-up is reached.
	const limit = 15 * time.Second
	for _, viaDevice := range []bool{true, false} {
		t.Run(fmt.Sprintf("device=%t", viaDevice), func(t *testing.T) {
			t.Parallel()
			e, whois := mergeEnv(t, func(c *Config) {
				c.revalidateInterval = 50 * time.Millisecond
				c.ownCloseLimit = limit
			})
			viKey, vi := addMember(t, e, "Vi", domain.RoleCollaborator, false)
			tina := addTailnetMember(t, e, "tina@example.com", domain.RoleCollaborator)
			absorbed, other, keep := e.dialWithTest(t, viKey), tailnetDial(t, e, whois, tina.TailnetLogin), tina.ID
			if !viaDevice {
				absorbed, other, keep = tailnetConn(t, e, whois, tina.TailnetLogin), controlAs(t, e, viKey), vi.ID
			}
			ac := controlClientOn(t, absorbed)
			reached, stuck := make(chan struct{}), make(chan struct{})
			t.Cleanup(func() { close(stuck) })
			e.runs.whileForgettingOMPAccount = func(context.Context) {
				close(reached)
				<-stuck
			}
			proposal := mustPropose(t, other, mergeStart(t, ac), string(keep))
			results := make(chan error, 1)
			sent := time.Now()
			go func() {
				_, err := mergeAccept(ac, proposal, false)
				results <- err
			}()
			select {
			case <-reached:
			case err := <-results:
				t.Fatalf("accept ended before its clean-up: %v", err)
			}
			closed := make(chan struct{})
			go func() {
				_ = absorbed.Wait()
				close(closed)
			}()
			select {
			case <-closed:
			case <-time.After(limit + 30*time.Second):
				t.Fatal("the connection still open 30s after the limit")
			}
			if open := time.Since(sent); open < limit {
				t.Fatalf("the connection closed %v after the accept was sent, before the %v limit, while its accept was still being answered", open, limit)
			}
			if err := <-results; err == nil {
				t.Fatal("accept answered though its handler never finished")
			}
		})
	}
}

// After an accept refused at its commit, an accept on the same connection
// that ends its own sign-in still gets its reply: the refused one's limit
// ended with its reply.
func TestMergeAcceptAfterARefusedOneStillReplies(t *testing.T) {
	t.Parallel()
	// Each accept's reply must beat the limit in a stalled test process,
	// and the second accept starts after the refused one's limit would
	// have fired, had it kept running.
	const limit = 15 * time.Second
	e, whois := mergeEnv(t, func(c *Config) { c.ownCloseLimit = limit })
	adaKey, _ := addMember(t, e, "Ada", domain.RoleSuperAdmin, false)
	if _, err := e.db.SetMemberRole(context.Background(), e.member.ID, domain.RoleAdmin, ""); err != nil {
		t.Fatal(err)
	}
	ada := controlAs(t, e, adaKey)
	tina := addTailnetMember(t, e, "tina@example.com", domain.RoleCollaborator)
	proposal := mustPropose(t, tailnetDial(t, e, whois, tina.TailnetLogin), mergeStart(t, ada), string(tina.ID))
	_, err := mergeAccept(ada, proposal, false)
	wantRefusal(t, err, "last super admin")
	time.Sleep(limit)
	if _, err := mergeAccept(ada, proposal, true); err != nil {
		t.Fatalf("accept with keep_admin: %v", err)
	}
}

// subscribedEvents subscribes to ws's events on client and returns a
// channel that yields, once the stream ends, the lines read after the
// subscription's answer.
func subscribedEvents(t *testing.T, client *ssh.Client, ws domain.WorkspaceID) <-chan []string {
	t.Helper()
	stream := openSubsystem(t, client, protocol.SubsystemEvents, nil)
	sub, _ := json.Marshal(protocol.SubscribeRequest{WorkspaceID: string(ws)})
	if _, err := stream.Write(append(sub, '\n')); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(stream)
	var ack protocol.SubscribeResponse
	if readJSONLine(t, r, &ack); !ack.OK {
		t.Fatalf("subscribe: %+v", ack)
	}
	ended := make(chan []string, 1)
	go func() {
		var lines []string
		for {
			line, err := protocol.ReadLine(r)
			if err != nil {
				ended <- lines
				return
			}
			lines = append(lines, string(line))
		}
	}()
	return ended
}

// A merge closes the absorbed member's connections before it ends that
// member's Always allow choices: its open events stream gets nothing from
// the merge.
func TestMergeClosesTheAbsorbedMembersStreamsFirst(t *testing.T) {
	t.Parallel()
	e, whois := mergeEnv(t, nil)
	ctx := context.Background()
	tina := addTailnetMember(t, e, "tina@example.com", domain.RoleCollaborator)
	if err := e.db.GrantWorkspace(ctx, e.ws.ID, tina.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	_, zed := addMember(t, e, "Zed", domain.RoleCollaborator, false)
	for range 20 {
		run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: zed.ID, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
		if err := e.store.CreateRun(ctx, run); err != nil {
			t.Fatal(err)
		}
		if err := e.store.SetRunAutoAllow(ctx, store.AutoAllowRow{RunID: run.ID, On: true, SetBy: tina.ID, SetAt: time.Now(),
			Source: domain.AutoAllowSourceCard, Client: domain.AutoAllowClientDashboard}); err != nil {
			t.Fatal(err)
		}
	}
	admin := controlClient(t, e)
	proposal := mustPropose(t, tailnetDial(t, e, whois, tina.TailnetLogin), mergeStart(t, admin), string(e.member.ID))
	events := subscribedEvents(t, tailnetConn(t, e, whois, tina.TailnetLogin), e.ws.ID)
	if _, err := mergeAccept(admin, proposal, true); err != nil {
		t.Fatalf("member.merge.accept: %v", err)
	}
	select {
	case lines := <-events:
		if len(lines) != 0 {
			t.Fatalf("Tina's events stream got %q after the merge", lines)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Tina's events stream still open 30s after the merge")
	}
}

// A merge hands the absorbed member's sessions to the survivor, whose
// setting must not cover them unchosen: Tina's session that asked, closed
// and reopened after the merge, still asks under the survivor's setting.
func TestMergeKeepsTheAbsorbedMembersAskingSessionAsking(t *testing.T) {
	t.Parallel()
	e, whois := mergeEnv(t, nil)
	ctx := context.Background()
	tina := addTailnetMember(t, e, "tina@example.com", domain.RoleCollaborator)
	tc := tailnetDial(t, e, whois, tina.TailnetLogin)
	admin := controlClient(t, e)
	own := &domain.Run{WorkspaceID: e.ws.ID, MemberID: tina.ID, HomeMemberID: tina.ID, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunInterrupted}
	if err := e.store.CreateRun(ctx, own); err != nil {
		t.Fatal(err)
	}
	if err := e.store.SetMemberAutoAllow(ctx, store.AutoAllowRow{SetBy: e.member.ID, On: true, SetAt: time.Now(),
		Source: domain.AutoAllowSourceSettings, Client: domain.AutoAllowClientDashboard}); err != nil {
		t.Fatal(err)
	}
	proposal := mustPropose(t, tc, mergeStart(t, admin), string(e.member.ID))
	if _, err := mergeAccept(admin, proposal, true); err != nil {
		t.Fatalf("member.merge.accept: %v", err)
	}
	if _, err := e.store.UpdateRunStatus(ctx, own.ID, domain.RunRunning, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if a, err := scheduler.AutoAllowNow(ctx, e.store, e.bus, own.ID); err != nil || a.On || a.From != domain.AutoAllowSession || a.Source != domain.AutoAllowSourceHandoff {
		t.Fatalf("Tina's session that asked, reopened as %s's whose setting is on: %+v, %v", e.member.ID, a, err)
	}
}

// Merging the server's only super admin into a collaborator demotes it
// unless that side asks to keep its role, and keep_admin counts only from
// that side. A merge that would leave the owner's GitHub account on a
// member who is not an admin is refused.
func TestMergeLastAdminNeedsKeepAdmin(t *testing.T) {
	t.Parallel()
	e, whois := mergeEnv(t, nil)
	ctx := context.Background()
	tina := addTailnetMember(t, e, "tina@example.com", domain.RoleCollaborator)
	tc := tailnetDial(t, e, whois, tina.TailnetLogin)
	admin := controlClient(t, e)

	code := mergeStart(t, admin)
	plan := mergePreview(t, tc, code)
	if plan.Role != string(domain.RoleCollaborator) || plan.RoleWithKeepAdmin != string(domain.RoleSuperAdmin) || !plan.KeepAdminRequired {
		t.Fatalf("plan = %+v", plan)
	}
	_, err := mergePropose(tc, code, string(e.member.ID), plan.PlanDigest, true)
	wantRefusal(t, err, "keep_admin is the admin's to ask for")
	proposal, err := mergePropose(tc, code, string(e.member.ID), plan.PlanDigest, false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = mergeAccept(admin, proposal, false)
	wantRefusal(t, err, "last super admin")

	_, _ = addMember(t, e, "Zed", domain.RoleSuperAdmin, false)
	if err = identities(t, e).BindIdentity(ctx, &domain.Identity{Member: e.member.ID, Provider: octo.Provider, Subject: octo.Subject, Login: octo.Login}); err != nil {
		t.Fatal(err)
	}
	e.srv.SetEdgeOwner(&fakeEdgeOwner{owner: &octo})
	var pending protocol.MemberMergePendingResult
	if err = admin.Call(protocol.MethodMemberMergePending, struct{}{}, &pending); err != nil || len(pending.Proposals) != 1 {
		t.Fatalf("pending = %+v, %v", pending, err)
	}
	if pending.Proposals[0].Refusal == "" {
		t.Fatal("a proposal whose members changed shows no refusal")
	}
	if err = admin.Call(protocol.MethodMemberMergeCancel, protocol.MemberMergeCancelParams{ProposalID: proposal.ID}, nil); err != nil {
		t.Fatalf("cancel: %v", err)
	}

	code = mergeStart(t, admin)
	proposal = mustPropose(t, tc, code, string(e.member.ID))
	_, err = mergeAccept(admin, proposal, false)
	wantRefusal(t, err, "owns this server at its edge")
	res, err := mergeAccept(admin, proposal, true)
	if err != nil || res.Member.Role != string(domain.RoleSuperAdmin) || res.Merge.RoleAfter != string(domain.RoleSuperAdmin) {
		t.Fatalf("keep_admin accept = %+v, %v", res, err)
	}
	if m := serverInfoMember(t, tailnetDial(t, e, whois, tina.TailnetLogin)); m.ID != string(e.member.ID) || m.Role != string(domain.RoleSuperAdmin) {
		t.Fatalf("tailnet login now reaches the server as %+v", m)
	}
}

// A member who is not an admin links their own GitHub account: the device
// opening the join link binds it and acts as that member.
func TestSelfLinkByNonAdmin(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	carolKey, carol := addMember(t, e, "Carol", domain.RoleViewer, false)
	c := controlAs(t, e, carolKey)
	link := e.invite(t, c, protocol.MethodMemberIdentityLink, protocol.MemberIdentityLinkParams{Login: "octo"})
	if link.Invitation.MemberID != string(carol.ID) || link.Invitation.Role != "" {
		t.Fatalf("link = %+v", link.Invitation)
	}
	laptop := newSigner(t)
	if m := serverInfoMember(t, controlClientOn(t, e.mustDialEdge(t, octo, laptop, "laptop"))); m.ID != string(carol.ID) || m.Role != string(domain.RoleViewer) {
		t.Fatalf("linked device connects as %+v", m)
	}
	for _, login := range []string{"someone", "someone-else"} {
		raw, _ := json.Marshal(protocol.MemberIdentityLinkParams{Login: login})
		if _, perr := e.srv.dispatch(context.Background(), carol.ID, protocol.MethodMemberIdentityLink, raw); perr != nil {
			t.Fatalf("link %s: %v", login, perr)
		}
	}
	invs, err := identities(t, e).ListInvitations(context.Background())
	if err != nil || len(invs) != 1 || invs[0].Login != "someone-else" || invs[0].Member != carol.ID {
		t.Fatalf("open invitations = %+v, %v; want only Carol's newest link", invs, err)
	}
}

// A merge that moved a home and signing key aside and never committed,
// because the server stopped, gets both back at the next start; one that
// fails while the server runs puts them back at once.
func TestRecoverMergeArchivesPutsBackAnUncommittedHome(t *testing.T) {
	t.Parallel()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), filepath.Join(t.TempDir(), "caches"), nil)
	if err != nil {
		t.Fatal(err)
	}
	keys := t.TempDir()
	signer, err := signing.New(keys, t.TempDir(), homes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = signer.Close() })
	merged := filepath.Join(t.TempDir(), "merged")
	e := newTestEnv(t, func(c *Config) { c.Homes, c.Signing, c.MergedDir = homes, signer, merged })
	home, err := homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(home, "notes.txt"), []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(keys, string(e.member.ID))
	if err = os.WriteFile(keyPath, []byte("the member's key"), 0o600); err != nil {
		t.Fatal(err)
	}
	assertKept := func(when string) {
		t.Helper()
		if data, rerr := os.ReadFile(filepath.Join(home, "notes.txt")); rerr != nil || string(data) != "kept" {
			t.Fatalf("home %s: %q, %v", when, data, rerr)
		}
		if data, rerr := os.ReadFile(keyPath); rerr != nil || string(data) != "the member's key" {
			t.Fatalf("signing key %s: %q, %v", when, data, rerr)
		}
	}

	dir, rollback, err := e.srv.archiveHome("mrg-failed", e.member.ID)
	if err != nil || dir == "" {
		t.Fatalf("archive = %q, %v", dir, err)
	}
	if _, serr := os.Stat(filepath.Join(dir, "signing-key")); serr != nil {
		t.Fatalf("archived signing key: %v", serr)
	}
	if err = rollback(); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	assertKept("after a rollback")

	dir, _, err = e.srv.archiveHome("mrg-unfinished", e.member.ID)
	if err != nil || dir == "" {
		t.Fatalf("archive = %q, %v", dir, err)
	}
	if err = e.srv.RecoverMergeArchives(context.Background()); err != nil {
		t.Fatalf("RecoverMergeArchives: %v", err)
	}
	assertKept("after recovery")
	if _, serr := os.Stat(dir); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("archive left behind: %v", serr)
	}
	empty := filepath.Join(merged, "mrg-stopped-in-setup")
	if err = os.MkdirAll(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = e.srv.RecoverMergeArchives(context.Background()); err != nil {
		t.Fatalf("RecoverMergeArchives with an archive stopped before its marker: %v", err)
	}
	if _, err := os.Stat(empty); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty archive left behind: %v", err)
	}
}

// Accepting a merge fences the control leases the two members hold and no
// one else's, and drops the absorbed member's account links.
func TestMergeFencesOnlyTheMembersLeasesAndDropsTheirLinks(t *testing.T) {
	t.Parallel()
	ctrl := control.New(control.Config{})
	e, whois := mergeEnv(t, func(c *Config) {
		c.Control = ctrl
		c.revalidateInterval = time.Hour
	})
	e.srv.SetEdgeOwner(&fakeEdgeOwner{})
	ctx := context.Background()
	tina := addTailnetMember(t, e, "tina@example.com", domain.RoleCollaborator)
	tc := tailnetDial(t, e, whois, tina.TailnetLogin)
	viKey, vi := addMember(t, e, "Vi", domain.RoleCollaborator, false)
	vc := controlAs(t, e, viKey)
	_, zed := addMember(t, e, "Zed", domain.RoleCollaborator, false)
	var runs []*domain.Run
	for range 2 {
		r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: zed.ID, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
		if err := e.store.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		runs = append(runs, r)
	}
	if _, _, err := ctrl.Acquire(string(runs[0].ID), string(vi.ID), "vi-session", false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ctrl.Acquire(string(runs[1].ID), string(zed.ID), "zed-session", false); err != nil {
		t.Fatal(err)
	}
	e.invite(t, vc, protocol.MethodMemberIdentityLink, protocol.MemberIdentityLinkParams{Login: "octo"})

	proposal := mustPropose(t, tc, mergeStart(t, vc), string(tina.ID))
	if _, err := mergeAccept(vc, proposal, false); err != nil {
		t.Fatalf("accept: %v", err)
	}
	if ctrl.HeldByMember(string(runs[0].ID), vi.ID) {
		t.Fatal("the absorbed member's lease survived the merge")
	}
	if holder, ok := ctrl.Status(string(runs[1].ID)); !ok || holder.MemberID != zed.ID {
		t.Fatalf("another member's lease = %+v, %v; want it kept", holder, ok)
	}
	if left, err := identities(t, e).ListInvitations(ctx); err != nil || len(left) != 0 {
		t.Fatalf("invitations after the merge = %+v, %v; want the absorbed member's link gone", left, err)
	}
}

// homesMerge proposes merging tailnet member Tina into the seeded admin on a
// server with member homes, which archives homes under merged. accept
// accepts the proposal.
func homesMerge(t *testing.T, merged string) (absorbed, survivor string, accept func() error) {
	t.Helper()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), filepath.Join(t.TempDir(), "caches"), nil)
	if err != nil {
		t.Fatal(err)
	}
	e, whois := mergeEnv(t, func(c *Config) { c.Homes, c.MergedDir = homes, merged })
	tina := addTailnetMember(t, e, "tina@example.com", domain.RoleCollaborator)
	tc := tailnetDial(t, e, whois, tina.TailnetLogin)
	admin := controlClient(t, e)
	if absorbed, err = homes.Path(tina.ID); err != nil {
		t.Fatal(err)
	}
	if survivor, err = homes.Path(e.member.ID); err != nil {
		t.Fatal(err)
	}
	proposal := mustPropose(t, tc, mergeStart(t, admin), string(e.member.ID))
	return absorbed, survivor, func() error {
		_, err := mergeAccept(admin, proposal, true)
		return err
	}
}

// A merge copies the absorbed member's agent conversations into the
// surviving home, where the survivor's sessions resume them; a merge that
// fails takes the copies back out.
func TestMergeCarriesTheAbsorbedMembersConversations(t *testing.T) {
	t.Parallel()
	merged := filepath.Join(t.TempDir(), "merged")
	absorbed, survivor, accept := homesMerge(t, merged)
	conversations := []string{
		".claude/projects/-workspace/0b2f6b8e-3c1d-4f5a-9e7b-1a2b3c4d5e6f.jsonl",
		".codex/sessions/2026/12/10/rollout-2026-12-10T09-48-15-01a25f5a-7d36-74c0-b60c-fca0e727f5b1.jsonl",
	}
	for _, rel := range conversations {
		writeAt(t, absorbed, rel, "Tina's conversation")
	}
	if err := os.WriteFile(merged, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := accept(); err == nil {
		t.Fatal("a merge whose archive cannot be made was accepted")
	}
	for _, dir := range []string{".claude", ".codex"} {
		if _, err := os.Lstat(filepath.Join(survivor, dir)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s in the surviving home after a failed merge: %v, want it taken back out", dir, err)
		}
	}
	if err := os.Remove(merged); err != nil {
		t.Fatal(err)
	}
	if err := accept(); err != nil {
		t.Fatalf("member.merge.accept: %v", err)
	}
	for _, rel := range conversations {
		if data, err := os.ReadFile(filepath.Join(survivor, rel)); err != nil || string(data) != "Tina's conversation" {
			t.Errorf("%s in the surviving home = %q, %v", rel, data, err)
		}
	}
}

// A conversation of the same name in both homes stays the survivor's.
func TestMergeNeverOverwritesASurvivorsConversation(t *testing.T) {
	t.Parallel()
	absorbed, survivor, accept := homesMerge(t, filepath.Join(t.TempDir(), "merged"))
	const both, only = ".claude/projects/-workspace/both.jsonl", ".claude/projects/-workspace/tina.jsonl"
	writeAt(t, absorbed, both, "Tina's")
	writeAt(t, absorbed, only, "Tina's")
	writeAt(t, survivor, both, "the survivor's")
	if err := accept(); err != nil {
		t.Fatalf("member.merge.accept: %v", err)
	}
	for rel, want := range map[string]string{both: "the survivor's", only: "Tina's"} {
		if data, err := os.ReadFile(filepath.Join(survivor, rel)); err != nil || string(data) != want {
			t.Errorf("%s in the surviving home = %q, %v; want %q", rel, data, err, want)
		}
	}
}
