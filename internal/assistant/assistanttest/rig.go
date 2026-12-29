// Package assistanttest runs the assistant's adapter, the acpmock agent,
// under the real dev-exec supervisor in a Docker container, for integration
// tests of the assistant and of what starts its turns.
package assistanttest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

const (
	// Image is the container the adapter runs in.
	Image = "busybox:1.36"
	// AgentBin is where the acpmock agent is mounted; a file named
	// acpmock.ScriptFile in Mounts beside it is the scripted assistant's
	// script.
	AgentBin = "/opt/acpmock/agent"
	user     = "65534:65534"
)

// BuildBinary builds the repository's package pkg, such as
// "./cmd/cloudfield-server", as a static binary named name.
func BuildBinary(t *testing.T, pkg, name string) string {
	t.Helper()
	_, self, _, _ := goruntime.Caller(0)
	out := filepath.Join(t.TempDir(), name)
	build := exec.CommandContext(t.Context(), "go", "build", "-o", out, pkg)
	build.Dir = filepath.Join(filepath.Dir(self), "..", "..", "..")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v (%s)", pkg, err, b)
	}
	return out
}

// Host is the assistant's host: like the scheduler, every start replaces
// the member's container, and turning the assistant off destroys it.
// Each container mounts the server's binaries, the agent and Mounts; its
// network is off.
type Host struct {
	// Dir is the assistant directory, Config.Dir of the service.
	Dir string
	// Argv starts the adapter; NewHost sets the acpmock agent's claude
	// fixture.
	Argv []string
	// Mounts are added to each container.
	Mounts []runtime.Mount

	d             *runtime.Docker
	server, agent string

	mu   sync.Mutex
	cids map[domain.MemberID]runtime.ID
}

// NewHost returns a host that runs agent, a built acpmock agent, with
// server mounted as the container's Cloudfield binaries, for members. It
// skips the test when Docker is unavailable.
func NewHost(t *testing.T, server, agent string, members ...domain.MemberID) *Host {
	t.Helper()
	d, err := runtime.NewDocker(runtime.WithLabels(map[string]string{"cloudfield.test": t.Name()}), runtime.WithNetworkMode("none"))
	if err != nil {
		t.Skipf("Docker is unavailable: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	h := &Host{Dir: t.TempDir(), Argv: []string{AgentBin, "claude"}, d: d, server: server, agent: agent, cids: map[domain.MemberID]runtime.ID{}}
	for _, m := range members {
		for _, sub := range []string{scheduler.AssistantInstructionsDir(h.Dir, m), scheduler.AssistantSocketDir(h.Dir, m)} {
			if err = os.MkdirAll(sub, 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		h.mu.Lock()
		defer h.mu.Unlock()
		for m := range h.cids {
			_ = h.removeLocked(ctx, m)
		}
	})
	return h
}

func (h *Host) AssistantAdapter(string) (scheduler.AssistantLaunch, error) {
	return scheduler.AssistantLaunch{Argv: h.Argv, Mode: "auto"}, nil
}

func (h *Host) StartAssistantExec(ctx context.Context, member domain.MemberID, _, _ string, spec runtime.ExecSpec, _ func()) (runtime.ManagedExec, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.removeLocked(ctx, member); err != nil {
		return nil, err
	}
	mounts := append([]runtime.Mount{
		{HostPath: scheduler.AssistantInstructionsDir(h.Dir, member), ContainerPath: scheduler.AssistantCwd, ReadOnly: true},
		{HostPath: scheduler.AssistantSocketDir(h.Dir, member), ContainerPath: coordtransport.AssistantMountDir, ReadOnly: true},
		{HostPath: h.server, ContainerPath: coordtransport.BinaryPath, ReadOnly: true},
		{HostPath: h.server, ContainerPath: coordtransport.CLIPath, ReadOnly: true},
		{HostPath: h.agent, ContainerPath: AgentBin, ReadOnly: true},
	}, h.Mounts...)
	cid, err := h.d.Create(ctx, runtime.Spec{
		Name:       fmt.Sprintf("it-assistant-%d", time.Now().UnixNano()),
		Image:      Image,
		User:       user,
		WorkingDir: scheduler.AssistantCwd,
		Command:    []string{"/bin/sh", "-c", "trap 'exit 0' TERM; while :; do sleep 3600 & wait $!; done"},
		Mounts:     mounts,
	})
	if err != nil {
		return nil, fmt.Errorf("assistanttest: create container: %w", err)
	}
	h.cids[member] = cid
	if err = h.d.Start(ctx, cid); err != nil {
		return nil, fmt.Errorf("assistanttest: start container: %w", err)
	}
	spec.WorkingDir = scheduler.AssistantCwd
	return h.d.StartExecPipe(ctx, cid, spec)
}

// Container is the member's current container, or "" when there is none.
func (h *Host) Container(member domain.MemberID) runtime.ID {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cids[member]
}

func (h *Host) removeLocked(ctx context.Context, member domain.MemberID) error {
	cid, ok := h.cids[member]
	if !ok {
		return nil
	}
	delete(h.cids, member)
	return h.d.Destroy(ctx, cid)
}

func (h *Host) StopAssistantExec(ctx context.Context, identity runtime.ExecIdentity) error {
	exec, err := h.d.RecoverExec(ctx, identity)
	if errors.Is(err, runtime.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = exec.Detach() }()
	_, err = exec.Stop(ctx, time.Second)
	return err
}

func (h *Host) DiscardAssistantState(ctx context.Context, m domain.MemberID) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.removeLocked(ctx, m)
}

func (*Host) RecordAssistantTitle(domain.MemberID, string, string) error { return nil }

func (h *Host) RemoveAssistant(ctx context.Context, m domain.MemberID) error {
	return h.DiscardAssistantState(ctx, m)
}

func (h *Host) PrepareAssistantContainer(context.Context, domain.MemberID) error {
	return nil
}

func (h *Host) ReleaseReadyAssistantContainers(context.Context) error { return nil }

func (h *Host) StopAssistantContainers(ctx context.Context, m domain.MemberID) error {
	return h.DiscardAssistantState(ctx, m)
}

func (h *Host) AssistantContainerRemoved(ctx context.Context, id runtime.ID) (bool, error) {
	_, err := h.d.Inspect(ctx, id)
	if errors.Is(err, runtime.ErrNotFound) {
		return true, nil
	}
	return false, err
}

func (h *Host) AssistantLoginFound(domain.MemberID, string) (bool, error) { return true, nil }

func (h *Host) AssistantAccount(context.Context, domain.MemberID, string) (protocol.AssistantAccount, error) {
	return protocol.AssistantAccount{}, nil
}

func (h *Host) AssistantSignInRecorded(domain.MemberID) (bool, error) { return true, nil }

func (h *Host) AssistantDisk(domain.MemberID) *protocol.AssistantDisk { return nil }

func (h *Host) MeasureAssistantDisk(domain.MemberID) error { return nil }
