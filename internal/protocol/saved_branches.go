package protocol

const (
	MethodRunSavedBranches = "run.saved_branches"
	MethodRunRestoreBranch = "run.restore_branch"
)

type RunSavedBranchesParams struct {
	RunID string `json:"run_id"`
	Repo  string `json:"repo,omitempty"`
}

type SavedBranch struct {
	Branch string `json:"branch"`
	Commit string `json:"commit"`
}

type RunSavedBranchesResult struct {
	Branches []SavedBranch `json:"branches"`
}

type RunRestoreBranchParams struct {
	RunID  string `json:"run_id"`
	Repo   string `json:"repo,omitempty"`
	Branch string `json:"branch"`
	Commit string `json:"commit"`
	Name   string `json:"name"`
}
