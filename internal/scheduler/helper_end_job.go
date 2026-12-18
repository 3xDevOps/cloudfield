package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// endHelpersBeside ends the helpers in the VM of entry's session, which
// runs. A pause of the session holds its helpers still with it, and a
// helper's work is committed by a process in it: a paused VM that holds a
// helper is resumed for as long as their ends take, and paused again for
// the session's own.
func (s *Scheduler) endHelpersBeside(ctx context.Context, entry *supervised, intent *endIntent, cid runtime.ID, paused bool) bool {
	if paused && cid != "" {
		slots, err := s.helpersOf(ctx, entry.runID)
		if err != nil {
			s.retryEnd(entry, err)
			return false
		}
		if len(slots) == 0 {
			return true
		}
		// As a person's resume: the agent runs again only on files that
		// hold its owner's pack.
		if err = s.clearForeignPack(ctx, entry); err != nil {
			s.retryEnd(entry, fmt.Errorf("the session stays paused: %w", err))
			return false
		}
		if err = s.cfg.Runtime.Resume(ctx, cid); err != nil {
			s.retryEnd(entry, fmt.Errorf("resume the paused sandbox to end the subsessions beside the session: %w", err))
			return false
		}
		defer func() {
			if err := s.cfg.Runtime.Pause(ctx, cid); err != nil {
				slog.Warn("scheduler: pause the sandbox again after the ends of the subsessions beside its session", "run", entry.runID, "error", err)
			}
		}()
	}
	return s.endHelpersOf(ctx, entry, intent, false)
}

// helperEndsDue makes the ends of the helpers beside host that wait to try
// again due now: what they waited on, a host that was paused, has changed.
func (s *Scheduler) helperEndsDue(ctx context.Context, host domain.RunID) {
	slots, err := s.helpersOf(ctx, host)
	if err != nil {
		slog.Warn("scheduler: read the subsessions beside a resumed session", "run", host, "error", err)
		return
	}
	for _, slot := range slots {
		s.mu.Lock()
		helper := s.runs[slot.Run]
		s.mu.Unlock()
		if helper != nil {
			s.updateEnd(helper, func(i *endIntent) { i.RetryAt = time.Time{} })
		}
	}
}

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
	case ended.NoRecord:
		lines = append(lines, fmt.Sprintf("The VM of session %s held no record of this subsession's helper, so nothing of it was committed or parked. Files its tree held stay on that session's checkout disk.", host))
	case ended.Uncommitted:
		lines = append(lines, "The files this subsession had not committed when the server restarted were not kept: no commit can be started in a subsession an earlier server left.")
	case len(ended.Dropped) > 0:
		lines = append(lines, fmt.Sprintf("The checkout of session %s could not take this subsession's work, which was left behind.", host))
	case ended.KeptRef != "":
		lines = append(lines, fmt.Sprintf("Session %s had moved or removed this subsession's branch, so its work, commit %s, is in that session's checkout under %s.", host, ended.Head, ended.KeptRef))
	case ended.Head != "":
		lines = append(lines, fmt.Sprintf("This subsession's work, commit %s, is on its branch in the checkout of session %s.", ended.Head, host))
	}
	switch {
	case !up || ended.Head == "":
	case ended.Unpublished != nil:
		lines = append(lines, fmt.Sprintf("It was not published to the workspace's repository: %v.", ended.Unpublished))
	default:
		lines = append(lines, "It is published on this subsession's branch in the workspace's repository.")
	}
	if len(ended.Kept) > 0 {
		lines = append(lines, "The home already held these files of its conversations from another session and kept its own: "+strings.Join(ended.Kept, ", ")+".")
	}
	for _, file := range slices.Sorted(maps.Keys(ended.Refused)) {
		lines = append(lines, fmt.Sprintf("Not copied into the home: %s (%s).", file, ended.Refused[file]))
	}
	return strings.Join(lines, "\n")
}
