package scheduler

import (
	"context"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/shellquote"
)

// The run directory is read-only inside the container.
const supervisorStateFile = "/tmp/aether-supervisor"

// Harness arguments stay positional parameters so argv can never become
// shell source. dir is the container path of the session directory.
func wrapTUICommand(dir string, argv []string) []string {
	return supervisorCommand(path.Join(dir, coordtransport.NextCommandName), supervisorStateFile, 0, argv)
}

// wrapResumeCommand is wrapTUICommand for argv that reopens the agent's
// conversation, with the next-command file holding a new one: an argv that
// fails within tuiSettle, as it does when the conversation is gone, makes
// the supervisor run that instead.
func wrapResumeCommand(dir string, argv []string) []string {
	return supervisorCommand(path.Join(dir, coordtransport.NextCommandName), supervisorStateFile, tuiSettle, argv)
}

func supervisorCommand(nextFile, stateFile string, resumeSettle time.Duration, argv []string) []string {
	script := "next_file=" + shellquote.Quote(nextFile) + "\nstate_file=" + shellquote.Quote(stateFile) + "\n"
	if resumeSettle > 0 {
		script += "resume_settle=" + strconv.Itoa(int(resumeSettle/time.Second)) + "\n"
	}
	return append([]string{"/bin/sh", "-c", script + supervisorScript, "aether-run-supervisor"}, argv...)
}

// supervisorScript contract: SIGUSR1 and SIGUSR2 end the container with 0
// and 1 (a background run's turn outcome). SIGALRM ends the current child and
// runs the body of the next-command file, or a login shell when the body is
// empty; a second SIGALRM while the first is pending kills the child, and one
// after the file's nonce was consumed is ignored. The file's first line is
// "# <nonce>"; the state file reads "<nonce> started" once the old child is
// gone and "<nonce> exited <status>" when the new one exits. It starts
// absent, and reads "exited <status>" once the argv exits on its own. With
// resume_settle set, an argv that fails within that many seconds runs the
// file's body as SIGALRM would.
const supervisorScript = `exec 3<&0
rm -f "$state_file"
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

forward_shutdown() {
	if [ -n "$child" ] && [ -z "$child_signaled" ]; then
		kill -"$child_signal" "$child" 2>/dev/null || :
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
		kill -"$child_signal" "$child" 2>/dev/null || :
	fi
}

trap 'request_shutdown TERM 143' TERM
trap 'request_shutdown INT 130' INT
trap 'request_shutdown HUP 129' HUP
trap 'request_shutdown USR1 0' USR1
trap 'request_shutdown USR2 1' USR2
trap request_swap ALRM

run_child() {
	child_signal=$1
	shift
	child_signaled=
	if [ -n "$pending_signal" ]; then
		exit "$pending_status"
	fi
	"$@" <&3 &
	child=$!
	if [ -n "$pending_signal" ]; then
		forward_shutdown
	elif [ -n "$swap" ]; then
		kill -"$child_signal" "$child" 2>/dev/null || :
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

if [ "$#" -gt 0 ]; then
	[ -z "$resume_settle" ] || started=$(date +%s)
	run_child TERM "$@"
	status=$?
	if [ -z "$swap" ]; then
		printf '\n[cloudfield] harness exited with code %s\n' "$status"
		if [ -n "$resume_settle" ] && [ "$status" -ne 0 ] && [ $(($(date +%s) - started)) -lt "$resume_settle" ]; then
			printf '[cloudfield] the agent could not reopen its conversation, so it starts a new one\n'
			swap=1
		else
			printf 'exited %s\n' "$status" > "$state_file"
		fi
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
		printf '%s started\n' "$nonce" > "$state_file"
	fi
	if [ -n "$body" ]; then
		run_child TERM /bin/sh -c "$body"
		status=$?
		if [ -z "$swap" ]; then
			printf '%s exited %s\n' "$nonce" "$status" > "$state_file"
			printf '\n[cloudfield] harness exited with code %s\n' "$status"
		fi
	elif [ -x /bin/bash ]; then
		run_child HUP /bin/bash -l
	else
		run_child HUP /bin/sh -l
	fi
done`

// PID 1 is Docker's init, which forwards the signal to the supervisor. The
// state file is written before the signal, by cat, whose error names the
// cause: a supervisor that cannot write it swaps its child all the same.
const swapScript = `nonce=$1 settle=$2 state=$3
echo waiting | cat > "$state" || exit 4
kill -ALRM 1 || exit 1
i=0
while :
do
	case $(cat "$state" 2>/dev/null) in
	"$nonce "*) break ;;
	esac
	i=$((i + 1))
	if [ "$i" -eq 100 ]; then
		kill -ALRM 1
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
	_, stdout, _, err := s.cfg.Runtime.Exec(ctx, cid, []string{"/bin/sh", "-c", `cat "$1" 2>/dev/null || :`, "aether-state", supervisorStateFile}, "")
	return stdout, err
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
	if _, code, exited := strings.Cut(strings.TrimSpace(stdout), "exited "); exited {
		return fmt.Errorf("the agent's terminal exited with code %s as it started; the Terminal tab shows its output", code)
	}
	return nil
}

func (s *Scheduler) swapChild(ctx context.Context, cid runtime.ID, nonce string, settle time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, swapBound)
	defer cancel()
	argv := []string{"/bin/sh", "-c", swapScript, "aether-swap", nonce, strconv.Itoa(int(settle / time.Second)), supervisorStateFile}
	code, stdout, stderr, err := s.cfg.Runtime.Exec(ctx, cid, argv, "")
	switch {
	case err != nil:
		return fmt.Errorf("signal the session supervisor: %w", err)
	case code == 3:
		return fmt.Errorf("the agent's terminal exited with code %s as it started; the Terminal tab shows its output", strings.TrimSpace(stdout))
	case code == 4:
		return fmt.Errorf("the session supervisor cannot record the switch in %s: %s", supervisorStateFile, strings.TrimSpace(stderr))
	case code != 0:
		return fmt.Errorf("signal the session supervisor: exit %d: %s", code, strings.TrimSpace(stderr))
	}
	return nil
}
