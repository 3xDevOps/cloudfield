//go:build integration && linux

package connection

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/moby/moby/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const stdioProgram = `package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"syscall"
)

func main() {
	if os.Getuid() != 65534 || os.Getgid() != 65534 {
		os.Exit(1)
	}
	if swap, err := os.ReadFile("/sys/fs/cgroup/memory.swap.max"); err != nil || string(swap) != "0\n" {
		os.Exit(7)
	}
	if !errors.Is(os.WriteFile("/marker", nil, 0600), syscall.EROFS) {
		os.Exit(2)
	}
	if err := os.WriteFile("/tmp/marker", nil, 0600); err != nil {
		os.Exit(3)
	}
	sc := bufio.NewScanner(os.Stdin)
	listed := false
	for sc.Scan() {
		var req struct {
			ID     any
			Method string
			Params struct{ Name string }
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			os.Exit(4)
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": struct{}{}}, "serverInfo": map[string]string{"name": "local", "version": "1"}}
		case "tools/list":
			listed = true
			var tools []any
			for _, name := range []string{"read", "write"} {
				tools = append(tools, map[string]any{"name": name, "inputSchema": map[string]string{"type": "object"}})
			}
			result = map[string]any{"tools": tools}
		case "tools/call":
			if !listed {
				os.Exit(5)
			}
			result = map[string]any{"content": []any{map[string]string{"type": "text", "text": req.Params.Name}}}
		default:
			if req.ID != nil {
				_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc":"2.0","id":req.ID,"error":map[string]any{"code":-32601,"message":"Method not found"}})
			}
			continue
		}
		fmt.Fprintln(os.Stderr, "diagnostic")
		if json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}) != nil {
			os.Exit(6)
		}
	}
}
`

