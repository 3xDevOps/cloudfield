package vm

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/3xDevOps/cloudfield/internal/contain"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/devexec"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

const stdinCloseTimeout = 5 * time.Second

func processID(kind string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return kind + "-" + hex.EncodeToString(b[:])
}

func overrideEnv(base, extra []string) []string {
	merged := make(map[string]string, len(base)+len(extra))
	for _, list := range [][]string{base, extra} {
		for _, pair := range list {
			if k, v, ok := strings.Cut(pair, "="); ok {
				merged[k] = v
			}
		}
	}
	return runtime.EnvList(merged)
}

func (e *engine) settingUp(key string) bool { return e.flag(e.booting, key) }

// SetupStatus reports whether the guest has started the script and
// whether it still runs. Boot also waits for swap and starts Main.
func (r *Runtime) SetupStatus(ctx context.Context, id runtime.ID) (ran, running bool) {
	var h helper
	if v, ok := r.onHost(id); ok {
		var err error
		if h, err = r.remote.helperOf(v); err != nil {
			return false, false
		}
	} else if key, ok := vmKey(id); ok {
		r.vms.mu.Lock()
		h = r.vms.helpers[key]
		r.vms.mu.Unlock()
		if h == nil {
			return false, false
		}
	} else {
		return r.Docker.SetupStatus(ctx, id)
	}
	state, err := h.Process(guest.SetupID).Status(ctx)
	return err == nil, err == nil && !state.Exited
}

// attach replays Main's output from its start only to the first attach after
// this process booted the VM; later ones, like docker attach, see output from
// now on.
func (e *engine) attach(ctx context.Context, key string) (runtime.Attachment, error) {
	if _, err := e.requireRunning(ctx, key, "attach to"); err != nil {
		return nil, err
	}
	h, err := e.helper(key)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	fromStart := e.fresh[key]
	delete(e.fresh, key)
	e.mu.Unlock()
	return h.Process(guest.MainID).Attach(fromStart), nil
}

// reach returns the helper of a VM that answers an exec now.
func (e *engine) reach(ctx context.Context, key string) (helper, *record, error) {
	rec, err := e.requireRunning(ctx, key, "exec in")
	if err != nil {
		return nil, nil, err
	}
	// A paused guest would hold the exec until ctx ends; Docker refuses it.
	if e.paused(ctx, key) {
		return nil, nil, fmt.Errorf("vm runtime: exec in VM %s: it is paused", key)
	}
	h, err := e.helper(key)
	return h, rec, err
}

// dialSocket connects to a Unix socket in the VM through its helper, in
// place of an exec that would dial it.
func (e *engine) dialSocket(ctx context.Context, place execPlace, path string) (io.ReadWriteCloser, error) {
	h, _, err := e.reach(ctx, place.key)
	if err != nil {
		return nil, err
	}
	return connect(ctx, e, place, h, path)
}

// connect connects to the socket at path as place sees it: the VM, or a
// helper of its session.
func connect(ctx context.Context, e *engine, place execPlace, h helper, path string) (io.ReadWriteCloser, error) {
	var p process
	var err error
	if place.helper.Run != "" {
		p, err = h.ConnectHelper(ctx, place.helper, processID("socket"), path)
	} else {
		p, err = h.Connect(ctx, processID("socket"), path)
	}
	if err != nil {
		return nil, err
	}
	return socketConn{newPipeAttachment(e, place.key, p, p.Attach(true), true)}, nil
}

// socketConn is a connection the helper holds, as one stream. Closing it
// closes the connection's write side, which the socket's peer answers by
// closing its own; a guest that does not answer is waited for only
// stdinCloseTimeout, and a halted one not at all.
type socketConn struct{ att *pipeAttachment }

func (c socketConn) Read(p []byte) (int, error)  { return c.att.Stdout().Read(p) }
func (c socketConn) Write(p []byte) (int, error) { return c.att.Stdin().Write(p) }

func (c socketConn) WriteContext(ctx context.Context, p []byte) (int, error) {
	return c.att.stdin.WriteContext(ctx, p)
}

