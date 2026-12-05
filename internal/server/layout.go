package server

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/3xDevOps/cloudfield/internal/shellquote"
)

const newDataDir = "/var/lib/cloudfield"

// CheckDataDir refuses a start on dataDir, /var/lib/aether or
// /var/lib/cloudfield under root, while /var/lib/aether is a link and
// neither dataDir nor the directory the link leads to holds a database or a
// host key: a data disk that is not mounted. The start would make a new
// database and host key, which every member's client sees as a host key
// change. A data directory under any other path is not checked. configPath
// is the config file whose data-dir the refusal tells the operator to set.
func CheckDataDir(root, dataDir, configPath string) error {
	oldDir, newDir := filepath.Join(root, DefaultDataDir), filepath.Join(root, newDataDir)
	if dataDir == "" {
		dataDir = oldDir
	}
	dataDir, err := filepath.Abs(dataDir)
	if err != nil {
		return fmt.Errorf("check data-dir: %w", err)
	}
	if dataDir != oldDir && dataDir != newDir {
		return nil
	}
	info, err := os.Lstat(oldDir)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return nil
	}
	var lookErr error
	for _, dir := range []string{dataDir, oldDir} {
		for _, path := range []string{filepath.Join(dir, databaseName), filepath.Join(dir, oldDatabaseName), HostKeyPath(dir)} {
			info, err := os.Stat(path)
			if err == nil && info.Mode().IsRegular() {
				return nil
			}
			if err != nil && !absent(err) && lookErr == nil {
				lookErr = err
			}
		}
	}
	if lookErr != nil {
		return fmt.Errorf("check data-dir: %w", lookErr)
	}
	target, _ := os.Readlink(oldDir)
	link := target
	resolved, evalErr := filepath.EvalSymlinks(oldDir)
	if evalErr != nil {
		resolved = target
	} else if resolved != target {
		link += " (" + resolved + ")"
	}
	msg := fmt.Sprintf("refusing to start: %s is a link to %s, and %s does not exist; a start would make a new database and host key. "+
		"Check that the data disk is mounted: findmnt %s", oldDir, link, StorePath(dataDir), shellquote.Quote(resolved))
	if evalErr == nil && resolved != oldDir && resolved != newDir {
		msg += fmt.Sprintf(". To start a new server in %s on purpose, set data-dir to it: sudo cloudfield-server config set data-dir %s --config %s",
			resolved, shellquote.Quote(resolved), shellquote.Quote(configPath))
	}
	return errors.New(msg)
}

// absent reports a lookup that found nothing: no such file, or a link that
// points at itself, which a move leaves between making a link and
// exchanging it. Any other failure leaves the answer unknown.
func absent(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ELOOP)
}
