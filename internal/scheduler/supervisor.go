package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/shellquote"
)

// The run directory is read-only inside the container.
const supervisorStateFile = "/tmp/aether-supervisor"

// Harness arguments stay positional parameters so argv can never become
// shell source. dir is the container path of the session directory.
func wrapTUICommand(dir string, argv []string) []string {
	return supervisorCommand(path.Join(dir, coordtransport.NextCommandName), supervisorStateFile, agentstatus.ReporterCommand, "", argv)
}

// wrapShell is wrapTUICommand for a terminal that starts as a login shell,
// with notice printed once above it.
func wrapShell(dir, notice string) []string {
	return supervisorCommand(path.Join(dir, coordtransport.NextCommandName), supervisorStateFile, agentstatus.ReporterCommand, notice, nil)
}

func supervisorCommand(nextFile, stateFile, reporter, notice string, argv []string) []string {
	script := "next_file=" + shellquote.Quote(nextFile) + "\nstate_file=" + shellquote.Quote(stateFile) + "\nreporter=" + shellquote.Quote(reporter) + "\n"
	if notice != "" {
		script += "notice=" + shellquote.Quote(notice) + "\n"
	}
	return append([]string{"/bin/sh", "-c", script + supervisorScript, "aether-run-supervisor"}, argv...)
}

