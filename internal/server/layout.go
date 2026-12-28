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

	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/shellquote"
)

const newDataDir = "/var/lib/cloudfield"

// placeSection is the docs/install.md section the refusals of checkPlace
// send the operator to.
const placeSection = `"Data under the other name or set aside" in docs/install.md`

// CheckDataDir refuses a start on dataDir, /var/lib/cloudfield or
// /var/lib/cloudfield under root, that would make a new database or host
// key, which every member's client sees as a host key change: while
// checkPlace finds the database or host key under the other name or set
// aside by a restore, and while /var/lib/cloudfield is a link and neither
// dataDir nor the directory the link leads to holds a database or a host
// key, a data disk that is not mounted. A data directory under any other
// path is not checked. configPath is the config file whose data-dir the
// refusal tells the operator to set.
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
	other := newDir
	if dataDir == newDir {
		other = oldDir
	}
	if err = checkPlace(dataDir, other, []string{newDir + ".before-restore", filepath.Join(newDir, ".before-restore")}); err != nil {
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
	for _, name := range []string{databaseName, oldDatabaseName} {
		path := filepath.Join(dir, name)
		if _, err := os.Stat(path); err != nil && !absent(err) {
			h.databaseErr = err
			break
		}
		if file, ok := databaseFile(path); ok {
			h.database = name
			if info, err := os.Stat(file); err == nil {
				h.modified = info.ModTime()
			}
			break
		}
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

// checkPlace refuses a start that would make a new database or host key in
// dataDir while the data lies elsewhere: dataDir has no database and other,
// the data directory's other name as a directory of its own, holds one;
// dataDir has no host key and one of asides, where the restore steps set
// the live data aside, holds one; or dataDir has a database without a host
// key and other holds one. The refusal lists what each of them holds.
// A dataDir this process may not search, and so cannot create anything in,
// is not checked further. Otherwise a failed lookup leaves its answer
// unknown, and the check looks only where a guard that dataDir's answers
// leave possible needs to: other's database while dataDir may lack one,
// asides while dataDir may lack the key, and other's key while dataDir may
// lack the key and may hold a database. It starts when no guard can refuse
// whatever the unknown answers are, and otherwise refuses with the first
// failed lookup, dataDir's first, before the refusal that lists them.
func checkPlace(dataDir, other string, asides []string) error {
	if _, err := os.Stat(dataDir + "/."); errors.Is(err, fs.ErrPermission) {
		return nil
	}
	here := lookIn(dataDir)
	newDatabase, newKey := here.database == "", !here.key
	splitName := newKey && (here.database != "" || here.databaseErr != nil)
	there := dirHolds{dir: other}
	if a, err := os.Stat(dataDir); (newDatabase || splitName) && (err != nil || !sameFile(a, other)) {
		there = lookBeside(other)
	}
	lookupErr := cmp.Or(here.databaseErr, here.keyErr, there.databaseErr, there.keyErr)
	var setAside []dirHolds
	asideKey := false
	for _, dir := range asides {
		if newKey {
			h := lookBeside(dir)
			lookupErr = cmp.Or(lookupErr, h.databaseErr, h.keyErr)
			if h.exists {
				setAside = append(setAside, h)
			}
			asideKey = asideKey || h.key || h.keyErr != nil
		}
	}
	databaseElsewhere := newDatabase && (there.database != "" || there.databaseErr != nil)
	keyElsewhere := newKey && (asideKey || splitName && (there.key || there.keyErr != nil))
	if !databaseElsewhere && !keyElsewhere {
		return nil
	}
	if lookupErr != nil {
		return fmt.Errorf("check data-dir: %w", lookupErr)
	}
	var made string
	switch {
	case newDatabase && newKey:
		made = "a new, empty database and a new host key"
	case newDatabase:
		made = "a new, empty database"
	default:
		made = "a new host key"
	}
	found := []string{"data-dir " + here.String()}
	if there.exists {
		found = append(found, there.String())
	}
	for _, h := range setAside {
		found = append(found, h.String()+", set aside by a restore")
	}
	msg := fmt.Sprintf("refusing to start: a start would make %s in %s", made, dataDir)
	if newKey {
		msg += ", and every member's client would report a host key change"
	}
	msg += ". Found: " + strings.Join(found, "; ")
	if there.database != "" && !there.key {
		msg += fmt.Sprintf(". A start on %s would make a new host key, and every member's client would report a host key change", other)
	}
	return fmt.Errorf("%s. See %s", msg, placeSection)
}

func sameFile(a os.FileInfo, path string) bool {
	b, err := os.Stat(path)
	return err == nil && os.SameFile(a, b)
}

// absent reports a lookup that found nothing: no such file, or a link that
// points at itself, which a move leaves between making a link and
// exchanging it. Any other failure leaves the answer unknown.
func absent(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ELOOP)
}
