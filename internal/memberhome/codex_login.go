package memberhome

import (
	"crypto/rand"
	"errors"
	"io/fs"
	"path"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// The .env.* rule protects both Codex's own scratch files and the file
// staged for rename, even if the process stops before cleanup.
const codexStagePrefix = ".env.cloudfield-codex-"

// StageCodexLogin gives Codex a private CODEX_HOME so an interrupted or
// unsuccessful login cannot overwrite the current one. Keep the member's
// configuration, including restrictions on which login method Codex accepts.
func (m *Manager) StageCodexLogin(member domain.MemberID, run func(rel string) error) (data []byte, err error) {
	home, err := m.openHome(member)
	if err != nil {
		return nil, err
	}
	defer func() { _ = home.Close() }()
	dir := codexStagePrefix + rand.Text()
	if err = home.Mkdir(dir, 0o700); err != nil {
		return nil, err
	}
	defer func() {
		if home.RemoveAll(dir) != nil {
			err = errors.Join(err, errors.New("could not remove the temporary Codex login directory"))
		}
	}()
	if err = chownLikeHome(home, dir); err != nil {
		return nil, err
	}
	if _, err = home.Lstat(".codex/config.toml"); err == nil {
		if err = home.Symlink("../.codex/config.toml", path.Join(dir, "config.toml")); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err = run(dir); err != nil {
		return nil, err
	}
	return readRegularFile(home, path.Join(dir, "auth.json"), 128<<10)
}

// SaveCodexLogin installs the vendor's file unchanged, only if the login
// is still the one the caller checked before running Codex.
func (m *Manager) SaveCodexLogin(member domain.MemberID, previous, data []byte) error {
	defer m.lock(string(member))()
	home, err := m.openExistingHome(member)
	if err != nil {
		return err
	}
	defer func() { _ = home.Close() }()
	if err = ensureDir(home, path.Dir(codexCredentialPath)); err != nil {
		return err
	}
	info, err := configTargetInfo(home, codexCredentialPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var expected string
	if info != nil {
		expected = revision(previous)
	} else if len(previous) > 0 {
		return ErrConfigConflict
	}
	return atomicConfigWrite(home, home, codexCredentialPath, data, 0o600, expected, info)
}
