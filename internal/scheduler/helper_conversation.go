package scheduler

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
)

// keptConversationsDirName holds, in the scheduler's state directory, a
// directory per subsession that a handoff moved out of its session's VM:
// the files of its conversation, read from its layer there, until its own
// sandbox has them (engineering/vm-guest.md#helpers). The directory's name
// is the run's id; nothing a guest sent names it.
const (
	keptConversationsDirName = "kept-conversations"
	keptRecordFile           = "kept.json"
	keptFilesDir             = "files"
	// maxKeptFiles is the guest's bound on what one read looks at.
	maxKeptFiles = 4096
	// conversationCopyLimit is the most the read of a conversation's files
	// takes, and the write of them: a guest that stops answering holds
	// neither a release nor a start longer.
	conversationCopyLimit = time.Minute

	conversationNotKeptNote     = "This subsession's conversation was not kept for its next sandbox, which starts a new one: %s"
	conversationNotReturnedNote = "This session's conversation was not brought into its new sandbox, which starts a new one: %s"
)

// keptConversation says whose files a kept directory holds. They go only
// into a sandbox on the same home, account and login, for the same
// conversation.
type keptConversation struct {
	Session       string          `json:"session"`
	HomeMember    domain.MemberID `json:"home_member"`
	AccountMember domain.MemberID `json:"account_member"`
	AccountLogin  domain.LoginID  `json:"account_login,omitempty"`
}

func keptFor(run *domain.Run, session string) keptConversation {
	return keptConversation{Session: session, HomeMember: run.HomeMember(), AccountMember: run.AccountMember(), AccountLogin: run.AccountLogin}
}

func (s *Scheduler) keptConversationsRoot() string {
	return filepath.Join(s.cfg.StateDir, keptConversationsDirName)
}

func (s *Scheduler) keptConversationDir(run domain.RunID) string {
	return filepath.Join(s.keptConversationsRoot(), string(run))
}

func (s *Scheduler) dropKeptConversation(run domain.RunID) {
	if err := os.RemoveAll(s.keptConversationDir(run)); err != nil {
		slog.Warn("scheduler: remove the kept conversation files", "run", run, "error", err)
	}
}

// conversationKept reports whether the files of run's conversation session
// are kept for its next sandbox.
func (s *Scheduler) conversationKept(run *domain.Run, session string) bool {
	kept, err := s.readKept(run.ID)
	return err == nil && kept == keptFor(run, session)
}

func (s *Scheduler) readKept(run domain.RunID) (keptConversation, error) {
	var kept keptConversation
	data, err := os.ReadFile(filepath.Join(s.keptConversationDir(run), keptRecordFile))
	if err == nil {
		err = json.Unmarshal(data, &kept)
	}
	return kept, err
}

// conversationPatterns are the home-relative patterns of the files of the
// conversation session of profile's agent, none for an agent whose
// conversation is no files or an id the agent could not have given.
func conversationPatterns(profile harness.Profile, session string) []string {
	if !domain.ValidAgentSessionID(session) || profile.ConversationID == nil || !profile.ConversationID.MatchString(session) {
		return nil
	}
	patterns := make([]string, 0, len(profile.ConversationFiles))
	for _, pattern := range profile.ConversationFiles {
		patterns = append(patterns, strings.ReplaceAll(pattern, harness.SessionPlaceholder, session))
	}
	return patterns
}

// keepConversation reads the files of entry's conversation from its helper
// ref, which is quiesced, and keeps them for its next sandbox, in place of
// what an earlier try kept. A read that fails keeps nothing and says so on
// the run: the release goes on, and the next sandbox starts a new
// conversation.
func (s *Scheduler) keepConversation(ctx context.Context, entry *supervised, g HelperGuest, ref guest.HelperRef) {
	s.dropKeptConversation(entry.runID)
	run, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		if profile, _ := harness.Lookup(entry.harness); len(profile.ConversationFiles) == 0 {
			return
		}
	} else {
		s.mu.Lock()
		session := cmp.Or(run.HarnessSessionID, entry.agentSessionID)
		s.mu.Unlock()
		profile, _ := harness.Lookup(run.Harness)
		patterns := conversationPatterns(profile, session)
		if len(patterns) == 0 {
			return
		}
		// The note below is published after this limit may have passed.
		read, cancel := context.WithTimeout(ctx, s.cfg.conversationCopy)
		defer cancel()
		err = s.readConversation(read, g, ref, run, session, patterns)
	}
	if err != nil {
		s.dropKeptConversation(entry.runID)
		slog.Warn("scheduler: keep the conversation of a subsession moved out of its session's VM", "run", entry.runID, "error", err)
		s.publishAgentNote(ctx, entry.workspaceID, entry.runID, "", fmt.Sprintf(conversationNotKeptNote, captureErrorText(err)))
	}
}

