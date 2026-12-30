//go:build linux

package devexec

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// A repeated hang-up waits long enough for a shell's exit work, which a
// second SIGHUP cuts short, and then comes every hangUpRepeat.
const (
	finalDrain        = 250 * time.Millisecond
	firstHangUpRepeat = 2 * time.Second
	hangUpRepeat      = 500 * time.Millisecond
)

type controlCall struct {
	request   Request
	response  chan State
	delivered chan struct{}
}

func (c controlCall) reply(state State) {
	c.response <- state
	<-c.delivered
}

// Tests set reapTimeout to zero to stand in for a supervisor that gets no CPU
// between the SIGKILL and its next kill tick.
var reapTimeout = ReapTimeout

// Run owns exactly one child process group. With tty, the child inherits
// Docker's real terminal and becomes its foreground process group, so
// terminal-generated signals, job control and ioctl geometry all reach the
// actual application. Without tty, the child inherits the helper's stdio pipes
// and has no controlling terminal.
// This must run in a dedicated helper process: subreaping and signal handling
// are process-wide properties, not appropriate for the Cloudfield server itself.
func Run(key, claim string, tty bool, argv []string) (int, error) {
	if key == "" || len(key) > 1024 || strings.ContainsRune(key, 0) || claim == "" || len(claim) > 1024 || len(argv) == 0 || argv[0] == "" {
		return 125, errors.New("creation key, claim identity and command are required")
	}
	// Linux parent-death signals track the creating OS thread, not the Go
	// process. Keep that thread alive until the owned children have ended.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if tty {
		if _, err := unix.IoctlGetTermios(int(os.Stdin.Fd()), unix.TCGETS); err != nil {
			return 125, fmt.Errorf("owned command requires an inherited PTY: %w", err)
		}
	}
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		return 125, fmt.Errorf("enable descendant reaping: %w", err)
	}
	if _, err := childrenOf(os.Getpid()); err != nil {
		return 125, fmt.Errorf("discover owned descendants: %w", err)
	}
	group, err := controlGroup()
	if err != nil {
		return 125, err
	}
	// The owned command does not inherit it.
	if err = os.Unsetenv(ControlGroupEnv); err != nil {
		return 125, err
	}
	if err = os.Mkdir(stateDir(key), 0o700); err != nil {
		return 125, fmt.Errorf("reserve single-use execution identity: %w", err)
	}
	socket := ControlSocket(key)
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return 125, err
	}
	defer func() { _ = listener.Close() }()
	// The group may enter, not list or change, the directory, and connect
	// to the socket.
	if err = errors.Join(shareWith(stateDir(key), group, 0o710), shareWith(socket, group, 0o660)); err != nil {
		return 125, fmt.Errorf("share execution control with gid %d: %w", group, err)
	}
	calls := make(chan controlCall)
	done := make(chan struct{})
	defer close(done)
	go serveControl(listener, calls, done)

	signals := make(chan os.Signal, 16)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGWINCH, syscall.SIGCHLD)
	defer signal.Stop(signals)
	state := State{CreationKey: key, ClaimToken: claim}
	startup := time.NewTimer(StartupTimeout)
	defer startup.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	var child *exec.Cmd
	var stopAt time.Time
	var killDeadline time.Time
	var killing, draining bool
	var rootReaped bool
	var rootCode int
	var nextHangUp time.Time

	finish := func(code int, cause error) (int, error) {
		state.Running, state.Exited, state.ExitCode = false, true, &code
		if cause != nil {
			state.Error = cause.Error()
		}
		return code, errors.Join(cause, saveState(state, group))
	}
	beginKill := func() error {
		if killing || child == nil {
			return nil
		}
		// The group leader is deliberately not reaped until after this kill.
		// Its PID therefore cannot have been reused for an unrelated group.
		if err := unix.Kill(-child.Process.Pid, unix.SIGKILL); err != nil && !errors.Is(err, unix.ESRCH) {
			return err
		}
		killing = true
		killDeadline = time.Now().Add(reapTimeout - finalDrain)
		return nil
	}
	// Any infrastructure error after Start still cleans up our descendants.
	defer func() {
		if child != nil {
			if !rootReaped {
				_ = beginKill()
			}
			if killDeadline.IsZero() {
				killDeadline = time.Now().Add(reapTimeout)
			}
			for time.Now().Before(killDeadline) {
				_ = signalChildren(unix.SIGKILL)
				var status unix.WaitStatus
				pid, waitErr := unix.Wait4(-1, &status, unix.WNOHANG, nil)
				if errors.Is(waitErr, unix.ECHILD) {
					break
				}
				if waitErr != nil && !errors.Is(waitErr, unix.EINTR) {
					break
				}
				if pid == 0 {
					time.Sleep(20 * time.Millisecond)
				}
			}
			_ = child.Process.Release()
		}
	}()

	for {
		select {
		case call := <-calls:
			req := call.request
			response := state
			if req.ClaimToken != claim || req.ExecID == "" || (state.ExecID != "" && state.ExecID != req.ExecID) {
				response.Error = "execution identity mismatch"
				call.reply(response)
				continue
			}
			switch req.Action {
			case "claim":
				// Binds the execution id before start, so the caller can
				// record an identity that status and stop answer to.
				state.ExecID = req.ExecID
				response = state
			case "start":
				if child != nil {
					response.Error = "execution creation key has already been used"
					break
				}
				state.ExecID = req.ExecID
				child = exec.Command(argv[0], argv[1:]...)
				child.Stdin, child.Stdout, child.Stderr = os.Stdin, os.Stdout, os.Stderr
				child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
				if tty {
					child.SysProcAttr.Foreground, child.SysProcAttr.Ctty = true, int(os.Stdin.Fd())
				}
				if err := child.Start(); err != nil {
					child = nil
					code := 126
					if errors.Is(err, os.ErrNotExist) || errors.Is(err, exec.ErrNotFound) {
						code = 127
					}
					_, saveErr := finish(code, err)
					call.reply(state)
					return code, saveErr
				}
				startup.Stop()
				state.Running = true
				if err := saveState(state, group); err != nil {
					response = state
					response.Error = err.Error()
					call.reply(response)
					return 125, err
				}
				response = state
			case "status":
				response = state
			case "stop":
				if req.GraceMillis < 0 || req.GraceMillis > 60000 {
					response.Error = "stop grace must be between 0 and 60000 milliseconds"
					break
				}
				if child == nil {
					state.ExecID = req.ExecID
					code, err := finish(125, nil)
					call.reply(state)
					return code, err
				}
				deadline := time.Now().Add(time.Duration(req.GraceMillis) * time.Millisecond)
				if stopAt.IsZero() || deadline.Before(stopAt) {
					stopAt = deadline
				}
				if !killing {
					// Stopping a terminal hangs it up: an interactive shell
					// ignores SIGTERM, exits on SIGHUP and passes the hang-up
					// on to its jobs.
					stopSignals := []unix.Signal{unix.SIGTERM}
					if tty {
						stopSignals = []unix.Signal{unix.SIGHUP, unix.SIGTERM}
					}
					for _, sig := range stopSignals {
						if err := unix.Kill(-child.Process.Pid, sig); err != nil && !errors.Is(err, unix.ESRCH) {
							response.Error = err.Error()
							break
						}
					}
					if tty && nextHangUp.IsZero() {
						nextHangUp = time.Now().Add(firstHangUpRepeat)
					}
				}
			default:
				response.Error = "unknown execution control operation"
			}
			call.reply(response)
		case received := <-signals:
			if received == syscall.SIGCHLD {
				if child != nil && !killing {
					if err := reapAdopted(child.Process.Pid); err != nil {
						return 125, err
					}
				}
				continue
			}
			if received == syscall.SIGWINCH && child == nil {
				continue
			}
			if child == nil {
				return finish(128+int(received.(syscall.Signal)), nil)
			}
			if !killing {
				_ = unix.Kill(-child.Process.Pid, received.(syscall.Signal))
			}
			if received != syscall.SIGWINCH && stopAt.IsZero() {
				stopAt = time.Now().Add(3 * time.Second)
			}
		case <-startup.C:
			if child == nil {
				return finish(125, errors.New("execution was not claimed before startup deadline"))
			}
		case <-tick.C:
			if child == nil {
				continue
			}
			if !killing {
				var info unix.Siginfo
				if err := unix.Waitid(unix.P_PID, child.Process.Pid, &info, unix.WEXITED|unix.WNOHANG|unix.WNOWAIT, nil); err != nil && !errors.Is(err, unix.EINTR) {
					return 125, fmt.Errorf("observe owned command exit: %w", err)
				}
				if info.Signo != 0 || (!stopAt.IsZero() && !time.Now().Before(stopAt)) {
					if err := beginKill(); err != nil {
						return 125, err
					}
				}
			}
			// Bash can lose a SIGHUP that lands just before it blocks on
			// input, so the hang-up repeats until the root exits.
			if !killing && !nextHangUp.IsZero() && !time.Now().Before(nextHangUp) {
				if err := unix.Kill(-child.Process.Pid, unix.SIGHUP); err != nil && !errors.Is(err, unix.ESRCH) {
					return 125, err
				}
				nextHangUp = time.Now().Add(hangUpRepeat)
			}
			if !killing {
				if err := reapAdopted(child.Process.Pid); err != nil {
					return 125, err
				}
				continue
			}
			// Subreaping adopts double-forked/session-detached descendants.
			// Only direct, unreaped children are signalled, so even a PID
			// recycled elsewhere in the container can never be targeted.
			if err := signalChildren(unix.SIGKILL); err != nil {
				return 125, err
			}
			for {
				var status unix.WaitStatus
				pid, err := unix.Wait4(-1, &status, unix.WNOHANG, nil)
				if errors.Is(err, unix.ECHILD) {
					if !rootReaped {
						return 125, errors.New("owned command exit status unavailable")
					}
					return finish(rootCode, nil)
				}
				if errors.Is(err, unix.EINTR) {
					continue
				}
				if err != nil {
					return 125, err
				}
				if pid == 0 {
					break
				}
				if pid == child.Process.Pid {
					rootReaped = true
					rootCode = status.ExitStatus()
					if status.Signaled() {
						rootCode = 128 + int(status.Signal())
					}
				}
			}
			if !time.Now().Before(killDeadline) {
				if draining {
					return 125, errors.New("owned descendants did not exit after SIGKILL")
				}
				// A delayed tick may first kill an escaped parent at the
				// deadline. Its children become ours on later ticks. Bound
				// this last wait even if more children keep appearing.
				draining = true
				killDeadline = time.Now().Add(finalDrain)
			}
		}
	}
}

