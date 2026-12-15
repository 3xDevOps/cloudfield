// Package connectiontest supplies local MCP and sign-in handlers for TLS tests.
package connectiontest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type counts struct {
	mu         sync.Mutex
	operations map[[2]string]int
}

func (c *counts) record(account, operation string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.operations == nil {
		c.operations = make(map[[2]string]int)
	}
	c.operations[[2]string{account, operation}]++
}

func (c *counts) Count(account, operation string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.operations[[2]string{account, operation}]
}

// Configure the handler before serving. SetTools and Count are safe during requests.
type Tracker struct {
	counts
	Account                                             func(*http.Request) string
	Legacy, SSE, LostReply, InputRequired, RepeatCursor bool
	PageSize, CallStatus, ReplyBytes, FailPage          int
	Delay, CacheTTL                                     time.Duration

	mu    sync.Mutex
	tools map[string][]trackerTool
}

type trackerTool struct {
	name string
	json.RawMessage
}

func newTracker(tools []mcp.Tool) *Tracker {
	tr := &Tracker{tools: make(map[string][]trackerTool)}
	tr.SetTools("", tools)
	return tr
}

func NewTracker() *Tracker {
	return newTracker([]mcp.Tool{
		{Name: "search_issues", Description: "Search issues", InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}}}`), Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		{Name: "create_issue", Description: "Create an issue", InputSchema: json.RawMessage(`{"type":"object","properties":{"title":{"type":"string"}}}`)},
		{Name: "comment", Description: "Add a comment", InputSchema: json.RawMessage(`{"type":"object","properties":{"issue":{"type":"string"},"body":{"type":"string"}}}`)},
		{Name: "set_status", Description: "Set issue status", InputSchema: json.RawMessage(`{"type":"object","properties":{"issue":{"type":"string"},"status":{"type":"string"}}}`)},
	})
}

func NewCatalog() *Tracker {
	return newTracker([]mcp.Tool{
		{Name: "list_books", Description: "List books", InputSchema: json.RawMessage(`{"type":"object"}`)},
		{Name: "reserve_book", Description: "Reserve a book", InputSchema: json.RawMessage(`{"type":"object","properties":{"isbn":{"type":"string"}}}`)},
	})
}

// The empty account selects the default catalog.
func (tr *Tracker) SetTools(account string, tools []mcp.Tool) {
	snapshot := make([]trackerTool, len(tools))
	for i, tool := range tools {
		data, err := json.Marshal(tool)
		if err != nil {
			panic(fmt.Errorf("encode tracker tool %q: %w", tool.Name, err))
		}
		snapshot[i] = trackerTool{tool.Name, data}
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.tools[account] = snapshot
}

func (tr *Tracker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	account := r.Header.Get("X-Account")
	if tr.Account != nil {
		account = tr.Account(r)
		if account == "" {
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
	}
	var req struct {
		ID     json.RawMessage
		Method string
		Params struct{ Cursor, Name string }
	}
	if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&req) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	tr.mu.Lock()
	tools, ok := tr.tools[account]
	if !ok {
		tools = tr.tools[""]
	}
	tr.mu.Unlock()
	reply := map[string]any{"jsonrpc": "2.0", "id": req.ID}
	caps := map[string]any{"tools": struct{}{}}
	switch req.Method {
	case "server/discover":
		if tr.Legacy {
			reply["error"] = map[string]any{"code": -32601, "message": "use initialize"}
		} else {
			reply["result"] = map[string]any{"supportedVersions": []string{"2026-07-28"}, "capabilities": caps}
		}
	case "initialize":
		reply["result"] = map[string]any{"protocolVersion": "2025-11-25", "capabilities": caps, "serverInfo": map[string]string{"name": "tracker", "version": "test"}}
	case "notifications/initialized", "notifications/cancelled":
		tr.record(account, req.Method)
		w.WriteHeader(http.StatusAccepted)
		return
	case "tools/list":
		tr.record(account, req.Method)
		start, err := strconv.Atoi(req.Params.Cursor)
		if err != nil && req.Params.Cursor != "" || start < 0 || start > len(tools) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		size := tr.PageSize
		if size <= 0 {
			size = max(len(tools), 1)
		}
		if start/size+1 == tr.FailPage {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		end := min(start+size, len(tools))
		page := map[string]any{"tools": tools[start:end], "ttlMs": tr.CacheTTL.Milliseconds()}
		if end < len(tools) {
			page["nextCursor"] = strconv.Itoa(end)
			if tr.RepeatCursor {
				page["nextCursor"] = strconv.Itoa(size)
			}
		}
		reply["result"] = page
	case "tools/call":
		tr.record(account, req.Method)
		name := req.Params.Name
		if !slices.ContainsFunc(tools, func(t trackerTool) bool { return t.name == name }) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		tr.record(account, name)
		if tr.LostReply {
			panic(http.ErrAbortHandler)
		}
		if tr.CallStatus != 0 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(tr.CallStatus)
			reply["error"] = map[string]any{"code": -32000, "message": "outside"}
			_ = json.NewEncoder(w).Encode(reply)
			return
		}
		if tr.Delay > 0 {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(tr.Delay):
			}
		}
		if tr.InputRequired {
			reply["result"] = map[string]any{"resultType": "input_required", "inputRequests": struct{}{}}
		} else {
			reply["result"] = map[string]any{
				"content":           []map[string]string{{"type": "text", "text": name + strings.Repeat(".", tr.ReplyBytes)}},
				"structuredContent": map[string]string{"operation": name},
			}
		}
	default:
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if req.Method == "initialize" || req.Method == "server/discover" {
		tr.record(account, req.Method)
	}
	data, err := json.Marshal(reply)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if tr.SSE {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", data)
	} else {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		_, _ = w.Write(data)
	}
}
