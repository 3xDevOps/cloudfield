package scheduler

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acpkeeper"
	"github.com/3xDevOps/cloudfield/internal/collab"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/devexec"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

var enhancedExecEnv = []string{coordtransport.EnhancedEnv + "=1", envname.New(coordtransport.EnhancedEnv) + "=1", "NO_BROWSER=1"}

// keeperRecord is how a server process reattaches to the keeper of a run's
// adapter: its container-local socket, the token the server gave it, and the
// newest generation that attached.
type keeperRecord struct {
	Socket string `json:"socket"`
	Token  string `json:"token"`
	Gen    uint64 `json:"gen"`
}

// keeperUser runs the keeper and its bridge as root, so the agent's user
// cannot reach the keeper's socket, its token or its memory.
const keeperUser = "0"

// keeperCLI is the path a keeper runs as in the container or session VM
// info describes: the new one only where Docker's inspect reports a
// read-only bind there from the source of the old path's bind, which only
// this server's own mounts make. An older server's container has no bind
// there, and an image volume is not a bind. A VM's info has no binds:
// nothing records whether a VM's guest helper has the new name, so a VM,
// on this machine or a host, keeps the old one.
func (s *Scheduler) keeperCLI(info runtime.ContainerInfo) string {
	old, okOld := info.ReadOnlyBinds[coordtransport.CLIPath]
	source, ok := info.ReadOnlyBinds[coordtransport.CloudfieldCLIPath]
	if okOld && ok && source == old {
		return coordtransport.CloudfieldCLIPath
	}
	return coordtransport.CLIPath
}

// startKeeper starts command, which serves the ACP server name, under a keeper
// and returns the keeper's exec once it listens. The keeper starts command as
// the container's user, as an exec without a user would run. The run records
// the exec and how to reattach before the adapter can do anything. protect is
// the environment that has the keeper, and its bridge, rank the agent behind
// its commands when memory runs out; empty for an agent with no way to tell
// its commands apart.
func (d *acpDriver) startKeeper(ctx context.Context, entry *supervised, managed runtime.ManagedExecRuntime, cid runtime.ID, name string, command, protect []string) (runtime.ManagedExec, error) {
	info, err := d.s.cfg.Runtime.Inspect(ctx, cid)
	if err != nil {
		return nil, fmt.Errorf("inspect the container's user: %w", err)
	}
	socket := path.Join(acpkeeper.SocketRoot, strings.ToLower(rand.Text()), "keeper.sock")
	exec, err := managed.StartExecPipe(ctx, cid, runtime.ExecSpec{
		Argv:        acpkeeper.ServeArgv(d.s.keeperCLI(info), socket, normalizeRecoveryRunUser(info.User), command),
		User:        keeperUser,
		WorkingDir:  d.s.cfg.WorktreeMount,
		CreationKey: "acp-" + rand.Text(),
		// A container started for a Standard run lacks both.
		Env: append(slices.Clone(enhancedExecEnv), protect...),
	})
	runtime.Part(ctx, "keeper_exec")
	if err != nil {
		return nil, fmt.Errorf("start %s: %w", name, err)
	}
	record := &keeperRecord{Socket: socket, Token: rand.Text()}
	identity := exec.Identity()
	if err = d.persist(entry, func() { entry.agentExec, entry.agentKeeper = &identity, record }); err != nil {
		err = fmt.Errorf("record the keeper: %w", err)
		if stopErr := d.stopExec(exec); stopErr != nil {
			return nil, errors.Join(err, keeperNotStopped(stopErr))
		}
		return nil, err
	}
	stderr, copied, err := keeperReady(ctx, exec, record.Token)
	runtime.Part(ctx, "keeper_ready")
	if err != nil {
		err = fmt.Errorf("start %s under its keeper: %w", name, err)
		if stopErr := d.stopExec(exec); stopErr != nil {
			return nil, errors.Join(err, keeperNotStopped(stopErr))
		}
		<-copied
		return nil, adapterError(err, stderr)
	}
	return exec, nil
}

// errKeeperNotStopped marks a failed keeper start whose keeper, and the
// agent it may have started, could not be stopped: starting the agent again
// would run two.
var errKeeperNotStopped = errors.New("the keeper that failed to start could not be stopped, so Cloudfield did not start the agent again")

func keeperNotStopped(err error) error { return fmt.Errorf("%w: %w", errKeeperNotStopped, err) }