func (c socketConn) Close() error {
	err := c.att.Stdin().Close()
	return errors.Join(err, c.att.Close())
}

func (e *engine) spawn(ctx context.Context, key string, spec guest.ProcessSpec) (process, runtime.Attachment, error) {
	h, rec, err := e.guestFor(ctx, key)
	if err != nil {
		return nil, nil, err
	}
	if spec.User == "" {
		spec.User = rec.User
	}
	if spec.User, err = e.numericUser(ctx, h, rec, spec.User); err != nil {
		return nil, nil, err
	}
	// Docker's no-new-privileges covers every process of a session without
	// sudo, so the image's own setuid sudo cannot skip the approval shim.
	spec.NoNewPrivileges = !rec.Sudo
	base, err := e.env(rec)
	if err != nil {
		return nil, nil, err
	}
	if spec.Helper.Run != "" {
		// The VM's environment names its session; the helper's own names
		// the helper, and no process of a helper starts without it.
		own, kept := rec.HelperEnv[spec.Helper.Run]
		if !kept {
			return nil, nil, fmt.Errorf("%w: helper %s of VM %s", ErrNoHelperEnv, spec.Helper.Run, key)
		}
		base = overrideEnv(base, own)
	}
	spec.Env = overrideEnv(base, spec.Env)
	if spec.Dir == "" {
		spec.Dir = rec.WorkingDir
	}
	p, err := h.Spawn(ctx, spec)
	if err != nil {
		return nil, nil, err
	}
	return p, p.Attach(true), nil
}

// spawnManaged is spawn for a process of a managed execution, named kind and
// a random ID. A start the helper gave up on is made again until ctx's
// deadline: the guest was short of CPU or still loading its memory after a
// restore, which says nothing about what already runs in it, and nothing of
// that program ran. A ctx with no deadline gets the one start: a close or a
// kill must not wait for a guest that may never start a program again.
func (e *engine) spawnManaged(ctx context.Context, key, kind string, spec guest.ProcessSpec) (string, process, runtime.Attachment, error) {
	_, bounded := ctx.Deadline()
	for {
		spec.ID = processID(kind)
		p, att, err := e.spawn(ctx, key, spec)
		if start, ok := errors.AsType[*guest.StartError](err); !ok || !start.TimedOut || !bounded || ctx.Err() != nil {
			return spec.ID, p, att, err
		}
		slog.Info("vm runtime: the guest took too long to start a program; starting it again", "vm", key, "error", err)
	}
}

// guestFor is the helper of key's running VM and what a command in it runs
// as: this server's record, or for a VM on a host what the host lists.
func (e *engine) guestFor(ctx context.Context, key string) (helper, *record, error) {
	if e.remoteGuest != nil {
		if h, rec, ok, err := e.remoteGuest(ctx, key); ok {
			return h, rec, err
		}
	}
	return e.reach(ctx, key)
}

func (e *engine) exec(ctx context.Context, key string, argv []string, workDir string) (int, string, string, error) {
	return e.execIn(ctx, execPlace{key: key}, argv, workDir)
}

// helperExecStop bounds stopping a helper's command whose caller stopped
// waiting for it; the guest gives up confirming the stop sooner.
const helperExecStop = 10 * time.Second

