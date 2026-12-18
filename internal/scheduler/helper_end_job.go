package scheduler

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// endHelperSandbox is, for a run that runs beside its session, what saving
// its work and removing its sandbox is for any other: it ends the helper,
// which leaves its commits on its branch in the session's checkout, and
// says on the run what that left. False means the end waits for its next
// try.
func (s *Scheduler) endHelperSandbox(ctx context.Context, entry *supervised, intent *endIntent) bool {
	var commit string
	if intent.Step == protocol.SandboxStepSave {
		commit = intent.Prefix + taskLine(entry.task)
	}
	ended, up, err := s.endHelper(ctx, entry.runID, commit)
	if err != nil {
		s.retryEnd(entry, fmt.Errorf("end the subsession beside session %s: %w", entry.helper.host, err))
		return false
	}
	if note := helperEndNote(entry.helper.host, ended, up); note != "" {
		s.publishAgentNote(ctx, entry.workspaceID, entry.runID, "", note)
	}
	return true
}

// helperKeptNote is the note on a subsession whose session ended with a VM
// that did not boot: the end keeps that session's checkout, and the
// helper's tree is on it.
const helperKeptNote = "The VM of session %s, which this subsession ran beside, could not boot when that session ended, so this subsession's work was not committed or parked. Its files stay with the checkout Cloudfield keeps for that session."

// helperEndNote says where an ended helper's work is, and which files of
// its conversations did not reach the home.
func helperEndNote(host domain.RunID, ended helperEnded, up bool) string {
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
