//go:build linux

package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/moby/moby/client"
)

var connectionTestID = "sha256:" + strings.Repeat("a", 64)

func connectionDocker(t *testing.T, handle http.HandlerFunc) *Docker {
	t.Helper()
	info := localCapacityInfo(t)
	socket := capacitySocketPath(t, "docker.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/info") {
			_ = json.NewEncoder(w).Encode(info)
			return
		}
		handle(w, r)
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	cli, err := client.New(client.WithHost("unix://"+socket), client.WithAPIVersion("1.52"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	return &Docker{cli: cli}
}

func TestConnectionImageLocalCommand(t *testing.T) {
	for _, tc := range []struct {
		name, id, config string
		ok               bool
	}{
		{"entrypoint", connectionTestID, `{"Entrypoint":["/mcp"]}`, true},
		{"cmd", connectionTestID, `{"Cmd":["/mcp"]}`, true},
		{"identity", "other", `{"Cmd":["/mcp"]}`, false},
		{"local", "", "", false},
		{"config", connectionTestID, "null", false},
		{"command", connectionTestID, `{}`, false},
		{"empty", connectionTestID, `{"Entrypoint":[" "],"Cmd":["arg"]}`, false},
		{"volume", connectionTestID, `{"Cmd":["/mcp"],"Volumes":{"/data":{}}}`, false},
		{"management", connectionTestID, `{"Cmd":["/mcp"],"Labels":{"aether.managed":"true"}}`, false},
		{"ownership", connectionTestID, `{"Cmd":["/mcp"],"Labels":{"cloudfield.connection.owner":"other"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := connectionDocker(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || !strings.HasSuffix(r.URL.Path, "/images/"+connectionTestID+"/json") {
					t.Errorf("request %s %s", r.Method, r.URL.Path)
				}
				if tc.id == "" {
					http.NotFound(w, r)
					return
				}
				_, _ = fmt.Fprintf(w, `{"Id":%q,"Config":%s}`, tc.id, tc.config)
			})
			if err := d.CheckConnectionImage(t.Context(), connectionTestID); (err == nil) != tc.ok {
				t.Fatalf("image check: %v", err)
			}
		})
	}
	info := localCapacityInfo(t)
	info.SwapLimit = false
	if err := capacityDocker(t, info).CheckConnectionImage(t.Context(), connectionTestID); err == nil {
		t.Fatal("require memory and swap controls")
	}
}

func TestConnectionStdioPartialStart(t *testing.T) {
	for _, stage := range []string{"attach", "start", "warning"} {
		t.Run(stage, func(t *testing.T) {
			var removed atomic.Int32
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			d := connectionDocker(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/images/"+connectionTestID+"/json"):
					_, _ = fmt.Fprintf(w, `{"Id":%q,"Config":{"Cmd":["/mcp"]}}`, connectionTestID)
				case strings.HasSuffix(r.URL.Path, "/containers/create"):
					if stage == "warning" {
						_, _ = io.WriteString(w, `{"Id":"created","Warnings":["limits"]}`)
						return
					}
					_, _ = io.WriteString(w, `{"Id":"created"}`)
				case strings.HasSuffix(r.URL.Path, "/created/attach"):
					if stage == "attach" {
						cancel()
						return
					}
					if stage != "start" {
						t.Errorf("attach at %s", stage)
					}
					c, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					defer func() { _ = c.Close() }()
					_, _ = io.WriteString(c, "HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
					_, _ = io.Copy(io.Discard, c)
				case strings.HasSuffix(r.URL.Path, "/created/start"):
					cancel()
					http.Error(w, `{"message":"start"}`, 500)
				case r.Method == "DELETE" && strings.HasSuffix(r.URL.Path, "/containers/created") && r.URL.Query().Get("force") == "1":
					removed.Add(1)
					http.Error(w, `{"message":"cleanup"}`, 500)
				default:
					t.Errorf("request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			})
			stream, err, cleanup := d.StartConnection(ctx, "server", connectionTestID)
			if stream != nil || err == nil || cleanup == nil || removed.Load() != 1 {
				t.Fatalf("start %v, cleanup %v, removals %d", err, cleanup, removed.Load())
			}
		})
	}
}

func TestConnectionStdioStopsAndReapsOwnedOnly(t *testing.T) {
	var removed atomic.Int32
	d := connectionDocker(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			if !strings.Contains(r.URL.Query().Get("filters"), "cloudfield.connection.owner=ours") || r.URL.Query().Get("all") != "1" {
				t.Errorf("sweep filter %v", r.URL)
			}
			_, _ = io.WriteString(w, `[
				{"Id":"mine","Labels":{"aether.managed":"true","cloudfield.connection.owner":"ours","cloudfield.connection.instance":"a"}},
				{"Id":"theirs","Labels":{"aether.managed":"true","cloudfield.connection.owner":"other","cloudfield.connection.instance":"b"}},
				{"Id":"unmarked","Labels":{"aether.managed":"true","cloudfield.connection.owner":"ours"}},
				{"Id":"another","Labels":{"cloudfield.connection.owner":"ours","cloudfield.connection.instance":"c"}}
			]`)
		case r.Method == "DELETE" && strings.HasSuffix(r.URL.Path, "/containers/mine"):
			removed.Add(1)
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected request: %s", r.URL)
			http.NotFound(w, r)
		}
	})
	if err := d.SweepConnections(t.Context(), "ours"); err != nil || removed.Load() != 1 {
		t.Fatalf("sweep %v, removals %d", err, removed.Load())
	}
}
