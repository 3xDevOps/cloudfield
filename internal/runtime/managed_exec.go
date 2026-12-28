package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/devexec"
)

// ErrExecUnavailable means execution identity or its terminal cannot be proved.
// It never authorizes starting the command again.
var ErrExecUnavailable = errors.New("runtime: managed execution unavailable")

// ManagedExecRuntime is optional: ordinary Runtime implementations and ExecTTY
// callers do not need process ownership. A creation key is single-use inside a
// container, including after an execution exits.
type ManagedExecRuntime interface {
	StartExecTTY(context.Context, ID, ExecSpec) (ManagedExec, error)
	// StartExecPipe owns the command the same way, without a terminal: it
	// gets its own process group and no controlling tty, and its attachment
	// carries separate stdin, stdout and stderr streams. Its stdout never
	// drops bytes: a reader that falls behind slows the command instead.
	StartExecPipe(context.Context, ID, ExecSpec) (ManagedExec, error)
	// RecoverExec, and a ManagedExec's Status and Stop, fail with
	// ErrNotFound only once the command provably no longer runs.
	RecoverExec(context.Context, ExecIdentity) (ManagedExec, error)
}

// SocketRuntime is optional: it connects to a Unix socket inside a container
// without starting a process there. DialSocket fails with
// errors.ErrUnsupported for a container that cannot, such as a session VM
// booted by a server from before it; the caller then runs a process that
// dials the socket. Closing the connection waits, within a bound, for the
// container to take what was written.
type SocketRuntime interface {
	DialSocket(ctx context.Context, id ID, path string) (io.ReadWriteCloser, error)
}

// ExecSpec inherits the container's configured user and environment. A
// non-empty User, such as "0", runs it as that user instead; the group of a
// configured "uid:gid" may then still read its state and stop it. An empty
// WorkingDir inherits its configured working directory. Argv is executed
// directly; callers wanting shell syntax must explicitly use /bin/sh -c.
// Cols and Rows size StartExecTTY's terminal; StartExecPipe ignores them.
type ExecSpec struct {
	Argv       []string
	User       string
	WorkingDir string
	// Env adds KEY=VALUE entries to this exec's environment.
	Env         []string
	Cols, Rows  uint
	CreationKey string
	// Lossless makes every output stream slow the command when its reader
	// falls behind, instead of dropping the oldest bytes past the buffer.
	// The caller must then read them all: one unread stream stalls the
	// others.
	Lossless bool
	// Created, when set, is called with the exec's identity after the exec
	// is created and claimed, so the identity recovers and stops it, and
	// before its command starts. An error from it stops the exec unstarted,
	// and starting it returns that error.
	Created func(ExecIdentity) error
}

// ExecIdentity must be persisted before publishing the terminal. ExecID names a
// specific Docker exec, not a PID that might later name unrelated work.
type ExecIdentity struct {
	ContainerID ID     `json:"container_id"`
	ExecID      string `json:"exec_id"`
	CreationKey string `json:"creation_key"`
	ClaimToken  string `json:"claim_token"`
	// User is the exec's user when it is not the container's; the helper's
	// control socket is that user's alone.
	User string `json:"user,omitempty"`
}

// ExecState keeps transport availability separate from command lifecycle.
// ExitCode is present only after the owned command and its descendants end.
type ExecState struct {
	Running           bool   `json:"running"`
	Exited            bool   `json:"exited"`
	ExitCode          *int   `json:"exit_code,omitempty"`
	Attached          bool   `json:"attached"`
	UnavailableReason string `json:"unavailable_reason,omitempty"`
}

// ManagedExec owns a command independently of any dashboard/stream. Detach
// only closes the stream. Attachment retains buffered output after EOF until
// Detach; Status.Attached reports whether the transport is still live.
// Stop signals and reaps the command's process group and adopted descendants
// without stopping the run container. A recovered Docker execution has no
// Attachment: Docker cannot reattach an exec's streams.
type ManagedExec interface {
	Identity() ExecIdentity
	Attachment() Attachment
	Status(context.Context) (ExecState, error)
	Wait(context.Context) (ExitStatus, error)
	Stop(context.Context, time.Duration) (ExitStatus, error)
	Resize(context.Context, uint, uint) error
	Detach() error
}

// ExecControlArgv is the staged helper's control command for one action on
// the execution identity names.
func ExecControlArgv(identity ExecIdentity, action string, grace time.Duration) []string {
	return []string{coordtransport.CLIPath, devexec.Command, "control", identity.CreationKey, identity.ExecID, identity.ClaimToken, action, strconv.FormatInt(grace.Milliseconds(), 10)}
}

// ExecControlReply turns the supervisor's own answer to action into the
// call's result: a command that could not be executed fails only its start.
func ExecControlReply(action string, state devexec.State) (devexec.State, error) {
	switch {
	case state.Error == "":
		return state, nil
	case !state.Exited || state.ExitCode == nil || (*state.ExitCode != 126 && *state.ExitCode != 127):
		return state, errors.New(state.Error)
	case action == "start":
		return state, &ExecExitError{Code: *state.ExitCode}
	}
	return state, nil
}

// ExecControlState reads the staged helper's reply to a control command that
// exited with code and printed stdout and stderr.
func ExecControlState(identity ExecIdentity, action string, code int, stdout, stderr string) (devexec.State, error) {
	var state devexec.State
	decodeErr := json.Unmarshal([]byte(stdout), &state)
	if decodeErr == nil && state.ExecID == identity.ExecID && state.CreationKey == identity.CreationKey && state.ClaimToken == identity.ClaimToken {
		if state.Error != "" {
			return ExecControlReply(action, state)
		}
		if code == 0 {
			return state, nil
		}
	}
	failed := fmt.Errorf("%w: helper %s failed (status %d): %s", ErrExecUnavailable, action, code, strings.TrimSpace(stderr))
	if strings.Contains(stderr, devexec.ErrNoSupervisor.Error()) {
		return state, fmt.Errorf("%w: %w", devexec.ErrNoSupervisor, failed)
	}
	return state, failed
}
