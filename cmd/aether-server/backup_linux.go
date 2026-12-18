package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	if _, err := checkRecoveryFiles(dir); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(filepath.Dir(output), ".backup-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	defer func() { _ = f.Close() }()
	sum := sha256.New()
	var stderr bytes.Buffer
	// GNU tar retains sparse VM disks and hard links. The NUL list keeps
	// member filenames out of tar's option parser.
	cmd := exec.Command("tar", "--create", "--file=-", "--sparse", "--numeric-owner", "--no-recursion", "--null", "--files-from=-")
	cmd.Dir, cmd.Env = dir, []string{"LC_ALL=C"}
	cmd.Stdout, cmd.Stderr = io.MultiWriter(f, sum), &stderr
	pipe, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	list := bufio.NewWriter(pipe)
	listErr := snapshotFiles(dir, list)
	writeErr := list.Flush()
	closeErr := pipe.Close()
	if err := cmd.Wait(); err != nil {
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

func snapshotFiles(dir string, out io.Writer) error {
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
		switch first {
		case "aether.db", "cloudfield.db", "aether.db-wal", "cloudfield.db-wal",
			"controller-epoch", "preference-tombstones", "ssh", "edge", "push", "slack",
			"repos", "transcripts", "homes", "logins", "signing-keys", "linear", "mirrors",
			"workspace-secrets", "merged", "evidence", "assistant", "connector", "connections",
			"connection-images", "artifacts":
			include = true
		case "scheduler":
			child, _, _ := strings.Cut(rest, "/")
			include = rest == "" || child == "vm-databases"
		case "checkouts":
			child, mark, _ := strings.Cut(rest, "/")
			include = rest == "" || strings.HasSuffix(child, ".diffsnap")
			if include && (mark == "uncarried" || mark == "commit-refused") {
				return fmt.Errorf("%s: park the kept checkout before taking a backup", name)
			}
		case "vm":
			include = rest == "" || rest == "images" || rest == "images/tags.json" ||
				rest == "images/bases" || strings.HasPrefix(rest, "images/bases/local-")
		}
		if !include {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 && (rest == "" && first != "cloudfield.db" && first != "aether.db" ||
			name == "scheduler/vm-databases" || name == "vm/images" || name == "vm/images/bases") {
			return fmt.Errorf("%s: snapshot root is a symlink", name)
		}
		if entry.Type()&fs.ModeSocket != 0 {
			return nil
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
		_, err = io.WriteString(out, name+"\x00")
		return err
	})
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
	for _, name := range []string{"cloudfield.db", "aether.db", "cloudfield.db-wal", "aether.db-wal"} {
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
		alias := name == "cloudfield.db" && link == "aether.db" || name == "aether.db" && link == "cloudfield.db"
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
	sum := sha256.New()
	if _, err = io.Copy(sum, f); err != nil {
		return 0, err
	}
	if !bytes.Equal(sum.Sum(nil), want) {
		return 0, errors.New("backup SHA-256 mismatch")
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	stage, err := os.MkdirTemp(filepath.Dir(target), ".restore-*")
	if err != nil {
		return 0, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	cmd := exec.Command("tar", "--extract", "--numeric-owner", "--same-permissions", "--file=-")
	cmd.Stdin, cmd.Dir, cmd.Env = f, stage, []string{"LC_ALL=C"}
	if out, tarErr := cmd.CombinedOutput(); tarErr != nil {
		return 0, fmt.Errorf("tar: %w: %s", tarErr, out)
	}
	path, err := checkRecoveryFiles(stage)
	if err != nil {
		return 0, err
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
	if err = errors.Join(db.ReconcileRestore(context.Background()), db.Close()); err != nil {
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
