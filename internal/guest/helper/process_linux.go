package helper

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acpkeeper"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"golang.org/x/sys/unix"
)

// defaultPath is the PATH Docker gives a container whose image sets none.
const defaultPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// startupTimeout bounds how long a process started through the helper
// binary may take to execute its program. Tests shorten it.
var startupTimeout = 10 * time.Second

// maxExited is how many exited processes keep their record and output for
// a late reader, besides the main process, which always does. A record
// whose exit or output a caller has not read yet stays until maxKept later
// exits.
const (
	maxExited = 32
	maxKept   = 4 * maxExited
)

var (
	errInvalid = errors.New("invalid process")
	errExists  = errors.New("process ID was already used")
	errFull    = fmt.Errorf("the VM has been given the %d process IDs a bare VM takes", guest.MaxBareProcesses)
	errPaused  = errors.New("the session is paused")
	errUnknown = errors.New("no such process")
	errExited  = errors.New("process exited")
	errNoInput = errors.New("process input is closed")
	errNoTerm  = errors.New("process has no terminal")
	// errNotCommand is a stop of a process that has no cgroup of its own in
	// the helper the stop names.
	errNotCommand = errors.New("no command of this helper with a cgroup of its own")
	// errSlowStart is a program the helper stopped waiting for and killed
	// before it ran, as in a guest short of CPU or still loading its memory.
	errSlowStart = errors.New("the program did not start")
)

// execError is a program that could not be executed; code is 126 or 127.
type execError struct {
	code int
	err  error
}

func (e *execError) Error() string { return e.err.Error() }

type process struct {
	id       string
	pid      int
	terminal *os.File
	stdinMu  sync.Mutex
	stdin    *os.File
	stdout   *output
	stderr   *output
	done     chan struct{}
	code     int
	// reported is set once a caller has been told the exit.
	reported atomic.Bool
	exit     uint64
	// conn is a connection to a Unix socket (connect): stdin is the same
	// file, which its output also reads, and there is no PID.
	conn *os.File
	// group is the cgroup of a helper's command that has one of its own.
	group *commandGroup
}

// commandGroup is the cgroup of one command of the helper owner. A test
// stands in for it with a dir of nil.
type commandGroup struct {
	owner *slot
	dir   *os.File
	// ask sends every process in the cgroup SIGTERM.
	ask func()
	// frozen reports whether the cgroup is frozen, where a process that
	// handles SIGTERM acts on it only once thawed.
	frozen func() bool
	// kill ends every process in the cgroup, also in a frozen one.
	kill func() error
	// populated reports whether a process is left in it.
	populated func() (bool, error)
	// remove fails while one is.
	remove func() error
}

// commandAsked bounds how long stop waits for a command's processes to
// end on SIGTERM before it kills them or, in a frozen cgroup, gives up,
// and commandStopped how long it waits after the kill. Together they stay
// under the server's limit for the call (vm.helperExecStop). Tests
// shorten them.
var (
	commandAsked   = 2 * time.Second
	commandStopped = 5 * time.Second
)

// settled reports that no caller has more to read of p: its exit was
// reported and both streams were read to their end.
func (p *process) settled() bool {
	return p.reported.Load() && p.stdout.drained() && p.stderr.drained()
}

// processes is the helper's process table. The helper reaps every child,
// its own and orphans, so it never waits on one process: a spawn holds mu
// from fork until the child is in forked, and reap takes mu before it
// waits, so no exit is collected before its process is known.
type processes struct {
	mu    sync.Mutex
	byID  map[string]*process
	byPID map[int]*process
	// forked holds the children whose spawn waits, without mu, for them to
	// execute their program: reap leaves the exit of one here.
	forked map[int]*forked
	// sessionStarts counts the forked children of the session.
	sessionStarts int
	exited        []string
	// exits counts the exits retire saw; a process's exit is its count then.
	exits uint64
	// cgroup is the directory every spawned process starts in, nil for none.
	cgroup *os.File
	// mainExited, when set, runs once the main process exited.
	mainExited func()
	// sessionFrozen refuses session processes while FreezeSession holds the
	// session: one forked into a frozen cgroup never reaches exec.
	sessionFrozen bool
	// bare is the table of a bare VM: no record is forgotten, so an ID
	// stays used and its output stays readable for the VM's life, and
	// kept counts the IDs taken, beside the main process's.
	bare bool
	kept int
	// left are the cgroups of ended commands that still held a process.
	left []*commandGroup
}

