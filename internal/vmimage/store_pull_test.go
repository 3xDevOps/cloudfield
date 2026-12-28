package vmimage

import (
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/remote"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

func TestStoreReportsRefusedImageBlobs(t *testing.T) {
	img := testImage(t, goruntime.GOARCH, standardLayers(t)...)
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
	for _, blob := range []string{config.String(), lower.String()} {
		reg := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/v2/cloudfield-ai/cloudfield-standard/blobs/"+blob {
				http.Error(w, "blob refused", http.StatusForbidden)
				return
			}
			reg.ServeHTTP(w, r)
		}))
		t.Cleanup(srv.Close)
		ref := strings.TrimPrefix(srv.URL, "http://") + "/cloudfield-ai/cloudfield-standard:v1.4.0"
		parsed, err := name.ParseReference(ref)
		if err != nil {
			t.Fatal(err)
		}
		if err = remote.Write(parsed, img); err != nil {
			t.Fatal(err)
		}
		s := openStore(t, nil)
		if _, err = s.BaseDisk(t.Context(), ref); err == nil || !strings.Contains(err.Error(), "blob refused") || !strings.Contains(err.Error(), ref) {
			t.Fatalf("BaseDisk(%s) error = %v, want the registry refusal", ref, err)
		}
		if _, err = s.LookupBase(ref); !errors.Is(err, runtime.ErrNotFound) {
			t.Fatalf("LookupBase(%s) after refusal = %v", ref, err)
		}
	}
}
