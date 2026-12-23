package sshd

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const protectedDetail = "Protected: only its owner or an admin can steer, message or close it"

func pullRequestDetail(pr *store.RunPullRequest) string {
	return fmt.Sprintf("Pull request %s#%d was %s, not merged, when Cloudfield last checked %s", pr.Repository, pr.Number, pr.State, pr.ObservedAt.UTC().Format(time.RFC3339))
}

// mergeDoubt is why a check does not know whether work is merged, as its
// warning starts, "" when it looked and knows.
type mergeDoubt string

const (
	mergeNotInTime mergeDoubt = "Could not confirm in time"
	mergeNotRead   mergeDoubt = "Could not confirm"
)

// unmergedDetail names the shared branch working when it is set.
func unmergedDetail(branch, base, working string, doubt mergeDoubt) string {
	branch, base = cmp.Or(branch, "its branch"), cmp.Or(base, "its base branch")
	switch {
	case doubt != "":
		return string(doubt) + " that commits on " + branch + " are merged into " + base
	case working != "":
		return "Merge not confirmed for work on " + working + ". Cloudfield backup: " + branch
	}
	return "Commits on " + branch + " are not merged into " + base
}

// withCloseEffect adds to the pull_request and unmerged_work warnings what
// a close leaves of the work. Deleting a workspace shows them too, and that
// keeps no branch.
func withCloseEffect(warnings []protocol.CloseWarning) []protocol.CloseWarning {
	for i, w := range warnings {
		switch {
		case w.Kind == protocol.CloseWarningPullRequest:
			warnings[i].Detail += ". Closing leaves it open"
		case w.Kind == protocol.CloseWarningUnmergedWork && w.Unconfirmed:
			warnings[i].Detail += ". The branch stays. Check again"
		case w.Kind == protocol.CloseWarningUnmergedWork:
			warnings[i].Detail += ". The branch stays; merge it or open a pull request"
		}
	}
	return warnings
}

func messagesDetail(n int, senders string) string {
	return fmt.Sprintf("%d %s from %s %s unread or arrived in the last 30 minutes. Closing means the agent never reads any still unread",
		n, plural(n, "message", "messages"), senders, plural(n, "is", "are"))
}

func awaitedDetail(waiters string) string {
	return "Waiting for it to finish: " + waiters + ". Closing wakes them with its outcome"
}

func subsessionsDetail(n int, labels string) string {
	return fmt.Sprintf("%d %s close with it: %s", n, plural(n, "subsession", "subsessions"), labels)
}

func keptSubsessionsDetail(n int, labels string) string {
	return fmt.Sprintf("%d finished %s open after this close: %s", n, plural(n, "subsession stays", "subsessions stay"), labels)
}

func besideSubsessionsDetail(n int, labels string) string {
	return fmt.Sprintf("%d finished %s in this session's VM and %s with it, which commits %s files and deletes the ones git ignores: %s",
		n, plural(n, "subsession runs", "subsessions run"), plural(n, "ends", "end"), plural(n, "its", "their"), labels)
}

// unpublishedDetail leaves out a branch or reason that is "".
func unpublishedDetail(branch, reason string, kept bool) string {
	detail, next := "Branch "+branch+" is not published", "Open the session to publish it again"
	switch {
	case kept && branch == "":
		detail = "Checkout kept for a branch"
	case kept:
		detail = "Checkout kept for branch " + branch
	case branch == "":
		detail = "A branch is not published"
	}
	if kept {
		next = "Resume the session to save what it holds, or discard it and lose that work"
	}
	if reason != "" {
		detail += ": " + strings.TrimSuffix(reason, ".")
	}
	return detail + ". " + next
}