// keeperReady hands a keeper exec its token and waits until it listens, then
// detaches from the exec, whose stdio the keeper no longer uses and which
// ends with this server process. stderr holds the tail of the keeper's
// stderr once copied is closed, which the end of the exec does.
func keeperReady(ctx context.Context, exec runtime.ManagedExec, token string) (stderr *tailBuffer, copied <-chan struct{}, err error) {
	att := exec.Attachment()
	stderr = &tailBuffer{max: acpStderrTail}
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(stderr, att.Stderr())
		close(done)
	}()
	ready := make(chan error, 1)
	go func() {
		// A binary without a keeper answers and exits without reading its
		// stdin, so its answer is read even when the token cannot be written.
		_, werr := io.WriteString(att.Stdin(), token+"\n")
		line, rerr := bufio.NewReader(att.Stdout()).ReadString('\n')
		switch {
		case rerr == nil && strings.TrimSpace(line) != "ready":
			rerr = &keeperOutputError{line: line}
		case werr != nil:
			rerr = fmt.Errorf("hand the keeper its token: %w", werr)
		}
		ready <- rerr
	}()
	select {
	case err = <-ready:
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err == nil {
		_ = exec.Detach()
	}
	return stderr, done, err
}

// keeperOutputError is a keeper exec whose first line of output is not
// "ready".
type keeperOutputError struct{ line string }

func (e *keeperOutputError) Error() string { return fmt.Sprintf("unexpected keeper output %q", e.line) }

// startKept starts command under a new keeper and attaches to it.
func (d *acpDriver) startKept(ctx context.Context, entry *supervised, managed runtime.ManagedExecRuntime, cid runtime.ID, name string, command, protect []string) (runtime.ManagedExec, *acpkeeper.Client, runtime.ManagedExec, error) {
	exec, err := d.startKeeper(ctx, entry, managed, cid, name, command, protect)
	if err != nil {
		return nil, nil, nil, err
	}
	keeper, bridge, err := d.attachKeeper(ctx, entry, managed, cid, protect)
	runtime.Part(ctx, "bridge")
	if err != nil {
		err = fmt.Errorf("attach to %s's keeper: %w", name, err)
		if stopErr := d.stopExec(exec); stopErr != nil {
			return nil, nil, nil, errors.Join(err, keeperNotStopped(stopErr))
		}
		d.forget(entry, exec)
		return nil, nil, nil, err
	}
	return exec, keeper, bridge, nil
}

// startDirect starts command as a managed exec whose stdio is this server
// process's.
func (d *acpDriver) startDirect(ctx context.Context, entry *supervised, managed runtime.ManagedExecRuntime, cid runtime.ID, name string, command []string, stderr *tailBuffer) (runtime.ManagedExec, error) {
	exec, err := managed.StartExecPipe(ctx, cid, runtime.ExecSpec{
		Argv: command, WorkingDir: d.s.cfg.WorktreeMount, CreationKey: "acp-" + rand.Text(),
		Env: slices.Clone(enhancedExecEnv),
	})
	if err != nil {
		return nil, fmt.Errorf("start %s: %w", name, err)
	}
	identity := exec.Identity()
	d.record(entry, func() { entry.agentExec, entry.agentKeeper = &identity, nil })
	go func() { _, _ = io.Copy(stderr, exec.Attachment().Stderr()) }()
	return exec, nil
}

// forget drops the run's record of exec, which no longer runs.
func (d *acpDriver) forget(entry *supervised, exec runtime.ManagedExec) {
	d.record(entry, func() {
		if entry.agentExec != nil && entry.agentExec.ExecID == exec.Identity().ExecID {
			entry.agentExec, entry.agentKeeper = nil, nil
		}
	})
}

// release ends the run's attachment to its keeper, if it has one.
func (r *acpRun) release() {
	if r.keeper != nil {
		_ = r.keeper.Close()
		if r.bridge != nil {
			_ = r.bridge.Detach()
		}
	}
}

// exit is how the adapter ended, when its keeper reported it.
func (r *acpRun) exit() *acpkeeper.Exit {
	if r.keeper == nil {
		return nil
	}
	return r.keeper.Exit()
}

// dialKeeper connects to the keeper that listens on socket in container cid.
// A runtime that reaches a container's sockets carries the connection itself.
// Any other, and a session VM booted by a server from before that, runs a
// bridge exec named by key with env, and dialKeeper returns it with the tail
// of its stderr; the bridge ends with the connection.
func (s *Scheduler) dialKeeper(ctx context.Context, managed runtime.ManagedExecRuntime, cid runtime.ID, socket, key string, env []string) (io.ReadWriteCloser, runtime.ManagedExec, *tailBuffer, error) {
	if sockets, ok := s.cfg.Runtime.(runtime.SocketRuntime); ok {
		conn, err := sockets.DialSocket(ctx, cid, socket)
		if !errors.Is(err, errors.ErrUnsupported) {
			return conn, nil, nil, err
		}
	}
	info, err := s.cfg.Runtime.Inspect(ctx, cid)
	if err != nil {
		info = runtime.ContainerInfo{}
	}
	bridge, err := managed.StartExecPipe(ctx, cid, runtime.ExecSpec{
		Argv:        acpkeeper.AttachArgv(s.keeperCLI(info), socket),
		User:        keeperUser,
		CreationKey: key,
		Env:         env,
	})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("start the keeper bridge: %w", err)
	}
	att := bridge.Attachment()
	stderr := &tailBuffer{max: acpStderrTail}
	go func() { _, _ = io.Copy(stderr, att.Stderr()) }()
	return bridgeConn{att}, bridge, stderr, nil
}