func serveControl(listener net.Listener, calls chan<- controlCall, done <-chan struct{}) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		_ = conn.SetDeadline(time.Now().Add(StartupTimeout))
		var request Request
		if err := json.NewDecoder(io.LimitReader(conn, 16<<10)).Decode(&request); err == nil {
			call := controlCall{request: request, response: make(chan State, 1), delivered: make(chan struct{})}
			select {
			case calls <- call:
				select {
				case state := <-call.response:
					_ = json.NewEncoder(conn).Encode(state)
					close(call.delivered)
				case <-done:
					// A final response may have been queued just before exit.
					select {
					case state := <-call.response:
						_ = json.NewEncoder(conn).Encode(state)
						close(call.delivered)
					default:
					}
				}
			case <-done:
			}
		}
		_ = conn.Close()
	}
}

// Children are found by parent PID because kernels built without
// CONFIG_PROC_CHILDREN have no /proc/<pid>/task/<tid>/children.
func childrenOf(parent int) ([]int, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	want := strconv.Itoa(parent)
	var children []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		stat := filepath.Join("/proc", entry.Name(), "stat")
		data, err := os.ReadFile(stat)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ESRCH) {
			continue // It exited during enumeration.
		}
		if err != nil {
			return nil, err
		}
		// The command name may itself contain ") ", so parse after the last.
		end := strings.LastIndexByte(string(data), ')')
		fields := strings.Fields(string(data[end+1:]))
		if end < 0 || len(fields) < 2 {
			return nil, fmt.Errorf("parse %s: %q", stat, data)
		}
		if fields[1] == want {
			children = append(children, pid)
		}
	}
	return children, nil
}

