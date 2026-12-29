package vm

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// TestOnlyAReplacedTerminalContainerIsKept gives a Docker daemon the
// containers of two servers' members, all running. Of this server's
// members, the containers that hold nothing are removed at once and the
// terminals' are stopped and kept through a Destroy. A kept one goes when
// the scheduler asks for it by its creation key, except one that would not
// stop, which only a removal that is not onlyStopped takes.
func TestOnlyAReplacedTerminalContainerIsKept(t *testing.T) {
	keys := map[string]string{
		"terminal":  "terminal:mem-here",
		"stuck":     "terminal:mem-stuck",
		"assistant": "assistant:mem-here",
		"install":   "assistant-install:mem-here",
		"updater":   "harness-update-mem-here-claude",
		"session":   "run-docker-era",
		"elsewhere": "terminal:mem-elsewhere",
	}
	running := map[string]bool{}
	for id := range keys {
		running[id] = true
	}
	var removed []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, path, _ := strings.Cut(r.URL.Path, "/containers/")
		id, action, _ := strings.Cut(path, "/")
		switch {
		case r.Method == http.MethodGet && path == "json":
			var list []map[string]any
			for id, key := range keys {
				if !slices.Contains(removed, id) {
					list = append(list, map[string]any{"Id": id, "Labels": map[string]string{"cloudfield.managed": "true", "cloudfield.creation-key": key}})
				}
			}
			_ = json.NewEncoder(w).Encode(list)
		case r.Method == http.MethodGet && action == "json":
			pid := 0
			if running[id] {
				pid = 4242
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": id, "State": map[string]int{"Pid": pid}})
		case r.Method == http.MethodPost && action == "stop" && id == "stuck":
			http.Error(w, `{"message":"cannot stop container"}`, http.StatusInternalServerError)
		case r.Method == http.MethodPost && action == "stop":
			running[id] = false
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && action == "":
			removed = append(removed, id)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusBadRequest)
		}
	}))
	defer api.Close()
	t.Setenv("DOCKER_HOST", "tcp://"+api.Listener.Addr().String())
	t.Setenv("DOCKER_API_VERSION", "1.51")
	t.Setenv("DOCKER_CERT_PATH", "")
	docker, err := runtime.NewDocker()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = docker.Close() }()
	r := &Runtime{Docker: docker}
	gone := func(want ...string) {
		t.Helper()
		slices.Sort(removed)
		if !slices.Equal(removed, want) {
			t.Fatalf("removed %v, want only %v", removed, want)
		}
	}

	r.RetireDockerContainers(t.Context(), []string{"mem-here", "mem-stuck"})
	gone("assistant", "install", "updater")
	if running["terminal"] || !running["session"] || !running["elsewhere"] {
		t.Fatalf("running after the server started = %v, want only this server's terminal stopped", running)
	}
	for _, id := range []runtime.ID{"terminal", "stuck"} {
		if err := r.Destroy(t.Context(), id); err != nil {
			t.Fatalf("Destroy of a replaced terminal container: %v", err)
		}
	}
	gone("assistant", "install", "updater")

	for key, want := range map[string]bool{"terminal:mem-stuck": false, "terminal:mem-elsewhere": false, "terminal:mem-here": true} {
		if got, err := r.RemoveReplacedContainer(t.Context(), key, true); err != nil || got != want {
			t.Fatalf("RemoveReplacedContainer(%s, onlyStopped) = %v, %v, want %v", key, got, err, want)
		}
	}
	gone("assistant", "install", "terminal", "updater")
	if got, err := r.RemoveReplacedContainer(t.Context(), "terminal:mem-here", true); err != nil || got {
		t.Fatalf("a second RemoveReplacedContainer = %v, %v, want nothing left to remove", got, err)
	}

	if got, err := r.RemoveReplacedContainer(t.Context(), "terminal:mem-stuck", false); err != nil || !got {
		t.Fatalf("RemoveReplacedContainer of a running container = %v, %v, want it removed", got, err)
	}
	gone("assistant", "install", "stuck", "terminal", "updater")
}
