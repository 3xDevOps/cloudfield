package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/rootfs"
	"github.com/3xDevOps/cloudfield/internal/server"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func recoveryCommand(command string, args []string, out io.Writer) error {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(out)
	var snapshot, output, input, digest, target string
	var floor uint64
	var off, drill bool
	if command == "backup" {
		flags.StringVar(&snapshot, "snapshot", "", "data directory on a read-only filesystem snapshot")
		flags.StringVar(&output, "output", "", "new tar file")
	} else {
		flags.StringVar(&input, "input", "", "backup tar file")
		flags.StringVar(&digest, "sha256", "", "trusted SHA-256 from backup")
		flags.StringVar(&target, "data-dir", "", "new data directory")
		flags.Uint64Var(&floor, "epoch-floor", 0, "highest controller epoch seen outside the backup")
		flags.BoolVar(&off, "source-off", false, "confirm the old server is off and fenced")
		flags.BoolVar(&drill, "drill", false, "confirm this copy is isolated and will never take over")
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("%s: unexpected argument %q", command, flags.Arg(0))
	}
	if command == "backup" {
		if snapshot == "" || output == "" {
			return errors.New("backup requires --snapshot and --output")
		}
		var stat unix.Statfs_t
		if err := unix.Statfs(snapshot, &stat); err != nil {
			return fmt.Errorf("inspect snapshot %s: %w", snapshot, err)
		}
		if stat.Flags&unix.ST_RDONLY == 0 {
			return fmt.Errorf("%s is writable: mount an atomic snapshot read-only", snapshot)
		}
		sum, err := archiveSnapshot(snapshot, output)
		if err != nil {
			return fmt.Errorf("backup: %w", err)
		}
		_, err = fmt.Fprintln(out, sum)
		return err
	}
	var floorSet bool
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "epoch-floor" {
			floorSet = true
		}
	})
	if input == "" || target == "" || digest == "" || !floorSet {
		return errors.New("restore requires --input, --sha256, --data-dir and --epoch-floor")
	}
	if off == drill {
		return errors.New("restore requires exactly one of --source-off or --drill")
	}
	epoch, err := restoreSnapshot(input, digest, target, floor)
	if err != nil {
		return fmt.Errorf("restore: %w", err)
	}
	_, err = fmt.Fprintln(out, epoch)
	return err
}

