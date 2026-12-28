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

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/devexec"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// startManagedExec runs the staged dev-exec supervisor through the helper,
// as the Docker runtime runs it through docker exec: it waits for a claim
// before it starts the command, so a lost reply cannot orphan the command.
func (e *engine) startManagedExec(ctx context.Context, key string, spec runtime.ExecSpec, tty bool) (runtime.ManagedExec, error) {
	return e.startExecIn(ctx, execPlace{key: key, id: runtime.ID(idPrefix + key)}, spec, tty)
}

func (e *engine) startExecIn(ctx context.Context, place execPlace, spec runtime.ExecSpec, tty bool) (_ runtime.ManagedExec, resultErr error) {
	key := place.key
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
	rec, err := e.managedRecord(ctx, place)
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
	execID, p, att, err := e.spawnManaged(ctx, key, "managed", guest.ProcessSpec{Argv: argv, Env: env, User: spec.User, Dir: spec.WorkingDir, TTY: size, Lossless: spec.Lossless || !tty, Helper: place.helper})
	if err != nil {
		return nil, fmt.Errorf("runtime: create managed execution: %w", err)
	}
	if !tty {
		att = newPipeAttachment(e, key, p, att, spec.Lossless)
	}
	m := &managedExec{engine: e, key: key, on: rec.remote, helper: place.helper, tty: tty, proc: p, attachment: att, identity: runtime.ExecIdentity{
		ContainerID: place.id, ExecID: execID, CreationKey: spec.CreationKey, ClaimToken: claim, User: spec.User,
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
	if spec.Created != nil {
		if _, err := m.control(ctx, "claim", 0); err != nil {
			return nil, err
		}
		if err := spec.Created(m.identity); err != nil {
			return nil, err
		}
	}
	if _, err := m.control(ctx, "start", 0); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	published = true
	return m, nil
}

// managedRecord is what a managed command of place runs as. A VM on another
// machine must be running and still have the value of each secret here: the
// command never runs without one.
func (e *engine) managedRecord(ctx context.Context, place execPlace) (*record, error) {
	if e.remoteGuest != nil {
		if _, rec, ok, err := e.remoteGuest(ctx, place.key); ok {
			if err != nil {
				return nil, err
			}
			if err = rec.refuseHelper(place); err != nil {
				return nil, err
			}
			for _, pair := range rec.Env {
				if !strings.Contains(pair, "=") {
					return nil, fmt.Errorf("%w: this server no longer has the value of %s, which VM %s on machine %s was made with", runtime.ErrExecUnavailable, pair, rec.Key, rec.remote.host)
				}
			}
			return rec, nil
		}
	}
	return e.load(place.key)
}

// refuseHelper refuses a helper beside a session on another machine, where
// none is placed.
func (r *record) refuseHelper(place execPlace) error {
	if r.remote != nil && place.helper.Run != "" {
		return r.remote.notHere("reach a helper of")
	}
	return nil
}

// recoverGuest is the guest of the VM that ran a command place names, for
// its recovery. ErrNotFound says the VM does not run, and so the command
// neither; a machine that does not answer proves nothing.
func (e *engine) recoverGuest(ctx context.Context, place execPlace) (helper, *remoteVM, error) {
	if e.remoteGuest != nil {
		if h, rec, ok, err := e.remoteGuest(ctx, place.key); ok {
			if err == nil {
				err = rec.refuseHelper(place)
			}
			switch {
			case errors.Is(err, guest.ErrVMNotRunning):
				return nil, nil, fmt.Errorf("%w: %w: %w", runtime.ErrExecUnavailable, runtime.ErrNotFound, err)
			case err != nil:
				return nil, nil, fmt.Errorf("%w: %v", runtime.ErrExecUnavailable, err)
			}
			return h, rec.remote, nil
		}
	}
	if _, err := e.load(place.key); err != nil {
		return nil, nil, err
	}
	up, err := e.running(ctx, place.key)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", runtime.ErrExecUnavailable, err)
	}
	if !up {
		return nil, nil, fmt.Errorf("%w: %w: VM %s is not running", runtime.ErrExecUnavailable, runtime.ErrNotFound, place.key)
	}
	h, err := e.helper(place.key)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", runtime.ErrExecUnavailable, err)
	}
	return h, nil, nil
}

// recoverExec proves the helper's claim. Like Docker's, the recovered
// execution has no attachment: callers reach a recovered command through its
// keeper.
func (e *engine) recoverExec(ctx context.Context, key string, identity runtime.ExecIdentity) (runtime.ManagedExec, error) {
	return e.recoverExecIn(ctx, execPlace{key: key}, identity)
}

func (e *engine) recoverExecIn(ctx context.Context, place execPlace, identity runtime.ExecIdentity) (runtime.ManagedExec, error) {
	key := place.key
	if identity.ExecID == "" || identity.CreationKey == "" || identity.ClaimToken == "" {
		return nil, fmt.Errorf("%w: incomplete identity", runtime.ErrExecUnavailable)
	}
	h, on, err := e.recoverGuest(ctx, place)
	if err != nil {
		return nil, err
	}
	p := h.Process(identity.ExecID)
	m := &managedExec{engine: e, key: key, on: on, helper: place.helper, proc: p, identity: identity}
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
	engine *engine
	key    string
	// on is the VM the command runs in when that is on another machine.
	on *remoteVM
	// helper, when its Run is set, is the helper beside key's session the
	// command runs in.
	helper   guest.HelperRef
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

// guest is the helper of the VM the command runs in, and an error once its
// session has another one: no command is looked for or started there.
func (m *managedExec) guest(ctx context.Context) (helper, error) {
	h, rec, err := m.engine.guestFor(ctx, m.key)
	if err != nil {
		return nil, err
	}
	if rec.remote != m.on {
		return nil, fmt.Errorf("vm runtime: VM %s: %w", m.key, errReplaced)
	}
	return h, nil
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
		h, err := m.guest(ctx)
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
		conn, err := connect(ctx, m.engine, execPlace{key: m.key, helper: m.helper}, h, devexec.ControlSocket(m.identity.CreationKey))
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
		Argv: runtime.ExecControlArgv(m.identity, action, grace), User: m.identity.User, Lossless: true, Helper: m.helper,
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