// supervisorScript contract: SIGUSR1 and SIGUSR2 end the container with 0
// and 1 (a background run's turn outcome). SIGALRM ends the current child and
// runs the body of the next-command file, or a login shell when the body is
// empty; a second SIGALRM while the first is pending kills the child, and one
// after the file's nonce was consumed is ignored. The file's first line is
// "# <nonce>".
//
// The state file says what the terminal runs. The agent's command: no file,
// while the argv runs, or "<nonce> started", once a swap's body does. A login
// shell: anything else, which is "shell" when there was no argv, written
// before anything slow since no file reads as the agent running, "exited
// <status>" once the argv exited on its own, "<nonce> shell" after a swap
// with no body and "<nonce> exited <status>" once a swap's body exited on its
// own. The supervisor of an older server writes "<nonce> started" for a swap
// with no body too, and tells the server nothing.
//
// A command that exits on its own, with any status, is followed by a login
// shell: the supervisor calls the staged server binary, which tells the
// server to read the state, drains the terminal's input through
// TerminalChild, and prints one line just before the shell starts, so that
// what a person types after reading it reaches the shell. The drain follows
// every exit of the agent, a swap's included. It starts once the server's
// claim on the terminal for a typed write (typingCommand) is gone, or after
// 30 seconds: longer than a claim's longest hold, its read and release
// (terminalReadTimeout each) and the write (ptyhost stdinWriteTimeout), for
// a claim a server that stopped mid-write left behind.
//
// Every child is started through the staged server binary's TerminalChild
// where that binary has it, which one run of true through it tells.
//
// The supervisor's process id is in "<state file>.pid" for swapScript.
const supervisorScript = `exec 3<&0
echo $$ > "$state_file.pid"
if [ "$#" -gt 0 ]; then
	rm -f "$state_file"
else
	printf 'shell\n' > "$state_file"
fi
nl='
'
child=
child_signal=TERM
child_signaled=
pending_signal=
pending_status=
swap=
consumed=
interrupted=

end_child() {
	{ printf '%s\n' "$child" > "$state_file.ending"; } 2>/dev/null || :
	kill -"$child_signal" "$child" 2>/dev/null || :
}

forward_shutdown() {
	if [ -n "$child" ] && [ -z "$child_signaled" ]; then
		end_child
		child_signaled=1
	fi
}

request_shutdown() {
	interrupted=1
	if [ -z "$pending_signal" ]; then
		pending_signal=$1
		pending_status=$2
	fi
	forward_shutdown
}

request_swap() {
	interrupted=1
	requested=
	{ read -r requested < "$next_file"; } 2>/dev/null || :
	if [ "$requested" = "# $consumed" ]; then
		return
	fi
	if [ -n "$swap" ] && [ -n "$child" ]; then
		kill -KILL "$child" 2>/dev/null || :
		return
	fi
	swap=1
	if [ -n "$child" ]; then
		end_child
	fi
}

trap 'request_shutdown TERM 143' TERM
trap 'request_shutdown INT 130' INT
trap 'request_shutdown HUP 129' HUP
trap 'request_shutdown USR1 0' USR1
trap 'request_shutdown USR2 1' USR2
trap request_swap ALRM

terminal_child=
if "$reporter" "` + TerminalChildCommand + `" true </dev/null >/dev/null 2>&1; then
	terminal_child=1
	export ` + endingEnv + `="$state_file.ending"
fi

run_child() {
	child_signal=$1
	shift
	child_signaled=
	if [ -n "$pending_signal" ]; then
		exit "$pending_status"
	fi
	[ -z "$terminal_child" ] || set -- "$reporter" "` + TerminalChildCommand + `" "$@"
	{ : > "$state_file.ending"; } 2>/dev/null || :
	"$@" <&3 &
	child=$!
	if [ -n "$pending_signal" ]; then
		forward_shutdown
	elif [ -n "$swap" ]; then
		end_child
	fi
	while :
	do
		interrupted=
		wait "$child" 2>/dev/null
		status=$?
		[ -n "$interrupted" ] || break
	done
	if [ -n "$pending_signal" ]; then
		exit "$pending_status"
	fi
	child=
	child_signaled=
	return "$status"
}

agent_exited() {
	"$reporter" report terminal </dev/null >/dev/null 2>&1 &
	exited=$1
}

say_exited() {
	how='Resume or Start a new conversation on the session page'
	run=${CLOUDFIELD_RUN_ID:-$AETHER_RUN_ID}
	[ -z "$run" ] || how="$how, or cloudfield resume $run on your own machine"
	printf '\n[cloudfield] the agent exited with code %s. This terminal is now a shell in %s. To start the agent again: %s. An agent you start here by hand gets no messages or status from Cloudfield.\n' "$1" "$PWD" "$how"
}

exited=
after_agent=
[ "$#" = 0 ] || after_agent=1
[ -z "$notice" ] || printf '[cloudfield] %s\n' "$notice"
if [ "$#" -gt 0 ]; then
	run_child TERM "$@"
	status=$?
	if [ -z "$swap" ]; then
		printf 'exited %s\n' "$status" > "$state_file"
		agent_exited "$status"
	fi
fi
while :
do
	if [ -n "$pending_signal" ]; then
		exit "$pending_status"
	fi
	body=
	if [ -n "$swap" ]; then
		swap=
		next=$(cat "$next_file" 2>/dev/null) || next=
		nonce=${next%%"$nl"*}
		nonce=${nonce#"# "}
		consumed=$nonce
		case $next in
		*"$nl"*) body=${next#*"$nl"} ;;
		esac
		if [ -n "$body" ]; then
			printf '%s started\n' "$nonce" > "$state_file"
		else
			printf '%s shell\n' "$nonce" > "$state_file"
		fi
	fi
	if [ -n "$body" ]; then
		run_child TERM /bin/sh -c "$body"
		status=$?
		after_agent=1
		if [ -z "$swap" ]; then
			printf '%s exited %s\n' "$nonce" "$status" > "$state_file"
			agent_exited "$status"
		fi
	else
		if [ -n "$after_agent" ]; then
			waited=0
			while [ -d "$state_file.typing" ] && [ "$waited" -lt 30 ] && [ -z "$pending_signal" ]; do
				sleep 1
				waited=$((waited + 1))
			done
			export ` + discardInputEnv + `=1
			run_child HUP /bin/sh -c :
			unset ` + discardInputEnv + `
			if [ -n "$swap" ]; then
				exited=
				continue
			fi
			after_agent=
		fi
		[ -z "$exited" ] || say_exited "$exited"
		exited=
		if [ -x /bin/bash ]; then
			run_child HUP /bin/bash -l
		else
			run_child HUP /bin/sh -l
		fi
	fi
done`

// discardInputEnv, set for the step after the agent's exit, has
// TerminalChild drain the terminal's input before it runs its command: the
// state file already says a shell runs, so what arrives until then was
// typed for the agent. A staged binary without it just runs the command.
const discardInputEnv = "CLOUDFIELD_TERMINAL_DISCARD_INPUT"

