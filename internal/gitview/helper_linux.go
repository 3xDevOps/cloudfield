package gitview

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Main is the git-view subcommand:
//
//	git-view --root R --parent-ns NS [--ro|--ro-nosymfollow|--rw|--exe|--rw-nofollow TARGET SOURCE]... -- GIT ARGS...
//
// It must be the first process of a PID namespace of its own, and NS the
// mount namespace of the process that started it, as
// /proc/thread-self/ns/mnt names it. In a mount namespace of its own, it
// mounts an empty tmpfs on R, binds each SOURCE at TARGET beneath it,
// makes R its root and starts GIT. --exe binds git's own files.
// --ro-nosymfollow is --ro following no link inside it, which needs Linux
// 5.14.
// --rw-nofollow binds a folder inside an --ro one read-write, following no
// link; see bindNoFollow. Any failure prints the step that failed and
// exits non-zero.
func Main(args []string) int {
	// Credentials, no_new_privs and system call filters are per thread, and
	// execve keeps the calling thread's.
	runtime.LockOSThread()
	_, _ = fmt.Fprintln(os.Stderr, run(args))
	return Failed
}

type mount struct {
	target, source string
	flags          uintptr
	noFollow       bool
	noSymfollow    bool
}

const (
	readOnly  = unix.MS_RDONLY | unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC
	readWrite = unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC
	program   = unix.MS_RDONLY | unix.MS_NOSUID | unix.MS_NODEV
	device    = unix.MS_RDONLY | unix.MS_NOSUID | unix.MS_NOEXEC
)

