package gitview

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Main is the git-view subcommand:
//
//	git-view --root R [--ro|--rw|--exe TARGET SOURCE]... -- GIT ARGS...
//
// Started in a new mount namespace, it mounts an empty tmpfs on R, binds
// each SOURCE at TARGET beneath it, makes R its root and starts GIT. --exe
// binds git's own files. Any failure prints the step that failed and
// exits non-zero.
func Main(args []string) int {
	// Credentials and no_new_privs are per thread, and execve keeps the
	// calling thread's.
	runtime.LockOSThread()
	_, _ = fmt.Fprintln(os.Stderr, run(args))
	return 1
}

type mount struct {
	target, source string
	flags          uintptr
}

const (
	readOnly  = unix.MS_RDONLY | unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC
	readWrite = unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC
	program   = unix.MS_RDONLY | unix.MS_NOSUID | unix.MS_NODEV
	device    = unix.MS_RDONLY | unix.MS_NOSUID | unix.MS_NOEXEC
)

func run(args []string) error {
	root, mounts, argv, err := parse(args)
	if err != nil {
		return err
	}
	// Nothing may change mounts before this: in the server's own namespace
	// every mount below would be the host's.
	if err = newNamespace(); err != nil {
		return err
	}
	if err = unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return step("make private", "/", err)
	}
	if err = unix.Mount("tmpfs", root, "tmpfs", readWrite, "mode=0755,size=1m"); err != nil {
		return step("mount tmpfs", root, err)
	}
	for _, m := range mounts {
		if err = bind(root, m); err != nil {
			return err
		}
	}
	if err = unix.Mount("", root, "", unix.MS_BIND|unix.MS_REMOUNT|readOnly, ""); err != nil {
		return step("remount", root, err)
	}
	if err = unix.Chdir(root); err != nil {
		return step("chdir", root, err)
	}
	if err = unix.PivotRoot(".", "."); err != nil {
		return step("pivot_root", root, err)
	}
	if err = unix.Unmount(".", unix.MNT_DETACH); err != nil {
		return step("detach", "the old root", err)
	}
	if err = unix.Chdir("/"); err != nil {
		return step("chdir", "/", err)
	}
	if err = dropPrivileges(); err != nil {
		return err
	}
	return step("exec", argv[0], execve(argv, os.Environ()))
}

// execve runs as a system call the runtime knows it is in. unix.Exec's raw
// one counts as running, so the runtime's preemption signal cuts an execve
// that waits over 10 ms on a slow file system, and every retry again.
func execve(argv, env []string) error {
	path, err := syscall.BytePtrFromString(argv[0])
	if err != nil {
		return err
	}
	args, err := syscall.SlicePtrFromStrings(argv)
	if err != nil {
		return err
	}
	vars, err := syscall.SlicePtrFromStrings(env)
	if err != nil {
		return err
	}
	_, _, errno := unix.Syscall(unix.SYS_EXECVE, uintptr(unsafe.Pointer(path)),
		uintptr(unsafe.Pointer(&args[0])), uintptr(unsafe.Pointer(&vars[0])))
	return errno
}

func parse(args []string) (root string, mounts []mount, argv []string, err error) {
	flags := map[string]uintptr{"--ro": readOnly, "--rw": readWrite, "--exe": program}
	for len(args) > 0 && args[0] != "--" {
		switch f := args[0]; {
		case f == "--root" && len(args) > 1:
			root, args = args[1], args[2:]
		case flags[f] != 0 && len(args) > 2:
			mounts = append(mounts, mount{target: args[1], source: args[2], flags: flags[f]})
			args = args[3:]
		default:
			return "", nil, nil, step("parse", f, errors.New("unknown or incomplete option"))
		}
	}
	if len(args) < 2 || !absolute(root) {
		return "", nil, nil, step("parse", root, errors.New("usage: git-view --root R [--ro|--rw|--exe TARGET SOURCE]... -- GIT ARGS"))
	}
	// git names its temporary object files from /dev/urandom.
	for _, dev := range []string{"/dev/null", "/dev/urandom"} {
		mounts = append(mounts, mount{target: dev, source: dev, flags: device})
	}
	for i, m := range mounts {
		if !absolute(m.target) || !absolute(m.source) {
			return "", nil, nil, step("parse", m.target+" "+m.source, errors.New("not a clean absolute path"))
		}
		for _, other := range mounts[:i] {
			if within(m.target, other.target) || within(other.target, m.target) {
				return "", nil, nil, step("parse", m.target, fmt.Errorf("overlaps %s", other.target))
			}
		}
	}
	return root, mounts, args[1:], nil
}

