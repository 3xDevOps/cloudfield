package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/overlap"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runrepo"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// TestCarriedCheckoutRefusesOutsideAgents: the Assistant of a member the
// tree's owner shares their account with, who may steer the carried
// session and use its login, is refused with the line every read and
// write of its checkout, which it does not reach; the member in person
// and the owner's own Assistant read it as before. run.overlaps leaves
// the session out of its list for that Assistant.
func TestCarriedCheckoutRefusesOutsideAgents(t *testing.T) {
	fixture, expected := newNativeRepoFixture(t)
	var mu sync.Mutex
	var execs []string
	fixture.native = runrepo.New(func(ctx context.Context, id runtime.ID, argv []string, dir string) (int, string, string, error) {
		mu.Lock()
		execs = append(execs, strings.Join(argv, " "))
		mu.Unlock()
		if slices.Contains(argv, "push") {
			return 0, "", "", nil
		}
		return repoLocalExec(ctx, id, argv, dir)
	})
	reached := func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := execs
		execs = nil
		return out
	}
	c := newLiftEnv(t)
	run := c.run.ID
	stored := handlerPacket("packet-carried", c.ws.ID, run, c.member.ID)
	if err := c.store.CreateEvidencePacket(t.Context(), stored); err != nil {
		t.Fatalf("create packet: %v", err)
	}
	c.srv.cfg.Services.RunRepo = fixture
	c.srv.cfg.AssistantActions = true
	c.srv.cfg.Services.Files = &fakeFiles{read: gitengine.FileRead{Content: []byte("quokka file")}}
	c.srv.cfg.Services.Patch = &fakePatcher{patch: gitengine.Patch{Text: "quokka patch"}}
	c.srv.cfg.Services.Evidence = &handlerEvidenceService{packet: protocol.EvidencePacketFromStore(stored), patch: gitengine.Patch{Text: "quokka evidence"}}
	c.srv.cfg.Services.Overlaps = fixedOverlaps{{RunID: run, With: []overlap.Peer{{RunID: run, MemberID: c.member.ID, Files: []string{"quokka.go"}}}}}
	if _, err := c.db.AdoptCarriedTrees(t.Context(), c.member.ID, []domain.RunID{run}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	_, eve := addMember(t, c.testEnv, "Eve", domain.RoleCollaborator, false)
	if _, err := c.store.ShareAccount(t.Context(), c.member.ID, eve.ID); err != nil {
		t.Fatalf("the owner shares their account with Eve: %v", err)
	}
	ws, id := string(c.ws.ID), string(run)
	push := protocol.RunGitPushTarget{Remote: "origin", Repository: "https://github.com/acme/app.git", HeadBranch: "main"}
	reads := map[string]any{
		protocol.MethodRunGitStatus:     protocol.RunGitStatusParams{RunID: id},
		protocol.MethodRunGitDiff:       protocol.RunGitDiffParams{RunID: id},
		protocol.MethodRunGitLog:        protocol.RunGitLogParams{RunID: id},
		protocol.MethodFilesTree:        protocol.FilesTreeParams{WorkspaceID: ws, RunID: id},
		protocol.MethodFilesRead:        protocol.FilesReadParams{WorkspaceID: ws, RunID: id, Path: "README.md"},
		protocol.MethodFilesDownload:    protocol.FilesReadParams{WorkspaceID: ws, RunID: id, Path: "README.md"},
		protocol.MethodFilesFind:        protocol.FilesFindParams{WorkspaceID: ws, RunID: id},
		protocol.MethodFilesSearch:      protocol.FilesSearchParams{WorkspaceID: ws, RunID: id, Query: "quokka"},
		protocol.MethodFilesDiff:        protocol.FilesDiffParams{RunID: id, Path: "README.md"},
		protocol.MethodRunPatch:         protocol.RunPatchParams{RunID: id},
		protocol.MethodRunEvidencePatch: protocol.RunEvidencePatchParams{WorkspaceID: ws, PacketID: stored.ID},
		protocol.MethodRunOverlaps:      protocol.RunOverlapsParams{RunID: id, PeerRunID: id},
		protocol.MethodDailyCheckoutCard: protocol.DailyCheckoutParams{Action: protocol.DailyCheckoutWrite, RunID: id, Path: "README.md",
			Edits: []protocol.DailyEdit{{Old: "quokka", New: "wombat"}}},
	}
	writes := map[string]any{
		protocol.MethodRunGitCommit: protocol.RunGitCommitParams{RunID: id, Expected: expected, Paths: []string{"selected"}, Message: "a commit"},
		protocol.MethodRunGitPush:   protocol.RunGitPushParams{RunID: id, Expected: expected, Target: push},
		protocol.MethodRunPull:      protocol.RunPullParams{RunID: id},
	}
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	outsider := c.srv.AssistantLocal(eve.ID)
	for method, params := range reads {
		if out, perr := outsider.Call(t.Context(), method, repoParams(t, params)); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != line {
			t.Errorf("the outside Assistant calls %s = %s %v, want CodeDenied with the line", method, out, perr)
		}
	}
	for method, params := range writes {
		if out, perr := outsider.Call(t.Context(), method, repoParams(t, params)); perr == nil || perr.Code != protocol.CodeDenied {
			t.Errorf("the outside Assistant calls %s = %s %v, want CodeDenied", method, out, perr)
		}
	}
	if got := reached(); len(got) != 0 {
		t.Errorf("the outside Assistant reached the session's checkout: %v", got)
	}
	c.runs.mu.Lock()
	finalized := slices.ContainsFunc(c.runs.calls, func(call string) bool { return strings.HasPrefix(call, "finalize-branch:") })
	c.runs.mu.Unlock()
	if finalized {
		t.Error("the outside Assistant's run.pull fixed the session's branch name")
	}
	var listed protocol.RunOverlapsResult
	if out, perr := outsider.Call(t.Context(), protocol.MethodRunOverlaps, repoParams(t, protocol.RunOverlapsParams{})); perr != nil {
		t.Errorf("the outside Assistant lists overlaps: %v", perr)
	} else if err := json.Unmarshal(out, &listed); err != nil || len(listed.Overlaps) != 0 {
		t.Errorf("the outside Assistant lists overlaps %s, want none", out)
	}

	for who, client := range map[string]*Local{"the member in person": c.srv.Local(eve.ID), "the owner's Assistant": c.srv.AssistantLocal(c.member.ID)} {
		for method, params := range reads {
			out, perr := client.Call(t.Context(), method, repoParams(t, params))
			if perr != nil && perr.Message == line || strings.Contains(string(out), line) {
				t.Errorf("%s calls %s = %s %v, want what the session wrote", who, method, out, perr)
			}
		}
		if got := reached(); len(got) == 0 {
			t.Errorf("%s never reached the session's checkout", who)
		}
	}
}
