package helper

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

const (
	// slotHolderArg runs the helper binary as a slot's holder: PID 1 of
	// the slot's PID namespace, in network and IPC namespaces of its own.
	// It brings the network up, says holderReady and reaps the slot's
	// orphans until it is killed, which ends every process of the slot.
	slotHolderArg = "helper-holder"
	// slotEnterArg runs the helper binary as the first step of a slot's
	// process, in a mount namespace of its own: it joins the holder's
	// namespaces and starts slotExecArg, which only a child can be in the
	// PID namespace. It then passes signals on and exits as the child did.
	slotEnterArg = "helper-enter"
	// slotExecArg is the second step: it mounts the slot's view, becomes
	// the process's user and executes the program, as startArg does for a
	// process of the session.
	slotExecArg = "helper-exec"
	holderReady = "ready\n"
)

// holdSlot is the holder. address is its end of the link to the VM, which
// PID 1 moves into its network namespace after it started.
func holdSlot(address, gateway string) int {
	children := make(chan os.Signal, 1)
	signal.Notify(children, unix.SIGCHLD)
	go func() {
		for range children {
			for {
				if pid, err := unix.Wait4(-1, nil, unix.WNOHANG, nil); pid <= 0 && !errors.Is(err, unix.EINTR) {
					break
				}
			}
		}
	}()
	if err := holderNetwork(address, gateway); err != nil {
		_, _ = fmt.Fprintln(os.Stdout, err)
		return 1
	}
	_, _ = os.Stdout.WriteString(holderReady)
	select {}
}

func holderNetwork(address, gateway string) error {
	lo, err := netlink.LinkByName("lo")
	if err == nil {
		err = netlink.LinkSetUp(lo)
	}
	if err != nil {
		return fmt.Errorf("bring up lo: %w", err)
	}
	// A new network namespace can hold tunnel devices of its own, so the
	// link is found by the name linkSlot gives it.
	var link netlink.Link
	for deadline := time.Now().Add(startupTimeout); ; time.Sleep(10 * time.Millisecond) {
		if link, err = netlink.LinkByName(slotPeer); err == nil {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("no link to the VM arrived: %w", err)
		}
	}
	addr, err := netlink.ParseAddr(address)
	if err != nil {
		return err
	}
	if err = netlink.AddrAdd(link, addr); err != nil {
		return fmt.Errorf("address %s: %w", link.Attrs().Name, err)
	}
	if err = netlink.LinkSetUp(link); err != nil {
		return fmt.Errorf("bring up %s: %w", link.Attrs().Name, err)
	}
	if err = netlink.RouteAdd(&netlink.Route{LinkIndex: link.Attrs().Index, Gw: net.ParseIP(gateway)}); err != nil {
		return fmt.Errorf("default route via %s: %w", gateway, err)
	}
	return nil
}

