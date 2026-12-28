package sshd

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/linear/api"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// testLinearKey is shaped like a Linear API key; it is not one.
const testLinearKey = "lin_api_TESTONLY0123456789abcdefghijklmn"

func linearEnv(t *testing.T, linearAPI *httptest.Server) *testEnv {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "linear")
	return newTestEnv(t, func(c *Config) {
		c.Services.Linear = &api.Service{Keys: api.NewKeys(dir), Client: &api.Client{URL: linearAPI.URL, HTTP: linearAPI.Client()}}
	})
}

// TestLinearKeyNeverInAResult: the assistant reads the member's Linear
// status, teams and issues through the raw tool socket with the key the
// member saved, and no reply carries that key, not even an error of
// Linear's that quotes it; linear.connect is not served there.
func TestLinearKeyNeverInAResult(t *testing.T) {
	t.Parallel()
	linearAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != testLinearKey {
			_, _ = w.Write([]byte(`{"errors":[{"message":"Authentication required"}]}`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		switch {
		case bytes.Contains(body, []byte("teams")):
			_, _ = w.Write([]byte(`{"data":{"teams":{"nodes":[{"key":"ENG","name":"Engineering"}]}}}`))
		case bytes.Contains(body, []byte("assignedIssues")):
			_, _ = w.Write([]byte(`{"data":{"viewer":{"assignedIssues":{"nodes":[{"identifier":"ENG-12","title":"Fix login","url":"https://linear.app/acme/issue/ENG-12",` +
				`"state":{"name":"Todo"},"team":{"key":"ENG","name":"Engineering"},"assignee":{"name":"Alice L"},"updatedAt":"2026-12-01T10:00:00Z"}]}}}}`))
		case bytes.Contains(body, []byte("ENG-404")):
			_, _ = w.Write([]byte(`{"errors":[{"message":"no issue ENG-404 for ` + testLinearKey + `"}]}`))
		case bytes.Contains(body, []byte("issue(")):
			_, _ = w.Write([]byte(`{"data":{"issue":{"identifier":"ENG-12","title":"Fix login","url":"https://linear.app/acme/issue/ENG-12","state":{"name":"Todo"}}}}`))
		default:
			_, _ = w.Write([]byte(`{"data":{"viewer":{"name":"Alice L","organization":{"name":"Acme","urlKey":"acme"}}}}`))
		}
	}))
	t.Cleanup(linearAPI.Close)
	e := linearEnv(t, linearAPI)
	signer, alice := addMember(t, e, "Alice", domain.RoleCollaborator, false)
	if err := controlAs(t, e, signer).Call(protocol.MethodLinearConnect, protocol.LinearConnectParams{APIKey: testLinearKey}, nil); err != nil {
		t.Fatalf("alice connects: %v", err)
	}
	c := memberReadSocket(t, e, alice.ID)
	for _, read := range []struct {
		method, want string
		params       any
	}{
		{protocol.MethodLinearStatus, "Acme", nil},
		{protocol.MethodLinearTeams, "Engineering", nil},
		{protocol.MethodLinearIssues, "Fix login", protocol.LinearIssuesParams{Team: "ENG"}},
		{protocol.MethodLinearIssue, "Fix login", protocol.LinearIssueParams{Identifier: "ENG-12"}},
		{protocol.MethodLinearIssue, "ENG-404", protocol.LinearIssueParams{Identifier: "ENG-404"}},
	} {
		var out json.RawMessage
		err := c.Call(read.method, read.params, &out)
		got := string(out)
		if err != nil {
			got = err.Error()
		}
		if strings.Contains(got, "TESTONLY") || !strings.Contains(got, read.want) || rpcCode(err) == protocol.CodeMethodNotFound {
			t.Errorf("%s through the assistant's socket = %s; want %q and no key", read.method, got, read.want)
		}
	}
	err := c.Call(protocol.MethodLinearConnect, protocol.LinearConnectParams{APIKey: "lin_api_other"}, nil)
	if rpcCode(err) != protocol.CodeMethodNotFound {
		t.Fatalf("linear.connect through the assistant's socket = %v, want method not found", err)
	}
}

// TestLinearWithoutAKeyNamesTheSetting: a member who saved no Linear key
// is told, through the assistant's tool socket, where to save one.
func TestLinearWithoutAKeyNamesTheSetting(t *testing.T) {
	t.Parallel()
	linearAPI := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("Linear was called without a key")
	}))
	t.Cleanup(linearAPI.Close)
	e := linearEnv(t, linearAPI)
	c := memberReadSocket(t, e, e.member.ID)
	err := c.Call(protocol.MethodLinearIssues, protocol.LinearIssuesParams{}, nil)
	if rpcCode(err) != protocol.CodeInvalidState || !strings.Contains(err.Error(), "save a personal API key in Settings → Connections → Linear") {
		t.Fatalf("linear.issues without a key = %v, want the setting named", err)
	}
}