// childExit is siginfo_t as waitid fills it for a child: x/sys/unix.Siginfo
// hides si_pid, which follows the pointer-aligned start of the union.
type childExit struct {
	signo, errno, code int32
	_                  [0]uintptr
	pid                int32
	_                  [124]byte
}

// reapBatch bounds the reaping done per SIGCHLD or tick, so that a flood of
// orphan exits cannot starve control calls and signals.
const reapBatch = 256

// Keep long-lived executions from accumulating orphaned zombies. The root is
// deliberately excluded: its unreaped PID pins the process-group identity.
// Peeking with WNOWAIT before reaping a named PID keeps it that way.
func reapAdopted(root int) error {
	for range reapBatch {
		var info childExit
		if err := unix.Waitid(unix.P_ALL, 0, (*unix.Siginfo)(unsafe.Pointer(&info)), unix.WEXITED|unix.WNOHANG|unix.WNOWAIT, nil); err != nil {
			if errors.Is(err, unix.ECHILD) || errors.Is(err, unix.EINTR) {
				return nil
			}
			return fmt.Errorf("find exited descendant: %w", err)
		}
		if info.pid == 0 || int(info.pid) == root {
			return nil
		}
		var status unix.WaitStatus
		if _, err := unix.Wait4(int(info.pid), &status, unix.WNOHANG, nil); err != nil && !errors.Is(err, unix.EINTR) {
			return fmt.Errorf("reap descendant %d: %w", info.pid, err)
		}
	}
	return nil
}

func signalChildren(signal unix.Signal) error {
	children, err := childrenOf(os.Getpid())
	if err != nil {
		return err
	}
	for _, pid := range children {
		// A descendant that gained privileges, such as through sudo, refuses
		// the signal; the reap deadline still bounds the wait for it.
		if err := unix.Kill(pid, signal); err != nil && !errors.Is(err, unix.ESRCH) && !errors.Is(err, unix.EPERM) {
			return err
		}
	}
	return nil
}
