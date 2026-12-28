package connection

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/connection/connectiontest"
)

func UseGatewayOAuthFake(t *testing.T, s *SignIns, methods []string) (*connectiontest.OAuth, *connectiontest.Tracker) {
	t.Helper()
	auth := connectiontest.NewOAuth()
	auth.BaseURL, auth.Resource, auth.Account = testOrigin, testOrigin+"/mcp", "reader"
	tracker := connectiontest.NewTracker()
	tracker.Account = auth.Authorize
	mux := http.NewServeMux()
	mux.Handle("/mcp", tracker)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/oauth-authorization-server" && r.URL.Path != "/token" {
			auth.ServeHTTP(w, r)
			return
		}
		rec := httptest.NewRecorder()
		auth.ServeHTTP(rec, r)
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Error(err)
			return
		}
		if r.URL.Path == "/token" {
			body["scope"] = "read"
		} else {
			body["token_endpoint_auth_methods_supported"] = methods
			body["scopes_supported"] = []string{"read", "write"}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rec.Code)
		_ = json.NewEncoder(w).Encode(body)
	})
	s.net = testNetwork(t, mux)
	return auth, tracker
}