func archiveSnapshot(dir, output string) (string, error) {
	if _, err := store.ControllerEpoch(dir); err != nil {
		return "", err
	}
	path, err := checkRecoveryFiles(dir)
	if err != nil {
		return "", err
	}
	db, err := store.OpenReadOnly(path)
	if err != nil {
		return "", err
	}
	refusals, err := db.ListPublishRefusals(context.Background(), "")
	if err = errors.Join(err, db.Close()); err != nil {
		return "", err
	}
	if len(refusals) != 0 {
		return "", fmt.Errorf("%s: park the kept checkout before taking a backup", refusals[0].Key)
	}
	f, err := os.CreateTemp(filepath.Dir(output), ".backup-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	defer func() { _ = f.Close() }()
	parent, err := filepath.Abs(filepath.Dir(output))
	if err != nil {
		return "", err
	}
	overlay, err := os.MkdirTemp(parent, ".backup-state-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(overlay) }()
	sum := sha256.New()
	var stderr bytes.Buffer
	// GNU tar retains sparse VM disks and hard links. The NUL list keeps
	// member filenames out of tar's option parser.
	cmd := exec.Command("tar", "--create", "--file=-", "--sparse", "--numeric-owner", "--no-recursion", "--null", "--files-from=-", "--directory", overlay, "--recursion", ".")
	cmd.Dir, cmd.Env = dir, []string{"LC_ALL=C"}
	cmd.Stdout, cmd.Stderr = io.MultiWriter(f, sum), &stderr
	pipe, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	if err = cmd.Start(); err != nil {
		return "", err
	}
	list := bufio.NewWriter(pipe)
	listErr := snapshotFiles(dir, overlay, list)
	writeErr := list.Flush()
	closeErr := pipe.Close()
	if err = cmd.Wait(); err != nil {
		return "", fmt.Errorf("tar: %w: %s", err, stderr.String())
	}
	if err := errors.Join(listErr, writeErr, closeErr); err != nil {
		return "", err
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if err := publishRecovery(f.Name(), output); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

func snapshotFiles(dir, overlay string, out io.Writer) error {
	var root unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, dir, 0, unix.STATX_MNT_ID, &root); err != nil {
		return err
	}
	return fs.WalkDir(os.DirFS(dir), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		first, rest, _ := strings.Cut(name, "/")
		include := false
		var pause, alternate bool
		switch first {
		case "cloudfield.db", "cloudfield.db", "cloudfield.db-wal", "cloudfield.db-wal",
			"controller-epoch", "preference-tombstones", "ssh", "edge", "push", "slack",
			"repos", "transcripts", "homes", "logins", "signing-keys", "linear", "mirrors",
			"workspace-secrets", "merged", "evidence", "assistant", "connector", "connections",
			"connection-images", "artifacts", "artifact.key":
			include = true
		case "scheduler":
			child, _, _ := strings.Cut(rest, "/")
			pause = rest == child && strings.HasSuffix(child, ".json") && strings.HasPrefix(child, "run-")
			include = rest == "" || child == "vm-databases" || pause
		case "checkouts":
			child, mark, _ := strings.Cut(rest, "/")
			include = rest == "" || strings.HasSuffix(child, ".diffsnap")
			alternate = include && mark == "objects/info/alternates"
			if include && (mark == "uncarried" || mark == "commit-refused" || mark == "copy-refused") {
				return fmt.Errorf("%s: park the kept checkout before taking a backup", name)
			}
		case "vm":
			include = rest == "" || rest == "images" || rest == "images/tags.json" ||
				rest == "images/bases" || strings.HasPrefix(rest, "images/bases/local-")
		}
		if (first == "repos" || first == "checkouts" || first == "mirrors") && gitTransactionLock(rest) {
			return nil
		}
		if !include {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 && (rest == "" && first != "cloudfield.db" && first != "cloudfield.db" ||
			name == "scheduler/vm-databases" || name == "vm/images" || name == "vm/images/bases") {
			return fmt.Errorf("%s: snapshot root is a symlink", name)
		}
		if entry.Type()&fs.ModeSocket != 0 {
			return nil
		}
		if rest != "" && entry.Type()&(fs.ModeNamedPipe|fs.ModeDevice) != 0 {
			switch first {
			case "homes", "assistant", "transcripts", "logins":
				return nil
			}
		}
		if !entry.IsDir() && !entry.Type().IsRegular() && entry.Type()&fs.ModeSymlink == 0 {
			return fmt.Errorf("unsupported file in snapshot: %s", name)
		}
		var st unix.Statx_t
		if err = unix.Statx(unix.AT_FDCWD, filepath.Join(dir, name), unix.AT_SYMLINK_NOFOLLOW, unix.STATX_MNT_ID, &st); err != nil {
			return err
		}
		if st.Mnt_id != root.Mnt_id || st.Mask&unix.STATX_MNT_ID == 0 {
			return fmt.Errorf("%s: cannot verify a single snapshot mount", name)
		}
		if pause || alternate {
			if !entry.Type().IsRegular() {
				return fmt.Errorf("unsupported file in snapshot: %s", name)
			}
			return portableState(dir, overlay, name, pause)
		}
		_, err = io.WriteString(out, name+"\x00")
		return err
	})
}

func gitTransactionLock(rest string) bool {
	_, file, _ := strings.Cut(rest, "/")
	switch file {
	case "packed-refs.lock", "HEAD.lock", "config.lock", "index.lock", "shallow.lock":
		return true
	}
	return strings.HasPrefix(file, "refs/") && strings.HasSuffix(file, ".lock")
}

// Keep a person's pause without bringing a live container or keeper back.
// Git resolves relative alternates from the borrowing objects directory.
func portableState(dir, overlay, name string, pause bool) error {
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	if pause {
		var state struct {
			Run       string `json:"run_id"`
			Workspace string `json:"workspace_id"`
			Paused    bool   `json:"person_paused"`
		}
		if err = json.Unmarshal(data, &state); err != nil || !state.Paused {
			return err
		}
		data, err = json.Marshal(state)
		if err != nil {
			return err
		}
	} else {
		path := strings.TrimSuffix(string(data), "\n")
		history := strings.Split(name, "/")[1]
		reader := filepath.Base(filepath.Dir(path))
		local := "../" + reader + "/objects"
		repo := "../../../repos/" + reader + "/objects"
		switch {
		case strings.ContainsAny(path, "\n\r\x00") || filepath.Clean(path) != path:
			return fmt.Errorf("unsupported file in snapshot: %s", name)
		case (reader == "checked-objects" || reader == "checkout-reader") &&
			(path == local || filepath.IsAbs(path) && strings.HasSuffix(path, "/"+history+"/"+reader+"/objects")):
			data = []byte(local + "\n")
		case strings.HasSuffix(reader, ".git") && (path == repo || filepath.IsAbs(path) && strings.HasSuffix(path, "/repos/"+reader+"/objects")):
			data = []byte(repo + "\n")
		default:
			return fmt.Errorf("unsupported file in snapshot: %s", name)
		}
	}
	path := filepath.Join(overlay, name)
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

func publishRecovery(temp, dest string) error {
	parent, err := os.OpenRoot(filepath.Dir(dest))
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()
	if err = rootfs.RenameNoReplace(parent, filepath.Base(temp), parent, filepath.Base(dest)); err != nil {
		return fmt.Errorf("publish %s: %w", dest, err)
	}
	dir, err := parent.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}

func checkRecoveryFiles(dir string) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	for _, name := range []string{"cloudfield.db", "cloudfield.db", "cloudfield.db-wal", "cloudfield.db-wal"} {
		info, statErr := root.Lstat(name)
		if errors.Is(statErr, fs.ErrNotExist) {
			continue
		}
		if statErr != nil {
			return "", statErr
		}
		if info.Mode().IsRegular() {
			continue
		}
		link, linkErr := root.Readlink(name)
		alias := name == "cloudfield.db" && link == "cloudfield.db" || name == "cloudfield.db" && link == "cloudfield.db"
		if linkErr != nil || !alias {
			return "", fmt.Errorf("expected a regular database file or local database alias: %s", name)
		}
	}
	db := server.StorePath(dir)
	file, err := rootfs.Open(root, filepath.Base(db))
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	var header [16]byte
	if _, err = io.ReadFull(file, header[:]); err != nil {
		return "", fmt.Errorf("read %s: %w", db, err)
	}
	if string(header[:]) != "SQLite format 3\x00" {
		return "", fmt.Errorf("%s is not a SQLite database", db)
	}
	key, err := rootfs.Open(root, server.HostKeyPath("."))
	if err != nil {
		return "", err
	}
	_ = key.Close()
	if _, err := serverID(dir); err != nil {
		return "", err
	}
	return db, nil
}

func restoreSnapshot(input, digest, target string, floor uint64) (uint64, error) {
	want, err := hex.DecodeString(digest)
	if err != nil || len(want) != sha256.Size {
		return 0, errors.New("--sha256 must be a 64-digit hexadecimal SHA-256")
	}
	f, err := os.Open(input)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	// A writer on the backup volume can change an open file after
	// verification. Extract only the private copy that was hashed.
	verified, err := os.CreateTemp(filepath.Dir(target), ".verified-*")
	if err != nil {
		return 0, err
	}
	defer func() { _ = verified.Close() }()
	if err = os.Remove(verified.Name()); err != nil {
		return 0, err
	}
	sum := sha256.New()
	if _, err = io.Copy(io.MultiWriter(verified, sum), f); err != nil {
		return 0, err
	}
	if !bytes.Equal(sum.Sum(nil), want) {
		return 0, errors.New("backup SHA-256 mismatch")
	}
	if _, err = verified.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	stage, err := os.MkdirTemp(filepath.Dir(target), ".restore-*")
	if err != nil {
		return 0, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	cmd := exec.Command("tar", "--extract", "--numeric-owner", "--same-permissions", "--file=-")
	cmd.Stdin, cmd.Dir, cmd.Env = verified, stage, []string{"LC_ALL=C"}
	if out, tarErr := cmd.CombinedOutput(); tarErr != nil {
		return 0, fmt.Errorf("tar: %w: %s", tarErr, out)
	}
	path, err := checkRecoveryFiles(stage)
	if err != nil {
		return 0, err
	}
	if err = relocateSavedRepositories(stage); err != nil {
		return 0, fmt.Errorf("restore saved repositories: %w", err)
	}
	epoch, err := store.ControllerEpoch(stage)
	if err != nil {
		return 0, err
	}
	epoch = max(epoch, floor) + 1
	if epoch == 0 {
		return 0, errors.New("controller epoch exhausted")
	}
	version, err := store.ReadSchemaVersion(path)
	if err != nil {
		return 0, err
	}
	if version == 0 {
		return 0, errors.New("backup contains an uninitialized database")
	}
	db, err := store.Open(path)
	if err != nil {
		return 0, err
	}
	if err = errors.Join(db.ReconcileRestore(context.Background(), target), db.Close()); err != nil {
		return 0, err
	}
	if err = os.WriteFile(filepath.Join(stage, "controller-epoch"), fmt.Appendf(nil, "%d\n", epoch), 0600); err != nil {
		return 0, err
	}
	dir, err := os.Open(stage)
	if err != nil {
		return 0, err
	}
	defer func() { _ = dir.Close() }()
	if err := unix.Syncfs(int(dir.Fd())); err != nil {
		return 0, err
	}
	return epoch, publishRecovery(stage, target)
}

// Older saved repositories borrow their workspace's objects by absolute
// path. Repair them in the private staging directory before publication.
func relocateSavedRepositories(stage string) error {
	root, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	matches, err := fs.Glob(root.FS(), "repos/*.git/saved/*.git/objects/info/alternates")
	if err != nil {
		return err
	}
	for _, name := range matches {
		f, err := rootfs.Open(root, name)
		if err != nil {
			return err
		}
		data, readErr := io.ReadAll(io.LimitReader(f, unix.PathMax+1))
		if err = errors.Join(readErr, f.Close()); err != nil {
			return err
		}
		path := strings.TrimSuffix(string(data), "\n")
		const relative = "../../../objects"
		if path == relative {
			continue
		}
		workspace := strings.Split(name, "/")[1]
		if len(data) > unix.PathMax || !filepath.IsAbs(path) || filepath.Clean(path) != path ||
			strings.ContainsAny(path, "\r\n\x00") || !strings.HasSuffix(path, "/repos/"+workspace+"/objects") {
			return fmt.Errorf("unexpected workspace link in %s", name)
		}
		if err = root.Remove(name); err != nil {
			return err
		}
		if err = root.WriteFile(name, []byte(relative+"\n"), 0600); err != nil {
			return err
		}
	}
	return nil
}
