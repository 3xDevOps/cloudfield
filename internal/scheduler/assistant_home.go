package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/google/uuid"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/signinfile"
)

// assistantSignIns are the sign-in files of the assistant's agents, the only
// entries of its home a New conversation keeps.
var assistantSignIns = map[string]string{".claude": ".credentials.json", ".codex": "auth.json"}

// assistantSessions are the entries of each agent's directory that resuming
// its session reads, which a start keeps besides the sign-in.
var assistantSessions = map[string]func(name string, dir bool) bool{
	".claude": func(name string, dir bool) bool { return name == "projects" && dir },
	// Codex resumes from the rollout files alone. Its sqlite files hold
	// memories, dynamic tools and config imports.
	".codex": func(name string, dir bool) bool { return dir && (name == "sessions" || name == "archived_sessions") },
}

// maxSignInBytes caps a sign-in file the server reads; a real one is a few
// KiB.
const maxSignInBytes = 64 << 10

// readSignInFile reads the regular file rel in root, up to maxSignInBytes.
func readSignInFile(root *os.Root, rel string) ([]byte, error) {
	info, err := root.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", rel)
	}
	if info.Size() > maxSignInBytes {
		return nil, fmt.Errorf("%s is larger than %d KiB", rel, maxSignInBytes>>10)
	}
	return root.ReadFile(rel)
}

// sweepAssistantHome deletes everything in the assistant home but each
// agent's sign-in file and, with sessions, what assistantSessions keeps. Only
// a regular file counts as a sign-in. The assistant container must not be
// running an agent.
func (s *Scheduler) sweepAssistantHome(ctx context.Context, home string, sessions bool) error {
	if err := os.MkdirAll(home, 0o755); err != nil {
		return fmt.Errorf("scheduler: create the assistant home: %w", err)
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		return fmt.Errorf("scheduler: read the assistant home: %w", err)
	}
	for _, e := range entries {
		signIn, ok := assistantSignIns[e.Name()]
		if !ok || !e.IsDir() {
			if err := s.removeAssistantEntry(ctx, home, e); err != nil {
				return err
			}
			continue
		}
		dir := filepath.Join(home, e.Name())
		inner, err := os.ReadDir(dir)
		if err != nil {
			return fmt.Errorf("scheduler: read the assistant's %s: %w", e.Name(), err)
		}
		for _, f := range inner {
			if f.Name() == signIn && f.Type().IsRegular() || sessions && assistantSessions[e.Name()](f.Name(), f.IsDir()) && (f.IsDir() || f.Type().IsRegular()) {
				continue
			}
			// A ready assistant VM has its database disk mounted here, and
			// the guest drops that mount when the directory goes.
			if f.IsDir() && slices.ContainsFunc(assistantVMState, func(v harness.VMState) bool { return v.Dir == e.Name()+"/"+f.Name() }) {
				if err := s.emptyAssistantDir(ctx, filepath.Join(dir, f.Name())); err != nil {
					return err
				}
				continue
			}
			if err := s.removeAssistantEntry(ctx, dir, f); err != nil {
				return err
			}
		}
	}
	return nil
}

// prepareAssistantHome sweeps the assistant home for a start, rewrites each
// sign-in file to signinfile.Fields and writes Claude Code's onboarding
// state. It reports what it removed from the sign-in files.
func (s *Scheduler) prepareAssistantHome(ctx context.Context, member domain.MemberID) ([]string, error) {
	home := AssistantHomeDir(s.cfg.AssistantDir, member)
	if err := s.sweepAssistantHome(ctx, home, true); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return nil, fmt.Errorf("scheduler: open the assistant home: %w", err)
	}
	defer func() { _ = root.Close() }()
	var removed []string
	for _, rel := range slices.Sorted(maps.Keys(signinfile.Fields)) {
		dropped, err := sanitizeAssistantLogin(root, rel, signinfile.Fields[rel])
		if err != nil {
			return nil, err
		}
		for _, key := range dropped {
			removed = append(removed, rel+": "+key)
		}
	}
	claude, _ := harness.Lookup("claude")
	for rel, keys := range claude.BorrowedState {
		data, err := json.Marshal(keys)
		if err != nil {
			return nil, fmt.Errorf("scheduler: encode %s: %w", rel, err)
		}
		if err := root.WriteFile(rel, data, 0o600); err != nil {
			return nil, fmt.Errorf("scheduler: write the assistant's %s: %w", rel, err)
		}
	}
	return removed, nil
}

// AssistantTitler titles a session of a member's Assistant.
type AssistantTitler interface {
	RecordAssistantTitle(member domain.MemberID, agent, sessionID string) error
}

