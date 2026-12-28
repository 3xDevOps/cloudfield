package memberhome

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// DefaultSignIn is what a sign-in of an agent's default login left in a
// home of the sign-in's own, outside the member's.
type DefaultSignIn struct {
	Identity LoginIdentity
	// credentials is the agent's login file, and account what Claude
	// Code's configuration file holds under each account key.
	credentials []byte
	account     map[string]json.RawMessage
}

// ReadDefaultSignIn reads the login a sign-in of agent, claude or codex,
// left in the home at dir. accountKeys are the keys of Claude Code's
// configuration file that describe the account. Identity.Kind is empty
// when the sign-in saved no login. A file that is a symlink, has another
// hard link or is too large is an error.
func ReadDefaultSignIn(dir, agent string, accountKeys []string) (DefaultSignIn, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return DefaultSignIn{}, err
	}
	defer func() { _ = root.Close() }()
	var in DefaultSignIn
	if agent == "codex" {
		if in.Identity, err = codexIdentity(root); err != nil {
			return DefaultSignIn{}, err
		}
		if in.credentials, err = readLoginFile(root, codexCredentialPath); err != nil {
			return DefaultSignIn{}, err
		}
		return in, nil
	}
	if in.Identity, err = claudeIdentity(root, claudeCredentialPath, []string{claudeLegacyConfigPath, claudeConfigPath}, AnthropicProfileDir); err != nil {
		return DefaultSignIn{}, err
	}
	if in.credentials, err = readLoginFile(root, claudeCredentialPath); err != nil {
		return DefaultSignIn{}, err
	}
	config, _, _, err := accountState(root)
	if err != nil {
		return DefaultSignIn{}, err
	}
	in.account = map[string]json.RawMessage{}
	for _, key := range accountKeys {
		if value, ok := config[key]; ok {
			in.account[key] = value
		}
	}
	return in, nil
}

// accountState reads Claude Code's configuration file below root: the
// legacy file when it holds anything, else the current one. It returns the
// file's object, its path and its content, the last nil when the file is
// absent or empty.
func accountState(root *os.Root) (config map[string]json.RawMessage, rel string, data []byte, err error) {
	for _, rel = range []string{claudeLegacyConfigPath, claudeConfigPath} {
		if data, err = readStateUpTo(root, rel, maxIdentityConfigBytes); err != nil {
			return nil, rel, nil, fmt.Errorf("%s: %w", rel, err)
		}
		if len(data) == 0 {
			continue
		}
		if config = jsonObject(data); config == nil {
			return nil, rel, nil, notJSON(rel)
		}
		return config, rel, data, nil
	}
	return nil, claudeConfigPath, nil, nil
}

// SaveDefaultSignIn makes in member's default login of agent: its login
// file replaces the one in their home, which must still read previous, and
// for Claude Code the account keys of the configuration file become the
// sign-in's. A login file that changed meanwhile is ErrConfigConflict.
func (m *Manager) SaveDefaultSignIn(member domain.MemberID, agent string, previous []byte, in DefaultSignIn, accountKeys []string) error {
	defer m.lock(string(member))()
	home, err := m.openExistingHome(member)
	if err != nil {
		return err
	}
	defer func() { _ = home.Close() }()
	if agent == "codex" {
		return writeLogin(home, codexCredentialPath, previous, in.credentials)
	}
	if err = writeLogin(home, claudeCredentialPath, previous, in.credentials); err != nil {
		return err
	}
	// Claude Code rewrites its configuration file as it runs, so a write
	// that lost to one is made again on what the file then holds.
	var rel string
	for range 3 {
		var config map[string]json.RawMessage
		var was []byte
		if config, rel, was, err = accountState(home); err != nil {
			break
		}
		if config == nil {
			config = map[string]json.RawMessage{}
		}
		for _, key := range accountKeys {
			delete(config, key)
			if value, ok := in.account[key]; ok {
				config[key] = value
			}
		}
		var data []byte
		if data, err = json.Marshal(config); err != nil {
			break
		}
		if err = writeLogin(home, rel, was, data); !errors.Is(err, ErrConfigConflict) {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("memberhome: the login file of %q was replaced, but the account in ~/%s was not: %v", member, rel, err)
	}
	return nil
}

// writeLogin writes data to the file rel of home, which must still read
// previous, in place and as the home's owner. It stages nothing under
// another name beside rel: a terminal that hides rel could read that. A
// symlink at rel or on the way to it, and a file with another hard link,
// are refused.
func writeLogin(home *os.Root, rel string, previous, data []byte) error {
	fail := func(err error) error { return fmt.Errorf("memberhome: write ~/%s: %w", rel, err) }
	if err := ensureDir(home, path.Dir(rel)); err != nil {
		return fail(err)
	}
	parent, leaf, err := openLoginParent(home, rel)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = parent.Close() }()
	before, err := parent.Lstat(leaf)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fail(err)
	}
	if before != nil && (!before.Mode().IsRegular() || hasMultipleLinks(before)) {
		return fail(errors.New("it is not a regular file with one name"))
	}
	flags := os.O_RDWR
	if before == nil {
		flags |= os.O_CREATE | os.O_EXCL
	}
	f, err := parent.OpenFile(leaf, flags, 0o600)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return fail(err)
	}
	if before != nil && !os.SameFile(before, info) {
		return ErrConfigConflict
	}
	current, err := io.ReadAll(io.LimitReader(f, maxIdentityConfigBytes+1))
	if err != nil {
		return fail(err)
	}
	if !bytes.Equal(current, previous) {
		return ErrConfigConflict
	}
	if err = chownFileLikeHome(home, f); err != nil {
		return fail(err)
	}
	if err = f.Truncate(0); err != nil {
		return fail(err)
	}
	if _, err = f.WriteAt(data, 0); err != nil {
		return fail(err)
	}
	if err = f.Sync(); err != nil {
		return fail(err)
	}
	return nil
}
