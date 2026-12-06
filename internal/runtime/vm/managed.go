package vm

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/devexec"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// startManagedExec runs the staged dev-exec supervisor through the helper,
// as the Docker runtime runs it through docker exec: it waits for a claim
// before it starts the command, so a lost reply cannot orphan the command.
func (e *engine) startManagedExec(ctx context.Context, key string, spec runtime.ExecSpec, tty bool) (_ runtime.ManagedExec, resultErr error) {
	if spec.CreationKey == "" || len(spec.CreationKey) > 1024 || strings.ContainsRune(spec.CreationKey, 0) {
		return nil, errors.New("runtime: valid single-use execution creation key is required")
	}
	if len(spec.Argv) == 0 || spec.Argv[0] == "" {
		return nil, errors.New("runtime: execution command is required")
	}
	for _, arg := range spec.Argv {
		if strings.ContainsRune(arg, 0) {
			return nil, errors.New("runtime: execution argument contains NUL")
		}
	}
	if spec.WorkingDir != "" && !path.IsAbs(spec.WorkingDir) {
		return nil, errors.New("runtime: execution working directory must be absolute")
	}
	if tty && (spec.Cols == 0 || spec.Rows == 0 || spec.Cols > 65535 || spec.Rows > 65535) {
		return nil, errors.New("runtime: execution terminal dimensions must be between 1 and 65535")
	}
	rec, err := e.load(key)
	if err != nil {
		return nil, err
	}
	var token [32]byte
	if _, err = rand.Read(token[:]); err != nil {
		return nil, fmt.Errorf("runtime: create execution claim: %w", err)
	}
	claim := hex.EncodeToString(token[:])
	mode := "run-pipe"
	var size *guest.Size
	if tty {
		mode, size = "run", &guest.Size{Cols: uint16(spec.Cols), Rows: uint16(spec.Rows)}
	}
	env := spec.Env
	if spec.User != "" && spec.User != rec.User {
		if _, gid, ok := strings.Cut(rec.User, ":"); ok && gid != "" {
			env = append(append([]string{}, env...), devexec.ControlGroupEnv+"="+gid)
		}
	}
	argv := append([]string{coordtransport.CLIPath, devexec.Command, mode, spec.CreationKey, claim}, spec.Argv...)
	execID, p, att, err := e.spawnManaged(ctx, key, "managed", guest.ProcessSpec{Argv: argv, Env: env, User: spec.User, Dir: spec.WorkingDir, TTY: size, Lossless: spec.Lossless || !tty})
	if err != nil {
		return nil, fmt.Errorf("runtime: create managed execution: %w", err)
	}
	if !tty {
		att = newPipeAttachment(e, key, p, att, spec.Lossless)
	}
	m := &managedExec{engine: e, key: key, tty: tty, proc: p, attachment: att, identity: runtime.ExecIdentity{
		ContainerID: runtime.ID(idPrefix + key), ExecID: execID, CreationKey: spec.CreationKey, ClaimToken: claim, User: spec.User,
	}}
	published := false
	defer func() {
		if published {
			return
		}
		cleanup, cancel := context.WithTimeout(context.Background(), devexec.StartupTimeout+5*time.Second)
		defer cancel()
		_, stopErr := m.control(cleanup, "stop", 0)
		if stopErr == nil {
			_, stopErr = m.Wait(cleanup)
		}
		_ = m.Detach()
		if stopErr != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("runtime: cancelled execution cleanup: %w", stopErr))
		}
	}()
	if _, err := m.control(ctx, "start", 0); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	published = true
	return m, nil
}

