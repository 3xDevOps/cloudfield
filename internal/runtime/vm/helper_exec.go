package vm

import (
	"cmp"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// helperIDPrefix starts the runtime ID of a helper beside a VM's session.
// It is no VM's ID: a call that does not route it below goes to Docker,
// which holds no such container, so nothing meant for a helper ever acts on
// the VM it runs in.
const helperIDPrefix = "vmhelper-"

// execPlace is where a managed command runs: in key's VM, and in the
// helper of that VM's session when helper names one. id is the runtime ID
// its identity carries.
type execPlace struct {
	key    string
	id     runtime.ID
	helper guest.HelperRef
}

// HelperID is the runtime ID of the helper ref beside host's session. Of
// the calls that take a runtime ID, a helper answers StartExecPipe,
// RecoverExec, Exec, Attach, Wait, Stop, Inspect and DialSocket, the last
// for a socket in a directory of root's the helper was started with or in
// its /tmp.
func HelperID(host domain.RunID, ref guest.HelperRef) runtime.ID {
	return runtime.ID(helperIDPrefix + strings.Join([]string{string(host), ref.Run, strconv.FormatUint(ref.Generation, 10), ref.Incarnation}, "/"))
}

func helperPlace(id runtime.ID) (execPlace, bool) {
	rest, ok := strings.CutPrefix(string(id), helperIDPrefix)
	if !ok {
		return execPlace{}, false
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 4 || slices.Contains(parts, "") {
		return execPlace{}, false
	}
	generation, err := strconv.ParseUint(parts[2], 10, 64)
	if err != nil {
		return execPlace{}, false
	}
	return execPlace{key: parts[0], id: id, helper: guest.HelperRef{Run: parts[1], Generation: generation, Incarnation: parts[3]}}, true
}

// helperMainID is the guest's ID of a helper's main process, one per life
// of the helper.
func helperMainID(ref guest.HelperRef) string {
	return "helper-main-" + ref.Run + "-" + ref.Incarnation
}

// StartHelperMain starts the main process of the helper id names, on a
// terminal, as a session VM's Start starts its session's: Attach reaches
// its terminal and Wait ends when it does, which is when the helper is
// removed or its VM stops. A repeat for a process that runs changes
// nothing. secret names the variables of spec.Env whose values are
// secrets.
func (r *Runtime) StartHelperMain(ctx context.Context, id runtime.ID, spec runtime.ExecSpec, secret []string) error {
	place, ok := helperPlace(id)
	if !ok {
		return fmt.Errorf("vm runtime: %s is not a helper", id)
	}
	err := r.vms.setHelperEnv(ctx, place, spec.Env, secret, false)
	if err != nil {
		return err
	}
	_, _, err = r.vms.spawn(ctx, place.key, guest.ProcessSpec{
		ID: helperMainID(place.helper), Argv: spec.Argv, User: spec.User, Dir: spec.WorkingDir,
		TTY: &guest.Size{Cols: uint16(spec.Cols), Rows: uint16(spec.Rows)}, Helper: place.helper,
	})
	if err != nil {
		return fmt.Errorf("vm runtime: start helper %s in VM %s: %w", place.helper.Run, place.key, err)
	}
	return nil
}

// ErrNoHelperEnv is a helper whose VM's record holds no environment for
// it: a server from before the record held one started it.
var ErrNoHelperEnv = errors.New("vm runtime: the VM's record holds no environment for the helper")

// HelperEnvKept reports whether the record of the VM holds the environment
// of the helper id names.
func (r *Runtime) HelperEnvKept(id runtime.ID) (bool, error) {
	place, ok := helperPlace(id)
	if !ok {
		return false, fmt.Errorf("vm runtime: %s is not a helper", id)
	}
	rec, err := r.vms.load(place.key)
	if err != nil {
		return false, err
	}
	_, kept := rec.HelperEnv[place.helper.Run]
	return kept, nil
}

// helperEnv is env, a helper's environment whose variables secret names
// hold secrets, as the record of rec's VM keeps it. The record of a team's
// VM holds no value of a secret variable: a pair that is the VM's own
// under a name the VM's spec named is kept by name alone, and every
// process of the helper is started with the VM's value (spawn). A secret
// variable of the helper with any other value, or one the VM keeps no
// value of, is refused. A pair under a name the VM's spec named that the
// helper does not call secret, with another value, is no secret now and
// is kept as given. Another VM's record keeps env as it is.
func (e *engine) helperEnv(rec *record, env, secret []string) ([]string, error) {
	if e.place(rec.Key).team == "" {
		return env, nil
	}
	own, err := e.env(rec)
	if err != nil {
		return nil, err
	}
	kept := make([]string, len(env))
	for i, pair := range env {
		name, _, ok := strings.Cut(pair, "=")
		named, called := slices.Contains(rec.SecretEnv, name), slices.Contains(secret, name)
		if kept[i] = pair; !ok || !named && !called {
			continue
		}
		at := -1
		if named {
			at = slices.IndexFunc(own, func(p string) bool { return strings.HasPrefix(p, name+"=") })
		}
		switch {
		case at >= 0 && subtle.ConstantTimeCompare([]byte(own[at]), []byte(pair)) == 1:
			kept[i] = name
		case called && at < 0:
			return nil, fmt.Errorf("vm runtime: VM %s keeps no value of the variable %s, which the helper's environment holds", rec.Key, name)
		case called:
			return nil, fmt.Errorf("vm runtime: the helper's value of the variable %s is not the one VM %s keeps", name, rec.Key)
		}
	}
	return kept, nil
}

// HelperValues reports why the record of host's VM cannot keep env, the
// environment of a helper beside host's session whose variables secret
// names hold secrets. It writes nothing.
func (r *Runtime) HelperValues(host domain.RunID, env, secret []string) error {
	if r.vms.place(string(host)).team == "" {
		return nil
	}
	rec, err := r.vms.load(string(host))
	if err == nil {
		_, err = r.vms.helperEnv(rec, env, secret)
	}
	return err
}

// setHelperEnv keeps env in the VM's record as the environment of the
// helper at place, so a server that starts later starts that helper's
// processes as this one does; remove takes it out. secret names the
// variables of env whose values are secrets.
func (e *engine) setHelperEnv(ctx context.Context, place execPlace, env, secret []string, remove bool) error {
	unlock, err := e.lockCtx(ctx, place.key)
	if err != nil {
		return err
	}
	defer unlock()
	rec, err := e.load(place.key)
	if err != nil {
		return err
	}
	if remove {
		if _, held := rec.HelperEnv[place.helper.Run]; !held {
			return nil
		}
		delete(rec.HelperEnv, place.helper.Run)
	} else {
		if env, err = e.helperEnv(rec, env, secret); err != nil {
			return err
		}
		if rec.HelperEnv == nil {
			rec.HelperEnv = map[string][]string{}
		}
		rec.HelperEnv[place.helper.Run] = env
	}
	return e.store(rec)
}

// ForgetHelper drops what the runtime keeps of the helper id names, once
// its guest removed it. A VM that is gone keeps nothing. Its error is of a
// record that still holds some of it: the caller asks again.
func (r *Runtime) ForgetHelper(id runtime.ID) error {
	place, ok := helperPlace(id)
	if !ok {
		return nil
	}
	envErr := r.vms.setHelperEnv(context.Background(), place, nil, nil, true)
	if envErr != nil && !errors.Is(envErr, runtime.ErrNotFound) {
		envErr = fmt.Errorf("vm runtime: forget the environment of helper %s in VM %s: %w", place.helper.Run, place.key, envErr)
	} else {
		envErr = nil
	}
	addrErr := r.vms.forgetHelperAddr(context.Background(), place)
	if addrErr != nil && !errors.Is(addrErr, runtime.ErrNotFound) {
		addrErr = fmt.Errorf("vm runtime: forget the address of helper %s in VM %s: %w", place.helper.Run, place.key, addrErr)
	} else {
		addrErr = nil
	}
	return errors.Join(envErr, addrErr)
}

// HostFrozen reports whether the record of host's VM reads its session as
// paused: freezeSession records a freeze before it asks the guest, and a
// failed one that no thaw undid stays recorded.
func (r *Runtime) HostFrozen(host domain.RunID) (bool, error) {
	rec, err := r.vms.load(string(host))
	if err != nil {
		return false, err
	}
	return rec.Frozen, nil
}

// HelperUser is the user host's session runs as, which owns the home and
// the checkout a helper of it shares, as the numbers the guest takes.
func (r *Runtime) HelperUser(ctx context.Context, host domain.RunID) (uid, gid int, err error) {
	h, rec, err := r.vms.guestFor(ctx, string(host))
	if err != nil {
		return 0, 0, err
	}
	user, err := r.vms.numericUser(ctx, h, rec, rec.User)
	if err != nil {
		return 0, 0, err
	}
	u, g, _ := strings.Cut(user, ":")
	if uid, err = strconv.Atoi(u); err == nil {
		gid, err = strconv.Atoi(cmp.Or(g, u))
	}
	if err != nil {
		return 0, 0, fmt.Errorf("vm runtime: the user %q of VM %s: %w", user, host, err)
	}
	return uid, gid, nil
}

// HelperSockets lists the sockets a helper gets of mounts, each on one of
// ports: those a session VM made with these mounts has forwarded to it.
// links names the host socket each port reaches, for LinkHelperSockets.
func (r *Runtime) HelperSockets(mounts []runtime.Mount, ports []uint32) ([]guest.Socket, map[uint32]string, error) {
	p, err := planMounts(nil, mounts, false, "", rootOnly)
	if err != nil {
		return nil, nil, err
	}
	if len(p.sockets) > len(ports) {
		return nil, nil, fmt.Errorf("vm runtime: a helper has %d ports for its sockets, and these mounts hold %d", len(ports), len(p.sockets))
	}
	links := make(map[uint32]string, len(p.sockets))
	for i, s := range p.sockets {
		links[ports[i]] = p.links[vsockSocket+"_"+strconv.FormatUint(uint64(s.Port), 10)]
		p.sockets[i].Port = ports[i]
	}
	return p.sockets, links, nil
}

// stopSessionHelper ends the helper's main process, which ends its Wait.
// The helper's other processes end when its guest removes it.
func (e *engine) stopSessionHelper(ctx context.Context, place execPlace) error {
	h, err := e.helper(place.key)
	if err != nil {
		return err
	}
	if err = h.Process(helperMainID(place.helper)).Signal(ctx, syscall.SIGKILL); err != nil && !errors.Is(err, guest.ErrNotFound) {
		return fmt.Errorf("vm runtime: stop helper %s of VM %s: %w", place.helper.Run, place.key, err)
	}
	return nil
}

func (e *engine) attachSessionHelper(ctx context.Context, place execPlace) (runtime.Attachment, error) {
	if _, err := e.requireRunning(ctx, place.key, "attach to a helper in"); err != nil {
		return nil, err
	}
	h, err := e.helper(place.key)
	if err != nil {
		return nil, err
	}
	return h.Process(helperMainID(place.helper)).Attach(true), nil
}

// waitSessionHelper waits for the helper's main process. A helper whose VM no
// longer runs is gone with it.
func (e *engine) waitSessionHelper(ctx context.Context, place execPlace) (runtime.ExitStatus, error) {
	h, err := e.helper(place.key)
	if err == nil {
		var code int
		if code, err = h.Process(helperMainID(place.helper)).Wait(ctx); err == nil {
			return runtime.ExitStatus{Code: code}, nil
		}
	}
	if ctx.Err() != nil {
		return runtime.ExitStatus{}, err
	}
	if up, upErr := e.running(ctx, place.key); errors.Is(err, guest.ErrNotFound) || upErr == nil && !up {
		return runtime.ExitStatus{}, fmt.Errorf("%w: helper %s of VM %s: %w", runtime.ErrNotFound, place.helper.Run, place.key, err)
	}
	return runtime.ExitStatus{}, err
}
