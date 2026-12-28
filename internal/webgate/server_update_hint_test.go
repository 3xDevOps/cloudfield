package webgate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type unframedBackend struct{ stubBackend }

func (unframedBackend) Attach(context.Context, protocol.AttachRequest) (Terminal, protocol.AttachResponse, error) {
	return newFollowTerminal(), protocol.AttachResponse{OK: true}, nil
}

func (unframedBackend) Terminal(context.Context, protocol.TerminalRequest) (Terminal, protocol.TerminalResponse, error) {
	return newFollowTerminal(), protocol.TerminalResponse{OK: true}, nil
}

func TestAServerWithoutOrderedTerminalsIsToldBothUpdateCommands(t *testing.T) {
	g, err := New(Config{Authorize: admitAll(&unframedBackend{})})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()
	ts := httptest.NewServer(g)
	defer ts.Close()

	for _, path := range []string{"/ws/attach/run_1", "/ws/terminal?assistant_login=claude"} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err = wsjson.Write(ctx, conn, protocol.DashAttachRequest{Cols: 80, Rows: 24}); err != nil {
			t.Fatal(err)
		}
		var ack struct{ Error string }
		if err = wsjson.Read(ctx, conn, &ack); err != nil {
			t.Fatal(err)
		}
		_ = conn.CloseNow()
		cancel()
		if !strings.HasSuffix(ack.Error, "; "+cli.ServerUpdateHint) {
			t.Errorf("%s: error = %q, want it to end with the hint %q", path, ack.Error, cli.ServerUpdateHint)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/api/runs/run_1/terminal-history", nil)
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), cli.ServerUpdateHint) {
		t.Errorf("history: body = %q, want the hint %q", rec.Body.String(), cli.ServerUpdateHint)
	}
}