// readConversation writes what the guest sends beneath run's kept
// directory. The guest's paths and sizes are not trusted: a path is a
// clean relative one, every file is made anew with mode 0600 beneath the
// directory, following no link, and the bytes are counted here.
func (s *Scheduler) readConversation(ctx context.Context, g HelperGuest, ref guest.HelperRef, run *domain.Run, session string, patterns []string) error {
	dir := s.keptConversationDir(run.ID)
	if err := os.MkdirAll(filepath.Join(dir, keptFilesDir), 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(filepath.Join(dir, keptFilesDir))
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	var file *os.File
	files, total := 0, 0
	err = g.ReadHelperConversation(ctx, ref, patterns, func(rel string, data []byte) error {
		if rel != "" {
			if file != nil {
				closeErr := file.Close()
				if file = nil; closeErr != nil {
					return closeErr
				}
			}
			if files++; files > maxKeptFiles {
				return fmt.Errorf("the guest sent more than %d files", maxKeptFiles)
			}
			if !utf8.ValidString(rel) || !filepath.IsLocal(rel) || path.Clean(rel) != rel {
				return fmt.Errorf("the guest named %q, which is no clean path beneath the home", rel)
			}
			if mkErr := root.MkdirAll(path.Dir(rel), 0o700); mkErr != nil {
				return mkErr
			}
			made, openErr := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if openErr != nil {
				return openErr
			}
			file = made
		}
		if file == nil {
			return errors.New("the guest sent data before a file's path")
		}
		if total += len(data); total > guest.MaxConversationBytes {
			return fmt.Errorf("the conversation's files are larger than %d bytes", guest.MaxConversationBytes)
		}
		_, writeErr := file.Write(data)
		return writeErr
	})
	if file != nil {
		err = errors.Join(err, file.Close())
	}
	if err == nil && files == 0 {
		err = errors.New("the subsession's home holds no file of the conversation")
	}
	if err != nil {
		return err
	}
	record, err := json.Marshal(keptFor(run, session))
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, keptRecordFile), record, 0o600)
}

// returnConversation writes the files kept of run's conversation into the
// home of its sandbox, which is up and runs no agent yet, and reports
// whether the home has them all from this call. Kept files that are not
// for this home, account, login and conversation, or that could not be
// written whole, are removed and the run says why. A write that the end of
// the start itself cut short leaves them for the next start.
func (s *Scheduler) returnConversation(ctx context.Context, entry *supervised, run *domain.Run, home string) bool {
	dir := s.keptConversationDir(run.ID)
	if _, err := os.Stat(dir); err != nil {
		return false
	}
	kept, err := s.readKept(run.ID)
	s.mu.Lock()
	session, helper := cmp.Or(run.HarnessSessionID, entry.agentSessionID), entry.helper != nil
	s.mu.Unlock()
	switch {
	case err != nil:
	case !s.cfg.PlaceHelpers || s.cfg.Helpers == nil:
		err = errors.New("this server places no subsession beside a session")
	case helper || home == "":
		err = errors.New("the sandbox is not the session's own")
	case kept != keptFor(run, session):
		err = errors.New("the session's home, account, login or conversation changed since its files were kept")
	default:
		if err = s.writeConversation(ctx, run.ID, filepath.Join(dir, keptFilesDir), home); err != nil && ctx.Err() != nil {
			return false
		}
	}
	if err != nil {
		s.dropKeptConversation(run.ID)
		slog.Warn("scheduler: bring a kept conversation into the session's sandbox", "run", run.ID, "error", err)
		s.publishAgentNote(ctx, run.WorkspaceID, run.ID, "", fmt.Sprintf(conversationNotReturnedNote, captureErrorText(err)))
	}
	return err == nil
}

func (s *Scheduler) writeConversation(ctx context.Context, run domain.RunID, from, home string) error {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.conversationCopy)
	defer cancel()
	g, err := s.cfg.Helpers.HelperGuest(ctx, run)
	if err != nil {
		return err
	}
	written, there, err := g.WriteHomeFiles(ctx, home, func(send func(rel string, data []byte) error) error {
		return filepath.WalkDir(from, func(at string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			rel, err := filepath.Rel(from, at)
			if err != nil {
				return err
			}
			file, err := os.Open(at)
			if err != nil {
				return err
			}
			defer func() { _ = file.Close() }()
			buf := make([]byte, guest.ObjectsChunk)
			for name := filepath.ToSlash(rel); ; name = "" {
				n, readErr := io.ReadFull(file, buf)
				if err = send(name, buf[:n]); err != nil {
					return err
				}
				if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
					return nil
				}
				if readErr != nil {
					return readErr
				}
			}
		})
	})
	switch {
	case err != nil:
		return err
	case len(there) > 0:
		return fmt.Errorf("the home already holds %s", there[0])
	case len(written) == 0:
		return errors.New("no file was kept")
	}
	return nil
}
