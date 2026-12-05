package server

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/3xDevOps/cloudfield/internal/shellquote"
)

const newDataDir = "/var/lib/cloudfield"

// CheckDataDir refuses a start on dataDir, /var/lib/aether or
// /var/lib/cloudfield under root, that would make a new database or host
// key, which every member's client sees as a host key change: while dataDir
// has no host key and a restore set one aside; while dataDir has no
// database and the other name holds one; and while /var/lib/aether is a
// link and neither dataDir nor the directory the link leads to holds a
// database or a host key, a data disk that is not mounted. A data directory
// under any other path is not checked. configPath is the config file whose
// data-dir the refusal tells the operator to set.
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
	if err = checkSetAsideKey(oldDir, newDir, dataDir); err != nil {
		return err
	}
	other := newDir
	if dataDir == newDir {
		other = oldDir
	}
	if err = checkOtherName(dataDir, other, configPath); err != nil {
		return err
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

// checkSetAsideKey refuses while dataDir has no host key and one of the two
// directories the restore steps set the live data aside in holds one, and
// names the restore steps' copy-back line for it.
func checkSetAsideKey(oldDir, newDir, dataDir string) error {
	if _, err := os.Stat(HostKeyPath(dataDir)); !absent(err) {
		return nil
	}
	for _, aside := range []struct{ dir, into string }{
		{newDir + ".before-restore", oldDir},
		{filepath.Join(newDir, ".before-restore"), newDir},
	} {
		_, err := os.Stat(HostKeyPath(aside.dir))
		if err == nil {
			return fmt.Errorf("refusing to start: %s does not exist, and %s holds the host key set aside before a restore; "+
				"a start would make a new one. Copy back what the restored backup lacks, then start again: "+
				"sudo sh -c 'for d in ssh edge push slack; do if [ -d %[3]s/$d ] && [ ! -e %[4]s/$d ]; then cp -a %[3]s/$d %[4]s/; fi; done'",
				HostKeyPath(dataDir), HostKeyPath(aside.dir), aside.dir, aside.into)
		}
		if !absent(err) {
			return fmt.Errorf("check data-dir: %w", err)
		}
	}
	return nil
}

// checkOtherName refuses while dataDir has no database and other, the data
// directory's other name, is a directory of its own that holds one. A
// lookup in dataDir that fails for another reason than a missing file,
// such as a user who cannot read it, leaves it unchecked.
func checkOtherName(dataDir, other, configPath string) error {
	for _, name := range []string{databaseName, oldDatabaseName} {
		path := filepath.Join(dataDir, name)
		_, err := os.Lstat(path)
		if _, ok := databaseFile(path); ok || err != nil && !absent(err) {
			return nil
		}
	}
	if a, err := os.Stat(dataDir); err == nil {
		if b, err := os.Stat(other); err == nil && os.SameFile(a, b) {
			return nil
		}
	}
	made := "a new database and host key"
	if _, err := os.Stat(HostKeyPath(dataDir)); err == nil {
		made = "a new database"
	}
	for _, name := range []string{databaseName, oldDatabaseName} {
		path := filepath.Join(other, name)
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() {
			return fmt.Errorf("refusing to start: data-dir %s has no database, and %s holds %s (modified %s); a start would make %s. "+
				"To serve that database, set data-dir to it: sudo cloudfield-server config set data-dir %s --config %s",
				dataDir, other, path, info.ModTime().UTC().Format(time.RFC3339), made, shellquote.Quote(other), shellquote.Quote(configPath))
		}
		if err != nil && !absent(err) {
			return fmt.Errorf("check data-dir: %w", err)
		}
	}
	return nil
}

// absent reports a lookup that found nothing: no such file, or a link that
// points at itself, which a move leaves between making a link and
// exchanging it. Any other failure leaves the answer unknown.
func absent(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ELOOP)
}
