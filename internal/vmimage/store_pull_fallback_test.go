package vmimage

import (
	"bytes"
	"context"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	goruntime "runtime"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/remote"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// A registry without the approved cloudfield-* name: the store builds the
// session disk from the cloudfield-* twin fetched at the signed digest, never by
// tag, and logs the failed pull.
func TestStorePullsTheLegacyNameAtTheDigestWhenTheNewNameFails(t *testing.T) {
	needTools(t, "mkfs.ext4")
	var out bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	reg := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.Method+" "+r.URL.Path)
		mu.Unlock()
		reg.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")
	cloudfield, legacy := host+"/3xdevops/cloudfield-standard:v1.4.0", host+"/3xdevops/cloudfield-standard:v1.4.0"
	img := testImage(t, goruntime.GOARCH, standardLayers(t)...)
	digest, err := img.Digest()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := name.ParseReference(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err = remote.Write(parsed, img); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	paths = nil
	mu.Unlock()
	s := openStore(t, nil)
	s.Aliases = []runtime.ImageAlias{{Name: cloudfield, Legacy: legacy, Digest: digest.String()}}
	pulled, err := s.BaseDisk(context.Background(), cloudfield)
	if err != nil {
		t.Fatalf("BaseDisk(%s): %v", cloudfield, err)
	}
	found, err := s.LookupBase(legacy)
	if err != nil || found.ID != pulled.ID {
		t.Fatalf("LookupBase(%s) = %v, %v; want the pulled base %s", legacy, found.ID, err, pulled.ID)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, p := range paths {
		if strings.HasSuffix(p, "/cloudfield-standard/manifests/v1.4.0") {
			t.Fatalf("requests = %v; the old name was fetched by tag", paths)
		}
	}
	atDigest := host + "/3xdevops/cloudfield-standard@" + digest.String()
	logged := out.String()
	if strings.Count(logged, "the old name at the same digest is used instead") != 1 || !strings.Contains(logged, cloudfield) || !strings.Contains(logged, atDigest) || !strings.Contains(logged, "NAME_UNKNOWN") {
		t.Fatalf("log = %q; want one line naming %s, %s and the registry's error", logged, cloudfield, atDigest)
	}
}

// A registry that serves a manifest but refuses its config blob or a layer
// fails that pull too: the store falls back past a refused new name, and
// names both refusals when the twin's blob is refused as well.
func TestStoreFallsBackWhenABlobIsRefused(t *testing.T) {
	needTools(t, "mkfs.ext4")
	img := testImage(t, goruntime.GOARCH, standardLayers(t)...)
	digest, err := img.Digest()
	if err != nil {
		t.Fatal(err)
	}
	config, err := img.ConfigName()
	if err != nil {
		t.Fatal(err)
	}
	layers, err := img.Layers()
	if err != nil {
		t.Fatal(err)
	}
	lower, err := layers[0].Digest()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		blob    string
		refused []string
	}{
		{config.String(), []string{"cloudfield-standard"}},
		{config.String(), []string{"cloudfield-standard", "cloudfield-standard"}},
		{lower.String(), []string{"cloudfield-standard"}},
		{lower.String(), []string{"cloudfield-standard", "cloudfield-standard"}},
	} {
		refused := tc.refused
		reg := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for _, repo := range refused {
				if r.Method == http.MethodGet && r.URL.Path == "/v2/3xdevops/"+repo+"/blobs/"+tc.blob {
					http.Error(w, "blob refused for "+repo, http.StatusForbidden)
					return
				}
			}
			reg.ServeHTTP(w, r)
		}))
		host := strings.TrimPrefix(srv.URL, "http://")
		cloudfield, legacy := host+"/3xdevops/cloudfield-standard:v1.4.0", host+"/3xdevops/cloudfield-standard:v1.4.0"
		for _, ref := range []string{cloudfield, legacy} {
			parsed, err := name.ParseReference(ref)
			if err != nil {
				t.Fatal(err)
			}
			if err = remote.Write(parsed, img); err != nil {
				t.Fatal(err)
			}
		}
		s := openStore(t, nil)
		s.Aliases = []runtime.ImageAlias{{Name: cloudfield, Legacy: legacy, Digest: digest.String()}}
		_, err := s.BaseDisk(context.Background(), cloudfield)
		srv.Close()
		if len(refused) == 1 && err != nil {
			t.Fatalf("BaseDisk(%s): %v; want the twin used", cloudfield, err)
		}
		if len(refused) == 2 && (err == nil || !strings.Contains(err.Error(), "blob refused for cloudfield-standard") || !strings.Contains(err.Error(), "blob refused for cloudfield-standard") || !strings.Contains(err.Error(), host+"/3xdevops/cloudfield-standard@"+digest.String())) {
			t.Fatalf("BaseDisk(%s) error = %v; want both refusals and the old name at the digest", cloudfield, err)
		}
	}
}