func run(args []string) error {
	root, parent, mounts, noFollow, argv, err := parse(args)
	if err != nil {
		return err
	}
	// Nothing may change mounts before newNamespace confirms this: in the
	// server's own namespace every mount below would be the host's. The
	// namespace is this thread's, which execve keeps.
	if err = unix.Unshare(unix.CLONE_NEWNS); err != nil {
		return step("unshare", "the mount namespace", err)
	}
	if err = newNamespace(parent); err != nil {
		return err
	}
	if os.Getpid() != 1 {
		return step("check", "the PID namespace", errors.New("not its first process; started without a PID namespace of its own"))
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
	for _, m := range noFollow {
		if err = bindNoFollow(root, m); err != nil {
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
	if err = refuseCalls(); err != nil {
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

func parse(args []string) (root, parent string, mounts, noFollow []mount, argv []string, err error) {
	flags := map[string]uintptr{"--ro": readOnly, "--ro-nosymfollow": readOnly, "--rw": readWrite, "--exe": program, "--rw-nofollow": readWrite}
	for len(args) > 0 && args[0] != "--" {
		switch f := args[0]; {
		case f == "--root" && len(args) > 1:
			root, args = args[1], args[2:]
		case f == "--parent-ns" && len(args) > 1:
			parent, args = args[1], args[2:]
		case flags[f] != 0 && len(args) > 2:
			m := mount{target: args[1], source: args[2], flags: flags[f], noFollow: f == "--rw-nofollow", noSymfollow: f == "--ro-nosymfollow"}
			if m.noFollow {
				noFollow = append(noFollow, m)
			} else {
				mounts = append(mounts, m)
			}
			args = args[3:]
		default:
			return "", "", nil, nil, nil, step("parse", f, errors.New("unknown or incomplete option"))
		}
	}
	if len(args) < 2 || !absolute(root) {
		return "", "", nil, nil, nil, step("parse", root, errors.New("usage: git-view --root R --parent-ns NS [--ro|--ro-nosymfollow|--rw|--exe|--rw-nofollow TARGET SOURCE]... -- GIT ARGS"))
	}
	if !strings.HasPrefix(parent, "mnt:[") || !strings.HasSuffix(parent, "]") {
		return "", "", nil, nil, nil, step("parse", "--parent-ns", fmt.Errorf("%q is not a mount namespace", parent))
	}
	// git names its temporary object files from /dev/urandom.
	for _, dev := range []string{"/dev/null", "/dev/urandom"} {
		mounts = append(mounts, mount{target: dev, source: dev, flags: device})
	}
	all := append(slices.Clone(mounts), noFollow...)
	for i, m := range all {
		if !absolute(m.target) || !absolute(m.source) {
			return "", "", nil, nil, nil, step("parse", m.target+" "+m.source, errors.New("not a clean absolute path"))
		}
		inside := false
		for _, other := range all[:i] {
			switch {
			case m.noFollow && !other.noFollow && other.flags == readOnly && within(other.target, m.target) && m.target != other.target:
				inside = true
			case within(m.target, other.target) || within(other.target, m.target):
				return "", "", nil, nil, nil, step("parse", m.target, fmt.Errorf("overlaps %s", other.target))
			}
		}
		if m.noFollow && !inside {
			return "", "", nil, nil, nil, step("parse", m.target, errors.New("not inside an --ro folder"))
		}
	}
	return root, parent, mounts, noFollow, args[1:], nil
}

func absolute(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && path != "/"
}

// within reports whether path is dir or beneath it.
func within(dir, path string) bool {
	return path == dir || strings.HasPrefix(path, dir+"/")
}

// newNamespace confirms this thread has a mount namespace of its own, not
// parent, its starter's, nor that of init in the PID namespace /proc
// shows, which is still the starter's.
func newNamespace(parent string) error {
	own, err := os.Readlink("/proc/thread-self/ns/mnt")
	if err != nil {
		return step("read namespace", "/proc/thread-self/ns/mnt", err)
	}
	initNS, err := os.Readlink("/proc/1/ns/mnt")
	if err != nil {
		return step("read namespace", "/proc/1/ns/mnt", err)
	}
	for _, other := range [][2]string{{"--parent-ns", parent}, {"/proc/1/ns/mnt", initNS}} {
		if other[1] == own {
			return step("check namespace", other[0], errors.New("this process shares it; started without a new mount namespace"))
		}
	}
	return nil
}

// bind mounts m.source, opened without following a link in any component,
// at m.target beneath root, then applies m.flags to that mount alone, and
// for m.noSymfollow MOUNT_ATTR_NOSYMFOLLOW.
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
	if m.noSymfollow {
		return bindNoSymfollow(fd, dst, m)
	}
	if err = unix.Mount(fmt.Sprintf("/proc/self/fd/%d", fd), dst, "", unix.MS_BIND, ""); err != nil {
		return step("bind", m.target, err)
	}
	if err = unix.Mount("", dst, "", unix.MS_BIND|unix.MS_REMOUNT|m.flags, ""); err != nil {
		return step("remount", m.target, err)
	}
	return nil
}

// bindNoSymfollow mounts a copy of the mount fd opens at dst, read-only,
// nosuid, nodev, noexec and following no link. A kernel that cannot
// (before Linux 5.14) fails it.
func bindNoSymfollow(fd int, dst string, m mount) error {
	tree, err := unix.OpenTree(fd, "", unix.OPEN_TREE_CLONE|unix.OPEN_TREE_CLOEXEC|unix.AT_EMPTY_PATH)
	if err != nil {
		return step("bind", m.target, err)
	}
	defer func() { _ = unix.Close(tree) }()
	attr := &unix.MountAttr{Attr_set: unix.MOUNT_ATTR_RDONLY | unix.MOUNT_ATTR_NOSUID | unix.MOUNT_ATTR_NODEV | unix.MOUNT_ATTR_NOEXEC | unix.MOUNT_ATTR_NOSYMFOLLOW}
	if err = unix.MountSetattr(tree, "", unix.AT_EMPTY_PATH, attr); err != nil {
		return step("set attributes", m.target, err)
	}
	if err = unix.MoveMount(tree, "", unix.AT_FDCWD, dst, unix.MOVE_MOUNT_F_EMPTY_PATH); err != nil {
		return step("bind", m.target, err)
	}
	return nil
}

// dropPrivileges sets no_new_privs and keeps of every capability only
// CAP_DAC_READ_SEARCH, which reads checkout files only the session's user
// may read, and CAP_FOWNER, which lets git refresh the time of an object
// the checkout's objects folder already holds.
func dropPrivileges() error {
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return step("set", "no_new_privs", err)
	}
	for c := 0; c < 64; c++ {
		if c == unix.CAP_DAC_READ_SEARCH || c == unix.CAP_FOWNER {
			continue
		}
		if err := unix.Prctl(unix.PR_CAPBSET_DROP, uintptr(c), 0, 0, 0); errors.Is(err, unix.EINVAL) {
			break
		} else if err != nil {
			return step("drop", fmt.Sprintf("capability %d", c), err)
		}
	}
	keep := uint32(1)<<unix.CAP_DAC_READ_SEARCH | uint32(1)<<unix.CAP_FOWNER
	data := [2]unix.CapUserData{{Effective: keep, Permitted: keep}}
	if err := unix.Capset(&unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}, &data[0]); err != nil {
		return step("drop", "capabilities", err)
	}
	return nil
}

// refuseCalls answers EPERM to calls git never makes: open_by_handle_at,
// name_to_handle_at, ptrace, process_vm_readv, process_vm_writev,
// pidfd_open, pidfd_getfd, pidfd_send_signal, keyctl, add_key and
// request_key, and to every call made as another architecture.
func refuseCalls() error {
	arch, ok := map[string]uint32{"amd64": unix.AUDIT_ARCH_X86_64, "arm64": unix.AUDIT_ARCH_AARCH64}[runtime.GOARCH]
	if !ok {
		return step("filter", "system calls", fmt.Errorf("no filter for %s", runtime.GOARCH))
	}
	denied := []unix.SockFilter{
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, K: unix.SYS_OPEN_BY_HANDLE_AT},
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, K: unix.SYS_NAME_TO_HANDLE_AT},
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, K: unix.SYS_PTRACE},
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, K: unix.SYS_PROCESS_VM_READV},
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, K: unix.SYS_PROCESS_VM_WRITEV},
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, K: unix.SYS_PIDFD_OPEN},
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, K: unix.SYS_PIDFD_GETFD},
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, K: unix.SYS_PIDFD_SEND_SIGNAL},
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, K: unix.SYS_KEYCTL},
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, K: unix.SYS_ADD_KEY},
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, K: unix.SYS_REQUEST_KEY},
	}
	if runtime.GOARCH == "amd64" {
		// x32 calls carry the x86-64 architecture and this bit in the number.
		denied = append(denied, unix.SockFilter{Code: unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K, K: 0x40000000})
	}
	const nr, archOffset = 0, 4
	deny := 3 + len(denied) + 1
	filter := []unix.SockFilter{
		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: archOffset},
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, K: arch, Jf: uint8(deny - 2)},
		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: nr},
	}
	for _, f := range denied {
		f.Jt = uint8(deny - len(filter) - 1)
		filter = append(filter, f)
	}
	filter = append(filter,
		unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ALLOW},
		unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)})
	prog := unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}
	err := unix.Prctl(unix.PR_SET_SECCOMP, unix.SECCOMP_MODE_FILTER, uintptr(unsafe.Pointer(&prog)), 0, 0)
	runtime.KeepAlive(filter)
	if err != nil {
		return step("filter", "system calls", err)
	}
	return nil
}

