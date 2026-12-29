package vm

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

func TestIsSessionNeedsTheRunIDTwice(t *testing.T) {
	for _, tc := range []struct {
		spec runtime.Spec
		want bool
	}{
		{runtime.Spec{CreationKey: "run-a", Env: map[string]string{"CLOUDFIELD_RUN_ID": "run-a"}}, true},
		{runtime.Spec{CreationKey: "terminal:m1"}, false},
		{runtime.Spec{CreationKey: "cloudfield-agent-update-x", Env: map[string]string{"CLOUDFIELD_RUN_ID": "run-a"}}, false},
		{runtime.Spec{Env: map[string]string{"CLOUDFIELD_RUN_ID": ""}}, false},
	} {
		if got := isSession(tc.spec); got != tc.want {
			t.Errorf("isSession(%+v) = %v", tc.spec, got)
		}
	}
}

func TestVMForRoutesEachKindToItsOwnVM(t *testing.T) {
	for key, want := range map[string]string{
		"terminal:m1":               "terminal-m1",
		"assistant:m1":              "assistant-m1",
		"assistant-install:m1":      "assistant-install-m1",
		"harness-update-m1-claude":  "harness-update-m1-claude",
		"login-signin-lgn-a":        "login-signin-lgn-a",
		"run-a":                     "",
		"cloudfield-agent-update-x": "",
	} {
		name, opts, ok := vmFor(runtime.Spec{CreationKey: key})
		if ok != (want != "") || name != want && ok {
			t.Errorf("vmFor(%q) = %q, %v", key, name, ok)
		}
		if (opts.Lifetime > 0) != (strings.HasPrefix(key, "harness-update-") || strings.HasPrefix(key, "login-signin-")) {
			t.Errorf("vmFor(%q) has a lifetime of %s", key, opts.Lifetime)
		}
	}
}

// TestEveryContainerMethodIsRouted fails when Docker gains a method that
// takes a container, unless Runtime routes it or it is listed above: a
// promoted method would hand a VM's ID to Docker.
func TestEveryContainerMethodIsRouted(t *testing.T) {
	declared := map[string]bool{}
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil {
				continue
			}
			if star, ok := fn.Recv.List[0].Type.(*ast.StarExpr); ok && star.X.(*ast.Ident).Name == "Runtime" {
				declared[fn.Name.Name] = true
			}
		}
	}
	container := map[reflect.Type]bool{
		reflect.TypeFor[runtime.ID](): true, reflect.TypeFor[runtime.ExecIdentity](): true, reflect.TypeFor[runtime.BrowserSpec](): true,
		reflect.TypeFor[runtime.Spec](): true,
	}
	docker := reflect.TypeFor[*runtime.Docker]()
	for i := range docker.NumMethod() {
		m := docker.Method(i)
		for j := 1; j < m.Type.NumIn(); j++ {
			if container[m.Type.In(j)] && !declared[m.Name] {
				t.Errorf("Runtime does not route %s, which takes a %s", m.Name, m.Type.In(j))
			}
		}
	}
	if !declared["FindByCreationKey"] || !declared["ContainerStats"] || !declared["Capacity"] {
		t.Error("Runtime must also route FindByCreationKey, ContainerStats and Capacity")
	}
}

func TestCheckCodexHomeRoutesOnlyDockerContainers(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || !strings.HasSuffix(req.URL.Path, "/containers/0123abcd/json") {
			t.Errorf("unexpected Docker request: %s %s", req.Method, req.URL.Path)
		}
		http.Error(w, "synthetic inspection failure", http.StatusNotFound)
	}))
	defer api.Close()
	t.Setenv("DOCKER_HOST", "tcp://"+api.Listener.Addr().String())
	t.Setenv("DOCKER_API_VERSION", "1.51")
	t.Setenv("DOCKER_CERT_PATH", "")
	t.Setenv("DOCKER_TLS_VERIFY", "")
	docker, err := runtime.NewDocker()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = docker.Close() }()
	r := &Runtime{Docker: docker, remote: &remote{vms: map[string]*remoteVM{
		"run-away": {run: "run-away", host: "machine-1"},
	}}}
	for _, id := range []runtime.ID{"vm-run-local", "vm-run-away", "vm-login-signin-lgn-test", "vmb-run-local"} {
		if err := r.CheckCodexHome(t.Context(), id, "/login", "/home/test/.codex"); !errors.Is(err, errors.ErrUnsupported) {
			t.Errorf("CheckCodexHome(%q) = %v, want unsupported", id, err)
		}
	}
	if err := r.CheckCodexHome(t.Context(), "0123abcd", "/login", "/home/test/.codex"); err == nil || !strings.Contains(err.Error(), "synthetic inspection failure") {
		t.Errorf("Docker inspection error lost: %v", err)
	}
}

func TestMemberKindMatchesOnlyTheseMembersKinds(t *testing.T) {
	members := []string{"mem-a", "01m2w6cky0mwwgxmr2sdgev2gs"}
	for key, want := range map[string]bool{
		"terminal:mem-a":                      true,
		"terminal:01m2w6cky0mwwgxmr2sdgev2gs": true,
		"assistant:mem-a":                     true,
		"assistant-install:mem-a":             true,
		"harness-update-mem-a-claude":         true,
		"terminal:mem-b":                      false,
		"harness-update-mem-b-claude":         false,
		"mem-a":                               false,
		"run-mem-a":                           false,
	} {
		if got := memberKind(key, members); got != want {
			t.Errorf("memberKind(%q) = %v, want %v", key, got, want)
		}
	}
}

func TestDestroyLeavesAStoppedDockerTerminal(t *testing.T) {
	r := &Runtime{}
	r.stopped.Store(runtime.ID("0123abcd"), true)
	if err := r.Destroy(t.Context(), "0123abcd"); err != nil {
		t.Fatalf("Destroy of a Docker terminal the server stopped = %v; it must leave it for a server switched back to docker", err)
	}
}

// A host that fails its check starts no new VM, with the check's error, and
// starts one again once the check passes: a full disk is no reason to
// refuse VMs until the next restart.
func TestCreateChecksTheHostBeforeEachNewVM(t *testing.T) {
	h := newHarness(t)
	hostErr := errors.New("session VMs need the data directory on XFS with reflink: write /data/vm/.reflink-check.1: no space left on device")
	h.engine.cfg.HostCheck = func() error { return hostErr }
	r := &Runtime{vms: h.engine}
	if _, err := r.Create(t.Context(), sessionSpec("run-a")); !errors.Is(err, hostErr) {
		t.Errorf("Create of a session VM = %v, want the host's error", err)
	}
	if _, err := h.engine.load("run-a"); !errors.Is(err, runtime.ErrNotFound) {
		t.Errorf("the refused VM has a record: %v", err)
	}
	hostErr = nil
	if _, err := r.Create(t.Context(), sessionSpec("run-a")); err != nil {
		t.Errorf("Create once the host passes its check = %v", err)
	}
}
