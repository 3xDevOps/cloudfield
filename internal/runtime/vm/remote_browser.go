package vm

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// onHostBrowser is the VM on another machine whose browser id names.
func (r *Runtime) onHostBrowser(id runtime.ID) (*remoteVM, bool) {
	key, ok := browserKey(id)
	if !ok {
		return nil, false
	}
	return r.remote.on(key)
}

// remoteBrowser is the browser of a VM on another machine, kept in memory
// only: after a restart the VM has none here, and the next one opened there
// stops what the guest still runs.
type remoteBrowser struct {
	companion
	image string
	env   []string
	relay *relay
}

// browserOf is v's browser as it is now, and an error when it has none.
func (m *remote) browserOf(v *remoteVM) (remoteBrowser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if v.browser == nil {
		return remoteBrowser{}, fmt.Errorf("vm runtime: VM %s on machine %s has no browser: %w", v.run, v.host, runtime.ErrNotFound)
	}
	return *v.browser, nil
}

// createBrowser makes the browser spec asks for in v's VM, whose machine
// gave it the disk of this server's own browser image, with the environment
// env of that image.
func (m *remote) createBrowser(ctx context.Context, v *remoteVM, spec runtime.BrowserSpec, env []string) (runtime.ID, error) {
	if err := spec.Validate(); err != nil {
		return "", err
	}
	if st, err := m.running(ctx, v, "open the browser in"); err != nil {
		return "", err
	} else if st.GetPaused() || st.GetFrozen() {
		return "", fmt.Errorf("vm runtime: open the browser in VM %s on machine %s: it is paused", v.run, v.host)
	}
	if err := m.stopBrowser(ctx, v); err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	v.browser = &remoteBrowser{
		companion: companion{CreationKey: spec.CreationKey, Control: spec.ControlHostPath, MemoryBytes: spec.MemoryLimitBytes, CPULimit: spec.CPULimit},
		image:     spec.Image, env: env,
	}
	return runtime.ID(browserPrefix + v.run), nil
}

func (m *remote) startBrowser(ctx context.Context, v *remoteVM) error {
	b, err := m.browserOf(v)
	if err != nil {
		return err
	}
	st, err := m.running(ctx, v, "start the browser in")
	if err != nil {
		return err
	}
	if st.GetUser() == "" {
		return fmt.Errorf("vm runtime: start the browser in VM %s on machine %s: the host has not sourced its user yet", v.run, v.host)
	}
	h, err := m.helperOf(v)
	if err != nil {
		return err
	}
	if err = h.StartBrowser(ctx, companionSpec(&b.companion, b.env, st.GetUser())); err != nil {
		return fmt.Errorf("vm runtime: start the browser in VM %s on machine %s: %w", v.run, v.host, err)
	}
	served := m.dialer(v, guest.BrowserPort)
	relay, err := newRelay(v.run, func(dialCtx context.Context) (net.Conn, error) {
		conn, dialErr := served(dialCtx)
		if dialErr != nil {
			return nil, dialErr
		}
		return guest.Served(dialCtx, conn, guest.BrowserPort)
	}, filepath.Join(b.Control, "browser.sock"))
	if err != nil {
		return err
	}
	// Another browser, or a VM made again, may have taken its place.
	m.mu.Lock()
	kept := v.browser != nil && v.browser.CreationKey == b.CreationKey
	if kept {
		v.browser.Started, v.browser.Paused, v.browser.relay = true, false, relay
	}
	m.mu.Unlock()
	if !kept {
		relay.close()
		return fmt.Errorf("vm runtime: the browser of VM %s on machine %s was closed while it started", v.run, v.host)
	}
	if b.relay != nil {
		b.relay.close()
	}
	return nil
}

func (m *remote) pauseBrowser(ctx context.Context, v *remoteVM, paused bool) error {
	b, err := m.browserOf(v)
	if err != nil {
		return err
	}
	if _, err = m.running(ctx, v, "pause the browser in"); err != nil {
		return err
	}
	h, err := m.helperOf(v)
	if err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, helperCallTimeout)
	defer cancel()
	if err = h.PauseBrowser(callCtx, paused); err != nil {
		return fmt.Errorf("vm runtime: browser in VM %s on machine %s: %w", v.run, v.host, err)
	}
	m.mu.Lock()
	if v.browser != nil && v.browser.CreationKey == b.CreationKey {
		v.browser.Paused = paused
	}
	m.mu.Unlock()
	return nil
}

// stopBrowser ends whatever browser v's guest runs, also one from before
// this server started. A VM that does not run has none, and neither has a
// paused one that runs again: the guest ends it then.
func (m *remote) stopBrowser(ctx context.Context, v *remoteVM) error {
	m.mu.Lock()
	b := v.browser
	v.browser = nil
	m.mu.Unlock()
	if b != nil && b.relay != nil {
		b.relay.close()
	}
	st, err := m.running(ctx, v, "stop the browser in")
	if errors.Is(err, guest.ErrVMNotRunning) || err == nil && (st.GetPaused() || st.GetFrozen()) {
		return nil
	}
	if err != nil {
		return err
	}
	h, err := m.helperOf(v)
	if err != nil {
		return err
	}
	stopCtx, cancel := context.WithTimeout(ctx, helperCallTimeout+browserStopWait)
	defer cancel()
	if err = h.StopBrowser(stopCtx); err != nil {
		return fmt.Errorf("vm runtime: stop the browser in VM %s on machine %s: %w", v.run, v.host, err)
	}
	return nil
}

func (m *remote) inspectBrowser(ctx context.Context, v *remoteVM) (runtime.BrowserInfo, error) {
	b, err := m.browserOf(v)
	if err != nil {
		return runtime.BrowserInfo{}, err
	}
	info := runtime.BrowserInfo{
		ContainerID: runtime.ID(browserPrefix + v.run), RunContainer: runtime.ID(idPrefix + v.run),
		CreationKey: b.CreationKey, Image: b.image, State: "created",
	}
	st, err := m.running(ctx, v, "read the browser of")
	switch {
	case errors.Is(err, guest.ErrVMNotRunning):
		info.State = "exited"
		return info, nil
	case err != nil:
		return runtime.BrowserInfo{}, err
	case !b.Started:
		return info, nil
	case b.Paused || st.GetPaused() || st.GetFrozen():
		info.State = "paused"
		return info, nil
	}
	h, err := m.helperOf(v)
	if err != nil {
		return runtime.BrowserInfo{}, err
	}
	statusCtx, cancel := context.WithTimeout(ctx, helperCallTimeout)
	defer cancel()
	state, err := h.Process(b.CreationKey).Status(statusCtx)
	switch {
	case errors.Is(err, guest.ErrNotFound), err == nil && state.Exited:
		info.State = "exited"
	case err != nil:
		return runtime.BrowserInfo{}, fmt.Errorf("vm runtime: browser in VM %s on machine %s: %w", v.run, v.host, err)
	default:
		info.State = "running"
	}
	return info, nil
}

// findBrowser is the VM whose browser has creationKey.
func (m *remote) findBrowser(creationKey string) (runtime.ID, bool) {
	if m == nil {
		return "", false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for run, v := range m.vms {
		if v.browser != nil && v.browser.CreationKey == creationKey {
			return runtime.ID(browserPrefix + run), true
		}
	}
	return "", false
}
