package connectiontest_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/connection"
	"github.com/cloudfield-ai/cloudfield/internal/connection/connectiontest"
)

func TestTrackerSetToolsSnapshotsDescriptors(t *testing.T) {
	tr := connectiontest.NewTracker()
	input := map[string]any{"type": "object", "title": "blue"}
	output := json.RawMessage(`{"type":"object","const":9007199254740992}`)
	hints := &mcp.ToolAnnotations{ReadOnlyHint: true}
	tools := []mcp.Tool{{Name: "lookup", InputSchema: input, OutputSchema: output, Annotations: hints}}
	tr.SetTools("blue", tools)
	tr.Account = func(r *http.Request) string {
		if r.URL.Path == "/green" {
			return "green"
		}
		if r.URL.Path == "/changing" && r.Header.Get("Mcp-Method") == "tools/list" {
			input["title"] = "green"
			output[len(output)-2] = '3'
			hints.ReadOnlyHint = false
			tr.SetTools("green", tools)
		}
		return "blue"
	}
	srv := httptest.NewTLSServer(tr)
	defer srv.Close()
	pin := func(path string) string {
		t.Helper()
		s, err := connection.Open(t.Context(), &mcp.StreamableClientTransport{
			Endpoint: srv.URL + path, HTTPClient: srv.Client(), DisableStandaloneSSE: true, MaxRetries: -1,
		})
		if err != nil {
			t.Fatal(err)
		}
		list, err := s.List(t.Context())
		if closeErr := s.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		if err != nil || len(list) != 1 {
			t.Fatalf("list %s = %v, %v", path, list, err)
		}
		return list[0].Pin
	}
	blue := pin("/blue")
	if pin("/changing") != blue || pin("/blue") != blue || pin("/green") == blue {
		t.Fatal("expected an independent pin for each account's snapshot")
	}
}