func TestConnectionStdioSandbox(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	t.Setenv("DOCKER_CERT_PATH", "")
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_CONTEXT", "")
	d, err := runtime.NewDocker()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	cli, err := client.New(client.FromEnv)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cli.Close() }()
	if !strings.HasPrefix(cli.DaemonHost(), "unix://") {
		t.Fatal("local Docker required")
	}
	if _, err = d.Capacity(ctx); err != nil {
		t.Fatal(err)
	}
	engine, err := cli.Info(ctx, client.InfoOptions{})
	if err != nil {
		t.Fatal(err)
	}
	parent := "/cloudfield"
	if engine.Info.CgroupDriver == "systemd" {
		parent = "cloudfield-connections.slice"
		limit := filepath.Join("/sys/fs/cgroup", runtime.SessionSlice, parent, "memory.swap.max")
		swap, readErr := os.ReadFile(limit)
		if errors.Is(readErr, os.ErrNotExist) || readErr == nil && strings.TrimSpace(string(swap)) != "0" {
			err = d.CheckConnectionImage(ctx, "sha256:"+strings.Repeat("1", 64))
			if !errors.Is(err, runtime.ErrConnectionDocker) || !strings.Contains(err.Error(), limit) {
				t.Fatalf("require %s: %v", limit, err)
			}
			t.Skip("live sandbox requires cloudfield-connections.slice with MemorySwapMax=0")
		}
		if readErr != nil {
			t.Fatal(readErr)
		}
	}
	dir := t.TempDir()
	for name, data := range map[string]string{"main.go": stdioProgram, "Dockerfile": "FROM scratch\nCOPY mcp /mcp\nENTRYPOINT [\"/mcp\"]\n"} {
		if err = os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	build := exec.CommandContext(ctx, "go", "build", "-p", "2", "-o", "mcp", "main.go")
	build.Dir = dir
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOMAXPROCS=2", "GOPROXY=off")
	if out, buildErr := build.CombinedOutput(); buildErr != nil {
		t.Fatalf("build fake: %s: %v", out, buildErr)
	}
	tag := "offline-mcp:" + strings.ToLower(rand.Text())
	if out, buildErr := exec.CommandContext(ctx, "docker", "build", "--network=none", "--pull=false", "-t", tag, dir).CombinedOutput(); buildErr != nil {
		t.Fatalf("build image: %s: %v", out, buildErr)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		if _, removeErr := cli.ImageRemove(cleanup, tag, client.ImageRemoveOptions{}); removeErr != nil {
			t.Error(removeErr)
		}
	}()
	img, err := cli.ImageInspect(ctx, tag)
	if err != nil {
		t.Fatal(err)
	}
	s := NewStdio(d, t.TempDir())
	if err = os.WriteFile(s.file, []byte(img.ID+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.CheckImage(ctx, &domain.Member{ID: "admin", Role: domain.RoleSuperAdmin}, img.ID); err != nil {
		t.Fatal(err, errors.Unwrap(err))
	}
	list := func() []string {
		result, listErr := cli.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: make(client.Filters).Add("label", "cloudfield.connection.owner="+s.owner)})
		if listErr != nil {
			t.Fatal(listErr)
		}
		var ids []string
		for _, item := range result.Items {
			ids = append(ids, item.ID)
		}
		return ids
	}
	var previous string
	for i, name := range []string{"read", "write"} {
		runErr, cleanup := s.Run(ctx, domain.MemberID(fmt.Sprint(i)), img.ID, stdioAllowed, func(ctx context.Context, tr mcp.Transport) error {
			ids := list()
			if len(ids) != 1 {
				t.Fatalf("active containers: %v", ids)
			}
			inspect, inspectErr := cli.ContainerInspect(ctx, ids[0], client.ContainerInspectOptions{})
			if inspectErr != nil {
				return inspectErr
			}
			c, h := inspect.Container.Config, inspect.Container.HostConfig
			instance := c.Labels["cloudfield.connection.instance"]
			if instance == "" || instance == previous || c.Image != img.ID || c.Tty || !c.OpenStdin || !c.StdinOnce || !c.AttachStdin || !c.AttachStdout || !c.AttachStderr || c.User != "65534:65534" {
				t.Fatalf("container identity or stdio: %+v", c)
			}
			previous = instance
			if h.CgroupParent != parent || h.CgroupnsMode != "private" || h.NetworkMode != "none" || h.IpcMode != "private" || !h.ReadonlyRootfs || h.Privileged || len(h.CapAdd) != 0 || !slices.Contains(h.CapDrop, "ALL") || !slices.Contains(h.SecurityOpt, "no-new-privileges=true") || h.LogConfig.Type != "none" {
				t.Fatalf("isolation: %+v", h)
			}
			if len(h.Binds)+len(h.Mounts)+len(h.Devices)+len(h.DeviceRequests) != 0 || !strings.Contains(h.Tmpfs["/tmp"], "size=16m") || h.Memory != 256<<20 || h.MemorySwap != h.Memory || h.NanoCPUs != 1e9 || h.PidsLimit == nil || *h.PidsLimit != 64 {
				t.Fatalf("mounts and limits: %+v", h)
			}
			session, connectErr := Open(ctx, tr)
			if connectErr != nil {
				return connectErr
			}
			defer func() { _ = session.Close() }()
			tools, listErr := session.List(ctx)
			if listErr != nil || len(tools) != 2 {
				t.Fatalf("tools: %v %v", tools, listErr)
			}
			result, callErr := session.Call(ctx, name, json.RawMessage("{}"))
			if callErr != nil {
				return callErr
			}
			if result.Outcome != "success" || len(result.Text) != 1 || result.Text[0] != name {
				t.Fatalf("result: %+v", result)
			}
			return nil
		})
		if runErr != nil || cleanup != nil {
			t.Fatalf("run %v (%v), cleanup %v", runErr, errors.Unwrap(runErr), cleanup)
		}
		if ids := list(); len(ids) != 0 {
			t.Fatalf("after close: %v", ids)
		}
	}
}
