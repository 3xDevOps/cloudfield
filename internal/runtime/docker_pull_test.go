package runtime

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/moby/moby/client"
)

func TestImageUserPullsOnlyTheRequestedImage(t *testing.T) {
	for _, mode := range []string{"success", "denied", "stream error"} {
		t.Run(mode, func(t *testing.T) {
			const repo = "ghcr.io/cloudfield-ai/cloudfield-standard"
			const ref = repo + ":v1.4.0"
			var mu sync.Mutex
			var pulls []string
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				switch {
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/images/"+ref+"/json"):
					if len(pulls) == 0 || mode != "success" {
						http.Error(w, `{"message":"No such image"}`, http.StatusNotFound)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"Id":"sha256:standard","Config":{"User":"1000:1000"}}`))
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/images/create"):
					pulls = append(pulls, r.URL.Query().Get("fromImage")+":"+r.URL.Query().Get("tag"))
					switch mode {
					case "denied":
						http.Error(w, `{"message":"pull refused"}`, http.StatusForbidden)
					case "stream error":
						_, _ = w.Write([]byte(`{"status":"Pulling"}
{"errorDetail":{"code":403,"message":"pull refused"}}
`))
					default:
						_, _ = w.Write([]byte("{}\n"))
					}
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
					http.Error(w, "unexpected", http.StatusBadRequest)
				}
			}))
			defer api.Close()
			cli, err := client.New(client.WithHost("tcp://"+api.Listener.Addr().String()), client.WithAPIVersion("1.51"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cli.Close() })
			d := &Docker{cli: cli}
			user, err := d.ImageUser(t.Context(), ref)
			if mode == "success" {
				if err != nil || user != "1000:1000" {
					t.Fatalf("ImageUser = %q, %v", user, err)
				}
				if _, err = d.ImageUser(t.Context(), ref); err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), ref) || !strings.Contains(err.Error(), "pull refused") {
				t.Fatalf("ImageUser error = %v, want the registry refusal", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(pulls, []string{ref}) {
				t.Fatalf("pulls = %v, want only %s", pulls, ref)
			}
		})
	}
}