// endingEnv names the file where the supervisor writes the process id of a
// child it is about to signal. A signal that reaches the child between its
// fork and its exec meets the supervisor's own trap and is lost, so
// TerminalChild, whose process id is the child's, exits when the file names
// it: either it reads the file after the write, or the signal comes after
// the read and finds it running.
const endingEnv = "CLOUDFIELD_TERMINAL_ENDING"

// The drain ends after drainQuiet with no input, longer than the pause
// between a paste and its Enter (ptyhost submitAfterPaste), or after
// drainLimit, the longest one write to a terminal waits (ptyhost
// stdinWriteTimeout).
const (
	drainQuiet = 750 * time.Millisecond
	drainLimit = 5 * time.Second
)

// TerminalChildCommand is the staged server binary's subcommand that runs
// TerminalChild.
const TerminalChildCommand = "terminal-child"

// TerminalChild replaces this process with argv, as a terminal emulator
// starts a program: SIGINT and SIGQUIT at their defaults and its process
// group in the foreground of the terminal on stdin. The supervisor's shell
// has no job control, so it can do neither: it starts a child ignoring both
// signals, which a login shell passes on to every command typed in it, and
// a login shell that a swap killed may have kept the foreground for its own
// group, which stops the next child at its first read.
//
// exec resets a caught signal to its default and keeps an ignored one, so
// catching the three is what clears them.
func TerminalChild(argv []string) error {
	if len(argv) == 0 {
		return fmt.Errorf("usage: %s <command> [argument...]", TerminalChildCommand)
	}
	if ending := os.Getenv(endingEnv); ending != "" {
		_ = os.Unsetenv(endingEnv)
		if pid, err := os.ReadFile(ending); err == nil && strings.TrimSpace(string(pid)) == strconv.Itoa(os.Getpid()) {
			os.Exit(1)
		}
	}
	file, err := exec.LookPath(argv[0])
	if err != nil {
		return err
	}
	// Taking the foreground from a background group raises SIGTTOU, which
	// stops the whole group unless it is ignored. Stdin is not a terminal
	// for a run with none, and then there is no foreground to take.
	signal.Ignore(unix.SIGTTOU)
	_ = unix.IoctlSetPointerInt(0, unix.TIOCSPGRP, unix.Getpgrp())
	if os.Getenv(discardInputEnv) != "" {
		_ = os.Unsetenv(discardInputEnv)
		// A swap ends this process with SIGHUP or SIGTERM: the drain
		// restores the terminal's settings before it goes.
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, unix.SIGHUP, unix.SIGTERM)
		_ = drainTerminalInput(drainQuiet, drainLimit, stop)
		signal.Reset(unix.SIGHUP, unix.SIGTERM)
		select {
		case sig := <-stop:
			os.Exit(128 + int(sig.(syscall.Signal)))
		default:
		}
	}
	signal.Notify(make(chan os.Signal, 1), unix.SIGINT, unix.SIGQUIT, unix.SIGTTOU)
	return fmt.Errorf("start %s: %w", file, syscall.Exec(file, argv, os.Environ()))
}

