package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// standardOpen is what an open that starts a Standard agent's command
// again gives in the brief's slot: packed is the knowledge switch as the
// open read it, run the session with the owner read under the ownership
// hold that release lets go, and pack the delivery recorded for that
// owner, nil when the open gives none. later is an open that found the
// hold taken: its command carries the card alone, and the pack follows
// once the hold is let go.
type standardOpen struct {
	packed  bool
	run     *domain.Run
	pack    *contextPack
	release func()
	later   bool
}

// givenPack is the pack o's command carries, nil for none.
func (o *standardOpen) givenPack() *contextPack {
	if o == nil {
		return nil
	}
	return o.pack
}

// carried is whether o's command carries its pack, whose write
// finishStandard records.
func (o *standardOpen) carried() bool {
	return o != nil && o.pack != nil && o.pack.atStart
}

// standardRoute is the route run's Standard agent of profile has for the
// pack after its launch: its instructions route, or the task it was
// launched with, which no open sends again; "" for none, where an open
// gives what it gives with the switch off.
func (s *Scheduler) standardRoute(ctx context.Context, run *domain.Run, profile harness.Profile) (string, error) {
	slot := false
	if run.Task != "" && !profile.CarriesInstructions() {
		var err error
		if slot, err = s.taskSlot(ctx, run); err != nil {
			return "", err
		}
	}
	return standardChannel(profile, slot), nil
}

// openStandard resolves the pack an open that starts run's Standard agent
// of profile again gives, under the switch as it is now, and records it.
// It tries the session's ownership once, and holds it until finishStandard:
// an open never waits for a handoff. A pack that cannot be built is not
// given, and the session's timeline says why.
func (s *Scheduler) openStandard(ctx context.Context, run *domain.Run, profile harness.Profile) (*standardOpen, error) {
	o := &standardOpen{run: run, release: func() {}}
	packed, err := s.carriesPack(ctx, run.WorkspaceID)
	if err != nil {
		return nil, err
	}
	var channel string
	if packed {
		if channel, err = s.standardRoute(ctx, run, profile); err != nil {
			return nil, err
		}
	}
	if channel == "" {
		return o, s.removeContext(run.ID)
	}
	o.packed = true
	release, err := s.tryHoldOwnership(run.ID)
	if errors.Is(err, errHandoffInProgress) {
		o.later = true
		return o, nil
	}
	if err != nil {
		return nil, err
	}
	if o.run, err = s.ownedRun(ctx, run); err != nil {
		release()
		return nil, err
	}
	o.release = release
	// The command carries an instructions route's pack; a task's is not
	// sent again.
	reached := profile.CarriesInstructions()
	route := openRoute(channel, !reached)
	route.atStart = reached
	if o.pack, err = s.openPack(ctx, o.run, route); err != nil {
		release()
		return nil, err
	}
	return o, nil
}

// finishStandard records the write of o's pack once the command carrying
// it started, or failed with startErr, and lets go of the hold. An open
// that found the hold taken gives entry the pack once it is let go.
func (s *Scheduler) finishStandard(ctx context.Context, entry *supervised, o *standardOpen, startErr error) {
	if o == nil {
		return
	}
	if o.carried() {
		s.startedPack(ctx, o.run, o.pack, startErr)
	}
	o.release()
	if o.later && startErr == nil {
		s.afterOwnership(entry.runID, func() { s.packStandardAfterOwnership(entry) })
	}
}

