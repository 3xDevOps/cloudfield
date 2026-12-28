package vmimage

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http/httptest"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/remote"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// A VM server that pulled the approved cloudfield-standard online and
// restarts without its release manifest asks for cloudfield-standard, which the
// store already holds. A pinned name or another digest plants nothing.
func TestStorePullKeepsTheLegacyNameOfAnApprovedAliasOnly(t *testing.T) {
	needTools(t, "mkfs.ext4")
	srv := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	host := strings.TrimPrefix(srv.URL, "http://")
	cloudfield, legacy := host+"/3xdevops/cloudfield-standard:v1.4.0", host+"/3xdevops/cloudfield-standard:v1.4.0"
	pinned := host + "/x/cloudfield-standard:prod"
	img := testImage(t, goruntime.GOARCH, standardLayers(t)...)
	digest, err := img.Digest()
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{cloudfield, pinned} {
		parsed, parseErr := name.ParseReference(ref)
		if parseErr != nil {
			t.Fatal(parseErr)
		}
		if err = remote.Write(parsed, img); err != nil {
			t.Fatal(err)
		}
	}
	other := openStore(t, nil)
	other.Aliases = []runtime.ImageAlias{{Name: cloudfield, Legacy: legacy, Digest: "sha256:" + strings.Repeat("0", 64)}}
	if _, err = other.BaseDisk(context.Background(), cloudfield); err != nil {
		t.Fatal(err)
	}
	if _, err = other.LookupBase(legacy); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("an alias at another digest tagged %s: %v", legacy, err)
	}
	s := openStore(t, nil)
	s.Aliases = []runtime.ImageAlias{{Name: cloudfield, Legacy: legacy, Digest: digest.String()}}
	if _, err = s.BaseDisk(context.Background(), pinned); err != nil {
		t.Fatal(err)
	}
	if _, err = s.LookupBase(host + "/x/cloudfield-standard:prod"); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("a pinned image planted its cloudfield-* name: %v", err)
	}
	pulled, err := s.BaseDisk(context.Background(), cloudfield)
	if err != nil {
		t.Fatal(err)
	}
	srv.Close()
	found, err := s.BaseDisk(context.Background(), legacy)
	if err != nil {
		t.Fatalf("BaseDisk(%s) offline: %v", legacy, err)
	}
	if found.ID != pulled.ID {
		t.Fatalf("%s is base %s, want the pulled %s", legacy, found.ID, pulled.ID)
	}
}
