package reason

import "errors"

// ErrShownChanged is the merge error when the pull request no longer
// matches what the person was shown; the merger has raised a new request.
var ErrShownChanged = errors.New("the pull request changed since it was shown")

// Reason is the typed cause of a carry outcome. Each part adds its codes in
// its own group below.
type Reason string

const (
	Machine         Reason = "machine"
	NoProxy         Reason = "no_proxy"
	LFS             Reason = "lfs"
	DefaultBranch   Reason = "default_branch"
	AccountDirLogin Reason = "account_dir_login"
	Running         Reason = "running"
	HomeLinks       Reason = "home_links"
	// A kept checkout whose own git configuration holds a credential.
	CheckoutCredential Reason = "checkout_credential"
	// A home file Cloudfield reads for tokens sets a forge token variable or
	// holds a forge token.
	HomeToken Reason = "home_token"
)

// A repository whose GitHub Actions can write (C-01f).
const (
	CIWrite    Reason = "ci_write"
	CIUnparsed Reason = "ci_unparsed"
	CIUnknown  Reason = "ci_unknown"
)

// ErrTargetGone is the merge error when the workspace's GitHub repository
// is no longer the one the request named; nothing new waits.
var ErrTargetGone = errors.New("the pull request's repository is no longer this workspace's")

// ErrAlreadyMerged is the merge error when GitHub merged the pull request
// before the person's tap; the request ends and nothing waits.
var ErrAlreadyMerged = errors.New("the pull request is merged already")

// Words says, for a person, what keeps a sandbox from starting confined.
func (r Reason) Words() string {
	switch r {
	case Machine:
		return "its VM is on another machine"
	case NoProxy:
		return "the server has no egress proxy"
	case LFS:
		return "a repository uses Git LFS"
	case DefaultBranch:
		return "it works on the default branch"
	case AccountDirLogin:
		return "it uses a shared login that is a directory"
	case HomeLinks:
		return "a credential path in its home is a link"
	case HomeToken:
		return "a file in its home sets or holds a forge token"
	case CheckoutCredential:
		return "a checkout holds its own credential"
	case CIWrite:
		return "GitHub Actions can write to the repository"
	case CIUnparsed:
		return "the workflow files cannot be read"
	case CIUnknown:
		return "GitHub did not say whether Actions can write"
	}
	return string(r)
}
