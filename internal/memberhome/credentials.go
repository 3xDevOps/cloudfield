package memberhome

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/rootfs"
)

const (
	claudeCredentialPath = ".claude/.credentials.json"
	codexCredentialPath  = ".codex/auth.json"
	githubCredentialPath = ".config/gh/hosts.yml"
)

// ReadCredential returns one of the vendor credential files from a member's
// home. The file is opened through the home root, so paths planted by a run
// cannot escape the member home or make the server follow a symlink. A missing
// file returns nil, nil. The caller must provide a small explicit size limit.
func (m *Manager) ReadCredential(member domain.MemberID, name string, limit int64) ([]byte, error) {
	return m.readCredential(member, name, limit, true)
}

// ReadExistingCredential is ReadCredential that never creates the home: a
// member who has none has no file.
func (m *Manager) ReadExistingCredential(member domain.MemberID, name string, limit int64) ([]byte, error) {
	return m.readCredential(member, name, limit, false)
}

func checkCredential(name string, limit int64) error {
	if name != claudeCredentialPath && name != codexCredentialPath && name != githubCredentialPath {
		return fmt.Errorf("memberhome: unsupported credential file %q", name)
	}
	if limit <= 0 {
		return fmt.Errorf("memberhome: credential file limit must be positive")
	}
	if name != path.Clean(name) || strings.HasPrefix(name, "/") || strings.Contains(name, "\x00") {
		return fmt.Errorf("memberhome: unsafe credential file path")
	}
	return nil
}

// WriteCredential writes one of the vendor credential files of member's
// existing home in place, under the home's lock: write gets what the file
// holds, nil when it is absent, and returns what to write. It never makes
// the home.
func (m *Manager) WriteCredential(member domain.MemberID, name string, limit int64, write func(current []byte) ([]byte, error)) error {
	if err := checkCredential(name, limit); err != nil {
		return err
	}
	root, err := m.openExistingHome(member)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	defer m.lock(string(member))()
	if err = writeInPlace(root, name, limit, write); err != nil {
		return fmt.Errorf("memberhome: write credential %q for %q: %w", name, member, err)
	}
	return nil
}

// writeInPlace writes name beneath root into the file already there, so
// its inode, and every mount of it, stays; a container that mounted the
// file sees the new content. A file that is absent is created mode 0600,
// owned like root, with missing parents created like root's. Anything but
// a single-link regular file of at most limit bytes is refused.
func writeInPlace(root *os.Root, name string, limit int64, write func(current []byte) ([]byte, error)) error {
	if err := ensureDirPathOwned(root, root, path.Dir(name), true); err != nil {
		return err
	}
	f, err := rootfs.OpenWrite(root, name)
	if errors.Is(err, fs.ErrNotExist) {
		data, werr := write(nil)
		if werr != nil {
			return werr
		}
		return writeNew(root, name, data, 0o600)
	}
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if hasMultipleLinks(info) {
		return fmt.Errorf("%s has multiple links", name)
	}
	if info.Size() > limit {
		return fmt.Errorf("%s is %d bytes, over the %d byte limit", name, info.Size(), limit)
	}
	current, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return err
	}
	data, err := write(current)
	if err != nil {
		return err
	}
	if err = f.Truncate(0); err != nil {
		return err
	}
	if _, err = f.WriteAt(data, 0); err != nil {
		return err
	}
	return f.Sync()
}

func (m *Manager) readCredential(member domain.MemberID, name string, limit int64, create bool) ([]byte, error) {
	if err := checkCredential(name, limit); err != nil {
		return nil, err
	}
	open := m.openExistingHome
	if create {
		open = m.openHome
	}
	root, err := open(member)
	if !create && errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	data, err := readRegularFile(root, name, limit)
	if err != nil {
		return nil, fmt.Errorf("memberhome: read credential %q for %q: %w", name, member, err)
	}
	return data, nil
}