// enterSlot gets the same descriptors as execStart and leaves the report
// on fd 3 to execInSlot, unless it fails before that starts. Its arguments
// are the view file, then execInSlot's own.
func enterSlot(args []string) int {
	runtime.LockOSThread()
	status := os.NewFile(3, "exec status")
	fail := func(err error) int {
		_, _ = status.Write([]byte{startMarker})
		return execFailed(status, err)
	}
	view, err := readSlotView(args[0])
	if err != nil {
		return fail(err)
	}
	own, err := unix.Open("/proc/self/ns/pid", unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return fail(err)
	}
	for _, ns := range []struct {
		name string
		kind int
	}{{"net", unix.CLONE_NEWNET}, {"ipc", unix.CLONE_NEWIPC}, {"pid", unix.CLONE_NEWPID}} {
		fd, openErr := unix.Open(fmt.Sprintf("/proc/%d/ns/%s", view.Holder, ns.name), unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if openErr != nil {
			return fail(openErr)
		}
		err = unix.Setns(fd, ns.kind)
		_ = unix.Close(fd)
		if err != nil {
			return fail(fmt.Errorf("join the helper's %s namespace: %w", ns.name, err))
		}
	}
	// On a terminal the program gets a process group of its own in the
	// foreground, so the keys that signal reach it once, not also through
	// this process.
	_, termErr := unix.IoctlGetTermios(0, unix.TCGETS)
	// No Pdeathsig here: Go's child compares its parent's PID with the one
	// taken before the fork, which a child in another PID namespace reads as
	// 0, and kills itself. execInSlot asks for the signal itself.
	attr := &syscall.SysProcAttr{Setsid: termErr != nil, Setpgid: termErr == nil}
	pid, err := syscall.ForkExec("/proc/self/exe", append([]string{"cloudfield-internal", "guest", slotExecArg}, args...), &syscall.ProcAttr{
		Dir: "/", Env: os.Environ(), Files: []uintptr{0, 1, 2, 3, 4}, Sys: attr,
	})
	// The thread makes its next child in the VM's PID namespace again; the
	// runtime starts no thread from a locked one.
	_ = unix.Setns(own, unix.CLONE_NEWPID)
	if err != nil {
		return fail(err)
	}
	if termErr == nil {
		_ = unix.IoctlSetPointerInt(0, unix.TIOCSPGRP, pid)
	}
	_ = status.Close()
	_ = unix.Close(4)
	signals := make(chan os.Signal, 32)
	signal.Notify(signals)
	go func() {
		for sig := range signals {
			if s, ok := sig.(syscall.Signal); ok && s != syscall.SIGCHLD && s != syscall.SIGURG {
				_ = syscall.Kill(pid, s)
			}
		}
	}()
	var ws syscall.WaitStatus
	for {
		if _, err = syscall.Wait4(pid, &ws, 0, nil); !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		return 126
	}
	if ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ws.ExitStatus()
}

// execInSlot reports like execStart, on fd 3, and takes the environment
// from fd 4 as it does. groups are the user's supplementary groups,
// separated by commas.
func execInSlot(viewFile, uid, gid, groups, noNewPrivs, dir, program string, argv []string) int {
	runtime.LockOSThread()
	status := os.NewFile(3, "exec status")
	env, err := started(status)
	if err == nil {
		err = unix.Prctl(unix.PR_SET_PDEATHSIG, uintptr(unix.SIGKILL), 0, 0, 0)
	}
	if err == nil {
		err = lowerSoftFileLimit()
	}
	var view slotView
	if err == nil {
		view, err = readSlotView(viewFile)
	}
	if err == nil {
		err = view.mount()
	}
	u, uidErr := strconv.Atoi(uid)
	g, gidErr := strconv.Atoi(gid)
	var extra []int
	for _, group := range strings.Split(groups, ",") {
		if id, groupErr := strconv.Atoi(group); groupErr == nil {
			extra = append(extra, id)
		}
	}
	if err == nil {
		err = errors.Join(uidErr, gidErr)
	}
	// Still root, so the filter needs no no_new_privs and sudo keeps
	// working under it.
	if err == nil {
		err = denyVsock()
	}
	if err == nil {
		err = unix.Setgroups(extra)
	}
	if err == nil {
		err = unix.Setresgid(g, g, g)
	}
	if err == nil {
		err = unix.Setresuid(u, u, u)
	}
	// A change of user clears it.
	if err == nil {
		err = unix.Prctl(unix.PR_SET_PDEATHSIG, uintptr(unix.SIGKILL), 0, 0, 0)
	}
	if err == nil && noNewPrivs == "true" {
		err = unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0)
	}
	if err == nil {
		err = unix.Chdir(dir)
		for errors.Is(err, unix.EINTR) {
			err = unix.Chdir(dir)
		}
		if errors.Is(err, unix.ENOENT) {
			err = unix.ENOTDIR
		}
	}
	if err == nil {
		var missing *execError
		if program, err = lookPath(program, envValue(env, "PATH"), dir); errors.As(err, &missing) {
			err = unix.EACCES
			if missing.code == 127 {
				err = unix.ENOENT
			}
		}
	}
	if err == nil {
		awaitForeground()
		err = unix.Exec(program, argv, env)
		for errors.Is(err, unix.EINTR) {
			err = unix.Exec(program, argv, env)
		}
	}
	if _, ok := err.(unix.Errno); !ok {
		fmt.Fprintln(os.Stderr, "start in the helper:", err)
	}
	return execFailed(status, err)
}

