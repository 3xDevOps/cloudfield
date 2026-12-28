//go:build linux

package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

var connectionTestID = "sha256:" + strings.Repeat("a", 64)

func connectionDocker(t *testing.T, handle http.HandlerFunc) *Docker {
	t.Helper()
	info := localCapacityInfo(t)
	info.CgroupDriver, info.CgroupVersion = "cgroupfs", "2"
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

func TestConnectionStdioMissingSystemdSlice(t *testing.T) {
	parent, err := connectionParent(t.TempDir(), "systemd", "2")
	if parent != "" || !errors.Is(err, ErrConnectionDocker) || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("parent %q, expected active slice check: %v", parent, err)
	}
}

func TestConnectionStdioNoSwapParent(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "cloudfield.slice", "cloudfield-connections.slice")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ driver, version, ceiling, parent string }{
		{"cgroupfs", "2", "", "/cloudfield"},
		{"cgroupfs", "1", "", ""},
		{"other", "2", "", ""},
		{"systemd", "2", "max", ""},
		{"systemd", "2", "4096", ""},
		{"systemd", "2", "0", "cloudfield-connections.slice"},
		{"systemd", "1", "0", ""},
	} {
		if tc.ceiling != "" {
			if err := os.WriteFile(filepath.Join(dir, "memory.swap.max"), []byte(tc.ceiling+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		got, err := connectionParent(root, tc.driver, tc.version)
		if got != tc.parent || (err == nil) != (tc.parent != "") || err != nil && !errors.Is(err, ErrConnectionDocker) {
			t.Errorf("%+v: parent %q, error %v", tc, got, err)
		}
	}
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
		{"management", connectionTestID, `{"Cmd":["/mcp"],"Labels":{"cloudfield.managed":"true"}}`, false},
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
					var req container.CreateRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.HostConfig == nil ||
						req.HostConfig.CgroupParent != "/cloudfield" || req.HostConfig.MemorySwap != req.HostConfig.Memory {
						t.Errorf("connection resource controls: %+v, %v", req.HostConfig, err)
					}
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
				{"Id":"mine","Names":["/cloudfield-connection-ours-a"],"Labels":{"cloudfield.managed":"true","cloudfield.connection.owner":"ours","cloudfield.connection.instance":"a"}},
				{"Id":"theirs","Labels":{"cloudfield.managed":"true","cloudfield.connection.owner":"other","cloudfield.connection.instance":"b"}},
				{"Id":"unmarked","Labels":{"cloudfield.managed":"true","cloudfield.connection.owner":"ours"}},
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

func TestConnectionSweepRequiresDedicatedIdentity(t *testing.T) {
	cfg, _ := (&Docker{}).containerConfig(Spec{Image: connectionTestID, CreationKey: "run-1"}, "")
	cfg.Labels[labelConnectionOwner] = "ours"
	cfg.Labels[labelConnectionInstance] = "a"
	unkeyed := map[string]string{labelManaged: "true", labelConnectionOwner: "ours", labelConnectionInstance: "a"}
	var removed atomic.Int32
	d := connectionDocker(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			_ = json.NewEncoder(w).Encode([]container.Summary{
				{ID: "session", Names: []string{"/cloudfield-run-one"}, Labels: cfg.Labels},
				{ID: "keyed", Names: []string{"/cloudfield-connection-ours-a"}, Labels: cfg.Labels},
				{ID: "ordinary", Names: []string{"/cloudfield-run-two"}, Labels: unkeyed},
				{ID: "different", Names: []string{"/cloudfield-connection-ours-b"}, Labels: unkeyed},
				{ID: "offline", Names: []string{"/cloudfield-connection-ours-c"}, Labels: map[string]string{
					labelManaged: "true", labelConnectionOwner: "ours", labelConnectionInstance: "c",
				}},
			})
		case r.Method == "DELETE" && strings.HasSuffix(r.URL.Path, "/containers/offline"):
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

func TestConnectionStdioReconcilesCanceledCreate(t *testing.T) {
	for _, outcome := range []string{"published", "unconfirmed"} {
		t.Run(outcome, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			lookup, stop := context.WithCancel(t.Context())
			defer stop()
			var pending atomic.Pointer[container.Summary]
			var lists, removed atomic.Int32
			d := connectionDocker(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/images/"+connectionTestID+"/json"):
					_, _ = fmt.Fprintf(w, `{"Id":%q,"Config":{"Cmd":["/mcp"]}}`, connectionTestID)
				case strings.HasSuffix(r.URL.Path, "/containers/create"):
					var cfg container.Config
					if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
						t.Error(err)
					}
					name, instance := r.URL.Query().Get("name"), cfg.Labels[labelConnectionInstance]
					if instance == "" || name != "cloudfield-connection-ours-"+instance {
						t.Errorf("name %q, instance %q", name, instance)
					}
					pending.Store(&container.Summary{ID: "late", Names: []string{"/" + name}, Labels: cfg.Labels})
					cancel()
				case strings.HasSuffix(r.URL.Path, "/containers/json"):
					if lists.Add(1) == 1 || outcome == "unconfirmed" {
						if lists.Load() == 2 {
							stop()
						}
						_, _ = io.WriteString(w, "[]")
						return
					}
					_ = json.NewEncoder(w).Encode([]*container.Summary{pending.Load()})
				case r.Method == "DELETE" && strings.HasSuffix(r.URL.Path, "/containers/late") && r.URL.Query().Get("force") == "1":
					removed.Add(1)
					w.WriteHeader(204)
				default:
					t.Errorf("unexpected request: %s", r.URL)
					http.NotFound(w, r)
				}
			})
			stream, err, cleanup := d.StartConnection(ctx, "ours", connectionTestID)
			var uncertain *ConnectionCreateError
			if stream != nil || !errors.As(err, &uncertain) || cleanup != nil {
				t.Fatalf("start %v, cleanup %v", err, cleanup)
			}
			cleanup = uncertain.Reconcile(lookup)
			if lists.Load() < 2 {
				t.Fatalf("reconciliation lists %d", lists.Load())
			}
			if outcome == "published" && (cleanup != nil || removed.Load() != 1) ||
				outcome == "unconfirmed" && (cleanup == nil || removed.Load() != 0) {
				t.Fatalf("cleanup %v, removals %d", cleanup, removed.Load())
			}
		})
	}
}

func TestConnectionStdioLateCreateAfterEmptyRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	lookup, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	var pending atomic.Pointer[container.Summary]
	var misses, removed atomic.Int32
	var published atomic.Bool
	ready := make(chan struct{})
	d := connectionDocker(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/images/"+connectionTestID+"/json"):
			_, _ = fmt.Fprintf(w, `{"Id":%q,"Config":{"Cmd":["/mcp"]}}`, connectionTestID)
		case strings.HasSuffix(r.URL.Path, "/containers/create"):
			var cfg container.Config
			if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
				t.Error(err)
			}
			pending.Store(&container.Summary{ID: "late", Names: []string{"/" + r.URL.Query().Get("name")}, Labels: cfg.Labels})
			cancel()
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			if !strings.Contains(r.URL.Query().Get("filters"), labelConnectionInstance+"=") {
				_, _ = io.WriteString(w, "[]")
			} else if !published.Load() {
				if misses.Add(1) == 5 {
					close(ready)
				}
				_, _ = io.WriteString(w, "[]")
			} else {
				_ = json.NewEncoder(w).Encode([]*container.Summary{pending.Load()})
			}
		case r.Method == "DELETE" && strings.HasSuffix(r.URL.Path, "/containers/late") && r.URL.Query().Get("force") == "1":
			removed.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request: %s", r.URL)
			http.NotFound(w, r)
		}
	})
	_, err, _ := d.StartConnection(ctx, "ours", connectionTestID)
	var uncertain *ConnectionCreateError
	if !errors.As(err, &uncertain) {
		t.Fatalf("start: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- uncertain.Reconcile(lookup) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("expected instance lookup: %v", err)
	case <-lookup.Done():
		t.Fatal(lookup.Err())
	}
	if err := d.SweepConnections(lookup, "ours"); err != nil {
		t.Fatal(err)
	}
	published.Store(true)
	if err := <-done; err != nil || removed.Load() != 1 {
		t.Fatalf("reconcile %v, removals %d", err, removed.Load())
	}
}