// attachKeeper connects to the run's keeper as the next generation. bridge
// is the exec that carries the attachment, nil when the runtime does.
func (d *acpDriver) attachKeeper(ctx context.Context, entry *supervised, managed runtime.ManagedExecRuntime, cid runtime.ID, protect []string) (*acpkeeper.Client, runtime.ManagedExec, error) {
	d.s.mu.Lock()
	record := entry.agentKeeper
	d.s.mu.Unlock()
	if record == nil {
		return nil, nil, errors.New("the run records no ACP keeper")
	}
	next := *record
	next.Gen++
	// Before the hello, so a later server never reuses the generation.
	if err := d.persist(entry, func() { entry.agentKeeper = &next }); err != nil {
		return nil, nil, fmt.Errorf("record the keeper generation: %w", err)
	}
	conn, bridge, stderr, err := d.s.dialKeeper(ctx, managed, cid, next.Socket, "acp-attach-"+rand.Text(), protect)
	if err != nil {
		return nil, nil, fmt.Errorf("connect to the keeper: %w", err)
	}
	client, err := acpkeeper.Attach(ctx, conn, acpkeeper.Hello{
		Gen: next.Gen, Token: next.Token,
		Timing: func(line string) { slog.Info("scheduler: agent timing", "run", entry.runID, "line", line) },
	})
	if err != nil {
		d.stopBridge(entry.runID, bridge)
		if stderr != nil {
			err = adapterError(err, stderr)
		}
		return nil, nil, err
	}
	return client, bridge, nil
}

// reattach takes over the keeper an earlier server process left running,
// whose agent has a session open, or with held is initialized and has none.
func (d *acpDriver) reattach(ctx context.Context, entry *supervised, managed runtime.ManagedExecRuntime, cid runtime.ID, protect []string, held bool) (runtime.ManagedExec, *acpkeeper.Client, runtime.ManagedExec, error) {
	d.s.mu.Lock()
	identity := entry.agentExec
	d.s.mu.Unlock()
	if identity == nil {
		return nil, nil, nil, errors.New("the run records no ACP keeper exec")
	}
	exec, err := managed.RecoverExec(ctx, *identity)
	runtime.Part(ctx, "keeper_recover")
	if err != nil {
		if unproved(err) && d.s.onWorker(ctx, entry.runID) {
			err = fmt.Errorf("%w: %w", errKeeperUnreached, err)
		}
		return nil, nil, nil, fmt.Errorf("recover the keeper exec: %w", err)
	}
	client, bridge, err := d.attachKeeper(ctx, entry, managed, cid, protect)
	runtime.Part(ctx, "bridge")
	if err != nil {
		if d.s.onWorker(ctx, entry.runID) && !keeperAnswered(ctx, exec, err) {
			err = fmt.Errorf("%w: %w", errKeeperUnreached, err)
		}
		return nil, nil, nil, err
	}
	state := client.State()
	opened := len(state.Session) != 0 && state.SessionID != ""
	var reason string
	switch {
	case len(state.Initialize) == 0:
		reason = "the server stopped before the agent was initialized"
	case held && opened:
		reason = "the agent was asked for a conversation the server did not record"
	case !held && !opened:
		reason = "the server stopped before the agent's session opened"
	}
	if reason != "" {
		_ = client.Close()
		d.stopBridge(entry.runID, bridge)
		return nil, nil, nil, errors.New(reason)
	}
	return exec, client, bridge, nil
}

// Reattached reports whether this server process adopted run's session from
// the agent's keeper, with the tags of the requests an earlier server process
// left with the agent. A paused or waking run with a keeper is undecided
// until its resume or wake reconnected.
func (s *Scheduler) Reattached(run domain.RunID) (delivered []string, state collab.Reattach) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch entry := s.runs[run]; {
	// The keeper answers before the session can accept redelivery.
	case s.workerRecovering[run] || entry != nil && entry.workerReopening:
		return nil, collab.Undecided
	case entry == nil:
		return nil, collab.Restored
	case entry.keeperAdopted:
		return entry.keeperDelivered, collab.Adopted
	case (entry.paused || entry.resuming || entry.waking != nil) && entry.agentKeeper != nil:
		return nil, collab.Undecided
	}
	return nil, collab.Restored
}