// forked is a child between its fork and its program's start.
type forked struct {
	exited bool
	status unix.WaitStatus
}

// refuseSessionSpawns sets sessionFrozen once no session process is still
// starting, which it waits for only until ctx ends.
func (t *processes) refuseSessionSpawns(ctx context.Context) error {
	for {
		t.mu.Lock()
		if t.sessionStarts == 0 {
			t.sessionFrozen = true
			t.mu.Unlock()
			return nil
		}
		t.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (t *processes) allowSessionSpawns() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sessionFrozen = false
}

func newProcesses(cgroup *os.File) *processes {
	return &processes{byID: map[string]*process{}, byPID: map[int]*process{}, forked: map[int]*forked{}, cgroup: cgroup}
}

// spawnSpec is a guest.ProcessSpec with the helper's own options: log sends
// both output streams to a file instead of the process's buffers; root runs
// the process chrooted there, with an absolute program in it; cgroup starts
// it in that cgroup instead of the session's; newIPC gives it an IPC
// namespace of its own; passed is a file the program inherits as fd 5;
// namespaces are more clone flags; slot is the view file of the helper the
// process belongs to, which it runs in the namespaces of, and owner that
// helper; group is the cgroup of its own the process starts in.
type spawnSpec struct {
	guest.ProcessSpec
	log    *os.File
	passed *os.File
	// cgroup, when set, is the directory the process starts in instead of
	// the session cgroup.
	cgroup     *os.File
	root       string
	newIPC     bool
	namespaces uintptr
	slot       string
	owner      *slot
	group      *commandGroup
}

// inSession reports a process of the session: in its cgroup, or in one
// inside it, as the browser's, which a frozen session holds too.
func (s spawnSpec) inSession() bool {
	return s.cgroup == nil || strings.HasPrefix(s.cgroup.Name(), "/sys/fs/cgroup"+sessionCgroupParent+"/")
}

func (t *processes) spawn(spec spawnSpec) (*process, error) {
	if err := checkSpec(spec.ProcessSpec); err != nil {
		return nil, fmt.Errorf("%w: %w", errInvalid, err)
	}
	cred, home, err := credential(spec.User)
	if err != nil {
		return nil, err
	}
	env := withDefaults(spec.Env, home, spec.TTY != nil)
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.byID[spec.ID]; ok {
		return nil, errExists
	}
	counted := t.bare && spec.ID != guest.MainID
	if counted && t.kept >= guest.MaxBareProcesses {
		return nil, errFull
	}
	if t.sessionFrozen && spec.inSession() {
		return nil, errPaused
	}
	// From here the ID is in the table, whatever becomes of its program.
	if counted {
		t.kept++
	}
	p := &process{
		id: spec.ID, done: make(chan struct{}), group: spec.group,
		stdout: newOutput(spec.Lossless), stderr: newOutput(spec.Lossless),
	}
	dir := cmp.Or(spec.Dir, "/")
	program, err := lookPath(spec.Argv[0], envValue(env, "PATH"), dir)
	if spec.root != "" {
		program = spec.Argv[0]
		err = nil
		if !filepath.IsAbs(program) {
			err = &execError{code: 127, err: fmt.Errorf("%s: a program in another root must be an absolute path", program)}
		} else if execErr := executable(filepath.Join(spec.root, program)); execErr != nil {
			err = execErr
		}
	}
	// A helper's program and working directory are looked up where it
	// runs, in its own view of the VM.
	if spec.slot != "" {
		program, err = spec.Argv[0], nil
	} else if info, statErr := os.Stat(filepath.Join(spec.root, dir)); err == nil && (statErr != nil || !info.IsDir()) {
		err = &execError{code: 126, err: fmt.Errorf("working directory %s: %w", dir, cmp.Or[error](statErr, syscall.ENOTDIR))}
	}
	var early *forked
	if err == nil {
		// Taken before start waits without mu.
		t.byID[p.id] = p
		early, err = t.start(p, spec, program, dir, env, cred)
	}
	if err != nil {
		var failed *execError
		switch {
		case errors.As(err, &failed):
		case errors.Is(err, syscall.ENOENT):
			failed = &execError{code: 127, err: err}
		default:
			failed = &execError{code: 126, err: err}
		}
		p.code = failed.code
		p.reported.Store(true)
		p.stdout.close()
		p.stderr.close()
		close(p.done)
		t.byID[p.id] = p
		t.retire(p)
		return nil, failed
	}
	t.byPID[p.pid] = p
	if early.exited {
		t.collect(p, early.status)
	}
	return p, nil
}

// start forks p and waits for its program to start, without mu, so that a
// slow start holds up no other process; the record it returns says whether
// the program has exited since. p's ends of the pipes or terminal are the
// only ones the helper keeps; the child's are closed once it runs. A log
// stays its caller's: the git service's is PID 1's stderr
// (docs/vm-guest.md#boot).
func (t *processes) start(p *process, spec spawnSpec, program, dir string, env []string, cred *syscall.Credential) (*forked, error) {
	attr := &syscall.SysProcAttr{Setsid: true, Credential: cred}
	if cgroup := cmp.Or(spec.cgroup, t.cgroup); cgroup != nil {
		attr.UseCgroupFD, attr.CgroupFD = true, int(cgroup.Fd())
	}
	if spec.newIPC {
		attr.Cloneflags |= syscall.CLONE_NEWIPC
	}
	attr.Cloneflags |= spec.namespaces
	var child []*os.File
	defer func() {
		for _, f := range child {
			if f != spec.log {
				_ = f.Close()
			}
		}
	}()
	var stdoutR, stderrR *os.File
	switch {
	case spec.log != nil:
		null, err := os.Open(os.DevNull)
		if err != nil {
			return nil, err
		}
		child = []*os.File{null, spec.log, spec.log}
	case spec.TTY != nil:
		master, slave, err := acpkeeper.OpenPTY(cred)
		if err != nil {
			return nil, err
		}
		child = []*os.File{slave, slave, slave}
		if err := resize(master, *spec.TTY); err != nil {
			_ = master.Close()
			return nil, err
		}
		attr.Setctty = true
		p.terminal, p.stdin, stdoutR = master, master, master
	default:
		stdinR, stdinW, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		child = append(child, stdinR)
		p.stdin = stdinW
		var outW, errW *os.File
		if stdoutR, outW, err = os.Pipe(); err == nil {
			child = append(child, outW)
			if stderrR, errW, err = os.Pipe(); err == nil {
				child = append(child, errW)
			}
		}
		if err != nil {
			for _, f := range []*os.File{stdinW, stdoutR, stderrR} {
				if f != nil {
					_ = f.Close()
				}
			}
			return nil, err
		}
	}
	var pid int
	born := &forked{}
	execStatus, statusW, err := os.Pipe()
	if err == nil {
		defer func() { _ = execStatus.Close() }()
		var environ *os.File
		if environ, err = environment(env); err == nil {
			argv := append([]string{"cloudfield-internal", "guest", startArg, strconv.FormatBool(spec.NoNewPrivileges), dir, program}, spec.Argv...)
			if spec.root != "" {
				uid, gid := os.Getuid(), os.Getgid()
				if cred != nil {
					uid, gid = int(cred.Uid), int(cred.Gid)
				}
				attr.Credential = nil
				attr.Cloneflags |= syscall.CLONE_NEWNS
				argv = append([]string{"cloudfield-internal", "guest", enterRootArg, spec.root, strconv.Itoa(uid), strconv.Itoa(gid), dir, program}, spec.Argv...)
			}
			if spec.slot != "" {
				uid, gid := os.Getuid(), os.Getgid()
				if cred != nil {
					uid, gid = int(cred.Uid), int(cred.Gid)
				}
				attr.Credential = nil
				attr.Cloneflags |= syscall.CLONE_NEWNS
				argv = append([]string{
					"cloudfield-internal", "guest", slotEnterArg, spec.slot, strconv.Itoa(uid), strconv.Itoa(gid), slotGroups(cred),
					strconv.FormatBool(spec.NoNewPrivileges), dir, program,
				}, spec.Argv...)
			}
			fds := make([]uintptr, 0, len(child)+3)
			for _, f := range append(child, statusW, environ) {
				fds = append(fds, f.Fd())
			}
			if spec.passed != nil {
				fds = append(fds, spec.passed.Fd())
			}
			// Go's exec is a raw system call, so the runtime's preemption
			// signal cuts a trampoline's execve that waits on the file
			// service for over 10 ms, and cuts every retry again.
			pid, err = syscall.ForkExec("/proc/self/exe", argv, &syscall.ProcAttr{
				Dir: "/", Env: []string{"GODEBUG=asyncpreemptoff=1"}, Files: fds, Sys: attr,
			})
			_ = environ.Close()
		}
		_ = statusW.Close()
		if err == nil {
			session := spec.inSession()
			t.forked[pid] = born
			if session {
				t.sessionStarts++
			}
			t.mu.Unlock()
			err = trampolineResult(execStatus)
			t.mu.Lock()
			delete(t.forked, pid)
			if session {
				t.sessionStarts--
			}
			// Only reap, under mu, releases the pid, so one it has not
			// collected is still the child's: a program that did not start
			// in time must not start later.
			if err != nil && !born.exited {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	}
	if err != nil {
		for _, f := range []*os.File{p.stdin, stdoutR, stderrR} {
			if f != nil {
				_ = f.Close()
			}
		}
		p.stdin, p.terminal = nil, nil
		return nil, fmt.Errorf("start %s: %w", program, err)
	}
	p.pid = pid
	if stdoutR != nil {
		go p.stdout.pump(stdoutR, p.done)
	} else {
		p.stdout.close()
	}
	if stderrR != nil {
		go p.stderr.pump(stderrR, p.done)
	} else {
		p.stderr.close()
	}
	return born, nil
}

// startMarker is the first byte the helper binary writes to its status
// pipe: an end without it means the helper binary died before it ran.
const startMarker = '+'

// trampolineResult is how the helper binary's exec of the program ended:
// its status pipe gets startMarker, then closes on a successful exec and
// carries the errno of a failed one.
func trampolineResult(status *os.File) error {
	if err := status.SetReadDeadline(time.Now().Add(startupTimeout)); err != nil {
		return err
	}
	out, err := io.ReadAll(io.LimitReader(status, 32))
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return fmt.Errorf("%w within %s", errSlowStart, startupTimeout)
	}
	if err != nil {
		return fmt.Errorf("wait for the program to start: %w", err)
	}
	reply, ran := bytes.CutPrefix(out, []byte{startMarker})
	if !ran {
		return errors.New("the helper binary ended before it started the program")
	}
	if len(reply) == 0 {
		return nil
	}
	errno, err := strconv.Atoi(string(reply))
	if err != nil {
		return fmt.Errorf("the program's start reported %q", reply)
	}
	return syscall.Errno(errno)
}

// environment is a memfd with env separated by NULs, which the helper
// binary passes on to the program.
func environment(env []string) (*os.File, error) {
	fd, err := unix.MemfdCreate("environment", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "environment")
	if _, err = f.WriteString(strings.Join(env, "\x00")); err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func checkSpec(spec guest.ProcessSpec) error {
	switch {
	case spec.ID == "" || len(spec.ID) > 1024 || strings.ContainsRune(spec.ID, 0):
		return errors.New("process ID must be 1 to 1024 bytes without NUL")
	case len(spec.Argv) == 0 || spec.Argv[0] == "":
		return errors.New("command is required")
	case spec.Dir != "" && !filepath.IsAbs(spec.Dir):
		return errors.New("working directory must be absolute")
	case spec.TTY != nil && (spec.TTY.Cols == 0 || spec.TTY.Rows == 0):
		return errors.New("terminal dimensions must be at least 1")
	}
	for _, s := range append(slices.Clone(spec.Argv), spec.Env...) {
		if strings.ContainsRune(s, 0) {
			return errors.New("command and environment must not contain NUL")
		}
	}
	for _, kv := range spec.Env {
		if k, _, ok := strings.Cut(kv, "="); !ok || k == "" {
			return fmt.Errorf("environment entry %q is not KEY=VALUE", kv)
		}
	}
	return nil
}

// credential resolves "uid:gid", "uid" or "" (root) the way runc does: the
// home comes from the uid's passwd entry, when it has one, and so do the
// primary and supplementary groups unless the gid is given. A helper that
// is not root, as in tests, runs a process as itself without changing its
// credentials.
func credential(spec string) (*syscall.Credential, string, error) {
	uidText, gidText, hasGID := strings.Cut(cmp.Or(spec, "0"), ":")
	uid, err := strconv.ParseUint(uidText, 10, 32)
	if err != nil {
		return nil, "", fmt.Errorf("%w: user %q is not a numeric uid:gid", errInvalid, spec)
	}
	home, gid, groups := "/", uint64(0), []uint32(nil)
	if u, lookupErr := user.LookupId(uidText); lookupErr == nil {
		home = cmp.Or(u.HomeDir, "/")
		gid, _ = strconv.ParseUint(u.Gid, 10, 32)
		ids, _ := u.GroupIds()
		for _, id := range ids {
			if g, parseErr := strconv.ParseUint(id, 10, 32); parseErr == nil && !hasGID {
				groups = append(groups, uint32(g))
			}
		}
	}
	if hasGID {
		if gid, err = strconv.ParseUint(gidText, 10, 32); err != nil {
			return nil, "", fmt.Errorf("%w: user %q is not a numeric uid:gid", errInvalid, spec)
		}
	}
	if os.Getuid() != 0 && int(uid) == os.Getuid() && int(gid) == os.Getgid() {
		return nil, home, nil
	}
	return &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: groups}, home, nil
}

// withDefaults adds what Docker adds to a process environment that lacks
// it: HOME, PATH, and TERM on a terminal.
func withDefaults(env []string, home string, tty bool) []string {
	env = slices.Clone(env)
	for _, kv := range [][2]string{{"HOME", home}, {"PATH", defaultPath}, {"TERM", "xterm"}} {
		if kv[0] == "TERM" && !tty {
			continue
		}
		if !slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, kv[0]+"=") }) {
			env = append(env, kv[0]+"="+kv[1])
		}
	}
	return env
}

