package server

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/shellquote"
)

// CheckDataDir protects the default directory against a missing data disk
// or a restore that left the server's SSH host key behind.
func CheckDataDir(root, dataDir, configPath string) error {
	defaultDir := filepath.Join(root, DefaultDataDir)
	if dataDir == "" {
		dataDir = defaultDir
	}
	dataDir, err := filepath.Abs(dataDir)
	if err != nil {
		return fmt.Errorf("check data-dir: %w", err)
	}
	if dataDir != defaultDir {
		return nil
	}
	if err = checkRestore(dataDir); err != nil {
		return err
	}
	info, err := os.Lstat(dataDir)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return nil
	}
	var lookErr error
	for _, path := range []string{filepath.Join(dataDir, databaseName), HostKeyPath(dataDir)} {
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() {
			return nil
		}
		if err != nil && !absent(err) && lookErr == nil {
			lookErr = err
		}
	}
	if lookErr != nil {
		return fmt.Errorf("check data-dir: %w", lookErr)
	}
	target, _ := os.Readlink(dataDir)
	link := target
	resolved, evalErr := filepath.EvalSymlinks(dataDir)
	if evalErr != nil {
		resolved = target
	} else if resolved != target {
		link += " (" + resolved + ")"
	}
	msg := fmt.Sprintf("refusing to start: %s is a link to %s, and %s does not exist; a start would make a new database and host key. "+
		"Check that the data disk is mounted: findmnt %s", dataDir, link, StorePath(dataDir), shellquote.Quote(resolved))
	if evalErr == nil {
		msg += fmt.Sprintf(". To start a new server in %s on purpose, set data-dir to it: sudo %s config set data-dir %s --config %s",
			resolved, selfupdate.ServerCommand(), shellquote.Quote(resolved), shellquote.Quote(configPath))
	}
	return errors.New(msg)
}

// dirHolds is what one data directory holds: the name of its database file,
// with the time it was last written, and whether it has the host key.
// databaseErr and keyErr are the lookups that failed, which leave that
// answer unknown.
type dirHolds struct {
	dir         string
	exists      bool
	database    string
	modified    time.Time
	key         bool
	databaseErr error
	keyErr      error
}

func lookIn(dir string) dirHolds {
	h := dirHolds{dir: dir}
	if _, err := os.Stat(dir); err != nil {
		if !absent(err) {
			h.databaseErr, h.keyErr = err, err
		}
		return h
	}
	h.exists = true
	if info, err := os.Stat(filepath.Join(dir, databaseName)); err == nil {
		if info.Mode().IsRegular() {
			h.database, h.modified = databaseName, info.ModTime()
		}
	} else if !absent(err) {
		h.databaseErr = err
	}
	_, err := os.Stat(HostKeyPath(dir))
	if err != nil && !absent(err) {
		h.keyErr = err
	}
	h.key = err == nil
	return h
}

// lookBeside is lookIn for a directory beside the data directory, where
// anything but a directory holds nothing.
func lookBeside(dir string) dirHolds {
	if info, err := os.Stat(dir); err == nil && !info.IsDir() {
		return dirHolds{dir: dir}
	}
	return lookIn(dir)
}

func (h dirHolds) String() string {
	db := fmt.Sprintf("%s (modified %s)", h.database, h.modified.UTC().Format(time.RFC3339))
	switch {
	case !h.exists:
		return h.dir + " does not exist"
	case h.database == "" && !h.key:
		return h.dir + " holds neither a database nor ssh/host_ed25519_key"
	case h.database == "":
		return h.dir + " holds ssh/host_ed25519_key and no database"
	case !h.key:
		return h.dir + " holds " + db + " and no ssh/host_ed25519_key"
	}
	return h.dir + " holds " + db + " and ssh/host_ed25519_key"
}

// A process without search permission cannot create a host key. Otherwise
// check both places where a restore can set the original key aside.
func checkRestore(dataDir string) error {
	if _, err := os.Stat(dataDir + "/."); errors.Is(err, fs.ErrPermission) {
		return nil
	}
	here := lookIn(dataDir)
	if here.key {
		return nil
	}
	lookupErr := cmp.Or(here.databaseErr, here.keyErr)
	found := []string{"data-dir " + here.String()}
	asideKey := false
	for _, dir := range []string{dataDir + ".before-restore", filepath.Join(dataDir, ".before-restore")} {
		h := lookBeside(dir)
		lookupErr = cmp.Or(lookupErr, h.databaseErr, h.keyErr)
		if h.exists {
			found = append(found, h.String()+", set aside by a restore")
		}
		asideKey = asideKey || h.key || h.keyErr != nil
	}
	if !asideKey {
		return nil
	}
	if lookupErr != nil {
		return fmt.Errorf("check data-dir: %w", lookupErr)
	}
	made := "a new host key"
	if here.database == "" {
		made = "a new, empty database and a new host key"
	}
	return fmt.Errorf("refusing to start: a start would make %s in %s, and every member's client would report a host key change. Found: %s. See docs/install.md", made, dataDir, strings.Join(found, "; "))
}

func absent(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ELOOP)
}