// recoverExec proves the helper's claim. Like Docker's, the recovered
// execution has no attachment: callers reach a recovered command through its
// keeper.
func (e *engine) recoverExec(ctx context.Context, key string, identity runtime.ExecIdentity) (runtime.ManagedExec, error) {
	if identity.ExecID == "" || identity.CreationKey == "" || identity.ClaimToken == "" {
		return nil, fmt.Errorf("%w: incomplete identity", runtime.ErrExecUnavailable)
	}
	if _, err := e.load(key); err != nil {
		return nil, err
	}
	up, err := e.running(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", runtime.ErrExecUnavailable, err)
	}
	if !up {
		return nil, fmt.Errorf("%w: %w: VM %s is not running", runtime.ErrExecUnavailable, runtime.ErrNotFound, key)
	}
	h, err := e.helper(key)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", runtime.ErrExecUnavailable, err)
	}
	p := h.Process(identity.ExecID)
	m := &managedExec{engine: e, key: key, proc: p, identity: identity}
	_, err = p.Status(ctx)
	if errors.Is(err, guest.ErrNotFound) {
		if _, err = m.final(ctx); err != nil {
			return nil, fmt.Errorf("%w: execution %s: %w", runtime.ErrNotFound, identity.ExecID, err)
		}
		return m, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", runtime.ErrExecUnavailable, err)
	}
	if _, err := m.control(ctx, "status", 0); err != nil {
		return nil, fmt.Errorf("%w: cannot prove helper ownership: %w", runtime.ErrExecUnavailable, err)
	}
	return m, nil
}

type managedExec struct {
	engine   *engine
	key      string
	tty      bool
	proc     process
	identity runtime.ExecIdentity

	mu         sync.Mutex
	attachment runtime.Attachment
}

func (m *managedExec) Identity() runtime.ExecIdentity { return m.identity }

func (m *managedExec) Attachment() runtime.Attachment {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.attachment
}

// errControlProcess says only a control process can answer: the VM's helper
// predates Connect, or the supervisor ended, and its final record is a file.
var errControlProcess = errors.New("the supervisor's socket does not answer")

// controlSocket asks the supervisor on its own socket, which the helper
// reaches without a process. A question the guest did not answer within
// engine.controlWait is asked again until ctx's deadline, as spawnManaged
// starts a process again: the guest was short of CPU or still loading its
// memory after a restore, which says nothing about the execution. A start is
// asked once, since its supervisor gives up on its own, and so is a ctx with
// no deadline: a close or a kill must not wait for a guest that may never
// answer.
func (m *managedExec) controlSocket(ctx context.Context, action string, grace time.Duration) (devexec.State, error) {
	_, bounded := ctx.Deadline()
	for {
		h, _, err := m.engine.reach(ctx, m.key)
		if err != nil {
			return devexec.State{}, fmt.Errorf("%w: helper %s: %w", runtime.ErrExecUnavailable, action, err)
		}
		attempt, cancel := context.WithTimeout(ctx, m.engine.controlWait)
		state, err := m.askSocket(attempt, h, action, grace)
		slow := attempt.Err() != nil
		cancel()
		if err == nil || errors.Is(err, errControlProcess) || !slow || action == "start" || !bounded || ctx.Err() != nil {
			return state, err
		}
		slog.Info("vm runtime: the guest took too long to answer for a managed execution; asking again", "vm", m.key, "action", action, "error", err)
	}
}

