package protocol

// Methods a confined session calls on its own socket for its pull request.
// The run is the socket's; no parameter names it.
const (
	MethodCarryPRCreate = "carry.pr.create"
	MethodCarryPRView   = "carry.pr.view"
	MethodCarryPRMerge  = "carry.pr.merge"
)

// CarryPRMethods lists every carry.pr method; none of them acts on a review.
var CarryPRMethods = []string{MethodCarryPRCreate, MethodCarryPRView, MethodCarryPRMerge}

// CarryPRCreateParams opens the pull request of the session's own branch.
// Repo is an extra repository's workspace, empty for the session's own.
type CarryPRCreateParams struct {
	Repo string `json:"repo,omitempty"`
	// Head is the commit the session has; the pull request opens only when
	// it is the tip last forwarded to GitHub.
	Head  string `json:"head"`
	Title string `json:"title"`
	Body  string `json:"body"`
	Base  string `json:"base,omitempty"`
	Draft bool   `json:"draft,omitempty"`
}

type CarryPRViewParams struct {
	Repo   string `json:"repo,omitempty"`
	Checks bool   `json:"checks,omitempty"`
}

// CarryPRMergeParams.Method is squash, merge or rebase; empty is squash.
type CarryPRMergeParams struct {
	Repo   string `json:"repo,omitempty"`
	Method string `json:"method,omitempty"`
}

// CarryPRResult is the session's pull request. Requested is the id of the
// request a merge raised for the person, set instead of a merge.
type CarryPRResult struct {
	Repo       string       `json:"repo,omitempty"`
	Repository string       `json:"repository,omitempty"`
	Number     int          `json:"number,omitempty"`
	URL        string       `json:"url,omitempty"`
	State      string       `json:"state,omitempty"`
	HeadOID    string       `json:"head_oid,omitempty"`
	Created    bool         `json:"created,omitempty"`
	Checks     []RunPRCheck `json:"checks,omitempty"`
	Requested  string       `json:"requested,omitempty"`
}

// MethodCarryCIState is a workspace admin's statement of whether GitHub
// Actions in the workspace's repository may write; an empty Default clears
// it.
const MethodCarryCIState = "carry.ci.state"

type CarryCIStateParams struct {
	WorkspaceID string `json:"workspace_id"`
	Repository  string `json:"repository"`
	Default     string `json:"default"`
}

type CarryCIStateResult struct {
	Repository string `json:"repository"`
	Default    string `json:"default"`
}