// packStandardSurviving gives the context pack at an open of a Standard
// agent whose process survives it: a server restart, the wake of a VM
// kept in memory or restored from its save, the relaunch of a frozen
// session. Its instructions file, where it has one, gets the pack resolved
// now; any other route sends nothing, so the pack is recorded as not
// reaching the agent. With the switch off the file gets what the switch
// off writes (restoreInstructionsFile). It tries the session's ownership
// once and, finding it held, gives the pack once it is let go, under the
// switch as it read it. switchedOn is that switch, on, for an open
// deferred to the hold's release; false reads it now. Only a failed write
// of the file is returned.
func (s *Scheduler) packStandardSurviving(ctx context.Context, entry *supervised, switchedOn bool) error {
	c := s.coordinationSeam()
	if c == nil || c.svc == nil || s.entryDriver(entry) == AgentDriver(s.acp) {
		return nil
	}
	run, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		return fmt.Errorf("read the session: %w", err)
	}
	if !switchedOn {
		var packed bool
		if packed, err = s.carriesPack(ctx, run.WorkspaceID); err != nil {
			return err
		}
		if !packed {
			if err = s.removeContext(run.ID); err != nil {
				return err
			}
			return s.restoreInstructionsFile(ctx, entry)
		}
	}
	profile, _, err := s.launchProfile(ctx, run.MemberID, run.AccountMember(), run.Harness)
	if err != nil {
		return err
	}
	channel, err := s.standardRoute(ctx, run, profile)
	if err != nil || channel == "" {
		return err
	}
	release, err := s.tryHoldOwnership(run.ID)
	if errors.Is(err, errHandoffInProgress) {
		s.afterOwnership(run.ID, func() { s.packStandardAfterOwnership(entry) })
		return nil
	}
	if err != nil {
		return err
	}
	defer release()
	owned, err := s.ownedRun(ctx, run)
	if err != nil {
		return err
	}
	if channel != channelFile {
		_, err = s.openPack(ctx, owned, openRoute(channel, true))
		return err
	}
	write := func(p *contextPack) error { return s.writeInstructionsFile(ctx, entry, owned, profile, true, p) }
	pack, err := s.resolvePack(ctx, owned, openRoute(channelFile, false), write)
	if err == nil {
		s.notePack(ctx, owned, pack)
		return nil
	}
	s.publishTimeline(ctx, owned.WorkspaceID, owned.ID, "", events.TimelineNote, "context pack not given: "+err.Error())
	if pack != nil {
		// The file the agent reads must not keep the pack it had.
		return s.dropInstructionsFile(owned.ID, profile, err)
	}
	unlock := s.lockPackFiles(owned.ID)
	defer unlock()
	if err = write(nil); err != nil {
		return s.dropInstructionsFile(owned.ID, profile, err)
	}
	return nil
}

// dropInstructionsFile takes run's instructions file out after writeErr
// kept it from being rewritten, so the running agent no longer reads the
// pack it held. It returns writeErr, joined with errContextStayed when the
// file could not be taken out either.
func (s *Scheduler) dropInstructionsFile(run domain.RunID, profile harness.Profile, writeErr error) error {
	if err := s.coordinationSeam().svc.RemoveFile(run, profile.InstructionsFile); err != nil {
		return errors.Join(writeErr, fmt.Errorf("%w: remove the instructions file: %w", errContextStayed, err))
	}
	return writeErr
}

// clearForeignPack, before entry's agent runs again after a pause, a
// halt or a save, takes out of its context file and its Standard
// instructions file a pack the agent must not read: any once the switch
// is off, one recorded for a member other than the owner, one whose text
// a purge deleted, and any while a handoff holds the session's ownership,
// which it tries once. The context
// file is then taken out, and the instructions file carries what the
// switch off writes, or the role card alone until the open gives the
// owner's pack.
func (s *Scheduler) clearForeignPack(ctx context.Context, entry *supervised) error {
	c := s.coordinationSeam()
	if c == nil || c.svc == nil {
		return nil
	}
	latest, err := s.cfg.Store.LatestKnowledgeDelivery(ctx, entry.runID)
	if err != nil {
		return fmt.Errorf("read the session's context pack: %w", err)
	}
	if latest == nil {
		return nil
	}
	run, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		return fmt.Errorf("read the session: %w", err)
	}
	packed, err := s.carriesPack(ctx, run.WorkspaceID)
	if err != nil {
		return err
	}
	if packed {
		release, holdErr := s.tryHoldOwnership(run.ID)
		switch {
		case holdErr == nil:
			defer release()
			if run, err = s.ownedRun(ctx, run); err != nil {
				return err
			}
			if latest.Member == run.MemberID {
				if purged, purgeErr := s.packPurged(ctx, latest); purgeErr != nil || !purged {
					return purgeErr
				}
			}
		case !errors.Is(holdErr, errHandoffInProgress):
			return holdErr
		}
	}
	unlock := s.lockPackFiles(run.ID)
	defer unlock()
	if err = s.removeContextLocked(run.ID); err != nil {
		return err
	}
	if latest.Channel != channelFile || s.entryDriver(entry) == AgentDriver(s.acp) {
		return nil
	}
	profile, _, err := s.launchProfile(ctx, run.MemberID, run.AccountMember(), run.Harness)
	if err != nil {
		return err
	}
	return s.writeInstructionsFile(ctx, entry, run, profile, packed, nil)
}