// The signal goes only to a process that is the session's supervisor: one
// started as supervisorCommand starts it, /bin/sh -c <script>
// aether-run-supervisor, whose script has the line state_file=$4, $4 being
// its state file as the script quotes it. Every supervisor since the first
// has that layout. tr puts one argument on each line and turns the script's
// own newlines into \001. Process 1 never is the supervisor: in a VM it is
// the guest helper, and on Docker the init that started the supervisor with
// the same arguments. Nor is a shell that runs it as a child, whose own
// script has no trap for the signal. The session user can write the process
// id file, so the process it names is taken only once its command line
// confirms it; otherwise the supervisor is looked for in /proc, as one older
// than that file is. With none found the swap exits 5 and leaves the state
// file as it was, which the server reads as what the terminal runs. With no
// nonce it only looks, and exits 0 once it found the supervisor. The state
// file is written just before the signal, by cat, whose error names the
// cause: a supervisor that cannot write it swaps its child all the same.
const swapScript = `nonce=$1 settle=$2 state=$3 want="state_file=$4"
soh=$(printf '\001') unread=0
unverified="the session supervisor could not be verified through $state.pid or /proc"
if ! command -v tr >/dev/null 2>&1; then
	echo "$unverified: tr, which reads a process's command line, is not installed in the session" >&2
	exit 5
fi
supervises() {
	[ "$1" -gt 1 ] 2>/dev/null || return 1
	args=$(tr '\0\n' '\n\001' 2>/dev/null <"/proc/$1/cmdline") || {
		unread=$((unread + 1))
		return 1
	}
	printf '%s\n' "$args" | {
		IFS= read -r _ && IFS= read -r c && IFS= read -r script && IFS= read -r name || exit 1
		[ "$c" = -c ] && [ "$name" = aether-run-supervisor ] || exit 1
		case $soh$script$soh in
		*"$soh$want$soh"*) exit 0 ;;
		esac
		exit 1
	}
}
pid=$(cat "$state.pid" 2>/dev/null) || pid=
case $pid in
'' | *[!0-9]*) pid= ;;
*) supervises "$pid" || pid= ;;
esac
if [ -z "$pid" ]; then
	for dir in /proc/[0-9]*; do
		if supervises "${dir#/proc/}"; then
			pid=${dir#/proc/}
			break
		fi
	done
fi
if [ -z "$pid" ]; then
	why="no process in /proc other than process 1 runs the supervisor's script with the line $want"
	[ "$unread" -eq 0 ] || why="$why; $unread of their command lines could not be read"
	echo "$unverified: $why" >&2
	exit 5
fi
[ -n "$nonce" ] || exit 0
echo waiting | cat > "$state" || exit 4
kill -ALRM "$pid" || exit 1
i=0
while :
do
	case $(cat "$state" 2>/dev/null) in
	"$nonce "*) break ;;
	esac
	i=$((i + 1))
	if [ "$i" -eq 100 ] && supervises "$pid"; then
		kill -ALRM "$pid"
	fi
	if [ "$i" -ge 150 ]; then
		echo "the session supervisor did not stop its child within 15 seconds" >&2
		exit 2
	fi
	sleep 0.1
done
sleep "$settle"
s=$(cat "$state")
case $s in
"$nonce exited "*)
	echo "${s##* }"
	exit 3
	;;
esac`

// swapBound must exceed swapScript's own 15 seconds plus the settle time.
const swapBound = 30 * time.Second

// supervisorState reads the supervisor's state file, empty while it has
// none.
func (s *Scheduler) supervisorState(ctx context.Context, cid runtime.ID) (string, error) {
	code, stdout, _, err := s.cfg.Runtime.Exec(ctx, cid, stateReadCommand(supervisorStateFile), "")
	if err == nil && code != 0 {
		err = fmt.Errorf("%s is not a regular file", supervisorStateFile)
	}
	return stdout, err
}

// claimTyping claims entry's terminal for a write typed to its agent, and
// reports whether its agent runs there by the supervisor's own state: the
// terminal of a Standard session whose agent exited starts its login shell
// only once release is called. A paused sandbox cannot change, so its
// record answers, and a session that is not Standard runs no supervisor.
func (s *Scheduler) claimTyping(ctx context.Context, entry *supervised) (runs bool, release func(), err error) {
	s.mu.Lock()
	standard, cid, paused, shell := entry.launchMode == domain.LaunchTUI, entry.containerID, entry.paused, entry.conversationErr != ""
	s.mu.Unlock()
	if !standard || paused {
		return !shell, func() {}, nil
	}
	release = func() {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), terminalReadTimeout)
		defer cancel()
		if _, _, _, releaseErr := s.cfg.Runtime.Exec(releaseCtx, cid, releaseCommand(supervisorStateFile), ""); releaseErr != nil {
			slog.Warn("scheduler: release the agent's terminal", "run", entry.runID, "error", releaseErr)
		}
	}
	readCtx, cancel := context.WithTimeout(ctx, terminalReadTimeout)
	defer cancel()
	code, state, _, err := s.cfg.Runtime.Exec(readCtx, cid, typingCommand(supervisorStateFile), "")
	if err == nil && code != 0 {
		err = fmt.Errorf("claim %s: the claim exited %d", supervisorStateFile, code)
	}
	if err != nil {
		release()
		return false, func() {}, fmt.Errorf("read what the agent's terminal runs: %w", err)
	}
	return agentRuns(state) && !shell, release, nil
}

