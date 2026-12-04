package runtime

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/moby/moby/client"
)

// imageDaemon is a Docker API with a local tag table and a registry that
// answers pulls only while online.
type imageDaemon struct {
	t        *testing.T
	mu       sync.Mutex
	online   bool
	registry map[string]string
	local    map[string]string
	pulls    []string
}

func (f *imageDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	path = "/" + path
	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/images/") && strings.HasSuffix(path, "/json"):
		id, ok := f.local[strings.TrimSuffix(strings.TrimPrefix(path, "/images/"), "/json")]
		if !ok {
			http.Error(w, `{"message":"No such image"}`, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Id":"` + id + `","Config":{"User":"1000:1000"}}`))
	case r.Method == http.MethodPost && path == "/images/create":
		ref := r.URL.Query().Get("fromImage") + ":" + r.URL.Query().Get("tag")
		f.pulls = append(f.pulls, ref)
		id, ok := f.registry[ref]
		if !f.online || !ok {
			http.Error(w, `{"message":"registry unreachable"}`, http.StatusInternalServerError)
			return
		}
		f.local[ref] = id
		_, _ = w.Write([]byte("{}\n"))
	case r.Method == http.MethodPost && strings.HasPrefix(path, "/images/") && strings.HasSuffix(path, "/tag"):
		id, ok := f.local[strings.TrimSuffix(strings.TrimPrefix(path, "/images/"), "/tag")]
		if !ok {
			http.Error(w, `{"message":"No such image"}`, http.StatusNotFound)
			return
		}
		f.local[r.URL.Query().Get("repo")+":"+r.URL.Query().Get("tag")] = id
		w.WriteHeader(http.StatusCreated)
	default:
		f.t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		http.Error(w, "unexpected", http.StatusBadRequest)
	}
}

func newImageDaemon(t *testing.T, local map[string]string) (*Docker, *imageDaemon) {
	f := &imageDaemon{t: t, online: true, local: local, registry: map[string]string{
		"ghcr.io/3xdevops/cloudfield-standard:v1.4.0": "sha256:standard",
		"ghcr.io/3xdevops/aether-standard:v1.4.0":     "sha256:standard",
	}}
	api := httptest.NewServer(f)
	t.Cleanup(api.Close)
	cli, err := client.New(client.WithHost("tcp://"+api.Listener.Addr().String()), client.WithAPIVersion("1.51"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	return &Docker{cli: cli}, f
}

// A server that pulled cloudfield-standard online and then restarts without
// its release manifest asks for aether-standard, which must be on the host.
func TestImageUserKeepsTheLegacyNameForAnOfflineRestart(t *testing.T) {
	t.Parallel()
	d, f := newImageDaemon(t, map[string]string{})
	const cloudfield, legacy = "ghcr.io/3xdevops/cloudfield-standard:v1.4.0", "ghcr.io/3xdevops/aether-standard:v1.4.0"
	for _, step := range []struct {
		online bool
		ref    string
	}{{true, cloudfield}, {false, legacy}, {true, cloudfield}, {false, legacy}} {
		f.mu.Lock()
		f.online = step.online
		f.mu.Unlock()
		user, err := d.ImageUser(t.Context(), step.ref)
		if err != nil || user != "1000:1000" {
			t.Fatalf("ImageUser(%s) online=%v = %q, %v", step.ref, step.online, user, err)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.pulls) != 1 || f.pulls[0] != cloudfield {
		t.Fatalf("pulls = %v, want one pull of %s", f.pulls, cloudfield)
	}
	if f.local[legacy] != "sha256:standard" {
		t.Fatalf("local tags = %v, want %s on the pulled image", f.local, legacy)
	}
}

func TestImageUserTagsTheLegacyNameOfAFoundImageOnly(t *testing.T) {
	t.Parallel()
	d, f := newImageDaemon(t, map[string]string{
		"ghcr.io/3xdevops/cloudfield-browser:v1.4.0":  "sha256:browser",
		"ghcr.io/3xdevops/cloudfield-standard:v1.4.0": "sha256:standard",
		"ghcr.io/3xdevops/aether-standard:v1.4.0":     "sha256:pinned",
		"ghcr.io/3xdevops/aether-browser:v1.3.0":      "sha256:old",
	})
	f.mu.Lock()
	f.online = false
	f.mu.Unlock()
	for _, ref := range []string{"ghcr.io/3xdevops/cloudfield-browser:v1.4.0", "ghcr.io/3xdevops/cloudfield-standard:v1.4.0", "ghcr.io/3xdevops/aether-browser:v1.3.0"} {
		if _, err := d.ImageUser(t.Context(), ref); err != nil {
			t.Fatalf("ImageUser(%s): %v", ref, err)
		}
	}
	want := map[string]string{
		"ghcr.io/3xdevops/cloudfield-browser:v1.4.0":  "sha256:browser",
		"ghcr.io/3xdevops/aether-browser:v1.4.0":      "sha256:browser",
		"ghcr.io/3xdevops/cloudfield-standard:v1.4.0": "sha256:standard",
		"ghcr.io/3xdevops/aether-standard:v1.4.0":     "sha256:pinned",
		"ghcr.io/3xdevops/aether-browser:v1.3.0":      "sha256:old",
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !maps.Equal(f.local, want) || len(f.pulls) != 0 {
		t.Fatalf("local tags = %v, pulls = %v; want %v and no pull", f.local, f.pulls, want)
	}
}

func TestLegacyImageName(t *testing.T) {
	t.Parallel()
	for ref, want := range map[string]string{
		"ghcr.io/3xdevops/cloudfield-standard:v1.4.0":                            "ghcr.io/3xdevops/aether-standard:v1.4.0",
		"ghcr.io/3xdevops/cloudfield-browser:v1.4.0":                             "ghcr.io/3xdevops/aether-browser:v1.4.0",
		"registry:5000/x/cloudfield-standard:v2":                                 "registry:5000/x/aether-standard:v2",
		"ghcr.io/3xdevops/aether-standard:v1.4.0":                                "",
		"ghcr.io/3xdevops/cloudfield-edge:v1.4.0":                                "",
		"ghcr.io/3xdevops/cloudfield-standard@sha256:" + strings.Repeat("a", 64): "",
		"ghcr.io/3xdevops/cloudfield-standard":                                   "",
		"cloudfield-standard:v1.4.0":                                             "",
		"sha256:" + strings.Repeat("b", 64):                                      "",
	} {
		if got := LegacyImageName(ref); got != want {
			t.Errorf("LegacyImageName(%q) = %q, want %q", ref, got, want)
		}
	}
}