// StartAssistantSession opens a session of the member's Assistant as
// acphost.Start does and titles it with titler before anything prompts it.
// A title titler refuses closes the session.
func StartAssistantSession(ctx context.Context, titler AssistantTitler, member domain.MemberID, agent string, r io.Reader, w io.WriteCloser, cfg acphost.Config) (*acphost.Session, error) {
	cfg.ID = string(member)
	sess, err := acphost.Start(ctx, r, w, cfg)
	if err != nil {
		return nil, err
	}
	if err = titler.RecordAssistantTitle(member, agent, sess.SessionID()); err != nil {
		_ = sess.Close()
		return nil, err
	}
	return sess, nil
}

// claudeAssistantProjects is the directory of the home where Claude Code
// keeps the transcript of each session run in AssistantCwd: the cwd with
// each "/" made "-".
var claudeAssistantProjects = path.Join(".claude", "projects", strings.ReplaceAll(AssistantCwd, "/", "-"))

// claudeTitleMark is in each transcript line that titles a session.
var claudeTitleMark = []byte(`"type":"custom-title"`)

// RecordAssistantTitle, with the sandbox on, titles the member's Claude Code
// session sessionID AssistantSessionTitle in its transcript, unless a line
// in the part of it claude-agent-sdk reads for the title has one already. claude-agent-acp adopts that title when a turn
// ends and asks no model for one. Claude Code creates a new session's
// transcript at its first prompt, appending to the file this one starts,
// so it is called after session/new and before the first prompt.
func (s *Scheduler) RecordAssistantTitle(member domain.MemberID, agent, sessionID string) error {
	if !s.cfg.AssistantSandbox || agent != "claude" || fakeAssistant(agent) {
		return nil
	}
	if id, err := uuid.Parse(sessionID); err != nil || id.String() != sessionID {
		return fmt.Errorf("scheduler: Claude Code session %q is not a UUID", sessionID)
	}
	lock := s.assistantLock(member)
	lock.Lock()
	defer lock.Unlock()
	root, err := os.OpenRoot(AssistantHomeDir(s.cfg.AssistantDir, member))
	if err != nil {
		return fmt.Errorf("scheduler: open the assistant home: %w", err)
	}
	defer func() { _ = root.Close() }()
	if err = root.MkdirAll(claudeAssistantProjects, 0o700); err != nil {
		return fmt.Errorf("scheduler: create the assistant's Claude Code projects: %w", err)
	}
	rel := path.Join(claudeAssistantProjects, sessionID+".jsonl")
	notFile := fmt.Errorf("scheduler: the Claude Code transcript %s is not a regular file", rel)
	// os.Root follows a symlink in the last element even with O_NOFOLLOW, so
	// the entry is checked first and the open must find the same file, or
	// create it where nothing was.
	flag := os.O_RDWR | os.O_APPEND | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	found, err := root.Lstat(rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		flag |= os.O_CREATE | os.O_EXCL
	case err != nil:
		return fmt.Errorf("scheduler: inspect the Claude Code transcript: %w", err)
	case !found.Mode().IsRegular():
		return notFile
	}
	f, err := root.OpenFile(rel, flag, 0o600)
	if err != nil {
		return fmt.Errorf("scheduler: open the Claude Code transcript: %w", err)
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil {
		return fmt.Errorf("scheduler: inspect the Claude Code transcript: %w", err)
	}
	if !opened.Mode().IsRegular() || found != nil && !os.SameFile(found, opened) {
		return notFile
	}
	titled, last, err := transcriptTitled(f, opened.Size())
	if err != nil {
		return fmt.Errorf("scheduler: read the Claude Code transcript: %w", err)
	}
	if !titled {
		var line []byte
		line, err = json.Marshal(struct {
			Type        string `json:"type"`
			CustomTitle string `json:"customTitle"`
			SessionID   string `json:"sessionId"`
		}{"custom-title", AssistantSessionTitle, sessionID})
		if err != nil {
			return fmt.Errorf("scheduler: encode the session title: %w", err)
		}
		if last != 0 && last != '\n' {
			line = append([]byte{'\n'}, line...)
		}
		if _, err = f.Write(append(line, '\n')); err != nil {
			return fmt.Errorf("scheduler: title the Claude Code session: %w", err)
		}
	}
	dirs := strings.Split(claudeAssistantProjects, "/")
	owned := []string{rel}
	for i := range dirs {
		owned = append(owned, path.Join(dirs[:i+1]...))
	}
	if err = giveRootOwner(root, owned...); err != nil {
		return fmt.Errorf("scheduler: hand the Claude Code transcript to the assistant's user: %w", err)
	}
	return nil
}

// claudeTitleWindow is how much of a transcript's start and of its end
// claude-agent-sdk reads for the session's title.
const claudeTitleWindow = 64 << 10

// transcriptTitled reports whether the first or the last claudeTitleWindow
// bytes of f, size bytes long, hold claudeTitleMark, and f's last byte.
func transcriptTitled(f *os.File, size int64) (bool, byte, error) {
	if size == 0 {
		return false, 0, nil
	}
	head := make([]byte, min(size, claudeTitleWindow))
	if _, err := f.ReadAt(head, 0); err != nil {
		return false, 0, err
	}
	tail := make([]byte, len(head))
	if _, err := f.ReadAt(tail, size-int64(len(tail))); err != nil {
		return false, 0, err
	}
	return bytes.Contains(head, claudeTitleMark) || bytes.Contains(tail, claudeTitleMark), tail[len(tail)-1], nil
}

func (s *Scheduler) emptyAssistantDir(ctx context.Context, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("scheduler: read the assistant's %s: %w", filepath.Base(dir), err)
	}
	for _, e := range entries {
		if err := s.removeAssistantEntry(ctx, dir, e); err != nil {
			return err
		}
	}
	return nil
}

