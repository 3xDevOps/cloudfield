package carry

// Reason is the typed cause of a carry outcome. Each part adds its codes in
// its own group below.
type Reason string

const (
	ReasonMachine         Reason = "machine"
	ReasonNoProxy         Reason = "no_proxy"
	ReasonLFS             Reason = "lfs"
	ReasonDefaultBranch   Reason = "default_branch"
	ReasonAccountDirLogin Reason = "account_dir_login"
	ReasonRunning         Reason = "running"

	// ReasonHomeLinks: a path the confined home hides is a symlink, lies
	// under a symlink or a non-directory, or has another name in the home.
	ReasonHomeLinks Reason = "home_links"
)
