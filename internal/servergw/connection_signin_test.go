package servergw

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConnectionSignInReturnOutsideInitiatingBrowser(t *testing.T) {
	for _, target := range []string{"http://test.example/connection/callback", "https://test.example/connection/callback?state=bad&code=example-code"} {
		req := httptest.NewRequest("GET", target, nil)
		w := httptest.NewRecorder()
		(&Gateway{}).connectionReturn(w, req)
		if w.Code != 400 ||
			strings.Contains(w.Body.String(), "example-code") ||
			w.Header().Get("Cache-Control") != "no-store" ||
			!strings.Contains(w.Body.String(), "history.replaceState") {
			t.Fatal(w.Code, w.Body)
		}
	}
}