// execIn is exec in place: in the VM, or in a helper of its session.
func (e *engine) execIn(ctx context.Context, place execPlace, argv []string, workDir string) (code int, stdout, stderr string, err error) {
	spec := guest.ProcessSpec{ID: processID("exec"), Argv: argv, Dir: workDir, Lossless: true, Helper: place.helper, OwnGroup: place.helper != (guest.HelperRef{})}
	if spec.OwnGroup {
		// A helper is held still and thawed with its processes, so a
		// command left behind by a caller that stopped waiting would run
		// on beside the caller's next. The guest ends every process of it
		// and answers once none is left; the stop names the command by the
		// ID chosen above, so it also reaches a spawn whose answer this
		// call did not wait for.
		defer func() {
			if ctx.Err() == nil {
				return
			}
			stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), helperExecStop)
			defer cancel()
			h, stopErr := e.helper(place.key)
			if stopErr == nil {
				stopErr = h.StopHelperProcess(stop, place.helper, spec.ID)
			}
			if errors.Is(stopErr, errors.ErrUnsupported) {
				// A guest from before the call ends the process it started
				// for the command, whose shell ends with it; a process
				// under that shell can finish the step it is in.
				stopErr = h.Process(spec.ID).Signal(stop, syscall.SIGKILL)
			}
			if stopErr != nil {
				slog.Warn("vm runtime: stop a helper's command whose caller stopped waiting", "vm", place.key, "helper", place.helper.Run, "error", stopErr)
				if err != nil {
					err = fmt.Errorf("%w; the command's processes were not confirmed stopped: %v", err, stopErr)
				}
			}
		}()
	}
	p, att, err := e.spawn(ctx, place.key, spec)
	var start *guest.StartError
	// A helper's command the guest gave up starting did not run: its
	// caller must not read that as the command's own exit.
	if errors.As(err, &start) && (!start.TimedOut || place.helper == (guest.HelperRef{})) {
		return start.Code, "", err.Error(), nil
	}
	if err != nil {
		return 0, "", "", fmt.Errorf("vm runtime: exec: %w", err)
	}
	defer func() { _ = att.Close() }()
	if err = p.CloseStdin(ctx); err != nil {
		return 0, "", "", fmt.Errorf("vm runtime: exec input: %w", err)
	}
	if stdout, stderr, err = readLimited(ctx, att); err != nil {
		return 0, stdout, stderr, fmt.Errorf("vm runtime: exec output: %w", err)
	}
	if code, err = p.Wait(ctx); err != nil {
		return 0, stdout, stderr, fmt.Errorf("vm runtime: exec wait: %w", err)
	}
	return code, stdout, stderr, nil
}

// readLimited reads both streams to their end and refuses output past
// runtime.ExecOutputLimit, which the two share.
func readLimited(ctx context.Context, att runtime.Attachment) (string, string, error) {
	var mu sync.Mutex
	total := 0
	var out, errOut bytes.Buffer
	limited := func(into *bytes.Buffer) io.Writer {
		return writerFunc(func(p []byte) (int, error) {
			mu.Lock()
			defer mu.Unlock()
			if total += len(p); total > runtime.ExecOutputLimit {
				return 0, fmt.Errorf("output passed the %d byte limit", runtime.ExecOutputLimit)
			}
			return into.Write(p)
		})
	}
	err := copyStreams(ctx, "", att, limited(&out), limited(&errOut), func() {})
	return out.String(), errOut.String(), err
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// copyStreams copies stdout and stderr at once. The first failure, or the
// end of ctx, calls abort and closes the attachment, so neither copy is left
// blocked on a guest that sends nothing. key names the VM in the log.
func copyStreams(ctx context.Context, key string, att runtime.Attachment, stdout, stderr io.Writer, onFail func()) error {
	abort := sync.OnceFunc(func() {
		onFail()
		_ = att.Close()
	})
	stop := context.AfterFunc(ctx, abort)
	defer stop()
	errs := make(chan error, 2)
	for _, pair := range [...]struct {
		w io.Writer
		r io.Reader
	}{{stdout, att.Stdout()}, {stderr, att.Stderr()}} {
		go func() {
			err := contain.Call("copy an execution's output", key, func() error {
				_, err := io.Copy(pair.w, pair.r)
				return err
			})
			if err != nil {
				abort()
			}
			errs <- err
		}()
	}
	err := errors.Join(<-errs, <-errs)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	return err
}

func (e *engine) execTTY(ctx context.Context, key string, argv []string, workDir string, cols, rows uint) (runtime.Attachment, error) {
	size := guest.Size{Cols: 80, Rows: 24}
	if cols != 0 && rows != 0 {
		size = guest.Size{Cols: uint16(min(cols, 65535)), Rows: uint16(min(rows, 65535))}
	}
	_, att, err := e.spawn(ctx, key, guest.ProcessSpec{ID: processID("tty"), Argv: argv, Dir: workDir, TTY: &size})
	var start *guest.StartError
	if errors.As(err, &start) && (start.Code == 126 || start.Code == 127) {
		return nil, &runtime.ExecExitError{Code: start.Code}
	}
	if err != nil {
		return nil, fmt.Errorf("vm runtime: exec: %w", err)
	}
	return att, nil
}

// execAttached keeps the staged helper's input open while it runs: closing
// it, when ctx ends or the output cannot be delivered, kills the command.
// As with Docker, it gets sudo's secure_path whatever its user.
func (e *engine) execAttached(ctx context.Context, key string, spec runtime.AttachedExec) (int, error) {
	argv := append([]string{coordtransport.CLIPath, devexec.Command, devexec.Attached, strconv.Itoa(len(spec.Stdin))}, spec.Argv...)
	p, att, err := e.spawn(ctx, key, guest.ProcessSpec{ID: processID("attached"), Argv: argv, Env: []string{runtime.RootPath}, User: spec.User, Dir: spec.WorkingDir, Lossless: true})
	if err != nil {
		return 0, fmt.Errorf("vm runtime: exec: %w", err)
	}
	defer func() { _ = att.Close() }()
	closeStdin := sync.OnceFunc(func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stdinCloseTimeout)
		defer cancel()
		_ = p.CloseStdin(closeCtx)
	})
	stop := context.AfterFunc(ctx, closeStdin)
	defer stop()
	if len(spec.Stdin) > 0 {
		if w, ok := att.Stdin().(runtime.ContextWriter); ok {
			_, err = w.WriteContext(ctx, spec.Stdin)
		} else {
			_, err = att.Stdin().Write(spec.Stdin)
		}
		if err != nil {
			closeStdin()
			return 0, fmt.Errorf("vm runtime: exec input: %w", err)
		}
	}
	if err = copyStreams(ctx, key, att, spec.Stdout, spec.Stderr, closeStdin); err != nil {
		return 0, fmt.Errorf("vm runtime: exec output: %w", err)
	}
	code, err := p.Wait(ctx)
	if err != nil {
		return 0, fmt.Errorf("vm runtime: exec wait: %w", err)
	}
	return code, nil
}