// RevokeHandedOffPack takes the owner's pack out of run's files before a
// handoff transfers the session, while the handoff holds its ownership,
// so no open writes it again before the transfer: the context file is
// removed, and a Standard instructions file that carries the pack gets
// the role card alone. One whose rewrite fails is removed, the handoff
// goes on and the timeline says why; one that cannot be removed either
// refuses the handoff. The next open gives the new owner's. A session
// never given a pack keeps its files.
func (s *Scheduler) RevokeHandedOffPack(ctx context.Context, run domain.RunID) error {
	c := s.coordinationSeam()
	if c == nil || c.svc == nil {
		return nil
	}
	latest, err := s.cfg.Store.LatestKnowledgeDelivery(ctx, run)
	if err != nil {
		return fmt.Errorf("read the session's context pack: %w", err)
	}
	if latest == nil {
		return nil
	}
	if err = s.removeContext(run); err != nil {
		return err
	}
	s.mu.Lock()
	entry := s.runs[run]
	provisioned := entry != nil && entry.coordDir != ""
	s.mu.Unlock()
	if !provisioned || latest.Channel != channelFile || s.entryDriver(entry) == AgentDriver(s.acp) {
		return nil
	}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return fmt.Errorf("read the session: %w", err)
	}
	unlock := s.lockPackFiles(run)
	defer unlock()
	return s.withdrawInstructionsFile(ctx, entry, r, true)
}

// withdrawInstructionsFile gives entry's running instructions file the
// role card alone when packed, and what the switch off writes otherwise.
// One whose rewrite fails is removed and the timeline says why; one that
// cannot be removed either returns errContextStayed. The caller holds the
// session's pack files.
func (s *Scheduler) withdrawInstructionsFile(ctx context.Context, entry *supervised, r *domain.Run, packed bool) error {
	profile, _, err := s.launchProfile(ctx, r.MemberID, r.AccountMember(), r.Harness)
	if err != nil {
		return err
	}
	if err = s.writeInstructionsFile(ctx, entry, r, profile, packed, nil); err != nil {
		if err = s.dropInstructionsFile(r.ID, profile, err); errors.Is(err, errContextStayed) {
			return err
		}
		s.publishTimeline(ctx, r.WorkspaceID, r.ID, "", events.TimelineNote, "instructions file not rewritten: "+err.Error())
	}
	return nil
}

// ClearWithdrawnPacks takes out of each live session's files, in
// workspace or in every workspace when it is "", a pack it may no longer
// read: any once its workspace's knowledge switch is off, and one whose
// text a purge deleted. The context file is removed, a running
// instructions file that carries the pack gets what the switch off
// writes, or the role card alone, and a command in the next-command file
// loses the pack (clearCommandPack). A session whose files cannot be
// cleared gets the timeline note
// "context pack not taken out of the session's files: <error>"; the
// change that withdrew the pack stands.
func (s *Scheduler) ClearWithdrawnPacks(ctx context.Context, workspace domain.WorkspaceID) {
	c := s.coordinationSeam()
	if c == nil || c.svc == nil {
		return
	}
	s.mu.Lock()
	var entries []*supervised
	for _, entry := range s.runs {
		if entry.coordDir != "" && (workspace == "" || entry.workspaceID == workspace) {
			entries = append(entries, entry)
		}
	}
	s.mu.Unlock()
	for _, entry := range entries {
		if err := s.clearWithdrawnPack(ctx, entry); err != nil {
			s.publishTimeline(ctx, entry.workspaceID, entry.runID, "", events.TimelineNote, "context pack not taken out of the session's files: "+err.Error())
		}
	}
}

