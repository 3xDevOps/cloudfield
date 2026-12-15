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
