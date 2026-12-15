package protocol

import "time"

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
	Name       string `json:"check_name"`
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

const (
	MethodPRCheckLog = "pr.check_log"
	MethodPRQueue    = "pr.queue"
)

// DefaultCheckLogTail and MaxCheckLogTail bound pr.check_log's tail_bytes.
const (
	DefaultCheckLogTail = 16 * 1024
	MaxCheckLogTail     = 64 * 1024
)

// PRCheckLogParams names a check run on the target's head commit, by an id
// pr.details lists, and how many of its log's last bytes to read.
type PRCheckLogParams struct {
	PRTarget
	CheckRunID int64 `json:"check_run_id"`
	TailBytes  int   `json:"tail_bytes,omitempty"`
}

// PRCheckLogResult is a check run's output and annotations and, for a
// GitHub Actions job, its log's tail; LogCut says the log ran past what
// one read streams, so LogTail ends there. NoLog says why there is no log.
type PRCheckLogResult struct {
	Repository  string         `json:"repository"`
	Number      int            `json:"number"`
	CheckRunID  int64          `json:"check_run_id"`
	Name        string         `json:"check_name"`
	Status      string         `json:"status"`
	Conclusion  string         `json:"conclusion,omitempty"`
	App         string         `json:"app"`
	DetailsURL  string         `json:"details_url,omitempty"`
	Title       string         `json:"title,omitempty"`
	Summary     string         `json:"summary,omitempty"`
	Annotations []PRAnnotation `json:"annotations"`
	LogTail     string         `json:"log_tail,omitempty"`
	LogCut      bool           `json:"log_cut,omitempty"`
	NoLog       string         `json:"no_log,omitempty"`
	ReadAs      string         `json:"read_as"`
	Account     string         `json:"account"`
}

type PRAnnotation struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	Message   string `json:"message"`
}

// PRQueueResult is where the target stands with merging, and the entries
// of its base branch's merge queue, the first 50 of EntriesTotal.
type PRQueueResult struct {
	Repository   string          `json:"repository"`
	Number       int             `json:"number"`
	Head         string          `json:"head"`
	Queued       bool            `json:"queued"`
	CanMerge     bool            `json:"can_merge"`
	Computing    bool            `json:"computing"`
	Removal      *PRQueueRemoval `json:"removal,omitempty"`
	Entries      []PRQueueEntry  `json:"entries"`
	EntriesTotal int             `json:"entries_total"`
	ReadAs       string          `json:"read_as"`
	Account      string          `json:"account"`
}

type PRQueueRemoval struct {
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
}

type PRQueueEntry struct {
	Position   int       `json:"position"`
	Number     int       `json:"number,omitempty"`
	State      string    `json:"state"`
	EnqueuedAt time.Time `json:"enqueued_at"`
	Title      string    `json:"title,omitempty"`
}
