package sshd

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/mirror"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestSavedBranchesOnlyForOwner(t *testing.T) {
	ctx := t.Context()
	e, engine, source, _ := workspaceImportEnv(t, true, func(cfg *Config, m *mirror.Config) { cfg.Git = m.Git.(GitTransport) })
	repo, err := engine.InitWorkspaceRepo(ctx, e.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	workspaceImportGit(t, source, "push", repo, "main")
	checkout, working, err := engine.CreateRunCheckout(ctx, e.ws.ID, e.run.ID, "main", "recover", "")
	if err != nil {
		t.Fatal(err)
	}
	workspaceImportGit(t, checkout, "switch", "-c", "private/idea")
	branch := protocol.SavedBranch{Branch: "private/idea", Commit: workspaceImportCommit(t, checkout)}
	workspaceImportGit(t, checkout, "switch", working)
	if err = engine.CheckUncarried(ctx, e.run.ID); err != nil {
		t.Fatal(err)
	}
	if err = engine.RemoveRunCheckout(ctx, e.run.ID); err != nil {
		t.Fatal(err)
	}
	owner := controlClient(t, e)
	bob, _ := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	other := controlAs(t, e, bob)
	list := protocol.RunSavedBranchesParams{RunID: string(e.run.ID)}
	restore := protocol.RunRestoreBranchParams{RunID: list.RunID, Branch: branch.Branch, Commit: branch.Commit, Name: "recover/idea"}
	wantDenied(t, other.Call(protocol.MethodRunSavedBranches, list, nil), "a collaborator listing private tips")
	wantDenied(t, other.Call(protocol.MethodRunRestoreBranch, restore, nil), "a collaborator publishing a private tip")
	for _, call := range []struct {
		method string
		params any
	}{{protocol.MethodRunSavedBranches, list}, {protocol.MethodRunRestoreBranch, restore}} {
		params, _ := json.Marshal(call.params)
		if _, perr := e.srv.AssistantLocal(e.member.ID).Call(ctx, call.method, params); perr == nil || perr.Code != protocol.CodeDenied {
			t.Fatalf("the owner's Assistant called %s: %v", call.method, perr)
		}
	}
	var saved protocol.RunSavedBranchesResult
	if err = owner.Call(protocol.MethodRunSavedBranches, list, &saved); err != nil || len(saved.Branches) != 1 || saved.Branches[0] != branch {
		t.Fatalf("owner's list = %+v, %v", saved, err)
	}
	choices := func() []protocol.WorkspaceBranch {
		t.Helper()
		var result protocol.WorkspaceBranchesResult
		if listErr := owner.Call(protocol.MethodWorkspaceBranches, protocol.WorkspaceBranchesParams{WorkspaceID: string(e.ws.ID), Query: "idea"}, &result); listErr != nil {
			t.Fatal(listErr)
		}
		return result.Branches
	}
	if got := choices(); len(got) != 0 {
		t.Fatalf("private branch exposed for launch: %+v", got)
	}
	var restored protocol.SavedBranch
	if err = owner.Call(protocol.MethodRunRestoreBranch, restore, &restored); err != nil || restored.Branch != restore.Name || restored.Commit != branch.Commit {
		t.Fatalf("restore = %+v, %v", restored, err)
	}
	if got := choices(); len(got) != 1 || got[0].Name != restore.Name {
		t.Fatalf("launch choices after restore: %+v", got)
	}
	base, err := e.srv.captureBranchStart(ctx, e.member.ID, protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), FromBranch: restore.Name})
	if err != nil || base.Commit != branch.Commit {
		t.Fatalf("launch base = %+v, %v", base, err)
	}
	var pe *protocol.Error
	restore.Repo = "another-workspace"
	if err := owner.Call(protocol.MethodRunRestoreBranch, restore, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidParams {
		t.Fatalf("restore into unrelated workspace = %v", err)
	}
	e.member.Role = domain.RoleViewer
	if err := e.db.UpdateMember(t.Context(), e.member); err != nil {
		t.Fatal(err)
	}
	restore.Repo = ""
	restore.Name = "recover/other"
	wantDenied(t, owner.Call(protocol.MethodRunRestoreBranch, restore, nil), "owner without push rights")
}
