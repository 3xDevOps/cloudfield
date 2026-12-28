package runtime

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/moby/moby/client"
)

const (
	cloudfieldStandard = "ghcr.io/3xdevops/cloudfield-standard:v1.4.0"
	cloudfieldStandard     = "ghcr.io/3xdevops/cloudfield-standard:v1.4.0"
	releaseDigest      = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	otherDigest        = "sha256:2222222222222222222222222222222222222222222222222222222222222222"

	cloudfieldStandardAtRelease = "ghcr.io/3xdevops/cloudfield-standard@" + releaseDigest
	refused                 = "denied: the test registry refuses this package"
)

var releaseAliases = []ImageAlias{{Name: cloudfieldStandard, Legacy: cloudfieldStandard, Digest: releaseDigest}}

type registryImage struct{ id, digest string }

// imageDaemon is a Docker API with a local tag table and a registry that
// answers pulls only while online. A pull records the registry digest in the
// image's RepoDigests, as Docker does.
type imageDaemon struct {
	t           *testing.T
	mu          sync.Mutex
	online      bool
	registry    map[string]registryImage
	local       map[string]string
	repoDigests map[string][]string
	pulls       []string
	denied      map[string]string
	streamed    map[string]string
	untaggable  map[string]bool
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
		_ = json.NewEncoder(w).Encode(map[string]any{"Id": id, "RepoDigests": f.repoDigests[id], "Config": map[string]string{"User": "1000:1000"}})
	case r.Method == http.MethodPost && path == "/images/create":
		repo := r.URL.Query().Get("fromImage")
		tag := r.URL.Query().Get("tag")
		ref := repo + ":" + tag
		if strings.HasPrefix(tag, "sha256:") {
			ref = repo + "@" + tag
		}
		f.pulls = append(f.pulls, ref)
		if msg, ok := f.denied[ref]; ok {
			http.Error(w, `{"message":"`+msg+`"}`, http.StatusForbidden)
			return
		}
		if msg, ok := f.streamed[ref]; ok {
			_, _ = w.Write([]byte(`{"status":"Pulling from x"}` + "\n" + `{"errorDetail":{"code":403,"message":"` + msg + `"}}` + "\n"))
			return
		}
		image, ok := f.registry[ref]
		if !f.online || !ok {
			http.Error(w, `{"message":"registry unreachable"}`, http.StatusInternalServerError)
			return
		}
		f.local[ref] = image.id
		f.repoDigests[image.id] = append(f.repoDigests[image.id], repo+"@"+image.digest)
		_, _ = w.Write([]byte("{}\n"))
	case r.Method == http.MethodPost && strings.HasPrefix(path, "/images/") && strings.HasSuffix(path, "/tag"):
		id, ok := f.local[strings.TrimSuffix(strings.TrimPrefix(path, "/images/"), "/tag")]
		if f.untaggable[r.URL.Query().Get("repo")+":"+r.URL.Query().Get("tag")] {
			http.Error(w, `{"message":"authorization denied by plugin"}`, http.StatusForbidden)
			return
		}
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

// newImageDaemon returns the daemon and a client of it for each alias list.
func newImageDaemon(t *testing.T, aliases ...[]ImageAlias) ([]*Docker, *imageDaemon) {
	f := &imageDaemon{t: t, online: true, local: map[string]string{}, repoDigests: map[string][]string{}, denied: map[string]string{}, streamed: map[string]string{}, untaggable: map[string]bool{}, registry: map[string]registryImage{
		cloudfieldStandard:      {"sha256:standard", releaseDigest},
		cloudfieldStandard:          {"sha256:standard", releaseDigest},
		cloudfieldStandardAtRelease: {"sha256:standard", releaseDigest},
	}}
	api := httptest.NewServer(f)
	t.Cleanup(api.Close)
	cli, err := client.New(client.WithHost("tcp://"+api.Listener.Addr().String()), client.WithAPIVersion("1.51"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	clients := make([]*Docker, len(aliases))
	for i, a := range aliases {
		clients[i] = &Docker{cli: cli, aliases: a}
	}
	return clients, f
}

func (f *imageDaemon) setOnline(online bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.online = online
}

// A server that pulled cloudfield-standard and then starts without its release
// manifest, offline, asks for cloudfield-standard, which must be on the host;
// the next start with the manifest finds cloudfield-standard again.
func TestImageUserKeepsTheLegacyNameForAnOfflineRestart(t *testing.T) {
	t.Parallel()
	d, f := newImageDaemon(t, releaseAliases, nil)
	withManifest, without := d[0], d[1]
	for _, step := range []struct {
		online bool
		d      *Docker
		ref    string
	}{{true, withManifest, cloudfieldStandard}, {false, without, cloudfieldStandard}, {true, withManifest, cloudfieldStandard}, {false, without, cloudfieldStandard}} {
		f.setOnline(step.online)
		user, err := step.d.ImageUser(t.Context(), step.ref)
		if err != nil || user != "1000:1000" {
			t.Fatalf("ImageUser(%s) online=%v = %q, %v", step.ref, step.online, user, err)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Equal(f.pulls, []string{cloudfieldStandard}) || f.local[cloudfieldStandard] != "sha256:standard" {
		t.Fatalf("pulls = %v, local tags = %v; want one pull of %s and %s on it", f.pulls, f.local, cloudfieldStandard, cloudfieldStandard)
	}
}

// A host that holds the release under its cloudfield-* name at the approved digest
// needs no registry for the cloudfield-* name.
func TestImageUserTakesTheNewNameFromTheLegacyImageAtTheDigest(t *testing.T) {
	t.Parallel()
	d, f := newImageDaemon(t, releaseAliases)
	if _, err := d[0].ImageUser(t.Context(), cloudfieldStandard); err != nil {
		t.Fatal(err)
	}
	f.setOnline(false)
	f.mu.Lock()
	f.pulls = nil
	f.mu.Unlock()
	if _, err := d[0].ImageUser(t.Context(), cloudfieldStandard); err != nil {
		t.Fatalf("ImageUser(%s) offline: %v", cloudfieldStandard, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.pulls) != 0 || f.local[cloudfieldStandard] != "sha256:standard" {
		t.Fatalf("pulls = %v, local tags = %v; want no pull and %s tagged", f.pulls, f.local, cloudfieldStandard)
	}
}

// A local cloudfield-* image at another digest is not the release's: the new name
// is pulled and the old one keeps its image.
func TestImageUserPullsWhenTheLegacyImageHasAnotherDigest(t *testing.T) {
	t.Parallel()
	d, f := newImageDaemon(t, releaseAliases)
	f.mu.Lock()
	f.local[cloudfieldStandard] = "sha256:other"
	f.repoDigests["sha256:other"] = []string{"ghcr.io/3xdevops/cloudfield-standard@" + otherDigest}
	f.mu.Unlock()
	if _, err := d[0].ImageUser(t.Context(), cloudfieldStandard); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Equal(f.pulls, []string{cloudfieldStandard}) || f.local[cloudfieldStandard] != "sha256:other" || f.local[cloudfieldStandard] != "sha256:standard" {
		t.Fatalf("pulls = %v, local tags = %v; want a pull of %s and %s left alone", f.pulls, f.local, cloudfieldStandard, cloudfieldStandard)
	}
}

// Only the approved release names are aliased: a pinned image whose name
// merely looks like one plants no cloudfield-* tag.
func TestImageUserAliasesNoPinnedImage(t *testing.T) {
	t.Parallel()
	d, f := newImageDaemon(t, releaseAliases)
	pins := []string{"registry.example/x/cloudfield-standard:prod", "registry.example/x/cloudfield-browser:prod", "ghcr.io/3xdevops/cloudfield-standard:v1.3.0"}
	f.mu.Lock()
	for _, pin := range pins {
		f.registry[pin] = registryImage{"sha256:pinned", releaseDigest}
	}
	f.mu.Unlock()
	for _, pin := range pins {
		if _, err := d[0].ImageUser(t.Context(), pin); err != nil {
			t.Fatalf("ImageUser(%s): %v", pin, err)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for tag := range f.local {
		if strings.Contains(tag, "/cloudfield-") {
			t.Fatalf("local tags = %v; a pinned image planted %s", f.local, tag)
		}
	}
}
