package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const (
	scratchDirName       = "scratch"
	accountConfigDirName = "account-config"
	// accountConfigVolume, in a run's account config directory, marks one a
	// session's mounts came through a volume of.
	accountConfigVolume = "volume"
	terminalScratchTag  = "terminal-"
	// A directory is planned before its owner is registered.
	scratchOrphanAge = time.Hour
)

func (s *Scheduler) scratchRoot() string {
	root := s.cfg.DataDir
	if root == "" {
		root = s.cfg.StateDir
	}
	return filepath.Join(root, scratchDirName)
}

func terminalScratchName(member domain.MemberID) string {
	return terminalScratchTag + string(member)
}

// ensureScratch creates the host directory bound at /tmp. Container
// processes run as arbitrary users, so it is world-writable with the sticky
// bit, like /tmp itself.
func (s *Scheduler) ensureScratch(name string) (string, error) {
	dir := filepath.Join(s.scratchRoot(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("scheduler: create scratch directory: %w", err)
	}
	if err := os.Chmod(dir, os.ModeSticky|0o777); err != nil {
		return "", fmt.Errorf("scheduler: set scratch directory mode: %w", err)
	}
	return dir, nil
}

// ensureOverlay makes the upper and work directories of an isolated run's
// overlay over layer, beside its /tmp in the run's scratch directory, or
// in its carried directory for a carried start.
func (s *Scheduler) ensureOverlay(run domain.RunID, layer string, carried bool) (string, error) {
	dir := filepath.Join(s.scratchRoot(), string(run), layer)
	if carried {
		dir = filepath.Join(s.carriedDir(run), layer)
	}
	for _, sub := range []string{"upper", "work"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return "", fmt.Errorf("scheduler: create %s overlay: %w", layer, err)
		}
	}
	return dir, nil
}

func (s *Scheduler) removeScratch(name string) {
	if err := s.cfg.RemoveAll(context.Background(), filepath.Join(s.scratchRoot(), name)); err != nil {
		slog.Warn("scheduler: remove scratch directory", "name", name, "error", err)
	}
}

