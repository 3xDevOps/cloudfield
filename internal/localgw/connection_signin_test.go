package localgw

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestConnectionCatalogBindsSummaryAndDetailToLink(t *testing.T) {
	b, calls, _ := backendWithLostFirstResponse(t)
	for _, params := range []string{`{"gateway_link":"other"}`, `{"gateway_link":"other","id":"books"}`} {
		if _, perr := b.Call(t.Context(), "connection.catalog", json.RawMessage(params)); perr == nil || calls.Load() != 0 {
			t.Fatalf("expected linked catalog only, calls %d, error %v", calls.Load(), perr)
		}
	}
}

func TestConnectionSignInSingleSend(t *testing.T) {
	for _, method := range []string{
		"connection.signin.start", "connection.signin.token", "connection.signin.finish",
		"connection.signin.cancel", "connection.signout", "connection.add",
		"connection.update", "connection.review", "connection.refresh",
	} {
		t.Run(method, func(t *testing.T) {
			b, calls, _ := backendWithLostFirstResponse(t)
			if _, perr := b.Call(t.Context(), method, json.RawMessage(`{"gateway_link":"other"}`)); perr == nil || calls.Load() != 0 {
				t.Fatal("server binding")
			}
			p := json.RawMessage(`{"gateway_link":` + strconv.Quote(linkKey(b.(*sshBackend).cfg)) + `}`)
			duplicate := json.RawMessage(`{"gateway_link":"other",` + string(p[1:]))
			if _, perr := b.Call(t.Context(), method, duplicate); perr == nil || calls.Load() != 0 {
				t.Fatal("single binding")
			}
			if _, perr := b.Call(t.Context(), method, p); perr == nil || calls.Load() != 1 {
				t.Fatal(calls.Load(), perr)
			}
		})
	}
}

func TestConnectionLoopbackCallbackStableAcrossAttempts(t *testing.T) {
	useTempConfigDir(t)
	cfg := cli.Config{Addr: "test"}
	g, err := New(Config{CLI: cfg, Backend: &verbStubBackend{}, Connections: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()
	const path = "/local/v1/connection.signin."
	if rec := do(g, "POST", path+"listen", "{}", false); rec.Code != 401 {
		t.Fatal(rec.Code)
	}
	var port int
	state := strings.Repeat("a", 43)
	for range 2 {
		rec := do(g, "POST", path+"listen", `{"gateway_link":"test|||"}`, true)
		var pickup struct {
			Handle string
			Port   int
		}
		if rec.Code != 200 ||
			json.Unmarshal(rec.Body.Bytes(), &pickup) != nil ||
			pickup.Handle == "" ||
			pickup.Port == 0 ||
			port != 0 && port != pickup.Port {
			t.Fatal(rec.Code, rec.Body.String())
		}
		port = pickup.Port
		base := fmt.Sprintf("http://127.0.0.1:%d/connection/callback?state=%s", port, state)
		var success atomic.Int32
		callback := func(extra, host string) {
			req, _ := http.NewRequestWithContext(t.Context(), "GET", base+extra, nil)
			if host != "" {
				req.Host = host
			}
			resp, err := (&http.Client{Transport: &http.Transport{}}).Do(req)
			if err != nil {
				return
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == 200 {
				if strings.Contains(string(body), "example-code") ||
					resp.Header.Get("Cache-Control") != "no-store" ||
					resp.Header.Get("Referrer-Policy") != "no-referrer" ||
					resp.Header.Get("Content-Security-Policy") == "" {
					t.Error("return privacy")
				}
				success.Add(1)
			}
		}
		callback("&code=example-code", "")
		params := `{"gateway_link":"test|||","handle":"` + pickup.Handle + `"`
		collect := func(extra string, want int) string {
			rec := do(g, "POST", path+"collect", params+extra+"}", true)
			if rec.Code != want {
				t.Fatal(rec.Code, rec.Body.String())
			}
			return rec.Body.String()
		}
		collect(`,"state":"`+state+`"`, 200)
		for _, extra := range []string{"x&code=x", "&code=x&error=denied", "&code=x&code=y", "&state=x&code=y", "&code="} {
			callback(extra, "")
		}
		callback("&code=x", "wrong.example")
		if success.Load() != 0 {
			t.Fatal("invalid return")
		}
		var wg sync.WaitGroup
		for range 5 {
			wg.Go(func() { callback("&code=example-code", "") })
		}
		wg.Wait()
		if success.Load() != 1 || !strings.Contains(collect("", 200), "example-code") {
			t.Fatal(success.Load())
		}
		collect("", 409)
	}
}

func TestConnectionSignInExpiryShowsRetry(t *testing.T) {
	useTempConfigDir(t)
	g, err := New(Config{CLI: cli.Config{Addr: "test"}, Backend: &verbStubBackend{}, Connections: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()
	const path = "/local/v1/connection.signin."
	for _, end := range []string{"cancel", "expire", "move"} {
		rec := do(g, "POST", path+"listen", `{"gateway_link":"test|||"}`, true)
		var p struct{ Handle string }
		if json.Unmarshal(rec.Body.Bytes(), &p) != nil || p.Handle == "" {
			t.Fatal(rec.Body.String())
		}
		body := `{"gateway_link":"test|||","handle":"` + p.Handle + `"`
		switch end {
		case "cancel":
			do(g, "POST", path+"collect", body+`,"cancel":true}`, true)
		case "expire":
			g.local.expirePickup(p.Handle)
		case "move":
			g.moveTo(cli.Config{Addr: "other"}, nil)
		}
		rec = do(g, "POST", path+"collect", body+"}", true)
		if rec.Code != 409 {
			t.Fatal(rec.Code)
		}
	}
}

func TestConnectionCallbackUsesConfiguredOriginOrLoopback(t *testing.T) {
	for _, input := range []string{`{"callback":"https://other"}`, `{"state":"a","state":"b"}`, `{"code":"x","Code":"y"}`} {
		var p protocol.ConnectionSignInParams
		if protocol.DecodeConnectionParams([]byte(input), &p) == nil {
			t.Fatal(input)
		}
	}
}

func TestConnectionLinkChangeShowsSafeRecovery(t *testing.T) {
	useTempConfigDir(t)
	g, err := New(Config{CLI: cli.Config{Addr: "test"}, Backend: &verbStubBackend{}, Connections: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()
	rec := do(g, "POST", "/local/v1/connection.signin.listen", `{"gateway_link":"other"}`, true)
	var response struct {
		Error struct{ Data struct{ Detail string } }
	}
	if rec.Code == 200 || json.Unmarshal(rec.Body.Bytes(), &response) != nil || response.Error.Data.Detail != "The server changed. Reopen Settings to sign in." {
		t.Fatalf("relink: %s", rec.Body.String())
	}
}

func TestConnectionsOffHasNoListener(t *testing.T) {
	useTempConfigDir(t)
	g, err := New(Config{CLI: cli.Config{Addr: "test"}, Backend: &verbStubBackend{}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()
	for verb := range signInHandlers {
		rec := do(g, "POST", "/local/v1/"+verb, `{"gateway_link":"test|||"}`, true)
		if slices.Contains(g.verbs, verb) || rec.Code != http.StatusNotFound || g.local.listener != nil || len(g.local.pickups) != 0 {
			t.Errorf("expected inactive %s, status %d", verb, rec.Code)
		}
	}
}