// askSocket is one question to the supervisor's socket. A supervisor that
// was just spawned may not listen yet, so a start waits for it.
func (m *managedExec) askSocket(ctx context.Context, h helper, action string, grace time.Duration) (devexec.State, error) {
	request := devexec.Request{Action: action, ExecID: m.identity.ExecID, ClaimToken: m.identity.ClaimToken, GraceMillis: grace.Milliseconds()}
	for {
		conn, err := connect(ctx, m.engine, m.key, h, devexec.ControlSocket(m.identity.CreationKey))
		if err == nil {
			state, exchangeErr := devexec.Exchange(ctx, conn, m.identity.CreationKey, request)
			_ = conn.Close()
			switch {
			case exchangeErr == nil:
				return runtime.ExecControlReply(action, state)
			case action != "start" && ctx.Err() == nil:
				return devexec.State{}, errControlProcess
			}
			return devexec.State{}, fmt.Errorf("%w: helper %s: %w", runtime.ErrExecUnavailable, action, exchangeErr)
		}
		switch {
		case errors.Is(err, errors.ErrUnsupported), action != "start" && errors.Is(err, guest.ErrNoSocket):
			return devexec.State{}, errControlProcess
		case !errors.Is(err, guest.ErrNoSocket):
			return devexec.State{}, fmt.Errorf("%w: helper %s: %w", runtime.ErrExecUnavailable, action, err)
		}
		select {
		case <-ctx.Done():
			return devexec.State{}, fmt.Errorf("%w: helper %s: the supervisor never listened: %w", runtime.ErrExecUnavailable, action, ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (m *managedExec) control(ctx context.Context, action string, grace time.Duration) (devexec.State, error) {
	if state, err := m.controlSocket(ctx, action, grace); !errors.Is(err, errControlProcess) {
		return state, err
	}
	_, p, att, err := m.engine.spawnManaged(ctx, m.key, "control", guest.ProcessSpec{
		Argv: runtime.ExecControlArgv(m.identity, action, grace), User: m.identity.User, Lossless: true,
	})
	if err != nil {
		return devexec.State{}, fmt.Errorf("%w: helper %s: %w", runtime.ErrExecUnavailable, action, err)
	}
	defer func() { _ = att.Close() }()
	if err = p.CloseStdin(ctx); err != nil {
		return devexec.State{}, fmt.Errorf("%w: helper %s: %w", runtime.ErrExecUnavailable, action, err)
	}
	stdout, stderr, err := readLimited(ctx, att)
	if err != nil {
		return devexec.State{}, fmt.Errorf("%w: helper %s output: %w", runtime.ErrExecUnavailable, action, err)
	}
	code, err := p.Wait(ctx)
	if err != nil {
		return devexec.State{}, fmt.Errorf("%w: helper %s: %w", runtime.ErrExecUnavailable, action, err)
	}
	return runtime.ExecControlState(m.identity, action, code, stdout, stderr)
}

// Status asks the helper whether the supervisor runs. Once it has ended, the
// supervisor's own record holds the command's exit; it outlives the helper,
// which forgets exited processes.
func (m *managedExec) Status(ctx context.Context) (runtime.ExecState, error) {
	state, err := m.status(ctx)
	return state, m.goneWithVM(ctx, err)
}

// goneWithVM reports err as runtime.ErrNotFound when the execution's VM is
// removed or not running once a change to it in progress, such as a
// destroy, has let go of its lock: the VM's helper, and the execution,
// went with it. Any other error stays as it is.
func (m *managedExec) goneWithVM(ctx context.Context, err error) error {
	if err == nil || errors.Is(err, runtime.ErrNotFound) {
		return err
	}
	unlock, lockErr := m.engine.lockCtx(ctx, m.key)
	if lockErr != nil {
		return err
	}
	defer unlock()
	if _, loadErr := m.engine.load(m.key); errors.Is(loadErr, runtime.ErrNotFound) {
		return fmt.Errorf("%w: %w: VM %s is removed: %w", runtime.ErrExecUnavailable, runtime.ErrNotFound, m.key, err)
	}
	if up, upErr := m.engine.running(ctx, m.key); upErr == nil && !up {
		return fmt.Errorf("%w: %w: VM %s is not running: %w", runtime.ErrExecUnavailable, runtime.ErrNotFound, m.key, err)
	}
	return err
}

func (m *managedExec) status(ctx context.Context) (runtime.ExecState, error) {
	st, err := m.proc.Status(ctx)
	if errors.Is(err, guest.ErrNotFound) {
		state, finalErr := m.final(ctx)
		if finalErr != nil {
			return state, fmt.Errorf("%w: %w: execution %s: %w", runtime.ErrExecUnavailable, runtime.ErrNotFound, m.identity.ExecID, finalErr)
		}
		return state, nil
	}
	if err != nil {
		return runtime.ExecState{}, fmt.Errorf("%w: %w", runtime.ErrExecUnavailable, err)
	}
	if st.Exited {
		return m.final(ctx)
	}
	return m.state(), nil
}

func (m *managedExec) state() runtime.ExecState {
	state := runtime.ExecState{Running: true, Attached: m.Attachment() != nil}
	if !state.Attached {
		state.UnavailableReason = "attachment is unavailable; the execution was detached"
	}
	return state
}

func (m *managedExec) final(ctx context.Context) (runtime.ExecState, error) {
	state := m.state()
	state.Running = false
	final, err := m.control(ctx, "status", 0)
	if err != nil {
		return state, fmt.Errorf("%w: command exit record unavailable: %w", runtime.ErrExecUnavailable, err)
	}
	if !final.Exited || final.ExitCode == nil {
		return state, fmt.Errorf("%w: helper ended without a command exit record", runtime.ErrExecUnavailable)
	}
	state.Exited, state.ExitCode = true, final.ExitCode
	return state, nil
}

func (m *managedExec) Wait(ctx context.Context) (runtime.ExitStatus, error) {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		state, err := m.Status(ctx)
		if err != nil {
			return runtime.ExitStatus{}, err
		}
		if state.Exited {
			return runtime.ExitStatus{Code: *state.ExitCode}, nil
		}
		select {
		case <-ctx.Done():
			return runtime.ExitStatus{}, ctx.Err()
		case <-tick.C:
		}
	}
}

func (m *managedExec) Stop(ctx context.Context, grace time.Duration) (runtime.ExitStatus, error) {
	st, err := m.stop(ctx, grace)
	return st, m.goneWithVM(ctx, err)
}

func (m *managedExec) stop(ctx context.Context, grace time.Duration) (runtime.ExitStatus, error) {
	if grace < 0 {
		grace = 3 * time.Second
	}
	if grace > time.Minute {
		return runtime.ExitStatus{}, errors.New("runtime: managed execution stop grace exceeds one minute")
	}
	ctx, cancel := context.WithTimeout(ctx, devexec.StartupTimeout+grace+devexec.ReapTimeout)
	defer cancel()
	st, err := m.proc.Status(ctx)
	if err != nil && !errors.Is(err, guest.ErrNotFound) {
		return runtime.ExitStatus{}, fmt.Errorf("%w: %w", runtime.ErrExecUnavailable, err)
	}
	if err == nil && !st.Exited {
		if _, err := m.control(ctx, "stop", grace); err != nil {
			return runtime.ExitStatus{}, err
		}
	}
	return m.Wait(ctx)
}

func (m *managedExec) Resize(ctx context.Context, cols, rows uint) error {
	if cols == 0 || rows == 0 || cols > 65535 || rows > 65535 {
		return errors.New("runtime: execution terminal dimensions must be between 1 and 65535")
	}
	if m.Attachment() == nil {
		return fmt.Errorf("%w: cannot resize an unavailable PTY", runtime.ErrExecUnavailable)
	}
	if !m.tty {
		return errors.New("runtime: resize: execution has no terminal")
	}
	return m.proc.Resize(ctx, guest.Size{Cols: uint16(cols), Rows: uint16(rows)})
}

func (m *managedExec) Detach() error {
	m.mu.Lock()
	attachment := m.attachment
	m.attachment = nil
	m.mu.Unlock()
	if attachment != nil {
		return attachment.Close()
	}
	return nil
}

// pipeAttachment gives a pipe execution Docker's semantics: closing its input
// ends the command's stdin, and unless the caller asked for every stream to
// be lossless, stderr drains into a buffer that drops its oldest bytes, so an
// unread stderr never stalls the lossless stdout.
type pipeAttachment struct {
	runtime.Attachment
	stdin  *pipeInput
	stderr io.Reader
}

func newPipeAttachment(e *engine, key string, p process, att runtime.Attachment, lossless bool) *pipeAttachment {
	a := &pipeAttachment{Attachment: att, stdin: &pipeInput{WriteCloser: att.Stdin(), engine: e, key: key, proc: p}, stderr: att.Stderr()}
	if !lossless {
		drained := runtime.NewStreamBuffer()
		go func() {
			_, err := io.Copy(drained, att.Stderr())
			drained.CloseWithError(err)
		}()
		a.stderr = drained
	}
	return a
}

func (a *pipeAttachment) Stdin() io.WriteCloser { return a.stdin }
func (a *pipeAttachment) Stderr() io.Reader     { return a.stderr }

type pipeInput struct {
	io.WriteCloser
	engine *engine
	key    string
	proc   process
	closed sync.Once
}

func (in *pipeInput) WriteContext(ctx context.Context, b []byte) (int, error) {
	if w, ok := in.WriteCloser.(runtime.ContextWriter); ok {
		return w.WriteContext(ctx, b)
	}
	return in.Write(b)
}

// Close ends the command's stdin once: in a guest that does not answer,
// each further try would wait out stdinCloseTimeout again. A halted guest
// is not asked: it answers nothing, and the command keeps its stdin as it
// does when the server is killed. A frozen monitor would not say whether
// its guest is halted, so a frozen VM is asked as before.
func (in *pipeInput) Close() error {
	_ = in.WriteCloser.Close()
	var err error
	in.closed.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), stdinCloseTimeout)
		defer cancel()
		if !in.engine.frozen(in.key) && in.engine.halted(ctx, in.key) {
			return
		}
		err = in.proc.CloseStdin(ctx)
	})
	return err
}
