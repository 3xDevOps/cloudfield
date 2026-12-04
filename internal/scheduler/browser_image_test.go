package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/browser"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// companionImageRuntime runs the sessions whose containers are named vm-* as
// session VMs, the others in Docker, and fails every companion creation
// after counting it.
type companionImageRuntime struct {
	pausingBrowserRuntime
	creates int
}

func (r *companionImageRuntime) CreateBrowser(context.Context, runtime.BrowserSpec) (runtime.ID, error) {
	r.mu.Lock()
	r.creates++
	r.mu.Unlock()
	return "", errors.New("browser create failed")
}

func (r *companionImageRuntime) created() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.creates
}

func (r *companionImageRuntime) Saves(id runtime.ID) bool {
	return strings.HasPrefix(string(id), "vm-")
}

func (r *companionImageRuntime) Save(context.Context, runtime.ID) error {
	return errors.New("unexpected save")
}

func (r *companionImageRuntime) Restore(context.Context, runtime.ID) error {
	return errors.New("unexpected restore")
}

func (r *companionImageRuntime) SavedMemory(runtime.ID) (uint64, error) { return 0, nil }

func (r *companionImageRuntime) SetCommand(context.Context, runtime.ID, []string) error {
	return nil
}

func newCompanionImageEnv(t *testing.T, image string) (*testEnv, *companionImageRuntime) {
	t.Helper()
	// The companion socket's path must stay under the 108-byte AF_UNIX bound.
	state, err := os.MkdirTemp("", "record-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(state) })
	var rt *companionImageRuntime
	e := newTestEnv(t, func(c *Config) {
		rt = &companionImageRuntime{pausingBrowserRuntime: pausingBrowserRuntime{&sweptBrowserRuntime{fakeRuntime: c.Runtime.(*fakeRuntime), browsers: make(map[runtime.ID]runtime.BrowserInfo)}}}
		c.Runtime = rt
		c.BrowserImage, c.DefaultBrowserImage = image, image
		c.StateDir = state
	})
	return e, rt
}

func recordedImages(t *testing.T, e *testEnv) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(e.sched.cfg.StateDir, "default-images"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(data)
}

// Another server on the same Docker daemon may run the same release's
// browser; a server records the browser tag only once it creates a companion
// in Docker, as a first open and a reset do.
func TestBrowserImageIsRecordedWhenADockerCompanionIsCreated(t *testing.T) {
	repo := "registry.example/aether-browser"
	current, next, last := repo+":v0.2.0", repo+":v0.3.0", repo+":v0.4.0"
	e, rt := newCompanionImageEnv(t, current)
	e.rt.images = map[string]string{current: "image", next: "image", last: "image"}
	e.sched.sweepCaches(t.Context(), false)
	if got := recordedImages(t, e); strings.Contains(got, current) {
		t.Fatalf("record = %q before any browser companion, want no browser tag", got)
	}
	e.sched.cfg.BrowserImage, e.sched.cfg.DefaultBrowserImage = next, next
	e.sched.sweepCaches(t.Context(), false)
	if !e.rt.hasImage(current) {
		t.Fatal("a server that never used a browser companion removed the browser image")
	}
	run, c := e.launchFake(t, "browser image record")
	live, err := e.sched.ResolveLiveRun(t.Context(), run.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = e.sched.browserClient(t.Context(), live, true); err == nil {
		t.Fatal("companion creation succeeded on a runtime that fails it")
	}
	if got := recordedImages(t, e); rt.created() != 1 || !strings.Contains(got, next+"\n") {
		t.Fatalf("after %d creations record = %q, want %s", rt.created(), got, next)
	}
	e.sched.cfg.BrowserImage, e.sched.cfg.DefaultBrowserImage = last, last
	d := e.sched.developmentState()
	if _, err = d.manager.Restart(t.Context(), browser.Run{ID: string(run.ID), ContainerID: c.id}); err == nil {
		t.Fatal("companion replacement succeeded on a runtime that fails it")
	}
	if got := recordedImages(t, e); rt.created() != 2 || !strings.Contains(got, last+"\n") {
		t.Fatalf("after %d creations record = %q, want %s", rt.created(), got, last)
	}
}

// A resumed companion keeps the image it was created from, and a session VM's
// companion runs from the browser disk the VM booted with; neither uses the
// current tag in Docker, so neither records it.
func TestBrowserImageIsNotRecordedOnResumeOrInAVM(t *testing.T) {
	image := "registry.example/aether-browser:v0.3.0"
	e, rt := newCompanionImageEnv(t, image)
	run, c := e.launchFake(t, "paused companion")
	companion := runtime.ID("companion-" + string(run.ID))
	journal, err := json.Marshal(browser.Status{RunID: string(run.ID), RunContainer: c.id, ContainerID: companion, CreationKey: "browser-companion", SessionID: "session", ProcessID: "process", State: "paused"})
	if err != nil {
		t.Fatal(err)
	}
	dir := browserJournalDir(e, run.ID)
	if err = os.MkdirAll(filepath.Join(dir, "control"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "state.json"), journal, 0o600); err != nil {
		t.Fatal(err)
	}
	rt.mu.Lock()
	rt.browsers[companion] = runtime.BrowserInfo{ContainerID: companion, RunContainer: c.id, CreationKey: "browser-companion", State: "paused"}
	rt.mu.Unlock()
	serveCompanion(t, dir, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"session_id":"session","released":true}`))
	})
	if err = e.sched.resumeDevelopmentBrowser(t.Context(), run.ID, c.id); err != nil {
		t.Fatal(err)
	}
	if info, inspectErr := rt.InspectBrowser(t.Context(), companion); inspectErr != nil || info.State != "running" {
		t.Fatalf("companion after resume = %+v, %v; want running", info, inspectErr)
	}
	if got := recordedImages(t, e); strings.Contains(got, image) {
		t.Fatalf("record = %q after a resume, want no browser tag", got)
	}

	vmRun, vm := domain.RunID("vm-session"), runtime.ID("vm-session")
	e.addCompanion(t, rt.sweptBrowserRuntime, vmRun, vm, "vmb-session", true)
	d := e.sched.developmentState()
	if _, err = d.manager.Restart(t.Context(), browser.Run{ID: string(vmRun), ContainerID: vm}); err == nil {
		t.Fatal("companion replacement succeeded on a runtime that fails it")
	}
	if got := recordedImages(t, e); rt.created() != 1 || strings.Contains(got, image) {
		t.Fatalf("after %d creations record = %q after a VM's reset, want no browser tag", rt.created(), got)
	}
}
