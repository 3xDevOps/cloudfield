package memberhome

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

const (
	// loginRenewedSep joins a login's id and the id of a sign-in that signed
	// it in again by Renew, naming the directory that sign-in left beside the
	// login's; '.' is never in a login id.
	loginRenewedSep = ".gen-"
	// loginCurrentSuffix names the file beside a login, written by Renew,
	// that holds the id of the sign-in whose directory is the login's now.
	loginCurrentSuffix = ".current"
)

var errMoveRenewed = errors.New("it was signed in again on a server that runs sessions as VMs, and a member merge does not move such a login yet (#1945); it stays whole with its old owner")

// current is the directory, below root, that login base (its rel) reads
// from now: base itself until Renew names another.
func current(root *os.Root, base string) (string, error) {
	data, err := readRegularFile(root, base+loginCurrentSuffix, 64)
	if err != nil {
		return "", fmt.Errorf("memberhome: read %s: %w", base+loginCurrentSuffix, err)
	}
	if data == nil {
		return base, nil
	}
	sign := strings.TrimSpace(string(data))
	if err := validLoginPart("sign-in id", sign); err != nil {
		return "", err
	}
	return base + loginRenewedSep + sign, nil
}

// currentRel is login id's rel as current names it; base when the logins
// root does not exist yet.
func (l *Logins) currentRel(member domain.MemberID, agent string, id domain.LoginID) (string, error) {
	base, err := l.rel(member, agent, id)
	if err != nil {
		return "", err
	}
	root, err := openManagedRoot(l.root, false)
	if errors.Is(err, fs.ErrNotExist) {
		return base, nil
	}
	if err != nil {
		return "", fmt.Errorf("memberhome: open logins root: %w", err)
	}
	defer func() { _ = root.Close() }()
	return current(root, base)
}

// Renew makes the settled sign-in in login from login to's directory from
// now on, for a runtime that reads a login by path: from's directory moves,
// whole, beside to's, and to's current file names it. Every earlier
// directory of to stays as it is, for the sessions that mounted it, until
// RemoveSuperseded.
func (l *Logins) Renew(member domain.MemberID, agent string, from, to domain.LoginID) error {
	src, err := l.rel(member, agent, from)
	if err != nil {
		return err
	}
	base, err := l.rel(member, agent, to)
	if err != nil {
		return err
	}
	root, err := openManagedRoot(l.root, false)
	if err != nil {
		return fmt.Errorf("memberhome: open logins root: %w", err)
	}
	defer func() { _ = root.Close() }()
	if err := root.Rename(src, base+loginRenewedSep+string(from)); err != nil {
		return fmt.Errorf("memberhome: renew login %s: %w", to, err)
	}
	pending := base + loginCurrentSuffix + ".new"
	if err := root.RemoveAll(pending); err != nil {
		return fmt.Errorf("memberhome: renew login %s: %w", to, err)
	}
	if err := writeNew(root, pending, []byte(from), 0o600); err != nil {
		return fmt.Errorf("memberhome: renew login %s: %w", to, err)
	}
	if err := root.Rename(pending, base+loginCurrentSuffix); err != nil {
		return fmt.Errorf("memberhome: renew login %s: %w", to, err)
	}
	return nil
}

// Renewed reports whether Renew named a directory for login id, which a
// session VM may serve whatever runtime the server runs now.
func (l *Logins) Renewed(member domain.MemberID, agent string, id domain.LoginID) (bool, error) {
	base, err := l.rel(member, agent, id)
	if err != nil {
		return false, err
	}
	now, err := l.currentRel(member, agent, id)
	return now != base, err
}

// superseded lists the rels of login base's directories that are not
// current: base itself once Renew named another, and every renewed one but
// the current.
func superseded(root *os.Root, base string) ([]string, error) {
	now, err := current(root, base)
	if err != nil {
		return nil, err
	}
	names, err := dirNames(root, path.Dir(base))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, name := range names {
		rel := path.Join(path.Dir(base), name)
		if rel != now && (rel == base || strings.HasPrefix(name, path.Base(base)+loginRenewedSep)) {
			out = append(out, rel)
		}
	}
	return out, nil
}

// Superseded reports whether login id keeps a directory Renew replaced.
func (l *Logins) Superseded(member domain.MemberID, agent string, id domain.LoginID) (bool, error) {
	base, err := l.rel(member, agent, id)
	if err != nil {
		return false, err
	}
	root, err := openManagedRoot(l.root, false)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("memberhome: open logins root: %w", err)
	}
	defer func() { _ = root.Close() }()
	old, err := superseded(root, base)
	return len(old) > 0, err
}

// RemoveSuperseded deletes the directories of login id that Renew
// replaced, once no session may mount them.
func (l *Logins) RemoveSuperseded(member domain.MemberID, agent string, id domain.LoginID) error {
	base, err := l.rel(member, agent, id)
	if err != nil {
		return err
	}
	root, err := openManagedRoot(l.root, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("memberhome: open logins root: %w", err)
	}
	defer func() { _ = root.Close() }()
	old, err := superseded(root, base)
	if err != nil {
		return err
	}
	for _, rel := range old {
		if err := root.RemoveAll(rel); err != nil {
			return fmt.Errorf("memberhome: remove %s: %w", rel, err)
		}
	}
	return nil
}

// renewed lists the rels beside login base that belong to it by Renew: its
// renewed directories, then its current file, a pending one included. List
// finds the login by that file, so Remove handles it last, and one it
// stops part way through is listed for a retry.
func renewed(root *os.Root, base string) (dirs, pointers []string, err error) {
	entries, err := fs.ReadDir(root.FS(), path.Dir(base))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("memberhome: list %s: %w", path.Dir(base), err)
	}
	for _, e := range entries {
		name := e.Name()
		rel := path.Join(path.Dir(base), name)
		switch {
		case strings.HasPrefix(name, path.Base(base)+loginRenewedSep):
			dirs = append(dirs, rel)
		case strings.HasPrefix(name, path.Base(base)+loginCurrentSuffix):
			pointers = append(pointers, rel)
		}
	}
	return dirs, pointers, nil
}
