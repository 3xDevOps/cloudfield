//go:build integration && kvm

package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestKVMTimedReleaseReopensRealAgents is
// TestIntegrationReleasedAgentsReopenTheirConversation where the timed
// release works: a server with --session-runtime vm releases each finished
// session's VM on its own, and the agent in the next VM goes on with the
// conversation from the home and the session's state disk.
func TestKVMTimedReleaseReopensRealAgents(t *testing.T) {
	image, kernel, server := os.Getenv("CLOUDFIELD_AGENTS_IMAGE"), os.Getenv("CLOUDFIELD_VM_TEST_KERNEL"), os.Getenv("CLOUDFIELD_VM_TEST_SERVER")
	if image == "" || kernel == "" || server == "" || os.Geteuid() != 0 {
		t.Skip("needs root, make agents-image and make test-kvm KVM_SHARD=agents")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()

	// A session VM reaches the host at any of the host's addresses.
	route, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		t.Fatalf("the host's address: %v", err)
	}
	host := route.LocalAddr().(*net.UDPAddr).IP.String()
	_ = route.Close()
	ln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatal(err)
	}
	model := &mockModel{answer: realAgentAnswer}
	modelServer := &httptest.Server{Listener: ln, Config: &http.Server{Handler: model}}
	modelServer.Start()
	t.Cleanup(modelServer.Close)

	e := &coordEnv{
		image: image, serverBinary: server, dataDir: filepath.Join(shortTempDir(t), "data"),
		tune: func(cfg *Config) {
			cfg.SessionRuntime, cfg.VMKernel = SessionRuntimeVM, kernel
			cfg.CarryGitWork, cfg.DurableCommits = true, true
			cfg.PollInterval = time.Second
			cfg.VMSleepAfter, cfg.VMUnloadAfter = 5*time.Second, time.Hour
			cfg.FinishedReleaseAfter = 5 * time.Second
			cfg.RunCPULimit, cfg.RunMemoryBytes = 2, 2<<30
		},
	}
	// omp's auth broker runs as its own user, which must reach its home here.
	for _, dir := range []string{filepath.Dir(e.dataDir), os.TempDir()} {
		if err = os.Chmod(dir, 0o711); err != nil {
			t.Fatal(err)
		}
	}
	srv := e.seed(ctx, t, false)
	// The server builds the standard image's disk before anyone needs it.
	for tags := []byte(nil); !strings.Contains(string(tags), image); {
		if tags, err = os.ReadFile(filepath.Join(e.dataDir, "vm", "images", "tags.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("the standard image %s was not built: %s", image, tags)
		case <-time.After(time.Second):
		}
	}
	// A launch of omp is refused until the server has downloaded it.
	for err = srv.srv.ompBrokers.Check(); err != nil; err = srv.srv.ompBrokers.Check() {
		select {
		case <-ctx.Done():
			t.Fatal(err)
		case <-time.After(time.Second):
		}
	}
	e.signInAgents(t, modelServer.URL)
	if err = srv.srv.db.SetWorkspaceEnvironment(ctx, e.ws.ID, domain.WorkspaceEnvironment{Variables: copilotModelEnv}); err != nil {
		t.Fatal(err)
	}
	ctrl, sshClient := srv.control(t, e.ada.key)
	boCtrl, boSSH := srv.control(t, e.bo.key)
	r := &realAgents{e: e, srv: srv, ctrl: ctrl, sshClient: sshClient, boCtrl: boCtrl, boSSH: boSSH, model: model}
	r.configureMoreAgents(t)

	t.Run("agents", func(t *testing.T) {
		for _, ag := range r.reopenAgents() {
			t.Run(ag.name, func(t *testing.T) {
				t.Parallel()
				a := r.told(ctx, t, ag, "timed")
				t.Cleanup(func() { a.closeVM(t) })
				before := r.conversation(ctx, t, a)
				done := a.marker + "/done"
				r.model.script(done, step{command: reportCommand("success", done)})
				a.inject(t, done, "you are done, report it.")
				a.waitFor(ctx, t, "the session finished", func() bool { return a.get(t).Activity == string(domain.ActivityFinished) })
				released := func() bool {
					sandbox := a.get(t).Sandbox
					return sandbox != nil && sandbox.State == protocol.SandboxNone
				}
				// A VM that waits for the host's CPU reads as busy, which
				// puts off its sleep and its release.
				for busy := time.Now().Add(8 * time.Minute); !released() && time.Now().Before(busy); {
					time.Sleep(time.Second)
				}
				a.waitFor(ctx, t, "the timed release", released)
				a.waitFor(ctx, t, "the note that the finished rule released it", func() bool {
					timed := false
					a.events(t, func(_ protocol.Event, p events.TimelinePayload) {
						timed = timed || p.Kind == events.TimelineNote && strings.Contains(p.Message, "its agent had finished")
					})
					return timed
				})
				r.resumeEnded(ctx, t, a)
				r.answersFromBefore(ctx, t, a)
				if after := r.conversation(ctx, t, a); after != before {
					t.Errorf("the session reopened conversation %q, want the recorded %q", after, before)
				}
			})
		}
	})
}

// closeVM ends a's session, so that no VM outlives the test.
func (a *realAgentRun) closeVM(t *testing.T) {
	if err := a.ctrl.Call(protocol.MethodRunClose, protocol.RunCloseParams{RunID: a.run.ID, Outcome: string(domain.RunAbandoned)}, nil); err != nil {
		t.Logf("close %s: %v", a.run.ID, err)
		return
	}
	a.waitFor(context.Background(), t, "the closed session's VM gone", func() bool {
		sandbox := a.get(t).Sandbox
		return sandbox == nil || sandbox.State == protocol.SandboxNone
	})
}