// shellStarted reports whether the supervisor of cid, booted as a login
// shell, wrote its state within terminalReadTimeout. Until then no file reads
// as the agent running, and Docker's setup gate starts the supervisor up to a
// poll after Start returns.
func (s *Scheduler) shellStarted(ctx context.Context, cid runtime.ID) bool {
	ctx, cancel := context.WithTimeout(ctx, terminalReadTimeout)
	defer cancel()
	for {
		if state, err := s.supervisorState(ctx, cid); err != nil || strings.TrimSpace(state) != "" {
			return err == nil
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// The session user can replace the state file with a pipe, which cat would
// wait on until somebody wrote to it.
func stateReadCommand(stateFile string) []string {
	return []string{"/bin/sh", "-c", stateReadScript, "aether-state", stateFile}
}

const stateReadScript = `if [ -f "$1" ]; then cat "$1" 2>/dev/null || :; elif [ -e "$1" ] || [ -L "$1" ]; then exit 1; fi`

// typingCommand is stateReadCommand that first claims the terminal for a
// write typed to its agent, by the directory "<state file>.typing": a
// supervisor whose agent exited starts its login shell only once the
// directory is gone, so what the claim's holder writes reaches the agent or
// the drain after it, never the shell.
func typingCommand(stateFile string) []string {
	return []string{"/bin/sh", "-c", `mkdir "$1.typing" 2>/dev/null || [ -d "$1.typing" ] || exit 2` + "\n" + stateReadScript, "aether-state", stateFile}
}

// releaseCommand ends the claim typingCommand made.
func releaseCommand(stateFile string) []string {
	return []string{"/bin/sh", "-c", `rmdir "$1.typing" 2>/dev/null || :`, "aether-release", stateFile}
}

// agentRuns reports whether the supervisor's state says its terminal runs
// the agent's command, not a login shell.
func agentRuns(state string) bool {
	state = strings.TrimSpace(state)
	return state == "" || strings.HasSuffix(state, " started")
}

// agentExit is the status the supervisor's state says the agent's command
// exited with on its own.
func agentExit(state string) (int, bool) {
	_, status, exited := strings.Cut(strings.TrimSpace(state), "exited ")
	code, err := strconv.Atoi(status)
	return code, exited && err == nil
}

// terminalJobScript prints the command of a program, other than a shell,
// that holds the foreground of the terminal the supervisor runs on: one a
// person started in the login shell there, which a swap would end. The
// supervisor is the process whose command line holds the line that sets its
// state file, $1 as its script quotes it. Fields after the command in
// /proc/<pid>/stat: state, ppid, pgrp, session, tty_nr, tpgid.
const terminalJobScript = `want="state_file=$1"
tty=
for dir in /proc/[0-9]*; do
	if tr '\0' '\n' <"$dir/cmdline" 2>/dev/null | {
		while IFS= read -r arg; do [ "$arg" != "$want" ] || exit 0; done
		exit 1
	}; then
		read -r line 2>/dev/null <"$dir/stat" || continue
		set -- ${line##*) }
		tty=$5
		[ "$tty" = 0 ] || break
	fi
done
if [ -z "$tty" ] || [ "$tty" = 0 ]; then
	echo "no session supervisor with a terminal was found" >&2
	exit 3
fi
for stat in /proc/[0-9]*/stat; do
	read -r line 2>/dev/null <"$stat" || continue
	comm=${line#*(}
	comm=${comm%)*}
	set -- ${line##*) }
	[ "$5" = "$tty" ] && [ "$6" -gt 0 ] 2>/dev/null && [ "$3" = "$6" ] || continue
	case $comm in
	bash | sh | dash | zsh | fish | ash | ksh | mksh | aether-server) ;;
	*) printf '%s\n' "$comm"; exit 0 ;;
	esac
done`

func terminalJobCommand(stateFile string) []string {
	return []string{"/bin/sh", "-c", terminalJobScript, "aether-terminal-job", shellquote.Quote(stateFile)}
}

// terminalJob names the program, other than a shell, that holds the
// foreground of the terminal cid's supervisor runs on, empty for none. The
// name is the program's own to set, so it comes back without control
// characters.
func (s *Scheduler) terminalJob(ctx context.Context, cid runtime.ID) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	code, stdout, stderr, err := s.cfg.Runtime.Exec(ctx, cid, terminalJobCommand(supervisorStateFile), "")
	if err == nil && code != 0 {
		err = fmt.Errorf("exit %d: %s", code, harnessUpdateText(stderr))
	}
	if err != nil {
		return "", fmt.Errorf("look for a program in the agent's terminal: %w", err)
	}
	return harnessUpdateText(stdout), nil
}

// harnessStarted tells, settle after the supervisor of container cid
// started, whether its agent is still running: an agent that exited within
// it, which leaves a login shell in its place, fails as swapChild's does.
func (s *Scheduler) harnessStarted(ctx context.Context, cid runtime.ID, settle time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, settle+swapBound)
	defer cancel()
	_, stdout, _, err := s.cfg.Runtime.Exec(ctx, cid, []string{"/bin/sh", "-c", `sleep "$1"; cat "$2" 2>/dev/null || :`, "aether-started",
		strconv.Itoa(int(settle / time.Second)), supervisorStateFile}, "")
	if err != nil {
		return fmt.Errorf("read whether the agent started: %w", err)
	}
	if _, code, exited := strings.Cut(stdout, "exited "); exited {
		return fmt.Errorf("the agent's terminal exited with code %s as it started; the Terminal tab shows its output", harnessUpdateText(code))
	}
	return nil
}

// noSupervisorError is a lookup that found no process it could verify as the
// session's supervisor.
type noSupervisorError struct{ error }

// findSupervisor runs swapScript's lookup alone, which signals and writes
// nothing.
func (s *Scheduler) findSupervisor(ctx context.Context, cid runtime.ID) error {
	ctx, cancel := context.WithTimeout(ctx, swapBound)
	defer cancel()
	argv := []string{"/bin/sh", "-c", swapScript, "aether-swap", "", "0", supervisorStateFile, shellquote.Quote(supervisorStateFile)}
	code, _, stderr, err := s.cfg.Runtime.Exec(ctx, cid, argv, "")
	switch {
	case err != nil:
		return fmt.Errorf("look for the session supervisor: %w", err)
	case code == 5:
		return noSupervisorError{fmt.Errorf("look for the session supervisor: exit %d: %s", code, harnessUpdateText(stderr))}
	case code != 0:
		return fmt.Errorf("look for the session supervisor: exit %d: %s", code, harnessUpdateText(stderr))
	}
	return nil
}

// What the script prints may quote a file the session user wrote, so it
// goes into the error without control characters.
func (s *Scheduler) swapChild(ctx context.Context, cid runtime.ID, nonce string, settle time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, swapBound)
	defer cancel()
	argv := []string{"/bin/sh", "-c", swapScript, "aether-swap", nonce, strconv.Itoa(int(settle / time.Second)), supervisorStateFile, shellquote.Quote(supervisorStateFile)}
	code, stdout, stderr, err := s.cfg.Runtime.Exec(ctx, cid, argv, "")
	switch {
	case err != nil:
		return fmt.Errorf("signal the session supervisor: %w", err)
	case code == 3:
		return fmt.Errorf("the agent's terminal exited with code %s as it started; the Terminal tab shows its output", harnessUpdateText(stdout))
	case code == 4:
		return fmt.Errorf("the session supervisor cannot record the switch in %s: %s", supervisorStateFile, harnessUpdateText(stderr))
	case code != 0:
		return fmt.Errorf("signal the session supervisor: exit %d: %s", code, harnessUpdateText(stderr))
	}
	return nil
}
