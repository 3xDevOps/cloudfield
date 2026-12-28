package vm

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// A session of a controller stops and cold starts on the worker that holds
// it, before and after the controller restarts, and leaves nothing here.
func TestAControllersSessionColdStartsOnItsWorker(t *testing.T) {
	dir := t.TempDir()
	hosts := newFakeHosts("run-a")
	open := func() *Runtime {
		r, err := NewController(t.Context(), ControllerConfig{DataDir: dir, Images: &fakeImages{}, Hosts: hosts})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := open()
	id, err := r.Create(t.Context(), sessionSpec("run-a"))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = errors.Join(r.Start(t.Context(), id), r.Stop(t.Context(), id, 0)); err != nil {
			t.Fatal(err)
		}
	}
	r = open()
	found, err := r.FindByCreationKey(t.Context(), "run-a")
	if err != nil || found != id {
		t.Fatalf("after a restart the session is %q, %v; want %q", found, err, id)
	}
	if err = r.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if got, want := hosts.sent(), []string{"admit", "create", "boot", "stop", "boot", "stop", "boot"}; !slices.Equal(got, want) {
		t.Errorf("calls = %v, want %v", got, want)
	}
	if _, err = os.Stat(filepath.Join(dir, "vm")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the controller keeps something of a VM: %v", err)
	}
}

func TestAControllerRunsNoVMHere(t *testing.T) {
	dir := t.TempDir()
	r, err := NewController(t.Context(), ControllerConfig{DataDir: dir, Images: &fakeImages{}, Hosts: newFakeHosts()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.Create(t.Context(), sessionSpec("run-b")); !errors.Is(err, runtime.ErrControllerOnly) {
		t.Errorf("create a session no worker has = %v, want ErrControllerOnly", err)
	}
	if err = r.CheckImage(t.Context(), "example.test/image:v1", "1000:1000"); !errors.Is(err, runtime.ErrControllerOnly) {
		t.Errorf("check an image = %v, want ErrControllerOnly", err)
	}
	if _, err = r.FindByCreationKey(t.Context(), "run-b"); !errors.Is(err, runtime.ErrNotFound) {
		t.Errorf("find a session no worker has = %v, want ErrNotFound", err)
	}
	if err = r.CheckSubpathAPI(t.Context()); err != nil {
		t.Errorf("check for subpath mounts: %v", err)
	}
	if err = r.vms.store(&record{Key: "run-c"}); err == nil {
		t.Fatal("a VM's record was stored with no directory for it")
	}
	if err = os.MkdirAll(r.vms.dir("run-c"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = r.vms.store(&record{Key: "run-c"}); err != nil {
		t.Fatal(err)
	}
	if _, err = NewController(t.Context(), ControllerConfig{DataDir: dir, Images: &fakeImages{}, Hosts: newFakeHosts()}); !errors.Is(err, runtime.ErrControllerOnly) {
		t.Errorf("a controller over a server's VMs = %v, want ErrControllerOnly", err)
	}
}