var numericUser = regexp.MustCompile(`^[0-9]+(:[0-9]+)?$`)

// numericUser resolves a user name, as docker exec accepts one, to the
// uid:gid the helper takes, from the guest's own user database.
func (e *engine) numericUser(ctx context.Context, h helper, rec *record, user string) (string, error) {
	if user == "" || numericUser.MatchString(user) {
		return user, nil
	}
	name, group, _ := strings.Cut(user, ":")
	script := `id -u -- "$1" && if [ -n "$2" ]; then getent group -- "$2" | cut -d: -f3; else id -g -- "$1"; fi`
	code, out, err := e.runAsRoot(ctx, h, rec, []string{"/bin/sh", "-c", script, "aether-user", name, group})
	ids := strings.Fields(out)
	if err != nil || code != 0 || len(ids) != 2 || !numericUser.MatchString(ids[0]+":"+ids[1]) {
		return "", errors.Join(err, fmt.Errorf("vm runtime: user %q is unknown in the VM: %s", user, strings.TrimSpace(out)))
	}
	return ids[0] + ":" + ids[1], nil
}

func (e *engine) runAsRoot(ctx context.Context, h helper, rec *record, argv []string) (int, string, error) {
	return e.runAs(ctx, h, rec, "0:0", argv)
}

func (e *engine) runAs(ctx context.Context, h helper, rec *record, user string, argv []string) (int, string, error) {
	p, err := h.Spawn(ctx, guest.ProcessSpec{
		ID: processID("prepare"), Argv: argv, User: user, Env: []string{runtime.RootPath}, Dir: "/", Lossless: true,
		NoNewPrivileges: !rec.Sudo,
	})
	if err != nil {
		return 0, "", err
	}
	att := p.Attach(true)
	defer func() { _ = att.Close() }()
	if err = p.CloseStdin(ctx); err != nil {
		return 0, "", err
	}
	stdout, stderr, err := readLimited(ctx, att)
	if err != nil {
		return 0, "", err
	}
	code, err := p.Wait(ctx)
	return code, stdout + stderr, err
}