// sweepScratch removes scratch and account config directories whose run or
// terminal no longer has a container to own them, and a session's state
// disk once the session's row is gone.
func (s *Scheduler) sweepScratch(ctx context.Context) {
	scratch, err := readRoot(s.scratchRoot())
	if err != nil {
		slog.Warn("scheduler: list scratch directories", "error", err)
		return
	}
	configs, err := readRoot(s.accountConfigRoot())
	if err != nil {
		slog.Warn("scheduler: list account config directories", "error", err)
		return
	}
	databases, err := readRoot(s.vmDatabasesRoot())
	if err != nil {
		slog.Warn("scheduler: list VM database directories", "error", err)
		return
	}
	conversations, err := readRoot(s.keptConversationsRoot())
	if err != nil {
		slog.Warn("scheduler: list kept conversation directories", "error", err)
		return
	}
	if len(scratch) == 0 && len(configs) == 0 && len(databases) == 0 && len(conversations) == 0 {
		return
	}
	active, err := s.cfg.Store.ListActiveRuns(ctx)
	if err != nil {
		slog.Warn("scheduler: scratch sweep: list active runs", "error", err)
		return
	}
	owned := make(map[string]bool, len(active))
	for _, run := range active {
		owned[string(run.ID)] = true
	}
	s.mu.Lock()
	for id := range s.runs {
		owned[string(id)] = true
	}
	for id := range s.pending {
		owned[string(id)] = true
	}
	for member := range s.terminals {
		owned[terminalScratchName(member)] = true
	}
	s.mu.Unlock()
	orphan := func(entry os.DirEntry) bool {
		if owned[strings.TrimSuffix(entry.Name(), carriedScratchSuffix)] {
			return false
		}
		info, err := entry.Info()
		return err == nil && time.Since(info.ModTime()) >= scratchOrphanAge
	}
	for _, entry := range scratch {
		name := entry.Name()
		if !orphan(entry) {
			continue
		}
		if member, ok := strings.CutPrefix(name, terminalScratchTag); ok {
			s.sweepTerminalScratch(ctx, domain.MemberID(member))
			continue
		}
		if _, err := os.Stat(s.sidecarPath(domain.RunID(strings.TrimSuffix(name, carriedScratchSuffix)))); err == nil {
			continue
		}
		if member, ok := strings.CutPrefix(name, signInScratchTag); ok {
			// A default sign-in's home, named for its member, outlived
			// its server: its sandbox and transcript go first.
			if err := s.sweepDefaultSignIn(ctx, domain.MemberID(member)); err != nil {
				slog.Warn("scheduler: remove a sign-in's sandbox", "name", name, "error", err)
			}
			continue
		}
		s.removeScratch(name)
	}
	for _, entry := range configs {
		if !orphan(entry) {
			continue
		}
		if _, err := os.Stat(s.sidecarPath(domain.RunID(entry.Name()))); err == nil {
			continue
		}
		s.removeAccountConfig(domain.RunID(entry.Name()))
	}
	for _, entry := range databases {
		if strings.HasPrefix(entry.Name(), expiredPrefix) || !orphan(entry) {
			continue
		}
		run := domain.RunID(strings.TrimSuffix(entry.Name(), carriedScratchSuffix))
		if _, err := s.cfg.Store.GetRun(ctx, run); !errors.Is(err, store.ErrNotFound) {
			if err != nil {
				slog.Warn("scheduler: scratch sweep: look up the session of a state disk", "run", run, "error", err)
			}
			continue
		}
		if err := s.removeVMDatabases(run); err != nil {
			slog.Warn("scheduler: scratch sweep", "run", run, "error", err)
		}
	}
	for _, entry := range conversations {
		if !orphan(entry) {
			continue
		}
		run := domain.RunID(entry.Name())
		row, getErr := s.cfg.Store.GetRun(ctx, run)
		switch {
		case errors.Is(getErr, store.ErrNotFound), getErr == nil && row.Status.Terminal():
			s.dropKeptConversation(run)
		case getErr != nil:
			slog.Warn("scheduler: scratch sweep: look up the session of kept conversation files", "run", run, "error", getErr)
		}
	}
}

// readRoot lists dir, which may not exist yet.
func readRoot(dir string) ([]os.DirEntry, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return entries, err
}

func (s *Scheduler) accountConfigRoot() string {
	return filepath.Join(s.cfg.StateDir, accountConfigDirName)
}

// removeAccountConfig removes a run's account config directory and the
// volume a session on an added login mounted it through, when it marked
// one. A directory whose volume stays is kept, so the orphan sweep tries
// both again.
func (s *Scheduler) removeAccountConfig(run domain.RunID) {
	dir := filepath.Join(s.accountConfigRoot(), string(run))
	if remover, ok := s.cfg.Runtime.(subpathVolumeRemover); ok {
		if _, err := os.Lstat(filepath.Join(dir, accountConfigVolume)); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			err = remover.RemoveSubpathVolume(ctx, dir)
			cancel()
			if err != nil {
				slog.Warn("scheduler: remove account config volume", "run", run, "error", err)
				return
			}
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		slog.Warn("scheduler: remove account config directory", "run", run, "error", err)
	}
}

// sweepTerminalScratch removes a terminal's scratch only under its terminal
// lock, so an open cannot recreate the directory between the ownership check
// and the removal. A busy lock skips it until the next sweep.
func (s *Scheduler) sweepTerminalScratch(ctx context.Context, member domain.MemberID) {
	lock := s.terminalLock(member)
	if !lock.TryLock() {
		return
	}
	defer lock.Unlock()
	if s.lookupLiveTerminal(member) != nil {
		return
	}
	if _, err := s.cfg.Store.GetTerminal(ctx, member); err == nil {
		return
	}
	if _, err := os.Stat(s.terminalSidecarPath(member)); err == nil {
		return
	}
	s.removeScratch(terminalScratchName(member))
}
