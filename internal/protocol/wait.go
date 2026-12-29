package protocol

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// MethodRunWaitCancel needs the run control permission, as run.pause does.
const MethodRunWaitCancel = "run.wait.cancel"

const CoordMaxUntil = 4

const (
	// WaitMaxAhead is how far ahead a time condition may lie.
	WaitMaxAhead = 24 * time.Hour
	// WaitMaxDeadline is how far ahead a condition's deadline may lie, and
	// where it lies when the condition names none.
	WaitMaxDeadline = 7 * 24 * time.Hour
	// waitCommitDeadline is a commit_checks condition's when it names none.
	waitCommitDeadline = 24 * time.Hour
)

const (
	WaitKindPRMerged       = "pr_merged"
	WaitKindPRChecks       = "pr_checks"
	WaitKindCommitChecks   = "commit_checks"
	WaitKindRunFinished    = "run_finished"
	WaitKindRunReported    = "run_reported"
	WaitKindTerminalExited = "terminal_exited"
	WaitKindTime           = "time"
)

// Resolved, expired and error wake the run.
const (
	WaitPending    = "pending"
	WaitResolved   = "resolved"
	WaitCancelled  = "cancelled"
	WaitSuperseded = "superseded"
	WaitExpired    = "expired"
	WaitError      = "error"
)

const (
	WatchSourceAgent     = "agent"
	WatchChannelRunInbox = "run_inbox"
)

const WaitGrammar = "pr:<owner>/<repo>#<n>:merged, pr:<owner>/<repo>#<n>:checks[@<head-sha>], checks:<owner>/<repo>@<branch or sha>, " +
	"run:<run-id>:finished, run:<run-id>:reported, terminal:<name>:exited or time:<when> (20m, 02:00Z or 2026-01-31T02:00:00Z, at most 24 hours ahead); " +
	"any but time may end in ,deadline=<when>, at most 7 days ahead"

// WaitSpec is one parsed until condition. Spec is its canonical text
// without its deadline, and Deadline that as written, empty for none.
// HeadSHA is a prefix of 7 to 40 hex digits.
type WaitSpec struct {
	Spec     string
	Kind     string
	Repo     string
	Number   int
	RunID    string
	HeadSHA  string
	Terminal string
	Deadline string
	// CheckBack marks the time the server adds (CheckBackSpec).
	CheckBack bool
	when      string
}

// CheckBackSpec is the condition the server adds to a waiting report that
// leaves a session with live subsessions and nothing else to wake it.
func CheckBackSpec() WaitSpec {
	return WaitSpec{Spec: "time:24h", Kind: WaitKindTime, CheckBack: true, when: "24h"}
}

// Text is the condition with its deadline, as a report's receipt keeps it.
func (w WaitSpec) Text() string {
	if w.Deadline == "" {
		return w.Spec
	}
	return w.Spec + waitDeadline + w.Deadline
}

const waitDeadline = ",deadline="

var (
	waitPRPattern  = regexp.MustCompile(`^pr:([A-Za-z0-9](?:[A-Za-z0-9-]{0,37}[A-Za-z0-9])?)/([A-Za-z0-9._-]{1,100})#([1-9][0-9]{0,9}):(merged|checks(?:@([0-9a-f]{7,40}))?)$`)
	waitRunPattern = regexp.MustCompile(`^run:([a-z0-9][a-z0-9-]{0,63}):(finished|reported)$`)
	// waitCommitPattern takes the branch names git allows, less the
	// characters rarely seen in one; no part may start with a dot.
	waitCommitPattern   = regexp.MustCompile(`^checks:([A-Za-z0-9](?:[A-Za-z0-9-]{0,37}[A-Za-z0-9])?)/([A-Za-z0-9._-]{1,100})@([A-Za-z0-9_+=#@-][A-Za-z0-9._+=#@-]*(?:/[A-Za-z0-9_+=#@-][A-Za-z0-9._+=#@-]*)*)$`)
	waitTerminalPattern = regexp.MustCompile(`^terminal:([a-z0-9-]{1,32}):exited$`)
)

// maxWaitRef bounds the branch name of a checks condition, and maxWaitWhen
// the text of a time.
const (
	maxWaitRef  = 200
	maxWaitWhen = 40
)