func envValue(env []string, key string) string {
	for _, kv := range slices.Backward(env) {
		if k, v, _ := strings.Cut(kv, "="); k == key {
			return v
		}
	}
	return ""
}

// lookPath finds name on the process's PATH, not the helper's, and a
// relative name in the process's working directory, dir.
func lookPath(name, path, dir string) (string, error) {
	if strings.Contains(name, "/") {
		if !filepath.IsAbs(name) {
			name = filepath.Join(dir, name)
		}
		return name, executable(name)
	}
	// A match that cannot run is the answer when nothing later on PATH can.
	var denied error
	for _, d := range filepath.SplitList(path) {
		candidate := filepath.Join(cmp.Or(d, "."), name)
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(dir, candidate)
		}
		err := executable(candidate)
		if err == nil {
			return candidate, nil
		}
		var failed *execError
		if denied == nil && errors.As(err, &failed) && failed.code == 126 {
			denied = err
		}
	}
	if denied != nil {
		return "", denied
	}
	return "", &execError{code: 127, err: fmt.Errorf("%s: executable file not found in $PATH", name)}
}

func executable(name string) error {
	info, err := os.Stat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return &execError{code: 127, err: fmt.Errorf("%s: no such file or directory", name)}
	case err != nil:
		return &execError{code: 126, err: err}
	case info.IsDir() || info.Mode()&0o111 == 0:
		return &execError{code: 126, err: fmt.Errorf("%s: permission denied", name)}
	}
	return nil
}

