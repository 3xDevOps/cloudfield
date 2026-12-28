package protocol

import "github.com/cloudfield-ai/cloudfield/internal/domain"

const MethodWorkspaceBranches = "workspace.branches"

type WorkspaceBranchesParams struct {
	WorkspaceID string `json:"workspace_id"`
	Query       string `json:"query,omitempty"`
	Page        int    `json:"page,omitempty"`
}

type WorkspaceBranch struct {
	Name      string `json:"name"`
	Workspace bool   `json:"workspace,omitempty"`
}

type BranchPR = domain.BranchPR

type WorkspaceBranchesResult struct {
	Branches     []WorkspaceBranch `json:"branches"`
	PullRequests []BranchPR        `json:"pull_requests,omitempty"`
	NextPage     int               `json:"next_page,omitempty"`
	Error        string            `json:"error,omitempty"`
}