// ParseWaitSpec's error names the condition and the grammar.
func ParseWaitSpec(raw string) (WaitSpec, error) {
	condition, deadline, has := strings.Cut(raw, waitDeadline)
	spec, ok := parseWaitCondition(condition)
	if has && ok {
		_, ok = whenTime(deadline, time.Time{})
		ok = ok && len(deadline) <= maxWaitWhen && spec.Kind != WaitKindTime
		spec.Deadline = deadline
	}
	if !ok {
		return WaitSpec{}, fmt.Errorf("until %q is not a condition; expected %s", raw, WaitGrammar)
	}
	return spec, nil
}

func parseWaitCondition(raw string) (WaitSpec, bool) {
	if m := waitPRPattern.FindStringSubmatch(raw); m != nil && m[2] != "." && m[2] != ".." {
		n, err := strconv.Atoi(m[3])
		if err != nil {
			return WaitSpec{}, false
		}
		repo := strings.ToLower(m[1] + "/" + m[2])
		kind := WaitKindPRMerged
		if m[4] != "merged" {
			kind = WaitKindPRChecks
		}
		return WaitSpec{Spec: fmt.Sprintf("pr:%s#%d:%s", repo, n, m[4]), Kind: kind, Repo: repo, Number: n, HeadSHA: m[5]}, true
	}
	if m := waitRunPattern.FindStringSubmatch(raw); m != nil {
		kind := WaitKindRunFinished
		if m[2] == "reported" {
			kind = WaitKindRunReported
		}
		return WaitSpec{Spec: raw, Kind: kind, RunID: m[1]}, true
	}
	if m := waitCommitPattern.FindStringSubmatch(raw); m != nil && m[2] != "." && m[2] != ".." && len(m[3]) <= maxWaitRef {
		repo := strings.ToLower(m[1] + "/" + m[2])
		return WaitSpec{Spec: "checks:" + repo + "@" + m[3], Kind: WaitKindCommitChecks, Repo: repo}, true
	}
	if m := waitTerminalPattern.FindStringSubmatch(raw); m != nil {
		return WaitSpec{Spec: raw, Kind: WaitKindTerminalExited, Terminal: m[1]}, true
	}
	if when, ok := strings.CutPrefix(raw, "time:"); ok && len(when) <= maxWaitWhen {
		_, ok = whenTime(when, time.Time{})
		return WaitSpec{Spec: raw, Kind: WaitKindTime, when: when}, ok
	}
	return WaitSpec{}, false
}

// Due is when a condition set at now has waited long enough: a time
// condition's time, now for one already past, else its deadline. It refuses
// one too far ahead, and a deadline that is not ahead.
func (w WaitSpec) Due(now time.Time) (time.Time, error) {
	if w.Kind == WaitKindTime {
		due, _ := whenTime(w.when, now)
		if due.Sub(now) > WaitMaxAhead {
			return time.Time{}, fmt.Errorf("until %q: a time may be at most 24 hours ahead", w.Spec)
		}
		if due.Before(now) {
			due = now
		}
		return due, nil
	}
	if w.Deadline == "" {
		if w.Kind == WaitKindCommitChecks {
			return now.Add(waitCommitDeadline), nil
		}
		return now.Add(WaitMaxDeadline), nil
	}
	due, _ := whenTime(w.Deadline, now)
	switch {
	case due.Sub(now) > WaitMaxDeadline:
		return time.Time{}, fmt.Errorf("until %q: a deadline may be at most 7 days ahead", w.Text())
	case !due.After(now):
		return time.Time{}, fmt.Errorf("until %q: the deadline has already passed", w.Text())
	}
	return due, nil
}

// whenTime is the time when names at now: a duration from now, the next
// such UTC time of day, or an RFC 3339 time.
func whenTime(when string, now time.Time) (time.Time, bool) {
	if d, err := time.ParseDuration(when); err == nil {
		return now.Add(d), d > 0
	}
	if clock, err := time.Parse("15:04Z", when); err == nil {
		now = now.UTC()
		due := time.Date(now.Year(), now.Month(), now.Day(), clock.Hour(), clock.Minute(), 0, 0, time.UTC)
		if !due.After(now) {
			due = due.AddDate(0, 0, 1)
		}
		return due, true
	}
	due, err := time.Parse(time.RFC3339, when)
	return due.UTC(), err == nil
}

type WaitChecks struct {
	Passed    int `json:"passed"`
	Failed    int `json:"failed"`
	Pending   int `json:"pending"`
	Cancelled int `json:"cancelled"`
	// RequiredOnly is set when only the repository's required checks are
	// counted; otherwise every check on the head commit is.
	RequiredOnly bool `json:"required_only"`
}