// reap collects every exited child, recording the code of the ones the
// helper spawned.
func (t *processes) reap() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for {
		var ws unix.WaitStatus
		pid, err := unix.Wait4(-1, &ws, unix.WNOHANG, nil)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil || pid <= 0 {
			return
		}
		if born := t.forked[pid]; born != nil {
			born.exited, born.status = true, ws
			continue
		}
		if p := t.byPID[pid]; p != nil {
			t.collect(p, ws)
		}
	}
}

// collect records the exit of p, which is in byPID. Caller holds mu.
func (t *processes) collect(p *process, ws unix.WaitStatus) {
	delete(t.byPID, p.pid)
	p.code = ws.ExitStatus()
	if ws.Signaled() {
		p.code = 128 + int(ws.Signal())
	}
	close(p.done)
	t.retire(p)
	if p.group != nil {
		go t.release(p.group)
	}
	if p.id == guest.MainID && t.mainExited != nil {
		go t.mainExited()
	}
	// A write blocked on a pipe its descendants still hold keeps the
	// lock until its deadline, so this must not wait for it.
	go func() { _ = p.closeInput() }()
}

// retire lists p as exited and keeps the newest maxExited exited processes.
// An older one is forgotten once no caller still reads it, or once maxKept
// processes exited after it, read or not; the output of an older one that
// was read to its end is dropped at once. The main process is never
// forgotten.
func (t *processes) retire(p *process) {
	if p.id == guest.MainID {
		return
	}
	t.exits++
	p.exit = t.exits
	if t.bare {
		return
	}
	t.exited = append(t.exited, p.id)
	older := len(t.exited) - maxExited
	kept := t.exited[:0]
	for i, id := range t.exited {
		old := t.byID[id]
		switch {
		case i >= older:
		case old == nil:
			continue
		case old.settled() || t.exits-old.exit >= maxKept:
			// Closing the output also ends a pump still waiting for a
			// reader of lossless output, which no one can attach to any
			// more, and so the writer behind it.
			old.stdout.close()
			old.stderr.close()
			delete(t.byID, id)
			continue
		default:
			old.stdout.release()
			old.stderr.release()
		}
		kept = append(kept, id)
	}
	t.exited = kept
}

