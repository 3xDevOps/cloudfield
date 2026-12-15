package server

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/3xDevOps/cloudfield/internal/connection/connectiontest"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

func TestConnectionProbeChecksAdmissionAndListsOneAccount(t *testing.T) {
	catalog := connectiontest.NewCatalog()
	srv := httptest.NewTLSServer(catalog)
	defer srv.Close()
	runtime := &connectionRuntime{}
	c := domain.Connection{ConnectionConfig: domain.ConnectionConfig{Transport: "http", Endpoint: srv.URL}}
	transport := &mcp.StreamableClientTransport{Endpoint: srv.URL, HTTPClient: srv.Client(), DisableStandaloneSSE: true, MaxRetries: -1}
	denied := errors.New("inactive member")
	_, err := runtime.probe(t.Context(), "reader", c, func(context.Context) error { return denied }, transport)
	if !errors.Is(err, denied) || catalog.Count("", "initialize") != 0 {
		t.Fatalf("admission: %v", err)
	}
	tools, err := runtime.probe(t.Context(), "reader", c, func(context.Context) error { return nil }, transport)
	if err != nil || len(tools) != 2 || tools[0].Name != "list_books" || tools[1].Name != "reserve_book" || catalog.Count("", "tools/list") != 1 {
		t.Fatalf("tools: %+v %v", tools, err)
	}
}