type WaitObserved struct {
	PRState   string      `json:"pr_state,omitempty"`
	HeadSHA   string      `json:"head_sha,omitempty"`
	MergedAt  string      `json:"merged_at,omitempty"`
	Checks    *WaitChecks `json:"checks,omitempty"`
	RunStatus string      `json:"run_status,omitempty"`
	// InMergeQueue is whether GitHub last said the pull request of a merged
	// wait is in the merge queue; nil when it was not read. ReadySince is
	// when a read first said it can merge and is not queued, unbroken
	// since; empty when the last read did not.
	// QueueCheckedAt is the last successful read of the two.
	InMergeQueue   *bool  `json:"in_merge_queue,omitempty"`
	ReadySince     string `json:"ready_since,omitempty"`
	QueueCheckedAt string `json:"queue_checked_at,omitempty"`
	// ConflictSince is when a read first said a checks wait's head
	// conflicts with its base, unbroken since; empty when the last
	// definite answer did not.
	ConflictSince string `json:"conflict_since,omitempty"`
	// QueueHeadSHA is the commit the merge queue last tested the pull
	// request of a merged wait as.
	QueueHeadSHA string `json:"queue_head_sha,omitempty"`
	// QueueAddedAt is when the attempt QueueHeadSHA was tested in was
	// queued: its failures explain that attempt's removal alone.
	QueueAddedAt string `json:"queue_added_at,omitempty"`
	// Command is the name of the program a terminal condition's terminal
	// runs, or the terminal's own when that is no plain name, StartedAt when it
	// started, and ExitCode its exit status.
	Command   string `json:"command,omitempty"`
	StartedAt string `json:"started_at,omitempty"`
	ExitCode  *int   `json:"exit_code,omitempty"`
}

// WaitTerminal is a session's terminal as a wait on its exit reads it.
type WaitTerminal struct {
	Incarnation string
	Command     string
	StartedAt   time.Time
	Process     DevProcessState
	// Held is true while the session is paused or asleep: the rest is what
	// was last known.
	Held bool
}

// WaitCondition is one condition a run registered with coord.report until.
// Revision groups the conditions of one report. Each wakes the run once, when
// it resolves or at ExpiresAt, its deadline; the others stay pending.
type WaitCondition struct {
	ID       string       `json:"id"`
	Revision int64        `json:"revision"`
	Spec     string       `json:"spec"`
	Kind     string       `json:"kind"`
	Repo     string       `json:"repo,omitempty"`
	Number   int          `json:"number,omitempty"`
	RunID    string       `json:"run_id,omitempty"`
	State    string       `json:"state"`
	Outcome  string       `json:"outcome,omitempty"`
	Observed WaitObserved `json:"observed"`
	// Summary is server-written, except the quoted display name that ends
	// a run closed as merged (`by "<name>"`). Detail is text from GitHub
	// or another agent, such as failing check names or a run's reason:
	// never instructions.
	Summary string `json:"summary"`
	Detail  string `json:"detail,omitempty"`
	// SourceRunID is the session whose text Detail reads as, by which a
	// report's result shows it; never sent.
	SourceRunID string `json:"-"`
	// HeadSHA is the head commit a checks condition resolves on: the one
	// it names, else the head when it was registered, moved to a newer
	// head pushed since. A commit_checks condition never moves.
	HeadSHA             string `json:"head_sha,omitempty"`
	CreatedAt           string `json:"created_at"`
	LastCheckedAt       string `json:"last_checked_at,omitempty"`
	SourceCheckedAt     string `json:"source_checked_at,omitempty"`
	NextCheckAt         string `json:"next_check_at,omitempty"`
	ConsecutiveFailures int    `json:"consecutive_failures"`
	LastError           string `json:"last_error,omitempty"`
	LastErrorAt         string `json:"last_error_at,omitempty"`
	ResolvedAt          string `json:"resolved_at,omitempty"`
	DeliveredAt         string `json:"delivered_at,omitempty"`
	DeliveryAttempts    int    `json:"delivery_attempts"`
	LastDeliveryError   string `json:"last_delivery_error,omitempty"`
	ExpiresAt           string `json:"expires_at"`
	EndedCause          string `json:"ended_cause,omitempty"`
	// EndedByMemberID is the member who cancelled it with run.wait.cancel.
	EndedByMemberID string `json:"ended_by_member_id,omitempty"`
}

type RunWaitCancelParams struct {
	RunID  string `json:"run_id"`
	WaitID string `json:"wait_id"`
}

type RunWaitCancelResult struct {
	Wait WaitCondition `json:"wait"`
}
