package connection

import (
	"net/http"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/connection/connectiontest"
)

func UseGatewayOAuthFake(t *testing.T, s *SignIns) (*connectiontest.OAuth, OAuthConfig) {
	t.Helper()
	auth := connectiontest.NewOAuth()
	auth.BaseURL, auth.Resource, auth.Account = testOrigin, testOrigin+"/mcp", "reader"
	tracker := connectiontest.NewTracker()
	tracker.Account = auth.Authorize
	mux := http.NewServeMux()
	mux.Handle("/mcp", tracker)
	mux.Handle("/", auth)
	s.net = testNetwork(t, mux)
	options, err := s.net.discover(t.Context(), auth.Resource, OAuthConfig{ClientMode: "dynamic", Scopes: []string{"read"}})
	if err != nil {
		t.Fatal(err)
	}
	return auth, options
}
