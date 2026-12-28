package localgw

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type previewTestBackend struct {
	apiStubBackend
	conn net.Conn
}

func (b *previewTestBackend) Preview(ctx context.Context, req protocol.DevRunParams) (io.ReadWriteCloser, protocol.DevStreamResponse, error) {
	if b.conn == nil {
		return nil, protocol.DevStreamResponse{}, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "unsupported"}
	}
	context.AfterFunc(ctx, func() { _ = b.conn.Close() })
	return b.conn, protocol.DevStreamResponse{OK: true, SessionID: "preview-" + req.RunID}, nil
}

func TestPreviewUnavailableOnPackagedGateway(t *testing.T) {
	g, err := New(Config{Backend: &previewTestBackend{}, Packaged: "Android app"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()
	var caps protocol.GatewayCapabilities
	res := do(g, http.MethodGet, "/api/v1/capabilities", "", true)
	if err := json.Unmarshal(res.Body.Bytes(), &caps); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(caps.WS, "dev/preview") {
		t.Fatal("packaged gateway advertises a local preview")
	}
	if res := do(g, http.MethodGet, "/ws/dev/preview", "", true); res.Code != http.StatusMethodNotAllowed {
		t.Fatalf("packaged preview route: %d", res.Code)
	}
}

func TestPreviewRefusalReachesDashboard(t *testing.T) {
	g, url := newWSGateway(t, &previewTestBackend{})
	defer func() { _ = g.Close() }()
	conn := wsDial(t, url, "/ws/dev/preview", g.Token())
	writeWSJSON(t, conn, protocol.DevRunParams{RunID: "run"})
	ack := readWSJSON[protocol.DevStreamResponse](t, conn)
	if ack.OK || ack.Code != protocol.CodeMethodNotFound || ack.Error == "" {
		t.Fatalf("unsupported server: %+v", ack)
	}
	expectClose(t, conn, websocket.StatusPolicyViolation)
}

func TestPreviewRelaysLargeReplyAndDisconnect(t *testing.T) {
	local, remote := net.Pipe()
	defer func() { _ = remote.Close() }()
	if err := remote.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	g, url := newWSGateway(t, &previewTestBackend{conn: local})
	defer func() { _ = g.Close() }()
	conn := wsDial(t, url, "/ws/dev/preview", g.Token())
	writeWSJSON(t, conn, protocol.DevRunParams{RunID: "run"})
	if ack := readWSJSON[protocol.DevStreamResponse](t, conn); !ack.OK || ack.SessionID != "preview-run" {
		t.Fatalf("preview ack: %+v", ack)
	}
	if _, err := io.WriteString(remote, `{"id":1,"request":{"operation":"capture"}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	if cmd := readWSJSON[struct{ ID int }](t, conn); cmd.ID != 1 {
		t.Fatalf("preview command: %+v", cmd)
	}
	reply := `{"id":1,"image":"` + strings.Repeat("A", 128<<10) + `"}`
	if err := conn.Write(t.Context(), websocket.MessageText, []byte(reply)); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(remote)
	if line, err := r.ReadString('\n'); err != nil || line != reply+"\n" {
		t.Fatalf("preview reply: %d bytes, %v", len(line), err)
	}
	_ = conn.CloseNow()
	if _, err := r.ReadByte(); err != io.EOF {
		t.Fatalf("stream after socket disconnect: %v", err)
	}
}
