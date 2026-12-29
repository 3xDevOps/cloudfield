package vmimage

import (
	"bytes"
	"context"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
)

func TestStoreImportsAnImageItWasSent(t *testing.T) {
	needTools(t, "mkfs.ext4", "debugfs")
	ctx := context.Background()
	img := testImage(t, goruntime.GOARCH, standardLayers(t)...)
	digest, err := img.ConfigName()
	if err != nil {
		t.Fatal(err)
	}
	const ref = "cloudfield/member-a:1"
	saved := func() *bytes.Buffer {
		var b bytes.Buffer
		if writeErr := tarball.Write(name.MustParseReference(ref), img, &b); writeErr != nil {
			t.Fatal(writeErr)
		}
		return &b
	}
	s := openStore(t, nil)
	other := "sha256:" + strings.Repeat("0", 64)
	if _, err = s.ImportImage(ctx, ref, other, saved()); err == nil || err.Error() != "vmimage: image "+ref+" has config digest "+digest.String()+", not the "+other+" it was sent as" {
		t.Fatalf("an image sent as another = %v", err)
	}
	if _, err = s.LookupBase(ref); err == nil {
		t.Fatal("an image sent as another was tagged")
	}
	base, err := s.ImportImage(ctx, ref, digest.String(), saved())
	if err != nil {
		t.Fatal(err)
	}
	if base.ID != digest.String() || base.Config.WorkingDir != "/workspace" {
		t.Errorf("base = %+v, want ID %s and the image's config", base, digest)
	}
	if got := debugfs(t, base.Path, "cat /etc/hostname"); got != "upper" {
		t.Errorf("/etc/hostname = %q", got)
	}
	if looked, lookErr := s.LookupBase(ref); lookErr != nil || looked.ID != base.ID {
		t.Errorf("LookupBase(%s) = %+v, %v", ref, looked, lookErr)
	}
	if ids, listErr := s.Images(); listErr != nil || !slices.Equal(ids, []string{digest.String()}) {
		t.Errorf("Images() = %q, %v; want [%s]", ids, listErr, digest)
	}
	file, err := img.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	file = file.DeepCopy()
	file.RootFS.DiffIDs[0] = v1.Hash{Algorithm: "sha256", Hex: strings.Repeat("1", 64)}
	altered, err := mutate.ConfigFile(img, file)
	if err != nil {
		t.Fatal(err)
	}
	alteredDigest, err := altered.ConfigName()
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err = tarball.Write(name.MustParseReference("cloudfield/altered:1"), altered, &b); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ImportImage(ctx, "cloudfield/altered:1", alteredDigest.String(), &b); err == nil || !strings.Contains(err.Error(), "layer 1 has diff ID ") {
		t.Errorf("an image whose layers are not the ones its config names = %v", err)
	}
	if _, err = s.ImportImage(ctx, ref, digest.String(), strings.NewReader("not a tar")); err == nil || !strings.HasPrefix(err.Error(), "vmimage: read "+ref+" from the primary: ") {
		t.Errorf("an import of bytes that are no image = %v", err)
	}
}
