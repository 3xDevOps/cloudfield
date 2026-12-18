package scheduler

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// helperCommitScript commits everything in the tree it runs in, as its
// first argument, when anything changed: the guest parks a tree's commits
// and refuses one with uncommitted files.
const helperCommitScript = `git add -A && { git diff --cached --quiet || git commit -q --no-verify -m "$1"; }`

// endHelperSandbox is, for a run that runs beside its session, what saving
// its work and removing its sandbox is for any other: it commits what the
// helper left in its tree, ends the helper in the guest's order, which
// leaves its commits on its branch in the session's checkout, and says on
// the run what that left. An end that does not save leaves behind what the
// checkout cannot take. False means the end waits for its next try.
func (s *Scheduler) endHelperSandbox(ctx context.Context, entry *supervised, intent *endIntent, cid runtime.ID) bool {
	save := intent.Step == protocol.SandboxStepSave
	s.mu.Lock()
	host := s.runs[entry.helper.host]
	up := host != nil && !host.gone && host.containerID != "" && !host.status.Terminal()
	s.mu.Unlock()
	if save && up && cid != "" {
		code, _, errOut, err := s.cfg.Runtime.Exec(ctx, cid, []string{"/bin/sh", "-c", helperCommitScript, "commit", intent.Prefix + taskLine(entry.task)}, s.cfg.WorktreeMount)
		if err == nil && code != 0 {
			err = fmt.Errorf("git exited %d: %s", code, strings.TrimSpace(errOut))
		}
		if err != nil {
			s.retryEnd(entry, fmt.Errorf("commit the subsession's work in its tree: %w", err))
			return false
		}
	}
	ended, err := s.endHelper(ctx, entry, !save)
	if err != nil {
		s.retryEnd(entry, fmt.Errorf("end the subsession beside session %s: %w", entry.helper.host, err))
		return false
	}
	if note := helperEndNote(entry, ended, up); note != "" {
		s.publishAgentNote(ctx, entry.workspaceID, entry.runID, "", note)
	}
	return true
}

// helperEndNote says where an ended helper's work is, and which files of
// its conversations did not reach the home.
func helperEndNote(entry *supervised, ended helperEnded, up bool) string {
	host := entry.helper.host
	var lines []string
	switch {
	case !up:
		lines = append(lines, fmt.Sprintf("Session %s, which this subsession ran beside, had no sandbox any more when it ended: what it had not committed and parked went with that sandbox.", host))
	case len(ended.Dropped) > 0:
		lines = append(lines, fmt.Sprintf("The checkout of session %s could not take this subsession's work, which was left behind.", host))
	case ended.KeptRef != "":
		lines = append(lines, fmt.Sprintf("Session %s had moved or removed this subsession's branch, so its work, commit %s, is in that session's checkout under %s.", host, ended.Head, ended.KeptRef))
	case ended.Head != "":
		lines = append(lines, fmt.Sprintf("This subsession's work, commit %s, is on its branch in the checkout of session %s.", ended.Head, host))
	}
	if len(ended.Kept) > 0 {
		lines = append(lines, "The home already held these files of its conversations from another session and kept its own: "+strings.Join(ended.Kept, ", ")+".")
	}
	for _, file := range slices.Sorted(maps.Keys(ended.Refused)) {
		lines = append(lines, fmt.Sprintf("Not copied into the home: %s (%s).", file, ended.Refused[file]))
	}
	return strings.Join(lines, "\n")
}