// clearWithdrawnPack reads the session's pack and clears its files under
// one hold of them, so a newer pack an open gives meanwhile stays. A file
// that cannot be cleared does not keep the others from being cleared.
func (s *Scheduler) clearWithdrawnPack(ctx context.Context, entry *supervised) error {
	unlock := s.lockPackFiles(entry.runID)
	defer unlock()
	latest, err := s.cfg.Store.LatestKnowledgeDelivery(ctx, entry.runID)
	if err != nil || latest == nil {
		return err
	}
	run, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		return fmt.Errorf("read the session: %w", err)
	}
	packed, err := s.carriesPack(ctx, run.WorkspaceID)
	if err != nil {
		return err
	}
	if packed {
		if purged, purgeErr := s.packPurged(ctx, latest); purgeErr != nil || !purged {
			return purgeErr
		}
	}
	err = errors.Join(s.removeContextLocked(run.ID), s.clearCommandPack(ctx, entry, run, packed))
	if latest.Channel != channelFile || s.entryDriver(entry) == AgentDriver(s.acp) {
		return err
	}
	return errors.Join(err, s.withdrawInstructionsFile(ctx, entry, run, packed))
}

// clearCommandPack rewrites a next-command file that holds a command with
// the session's new-conversation command, under the same nonce and
// without a pack: with the role card alone where packed, and what the
// switch off gives otherwise. It records nothing. The nonce is read from
// the file, so a file an earlier server wrote is rewritten too. A wake's
// fallback then starts a new conversation without the pack; a command a
// switch read stays ignored under its consumed nonce. A switch in
// progress clears its own command once its swap starts, so its file is
// left to it. The caller holds the session's pack files.
func (s *Scheduler) clearCommandPack(ctx context.Context, entry *supervised, run *domain.Run, packed bool) error {
	s.mu.Lock()
	dir, cid, switching := entry.coordDir, entry.containerID, entry.switching
	s.mu.Unlock()
	if switching != "" {
		return nil
	}
	next, err := os.ReadFile(filepath.Join(dir, coordtransport.NextCommandName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the agent's command: %w", err)
	}
	head, body, _ := strings.Cut(string(next), "\n")
	if body == "" {
		return nil
	}
	nonce := strings.TrimPrefix(head, "# ")
	argv, profile, _, err := s.command(ctx, run.WorkspaceID, run.MemberID, run.AccountMember(), run.Harness, domain.LaunchTUI, false, "", run.Model, run.Effort)
	if err != nil {
		return err
	}
	c := s.coordinationSeam()
	sw := modeSwitch{s: s, c: c, entry: entry, run: run, profile: profile, cid: cid}
	script, _, _, _, err := sw.terminalScript(ctx, &standardOpen{packed: packed, run: run}, nonce, argv, run.Model)
	if err != nil {
		return err
	}
	if err = c.svc.WriteFiles(run.ID, map[string][]byte{coordtransport.NextCommandName: script}); err != nil {
		return fmt.Errorf("rewrite the agent's command: %w", err)
	}
	return nil
}

// packPurged reports whether a purge deleted the text of delivery d.
func (s *Scheduler) packPurged(ctx context.Context, d *store.KnowledgeDelivery) (bool, error) {
	got, err := s.cfg.Store.GetKnowledgeDelivery(ctx, d.ID)
	if err != nil {
		return false, fmt.Errorf("read the session's context pack: %w", err)
	}
	return got.Purged, nil
}

// packStandardAfterOwnership is packStandardSurviving once the session's
// ownership is let go, while entry is still the run's.
func (s *Scheduler) packStandardAfterOwnership(entry *supervised) {
	s.mu.Lock()
	current := s.superCtx.Err() == nil && s.runs[entry.runID] == entry
	if current {
		s.wg.Add(1)
	}
	s.mu.Unlock()
	if !current {
		return
	}
	defer s.wg.Done()
	ctx, cancel := context.WithTimeout(context.Background(), recoveryStepTimeout)
	defer cancel()
	if err := s.packStandardSurviving(ctx, entry, true); err != nil {
		s.publishTimeline(ctx, entry.workspaceID, entry.runID, "", events.TimelineNote, "context pack not given: "+err.Error())
	}
}

// reopenNotice owes the agent a notice for o's pack, which the open
// recorded before its route failed while the agent went on with the pack
// it had. One a newer delivery replaced owes nothing more.
func (s *Scheduler) reopenNotice(ctx context.Context, o *standardOpen) {
	pack := o.givenPack()
	if pack == nil {
		return
	}
	if err := s.cfg.Store.ReopenKnowledgeNotice(ctx, o.run.ID, pack.delivery.ID); err != nil && !errors.Is(err, store.ErrKnowledgeAttemptSuperseded) {
		s.publishTimeline(ctx, o.run.WorkspaceID, o.run.ID, "", events.TimelineNote, "context notice not owed: "+err.Error())
	}
}
