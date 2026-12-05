package server

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// The data directory's two names: Cloudfield's, and the one every release
// before it creates.
const (
	newDataDir = "/var/lib/cloudfield"
	oldDataDir = DefaultDataDir
)

// CheckDataDir refuses a start on dataDir that would make a new database
// or host key while the server's data is elsewhere under the data
// directory's other name, or behind a /var/lib/aether link that leads to
// none: every member's client would see a host key change. A data
// directory under any other path is not checked.
func CheckDataDir(dataDir string) error { return checkDataDir("/", dataDir) }

// checkDataDir is CheckDataDir with the two names under root.
func checkDataDir(root, dataDir string) error {
	oldDir, newDir := filepath.Join(root, oldDataDir), filepath.Join(root, newDataDir)
	if dataDir == "" {
		dataDir = oldDir
	}
	dataDir, err := filepath.Abs(dataDir)
	if err != nil {
		return fmt.Errorf("check data-dir: %w", err)
	}
	var other string
	switch dataDir {
	case oldDir:
		other = newDir
	case newDir:
		other = oldDir
	default:
		return nil
	}
	if _, err = os.Lstat(filepath.Join(dataDir, databaseName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("check data-dir: %w", err)
	}
	db := StorePath(dataDir)
	_, hasDB := databaseFile(db)
	_, err = os.Stat(HostKeyPath(dataDir))
	noKey := errors.Is(err, os.ErrNotExist)
	made := "a new host key"
	if !hasDB {
		made = "a new database"
		if noKey {
			made += " and host key"
		}
	}
	if noKey {
		var lookErr error
		var lookDir string
		for _, aside := range []struct{ dir, copyBack string }{
			{newDir + ".before-restore", copyBackWhole},
			{filepath.Join(newDir, ".before-restore"), copyBackMount},
		} {
			_, err := os.Stat(HostKeyPath(aside.dir))
			if err == nil {
				return fmt.Errorf("refusing to start: %s does not exist, and %s holds the host key set aside before a restore; "+
					"a start would make a new one. Copy back what the backup lacks: %s", HostKeyPath(dataDir), HostKeyPath(aside.dir), aside.copyBack)
			}
			if !absent(err) && lookErr == nil {
				lookErr, lookDir = err, filepath.Dir(HostKeyPath(aside.dir))
			}
		}
		if lookErr != nil {
			return fmt.Errorf("refusing to start: %s does not exist, and looking for a host key set aside before a restore failed: %w; "+
				"a start would make a new one. Check what it holds: sudo ls -la %s", HostKeyPath(dataDir), lookErr, lookDir)
		}
	}
	if !hasDB && !sameDir(dataDir, other) {
		var lookErr error
		for _, name := range []string{databaseName, oldDatabaseName} {
			path := filepath.Join(other, name)
			info, err := os.Stat(path)
			if err == nil && info.Mode().IsRegular() {
				return fmt.Errorf("refusing to start: data-dir %s has no database, and %s holds %s (modified %s); "+
					"a start would make %s", dataDir, other, path, info.ModTime().UTC().Format(time.RFC3339), made)
			}
			if err != nil && !absent(err) && !errors.Is(err, syscall.ELOOP) && lookErr == nil {
				lookErr = err
			}
		}
		if lookErr != nil {
			return fmt.Errorf("refusing to start: data-dir %s has no database, and looking for one in %s failed: %w; "+
				"a start would make %s. Check what it holds: sudo ls -la %s", dataDir, other, lookErr, made, other)
		}
	}
	if info, err := os.Lstat(oldDir); err == nil && info.Mode()&os.ModeSymlink != 0 && (!hasDB || noKey) {
		target, _ := os.Readlink(oldDir)
		missing := db
		if hasDB {
			missing = HostKeyPath(dataDir)
		}
		return fmt.Errorf("refusing to start: %s is a link to %s, and %s does not exist; a start would make %s. "+
			"Check that the data disk is mounted: findmnt %s", oldDir, target, missing, made, newDataDir)
	}
	return nil
}

// The copy-back lines of the two restore steps, for the data directory set
// aside whole and for its contents set aside inside a mount point.
const (
	copyBackWhole = `sudo sh -c 'for d in ssh edge push slack; do if [ -d /var/lib/cloudfield.before-restore/$d ] && [ ! -e /var/lib/aether/$d ]; then cp -a /var/lib/cloudfield.before-restore/$d /var/lib/aether/; fi; done'`
	copyBackMount = `sudo sh -c 'for d in ssh edge push slack; do if [ -d /var/lib/cloudfield/.before-restore/$d ] && [ ! -e /var/lib/cloudfield/$d ]; then cp -a /var/lib/cloudfield/.before-restore/$d /var/lib/cloudfield/; fi; done'`
)

// absent reports a lookup that found nothing, including under a path
// component that is a file; any other failure leaves the answer unknown.
func absent(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

func sameDir(a, b string) bool {
	ai, aerr := os.Stat(a)
	bi, berr := os.Stat(b)
	return aerr == nil && berr == nil && os.SameFile(ai, bi)
}
