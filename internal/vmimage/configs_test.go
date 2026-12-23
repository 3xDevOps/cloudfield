package vmimage

import (
	goruntime "runtime"
	"testing"
)

// A store of configurations needs no disk tool, reads no layer, and
// answers after its registry is gone and it was opened again.
func TestConfigsKeepsAnImagesConfigurationWithoutItsDisk(t *testing.T) {
	layers := standardLayers(t)
	ref, reg, stopRegistry := push(t, testImage(t, goruntime.GOARCH, layers...))
	t.Setenv("PATH", "")
	dir := t.TempDir()
	s, err := OpenConfigs(dir, unchecked)
	if err != nil {
		t.Fatal(err)
	}
	base, err := s.BaseDisk(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if base.Config.User != "1000:1000" || base.Config.WorkingDir != "/workspace" {
		t.Errorf("configuration = %+v", base.Config)
	}
	for _, l := range layers {
		digest, digestErr := l.Digest()
		if digestErr != nil {
			t.Fatal(digestErr)
		}
		if got := reg.blobGets(digest); got != 0 {
			t.Errorf("layer %s was read %d times", digest, got)
		}
	}
	stopRegistry()
	if s, err = OpenConfigs(dir, unchecked); err != nil {
		t.Fatal(err)
	}
	if err = s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if again, againErr := s.BaseDisk(t.Context(), ref); againErr != nil || again.ID != base.ID {
		t.Errorf("after a restart = %+v, %v; want %s", again, againErr, base.ID)
	}
}
