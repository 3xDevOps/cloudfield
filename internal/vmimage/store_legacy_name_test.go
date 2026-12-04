package vmimage

import (
	"context"
	"io"
	"log"
	"net/http/httptest"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// A VM server that pulled cloudfield-standard online and restarts without its
// release manifest asks for aether-standard, which the store already holds.
func TestStorePullKeepsTheLegacyNameForAnOfflineRestart(t *testing.T) {
	needTools(t, "mkfs.ext4")
	srv := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	host := strings.TrimPrefix(srv.URL, "http://")
	cloudfield, legacy := host+"/3xdevops/cloudfield-standard:v1.4.0", host+"/3xdevops/aether-standard:v1.4.0"
	parsed, err := name.ParseReference(cloudfield)
	if err != nil {
		t.Fatal(err)
	}
	if err = remote.Write(parsed, testImage(t, goruntime.GOARCH, standardLayers(t)...)); err != nil {
		t.Fatal(err)
	}
	s := openStore(t, nil)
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
