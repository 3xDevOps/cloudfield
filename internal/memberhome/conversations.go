package memberhome

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/rootfs"
)

// CarryConversations copies what is under each of dirs, home-relative
// directories, from one member's home into another's, and never replaces a
// file that is there. Symlinks are not copied or followed, and a directory
// reached through one is skipped. undo removes what it copied.
func (m *Manager) CarryConversations(from, to domain.MemberID, dirs []string) (undo func() error, err error) {
	if from == to {
		return nil, fmt.Errorf("memberhome: carry the conversations of member %s into its own home", from)
	}
	src, err := m.openExistingHome(from)
	if errors.Is(err, fs.ErrNotExist) {
		return func() error { return nil }, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = src.Close() }()
	dst, err := m.openHome(to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dst.Close() }()
	defer m.lock(string(min(from, to)))()
	defer m.lock(string(max(from, to)))()
	var created []string
	for _, dir := range dirs {
		if err = carryDir(src, dst, dir, &created); err != nil {
			err = fmt.Errorf("memberhome: carry %s from member %s into member %s: %w", dir, from, to, err)
			return nil, errors.Join(err, removeCarried(dst, created))
		}
	}
	return func() error {
		home, err := m.openExistingHome(to)
		if err != nil {
			return err
		}
		defer func() { _ = home.Close() }()
		defer m.lock(string(to))()
		return removeCarried(home, created)
	}, nil
}

func carryDir(src, dst *os.Root, dir string, created *[]string) error {
	if _, err := relPath(dir, false); err != nil {
		return err
	}
	from, err := rootfs.OpenRoot(src, dir)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, rootfs.ErrWrongType) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = from.Close() }()
	parents := strings.Split(dir, "/")
	for i := 1; i < len(parents); i++ {
		if err := mkdirCarried(dst, path.Join(parents[:i]...), 0o700, created); err != nil {
			return err
		}
	}
	return fs.WalkDir(from.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := path.Join(dir, name)
		switch {
		case entry.IsDir():
			info, err := entry.Info()
			if err != nil {
				return err
			}
			return mkdirCarried(dst, rel, info.Mode().Perm(), created)
		case entry.Type().IsRegular():
			return copyCarried(from, name, dst, rel, created)
		}
		return nil
	})
}

func mkdirCarried(home *os.Root, rel string, perm fs.FileMode, created *[]string) error {
	err := home.Mkdir(rel, perm)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	*created = append(*created, rel)
	if err = home.Chmod(rel, perm); err != nil {
		return err
	}
	return chownLikeHomeAt(home, home, rel)
}

func copyCarried(from *os.Root, name string, home *os.Root, rel string, created *[]string) error {
	in, err := rootfs.Open(from, name)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := home.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	*created = append(*created, rel)
	_, err = io.Copy(out, in)
	if err == nil {
		err = chownFileLikeHome(home, out)
	}
	if err == nil {
		err = out.Chmod(info.Mode().Perm())
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = home.Chtimes(rel, info.ModTime(), info.ModTime())
	}
	return err
}

// removeCarried leaves a directory it made that something else has since
// written into.
func removeCarried(home *os.Root, created []string) error {
	var errs []error
	for _, rel := range slices.Backward(created) {
		if err := home.Remove(rel); err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTEMPTY) {
			errs = append(errs, fmt.Errorf("memberhome: remove carried %s: %w", rel, err))
		}
	}
	return errors.Join(errs...)
}

// RemoveConversation removes from member's home what the agent's
// ConversationFiles match once SessionPlaceholder in them is id, leaving
// anything made before since. Nothing matching is not an error, and nothing
// reached through a symlink is removed. The id names what is deleted, so it
// must be one an agent that could write this home reported; one the agent's
// ConversationID does not match removes nothing.
func (m *Manager) RemoveConversation(member domain.MemberID, agent harness.Profile, id string, since time.Time) error {
	if !domain.ValidAgentSessionID(id) {
		return fmt.Errorf("memberhome: %q is not a conversation id", id)
	}
	if agent.ConversationID == nil || !agent.ConversationID.MatchString(id) {
		return nil
	}
	home, err := m.openExistingHome(member)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = home.Close() }()
	defer m.lock(string(member))()
	return removeConversation(home, member, agent, id, since)
}

func (l *Logins) RemoveConversation(account domain.Account, agent harness.Profile, id string, since time.Time) error {
	if !domain.ValidAgentSessionID(id) || agent.ConversationID == nil || !agent.ConversationID.MatchString(id) {
		return nil
	}
	dir, err := l.openLogin(account.Member, agent.Name, account.Login)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return removeConversation(dir, account.Member, agent, id, since)
}

// RemoveConversationIn is RemoveConversation for a home the caller opened,
// such as the member's Assistant home.
func RemoveConversationIn(home *os.Root, member domain.MemberID, agent harness.Profile, id string, since time.Time) error {
	if !domain.ValidAgentSessionID(id) || agent.ConversationID == nil || !agent.ConversationID.MatchString(id) {
		return nil
	}
	return removeConversation(home, member, agent, id, since)
}

func removeConversation(home *os.Root, member domain.MemberID, agent harness.Profile, id string, since time.Time) error {
	for _, pattern := range agent.ConversationFiles {
		matches, err := fs.Glob(home.FS(), strings.ReplaceAll(pattern, harness.SessionPlaceholder, id))
		if err != nil {
			return fmt.Errorf("memberhome: conversation pattern %q: %w", pattern, err)
		}
		for _, match := range matches {
			if err := removeUnlinked(home, match, since); err != nil {
				return fmt.Errorf("memberhome: remove %s of conversation %s from member %s: %w", match, id, member, err)
			}
		}
	}
	return nil
}

func removeUnlinked(home *os.Root, rel string, since time.Time) error {
	parent, err := rootfs.OpenRoot(home, path.Dir(rel))
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, rootfs.ErrWrongType) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()
	old, err := bornBefore(parent, path.Base(rel), since)
	if err != nil || old {
		return err
	}
	return parent.RemoveAll(path.Base(rel))
}