// bindNoFollow mounts m.source at m.target, a folder inside an --ro bind
// whose content the session writes, read-write, nosuid, nodev, noexec and
// following no link. Both ends are opened without following a link, the
// target beneath root, and the mount goes onto the opened target, never by
// a path. Where either end is a link or missing, or the kernel cannot mount
// without following links (before Linux 5.14), the folder stays as the
// --ro bind shows it.
func bindNoFollow(root string, m mount) error {
	how := &unix.OpenHow{Flags: unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS}
	src, err := unix.Openat2(unix.AT_FDCWD, m.source, how)
	if unavailable(err) {
		return nil
	}
	if err != nil {
		return step("open", m.source, err)
	}
	defer func() { _ = unix.Close(src) }()
	top, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return step("open", root, err)
	}
	defer func() { _ = unix.Close(top) }()
	how.Resolve |= unix.RESOLVE_BENEATH
	dst, err := unix.Openat2(top, strings.TrimPrefix(m.target, "/"), how)
	if unavailable(err) {
		return nil
	}
	if err != nil {
		return step("open", m.target, err)
	}
	defer func() { _ = unix.Close(dst) }()
	tree, err := unix.OpenTree(src, "", unix.OPEN_TREE_CLONE|unix.OPEN_TREE_CLOEXEC|unix.AT_EMPTY_PATH)
	if errors.Is(err, unix.ENOSYS) {
		return nil
	}
	if err != nil {
		return step("bind", m.target, err)
	}
	defer func() { _ = unix.Close(tree) }()
	attr := &unix.MountAttr{
		Attr_set: unix.MOUNT_ATTR_NOSUID | unix.MOUNT_ATTR_NODEV | unix.MOUNT_ATTR_NOEXEC | unix.MOUNT_ATTR_NOSYMFOLLOW,
		Attr_clr: unix.MOUNT_ATTR_RDONLY,
	}
	err = unix.MountSetattr(tree, "", unix.AT_EMPTY_PATH, attr)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) {
		return nil
	}
	if err != nil {
		return step("set attributes", m.target, err)
	}
	if err = unix.MoveMount(tree, "", dst, "", unix.MOVE_MOUNT_F_EMPTY_PATH|unix.MOVE_MOUNT_T_EMPTY_PATH); err != nil {
		return step("bind", m.target, err)
	}
	return nil
}

// unavailable reports an open that found a link or nothing where a folder
// was expected.
func unavailable(err error) bool {
	return errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.EXDEV)
}

func step(name, path string, err error) error {
	return fmt.Errorf("git view: %s %s: %w", name, path, err)
}
