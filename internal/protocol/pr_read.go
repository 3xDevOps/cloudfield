package protocol

const MethodPRDetails = "pr.details"

// MaxPRFiles is how many files one page of pr.details lists, GitHub's
// largest page.
const MaxPRFiles = 100

// PRTarget names a pull request: a session's latest recorded one by RunID,
// with Repo for one of its extra repositories, or any in a reachable
// workspace's own repository by Repository (owner/name) and Number.
type PRTarget struct {
	RunID      string `json:"run_id,omitempty"`
	Repo       string `json:"repo,omitempty"`
	Repository string `json:"repository,omitempty"`
	Number     int    `json:"number,omitempty"`
}

// PRDetailsParams lists the target's changed files when Files is set, a
// page of MaxPRFiles at a time from FilesPage (default 1).
type PRDetailsParams struct {
	PRTarget
	Files     bool `json:"files,omitempty"`
	FilesPage int  `json:"files_page,omitempty"`
}

// PRDetailsResult is a pull request's size and the check runs on its head
// commit, read with the caller's own GitHub sign-in as ReadAs. Account is
// "session" when the caller launched the session named by run_id, and "you"
// otherwise.
type PRDetailsResult struct {
	Repository    string       `json:"repository"`
	Number        int          `json:"number"`
	State         string       `json:"state"`
	Title         string       `json:"title"`
	Head          string       `json:"head"`
	Additions     int          `json:"additions"`
	Deletions     int          `json:"deletions"`
	ChangedFiles  int          `json:"changed_files"`
	Checks        []PRCheckRun `json:"checks"`
	ChecksTotal   int          `json:"checks_total"`
	Files         []PRFile     `json:"files,omitempty"`
	NextFilesPage int          `json:"next_files_page,omitempty"`
	ReadAs        string       `json:"read_as"`
	Account       string       `json:"account"`
}

type PRCheckRun struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion,omitempty"`
	App        string `json:"app"`
}

type PRFile struct {
	Path      string `json:"path"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}
