package reason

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
)
