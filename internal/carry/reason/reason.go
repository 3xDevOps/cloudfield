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
	// CheckoutCredential: a checkout the sandbox keeps holds a credential
	// in its own git configuration, or cannot be shown to hold none.
	CheckoutCredential Reason = "checkout_credential"
)

// A repository whose GitHub Actions can write (C-01f).
const (
	CIWrite    Reason = "ci_write"
	CIUnparsed Reason = "ci_unparsed"
	CIUnknown  Reason = "ci_unknown"
)