func (d *acpDriver) stopExec(exec runtime.ManagedExec) error {
	ctx, cancel := context.WithTimeout(context.Background(), acpStopGrace+10*time.Second)
	defer cancel()
	defer func() { _ = exec.Detach() }()
	_, err := exec.Stop(ctx, acpStopGrace)
	if err == nil {
		return nil
	}
	if state, statusErr := exec.Status(ctx); statusErr == nil && !state.Running {
		return nil
	}
	return fmt.Errorf("stop the agent's ACP server (exec %s): %w", exec.Identity().ExecID, err)
}

// stopStaleExec stops the keeper, or the adapter an older server ran without
// one, that an earlier open or server process started and that is not
// reattached. One it ran out of time to ask about may still run, so it stays
// recorded and the open fails rather than start a second agent beside it.
func (d *acpDriver) stopStaleExec(ctx context.Context, entry *supervised) error {
	d.s.mu.Lock()
	stale := entry.agentExec
	d.s.mu.Unlock()
	if stale == nil {
		return nil
	}
	if managed, ok := d.s.cfg.Runtime.(runtime.ManagedExecRuntime); ok {
		if exec, err := managed.RecoverExec(ctx, *stale); err == nil {
			if stopErr := d.stopExec(exec); stopErr != nil {
				if d.s.onWorker(ctx, entry.runID) {
					return fmt.Errorf("%w: stop the earlier ACP server: %w", errKeeperUnreached, stopErr)
				}
				slog.Warn("scheduler: stop the earlier ACP server", "run", entry.runID, "error", stopErr)
			}
		} else if ctx.Err() != nil || unproved(err) && d.s.onWorker(ctx, entry.runID) {
			return fmt.Errorf("%w: find the earlier ACP server to stop it: %w", errKeeperUnreached, err)
		} else {
			slog.Info("scheduler: earlier ACP server is gone", "run", entry.runID, "error", err)
		}
	}
	d.record(entry, func() { entry.agentExec, entry.agentKeeper = nil, nil })
	return nil
}

// keeperAnswered reports whether err, from attaching to the keeper exec
// runs, came from the sandbox: the keeper refused or does not listen, or it
// ended. Any other failure may be the worker's link alone.
func keeperAnswered(ctx context.Context, exec runtime.ManagedExec, err error) bool {
	var refused *acpkeeper.RefusedError
	if errors.As(err, &refused) || errors.Is(err, guest.ErrNoSocket) {
		return true
	}
	state, statusErr := exec.Status(ctx)
	return statusErr == nil && !state.Running
}

// lostWorker reports whether r's connection, which failed, may have failed
// alone: its agent runs on a worker, and its keeper reported no exit and no
// other attacher.
func (s *Scheduler) lostWorker(run domain.RunID, r *acpRun) bool {
	return r.keeper != nil && r.exit() == nil && !errors.Is(r.keeper.Err(), acpkeeper.ErrPreempted) && s.onWorker(context.Background(), run)
}

// unproved reports whether err, from RecoverExec, leaves open that the
// command still runs, as a worker out of reach does.
func unproved(err error) bool {
	return errors.Is(err, runtime.ErrExecUnavailable) && !errors.Is(err, runtime.ErrNotFound) && !errors.Is(err, devexec.ErrNoSupervisor)
}

// onWorker reports whether run's sandbox is a worker's, whose silence says
// nothing about what runs there. A row that cannot be read may be one.
func (s *Scheduler) onWorker(ctx context.Context, run domain.RunID) bool {
	if s.cfg.WorkerSessions == nil {
		return false
	}
	r, err := s.cfg.Store.GetRun(context.WithoutCancel(ctx), run)
	return err != nil || elsewhere(r)
}

func (d *acpDriver) stopBridge(run domain.RunID, bridge runtime.ManagedExec) {
	if bridge == nil {
		return
	}
	if err := d.stopExec(bridge); err != nil {
		slog.Warn("scheduler: stop the ACP keeper bridge", "run", run, "error", err)
	}
}

// bridgeConn is the bridge exec's stdio as one stream.
type bridgeConn struct{ att runtime.Attachment }

func (c bridgeConn) Read(p []byte) (int, error)  { return c.att.Stdout().Read(p) }
func (c bridgeConn) Write(p []byte) (int, error) { return c.att.Stdin().Write(p) }
func (c bridgeConn) Close() error {
	// A frozen bridge cannot answer EOF. Detach its output too so
	// cancelling a handshake interrupts a read of the welcome.
	return errors.Join(c.att.Stdin().Close(), c.att.Close())
}

func (c bridgeConn) WriteContext(ctx context.Context, p []byte) (int, error) {
	if w, ok := c.att.Stdin().(runtime.ContextWriter); ok {
		return w.WriteContext(ctx, p)
	}
	return c.Write(p)
}