func absolute(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && path != "/"
}

// within reports whether path is dir or beneath it.
func within(dir, path string) bool {
	return path == dir || strings.HasPrefix(path, dir+"/")
}

// newNamespace confirms this process has a mount namespace of its own, not
// its parent's or init's.
func newNamespace() error {
	own, err := os.Readlink("/proc/self/ns/mnt")
	if err != nil {
		return step("read namespace", "/proc/self/ns/mnt", err)
	}
	for _, pid := range []int{os.Getppid(), 1} {
		path := fmt.Sprintf("/proc/%d/ns/mnt", pid)
		other, readErr := os.Readlink(path)
		if readErr != nil {
			return step("read namespace", path, readErr)
		}
		if other == own {
			return step("check namespace", path, errors.New("this process shares it; started without a new mount namespace"))
		}
	}
	return nil
}

// bind mounts m.source, opened without following a link in any component,
// at m.target beneath root, then applies m.flags to that mount alone.
func bind(root string, m mount) error {
	fd, err := unix.Openat2(unix.AT_FDCWD, m.source, &unix.OpenHow{
		Flags: unix.O_PATH | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
	})
	if err != nil {
		return step("open", m.source, err)
	}
	defer func() { _ = unix.Close(fd) }()
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil {
		return step("stat", m.source, err)
	}
	dst := filepath.Join(root, m.target)
	if err = os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return step("create", m.target, err)
	}
	if st.Mode&unix.S_IFMT == unix.S_IFDIR {
		err = unix.Mkdir(dst, 0o755)
	} else {
		var f int
		if f, err = unix.Open(dst, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_CLOEXEC, 0o644); err == nil {
			err = unix.Close(f)
		}
	}
	if err != nil {
		return step("create", m.target, err)
	}
	if err = unix.Mount(fmt.Sprintf("/proc/self/fd/%d", fd), dst, "", unix.MS_BIND, ""); err != nil {
		return step("bind", m.target, err)
	}
	if err = unix.Mount("", dst, "", unix.MS_BIND|unix.MS_REMOUNT|m.flags, ""); err != nil {
		return step("remount", m.target, err)
	}
	return nil
}

// dropPrivileges sets no_new_privs and keeps of every capability only
// CAP_DAC_READ_SEARCH, which reads checkout files the session's user owns.
func dropPrivileges() error {
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return step("set", "no_new_privs", err)
	}
	for c := 0; c < 64; c++ {
		if c == unix.CAP_DAC_READ_SEARCH {
			continue
		}
		if err := unix.Prctl(unix.PR_CAPBSET_DROP, uintptr(c), 0, 0, 0); errors.Is(err, unix.EINVAL) {
			break
		} else if err != nil {
			return step("drop", fmt.Sprintf("capability %d", c), err)
		}
	}
	keep := uint32(1) << unix.CAP_DAC_READ_SEARCH
	data := [2]unix.CapUserData{{Effective: keep, Permitted: keep}}
	if err := unix.Capset(&unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}, &data[0]); err != nil {
		return step("drop", "capabilities", err)
	}
	return nil
}

func step(name, path string, err error) error {
	return fmt.Errorf("git view: %s %s: %w", name, path, err)
}
