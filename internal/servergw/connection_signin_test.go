package servergw

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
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

func TestConnectionReturnRequiresAnotherTailnetNode(t *testing.T) {
	g := &Gateway{node: []netip.Addr{netip.MustParseAddr("100.64.0.1")}}
	req := httptest.NewRequest(http.MethodGet, "https://dashboard.example/connection/callback?state="+strings.Repeat("s", 43)+"&code=example-code", nil)
	req.RemoteAddr = "100.64.0.1:50000"
	req.Header.Set("Accept", "text/html")
	w := httptest.NewRecorder()
	g.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden || w.Header().Get("Cache-Control") != "no-store" ||
		w.Header().Get("Referrer-Policy") != "no-referrer" || w.Header().Get("Content-Security-Policy") == "" ||
		!strings.Contains(w.Body.String(), "history.replaceState") || strings.Contains(w.Body.String(), "example-code") {
		t.Fatalf("expected a private refusal page, got status %d and headers %v", w.Code, w.Header())
	}
}