// awaitForeground waits, on a terminal, until enterSlot put this process
// group in its foreground: a program that read the terminal before would
// be stopped.
func awaitForeground() {
	for deadline := time.Now().Add(startupTimeout); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if pgrp, err := unix.IoctlGetInt(0, unix.TIOCGPGRP); err != nil || pgrp == unix.Getpgrp() {
			return
		}
	}
}

func readSlotView(path string) (slotView, error) {
	var view slotView
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &view)
	}
	return view, err
}

// mount makes the calling process's mount namespace the slot's: nothing it
// mounts reaches the VM's, and the slot's own /proc shows its PID
// namespace.
func (v slotView) mount() error {
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return err
	}
	sources, dirs := make([]int, len(v.Binds)), make([]bool, len(v.Binds))
	for i, b := range v.Binds {
		fd, err := unix.OpenTree(unix.AT_FDCWD, b.Source, unix.OPEN_TREE_CLONE|unix.OPEN_TREE_CLOEXEC)
		if err != nil {
			return fmt.Errorf("take %s: %w", b.Source, err)
		}
		var st unix.Stat_t
		if err = unix.Fstat(fd, &st); err != nil {
			return fmt.Errorf("take %s: %w", b.Source, err)
		}
		sources[i], dirs[i] = fd, st.Mode&unix.S_IFMT == unix.S_IFDIR
	}
	if err := unix.MountSetattr(unix.AT_FDCWD, "/", unix.AT_RECURSIVE, &unix.MountAttr{Attr_set: unix.MOUNT_ATTR_RDONLY}); err != nil {
		return fmt.Errorf("make the VM read-only to the helper: %w", err)
	}
	for _, mask := range v.Masks {
		info, err := os.Lstat(mask)
		if err != nil {
			return err
		}
		if info.IsDir() {
			err = unix.Mount("tmpfs", mask, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "size=64k,mode=0555")
		} else {
			err = unix.Mount(os.DevNull, mask, "", unix.MS_BIND, "")
		}
		if err != nil {
			return fmt.Errorf("hide %s: %w", mask, err)
		}
	}
	for i, b := range v.Binds {
		if err := ensureTarget(b.Target, dirs[i]); err != nil {
			return targetError(os.Stderr, b.Target, err)
		}
		if err := unix.MoveMount(sources[i], "", unix.AT_FDCWD, b.Target, unix.MOVE_MOUNT_F_EMPTY_PATH); err != nil {
			return fmt.Errorf("mount %s at %s: %w", b.Source, b.Target, err)
		}
		_ = unix.Close(sources[i])
		if b.ReadOnly {
			if err := unix.Mount("", b.Target, "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY, ""); err != nil {
				return fmt.Errorf("make %s read-only: %w", b.Target, err)
			}
		}
	}
	if err := unix.Mount("proc", "/proc", "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		return fmt.Errorf("mount the helper's /proc: %w", err)
	}
	return nil
}

func targetError(stderr io.Writer, path string, err error) error {
	// execFailed sends only a bare errno over the status pipe.
	if errors.Is(err, unix.EROFS) {
		_, _ = fmt.Fprintf(stderr, "start in the helper: make %s: %v\n", path, err)
		return unix.EROFS
	}
	return fmt.Errorf("make %s: %w", path, err)
}