// removeAssistantEntry deletes e in dir. Only a real directory reaches
// s.cfg.RemoveAll, which may empty it as root.
func (s *Scheduler) removeAssistantEntry(ctx context.Context, dir string, e fs.DirEntry) error {
	p := filepath.Join(dir, e.Name())
	var err error
	if e.IsDir() {
		err = s.cfg.RemoveAll(ctx, p)
	} else {
		err = os.Remove(p)
	}
	if err != nil {
		return fmt.Errorf("scheduler: delete the assistant's %s: %w", e.Name(), err)
	}
	return nil
}

// sanitizeAssistantLogin rewrites the sign-in file rel to the keys allow
// permits and returns what it dropped. A file that is not a JSON object is
// deleted.
func sanitizeAssistantLogin(root *os.Root, rel string, allow map[string][]string) ([]string, error) {
	info, err := root.Lstat(rel)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("scheduler: inspect the assistant's %s: %w", rel, err)
	}
	if info.Size() > maxSignInBytes {
		if err = root.Remove(rel); err != nil {
			return nil, fmt.Errorf("scheduler: delete the assistant's %s: %w", rel, err)
		}
		return []string{fmt.Sprintf("the whole file, larger than %d KiB", maxSignInBytes>>10)}, nil
	}
	data, err := root.ReadFile(rel)
	if err != nil {
		return nil, fmt.Errorf("scheduler: read the assistant's %s: %w", rel, err)
	}
	fields, dropped, err := signinfile.Keep(data, allow)
	if errors.Is(err, signinfile.ErrNotObject) {
		if err = root.Remove(rel); err != nil {
			return nil, fmt.Errorf("scheduler: delete the assistant's %s: %w", rel, err)
		}
		return []string{"the whole file, which is not a JSON object"}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("scheduler: encode the assistant's %s: %w", rel, err)
	}
	if len(dropped) == 0 {
		return nil, nil
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return nil, fmt.Errorf("scheduler: encode the assistant's %s: %w", rel, err)
	}
	if err := root.WriteFile(rel, out, 0o600); err != nil {
		return nil, fmt.Errorf("scheduler: rewrite the assistant's %s: %w", rel, err)
	}
	return dropped, nil
}

// AssistantLoginFound reports whether agent is signed in for the assistant:
// a non-empty sign-in file in the assistant home from a sign-in the member
// made. Whose account it holds is checked at the next start. A sign-in in
// the member's own home does not count; their runs can write it.
func (s *Scheduler) AssistantLoginFound(member domain.MemberID, agent string) (bool, error) {
	if fakeAssistant(agent) {
		return true, nil
	}
	profile, ok := harness.Lookup(agent)
	if !ok {
		return false, fmt.Errorf("agent %q cannot run the assistant", agent)
	}
	rels, err := profile.LoginPaths()
	if err != nil {
		return false, fmt.Errorf("scheduler: %w", err)
	}
	root, err := os.OpenRoot(AssistantHomeDir(s.cfg.AssistantDir, member))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("scheduler: open the assistant home: %w", err)
	}
	defer func() { _ = root.Close() }()
	for _, rel := range rels {
		info, err := root.Lstat(rel)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("scheduler: inspect the assistant's %s: %w", rel, err)
		}
		if info.Mode().IsRegular() && info.Size() > 0 {
			return s.assistantSignedIn(member, agent)
		}
	}
	return false, nil
}