// forget drops p once it exited, so its ID can be used again. A later
// process under that ID stays, and nothing of p's is left among the exited
// that retire would take for it.
func (t *processes) forget(p *process) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.byID[p.id] != p || !p.exited() {
		return
	}
	p.stdout.close()
	p.stderr.close()
	delete(t.byID, p.id)
	t.exited = slices.DeleteFunc(t.exited, func(id string) bool { return id == p.id })
}

func (t *processes) get(id string) (*process, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.byID[id]
	if p == nil {
		return nil, errUnknown
	}
	return p, nil
}

// signal sends sig to a running process. Its PID cannot name another
// process yet: only reap, which holds the same lock, releases it.
func (t *processes) signal(id string, sig syscall.Signal) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.byID[id]
	switch {
	case p == nil:
		return errUnknown
	case t.byPID[p.pid] != p:
		return errExited
	}
	return unix.Kill(p.pid, sig)
}

// release removes the cgroup g and those of earlier commands, each once no
// process is left in it: a command that ended on its own may have left one
// running.
func (t *processes) release(g *commandGroup) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.left = slices.DeleteFunc(append(t.left, g), func(c *commandGroup) bool { return c.remove() == nil })
}

// stop ends every process of the command id of the helper owner and waits,
// without mu, until none is left. It asks first, so a git among them
// removes the lock files it holds, and kills what is left after
// commandAsked. What is left in a frozen cgroup is not killed: a git there
// removes its lock files once thawed, and the caller is told the stop is
// not confirmed. It reaches only what is in the cgroup the command was
// started in for that helper. A spawn puts its record in the table and
// forks its child into the cgroup under one hold of mu, so a record found
// here has its child in the cgroup. An ID with no record gets an exited
// one, so its spawn, if it comes, starts nothing.
func (t *processes) stop(ctx context.Context, owner *slot, id string) error {
	t.mu.Lock()
	p := t.byID[id]
	if p == nil {
		p = &process{id: id, done: make(chan struct{}), code: 128 + int(syscall.SIGKILL), stdout: newOutput(false), stderr: newOutput(false)}
		p.reported.Store(true)
		p.stdout.close()
		p.stderr.close()
		close(p.done)
		t.byID[id] = p
		t.retire(p)
		t.mu.Unlock()
		return nil
	}
	if p.group == nil || p.group.owner != owner {
		t.mu.Unlock()
		return fmt.Errorf("%w: %s", errNotCommand, id)
	}
	t.mu.Unlock()
	ended := func(limit time.Duration) (bool, error) {
		wait, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		for {
			left, readErr := p.group.populated()
			if readErr != nil || !left && p.exited() {
				return readErr == nil, readErr
			}
			select {
			case <-wait.Done():
				return false, nil
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	p.group.ask()
	done, err := ended(commandAsked)
	if err == nil && !done {
		if p.group.frozen() {
			return fmt.Errorf("processes of %s were asked to end while frozen and did not within %s: %w", id, commandAsked, os.ErrDeadlineExceeded)
		}
		if err = p.group.kill(); err == nil {
			done, err = ended(commandStopped)
		}
	}
	switch {
	case err != nil:
		return fmt.Errorf("stop %s: %w", id, err)
	case !done:
		return fmt.Errorf("processes of %s did not end within %s of being killed: %w", id, commandStopped, os.ErrDeadlineExceeded)
	}
	return nil
}

func (p *process) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// write writes b to the process's input until ctx ends; a deadline or a
// cancellation interrupts the write without closing the input.
func (p *process) write(ctx context.Context, b []byte) (int, error) {
	p.stdinMu.Lock()
	defer p.stdinMu.Unlock()
	stdin := p.stdin
	if stdin == nil {
		return 0, errNoInput
	}
	deadline, _ := ctx.Deadline()
	if err := stdin.SetWriteDeadline(deadline); err != nil {
		return 0, err
	}
	// A cancellation that already started must end before the next write
	// sets its own deadline.
	cancelled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = stdin.SetWriteDeadline(time.Now())
		close(cancelled)
	})
	n, err := stdin.Write(b)
	if !stop() {
		<-cancelled
	}
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	return n, err
}

func (p *process) closeInput() error {
	p.stdinMu.Lock()
	defer p.stdinMu.Unlock()
	if p.terminal != nil {
		return errNoTerm
	}
	if p.stdin == nil {
		return nil
	}
	var err error
	if p.conn != nil {
		err = shutdownWrite(p.stdin)
	} else {
		err = p.stdin.Close()
	}
	p.stdin = nil
	return err
}

func (p *process) resize(size guest.Size) error {
	if p.terminal == nil {
		return errNoTerm
	}
	return resize(p.terminal, size)
}

// resize goes through the master's raw descriptor: Fd would switch the
// master to blocking mode and end its deadlines.
func resize(master *os.File, size guest.Size) error {
	raw, err := master.SyscallConn()
	if err != nil {
		return err
	}
	var ioctlErr error
	err = raw.Control(func(fd uintptr) {
		ioctlErr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{Row: size.Rows, Col: size.Cols})
	})
	return errors.Join(err, ioctlErr)
}
