package selfupdate

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestReleaseURLsNameTheCloudfieldRepository(t *testing.T) {
	base := DefaultChecker().BaseURL()
	for got, want := range map[string]string{
		base: "https://github.com/cloudfield-ai/cloudfield",
		Manifest{Version: "v1.3.0"}.AssetURL(ManifestName): "https://github.com/cloudfield-ai/cloudfield/releases/download/v1.3.0/cloudfield-release.json",
		PointerURL(base, ChannelStable):                    "https://github.com/cloudfield-ai/cloudfield/releases/download/channels/stable.json",
	} {
		if got != want {
			t.Errorf("built %s, want %s", got, want)
		}
	}
}

func TestDownloadFromCloudfieldRepository(t *testing.T) {
	setVersion(t, "v0.9.0-beta.1", "abc1234")
	f := &fakeRelease{latest: "v0.9.0-beta.1", assets: testAssets, served: map[string][]byte{},
		builds: map[string]Release{"v0.9.0-beta.2": {Channel: ChannelBeta, Build: 412}}}
	f.setPointer(t, "v0.9.0-beta.2", 412)
	var requests atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("/previous/cloudfield/", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/cloudfield-ai"+r.URL.Path[len("/previous"):], http.StatusMovedPermanently)
	})
	mux.HandleFunc("/cloudfield-ai/cloudfield/", func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.StripPrefix("/cloudfield-ai/cloudfield", f).ServeHTTP(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	base := srv.URL + "/previous/cloudfield"
	if tag, err := LatestTag(t.Context(), base+"/releases/latest"); err != nil || tag != "v0.9.0-beta.1" {
		t.Fatalf("latest = %q, %v; want v0.9.0-beta.1", tag, err)
	}
	c := NewChannelChecker(base, time.Hour, ChannelBeta, filepath.Join(t.TempDir(), "update.json"))
	got, err := c.CheckFresh(t.Context())
	if err != nil || got.Latest != "v0.9.0-beta.2" || !got.UpdateAvailable {
		t.Fatalf("beta pointer = %+v, %v; want v0.9.0-beta.2 offered", got, err)
	}
	m, err := FetchManifestFrom(t.Context(), base, got.Latest)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "cloudfield")
	staged, err := stageIn(t.Context(), m, "cloudfield-linux-amd64", dst, filepath.Dir(dst))
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	t.Cleanup(staged.Discard)
	if body, err := os.ReadFile(staged.tmp); err != nil || string(body) != "binary" {
		t.Fatalf("staged %q, %v; want the published binary", body, err)
	}
	// latest, the pointer and its signature, the manifest and its signature
	// for the check and again here, and the asset.
	if n := requests.Load(); n != 8 {
		t.Fatalf("%d requests reached the release server, want all 8", n)
	}
}
