package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
	"github.com/coder/websocket"
)

// leavingEdge enrolls any server as claimed, with plain messages, and
// answers its Unenroll with the close answer, or not at all when answer is
// nil.
func leavingEdge(answer *websocket.CloseError) http.HandlerFunc {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow() //nolint:errcheck // test edge
		ctx := r.Context()
		nonce := make([]byte, edgeproto.NonceSize)
		_, _ = rand.Read(nonce)
		write := func(m edgeproto.Message) bool {
			data, encErr := edgeproto.EncodeControl(m)
			return encErr == nil && c.Write(ctx, websocket.MessageText, data) == nil
		}
		if !write(edgeproto.Challenge{Version: edgeproto.Version, Nonce: nonce, Origin: "http://" + r.Host}) {
			return
		}
		_, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		m, err := edgeproto.DecodeControl(data)
		hello, ok := m.(edgeproto.Hello)
		if err != nil || !ok {
			return
		}
		key, err := hello.PublicKey()
		if err != nil {
			return
		}
		if !write(edgeproto.Ready{ServerID: edgeproto.ServerID(key), State: edgeproto.StateClaimed, EdgeKey: priv.Public().(ed25519.PublicKey)}) {
			return
		}
		if _, _, err = c.Read(ctx); err != nil {
			return
		}
		if answer != nil {
			_ = c.Close(answer.Code, answer.Reason)
			return
		}
		_, _, _ = c.Read(ctx)
	}
}

// edge leave on a server with a DSA host key, whose leave the edge
// refuses, prints the edge's reason and the ways to remove the server,
// and keeps edge-url. Any other answer that keeps the server prints the
// edge's reason alone and keeps edge-url too. A leave the edge applies
// prints left, one it had already applied says the edge no longer lists
// the server, and one it does not answer within the wait does as before
// and says so. Each first says, before asking the edge, what ends without
// it and how to come back.
func TestEdgeLeaveAnswers(t *testing.T) {
	warning := "without an edge nothing vouches for this server's devices, so their direct and tailnet access ends within 24 hours " +
		"of each one's last connection through the edge; tailnet logins and the server's console keep working\n" +
		"to come back, run:\n  cloudfield-server config set --config '<conf>' edge-url <url>\n  systemctl restart cloudfield-server\n" +
		"  cloudfield-server edge claim-code --config '<conf>' --admin <member id>\n"
	refused := &websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: "leave refused: DSA host key signs no control messages (sign_frames)"}
	applied := &websocket.CloseError{Code: websocket.StatusNormalClosure, Reason: "server is no longer enrolled at this edge"}
	unlisted := &websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: "server is no longer enrolled at this edge"}
	replaced := &websocket.CloseError{Code: websocket.StatusNormalClosure, Reason: "replaced by a newer connection of this server"}
	since := &websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: "unsigned; signed since 2026-12-01: update the server again, or edge operator: accept-unsigned"}
	other := &websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: "frame 0: bad signature"}
	unset := "to stop using the edge without telling it, run:\n  cloudfield-server config set --config '<conf>' edge-url \"\""
	for _, row := range []struct {
		name     string
		dsa      bool
		answer   *websocket.CloseError
		left     bool
		want     []string
		wantNone string
	}{
		{"refused", true, refused, false, []string{
			"the edge kept this server: the edge closed the control connection (status 1008): leave refused: DSA host key signs no control messages (sign_frames)\n" +
				"edge-url is unchanged: the edge removes a server at its request only over a connection whose control messages are signed (sign_frames). " +
				"To remove it, its owner presses Remove on the edge's Servers page, or the edge's operator runs `cloudfield-edge servers remove <id>`\n" + unset,
		}, "left "},
		{"replaced", false, replaced, false, []string{
			"the edge kept this server: the edge closed the control connection (status 1000): replaced by a newer connection of this server\nedge-url is unchanged\n" + unset,
		}, "Servers page"},
		{"signed since", false, since, false, []string{
			"the edge kept this server: the edge closed the control connection (status 1008): " + since.Reason + "\nedge-url is unchanged\n" + unset,
		}, "Servers page"},
		{"other refusal", false, other, false, []string{
			"the edge kept this server: the edge closed the control connection (status 1008): frame 0: bad signature\nedge-url is unchanged\n" + unset,
		}, "Servers page"},
		{"applied", false, applied, true, []string{"left <url>\n"}, "did not answer"},
		{"already removed", false, unlisted, true, []string{"left <url>\nthe edge no longer lists this server\n"}, "did not answer"},
		{"no answer", false, nil, true, []string{"left <url>\n" +
			"the edge did not answer within 200ms, so it may still list this server; its owner can remove it with Remove on the edge's Servers page\n"}, ""},
	} {
		t.Run(row.name, func(t *testing.T) {
			edge := httptest.NewServer(leavingEdge(row.answer))
			defer edge.Close()
			dir := t.TempDir()
			if row.dsa {
				writeDSAHostKey(t, dir)
			}
			id, err := serverID(dir)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "edge leave.conf")
			if err = serversetup.WriteConfig(path, map[string]string{"data-dir": dir, "edge-url": edge.URL}); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			err = edgeLeave(&out, dir, edge.URL, path, 200*time.Millisecond)
			if (err == nil) != row.left {
				t.Fatalf("edge leave = %v, want left %v", err, row.left)
			}
			got := out.String()
			if err != nil {
				got += err.Error()
			}
			t.Logf("edge leave printed:\n%s", got)
			r := strings.NewReplacer("<id>", id, "<url>", edge.URL, "<conf>", path)
			if !strings.HasPrefix(got, r.Replace(warning)) {
				t.Errorf("edge leave does not start with %q:\n%s", r.Replace(warning), got)
			}
			for _, want := range row.want {
				if !strings.Contains(got, r.Replace(want)) {
					t.Errorf("edge leave lacks %q:\n%s", r.Replace(want), got)
				}
			}
			if row.wantNone != "" && strings.Contains(got, row.wantNone) {
				t.Errorf("edge leave holds %q:\n%s", row.wantNone, got)
			}
			values, err := serversetup.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if kept := values["edge-url"] == edge.URL; kept == row.left {
				t.Errorf("edge-url = %q after edge leave, want kept %v", values["edge-url"], !row.left)
			}
		})
	}
}
