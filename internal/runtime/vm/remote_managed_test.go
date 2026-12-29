package vm

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acpkeeper"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

var keeperSpec = runtime.ExecSpec{Argv: []string{"keeper"}, User: "0", WorkingDir: "/workspace", CreationKey: "acp-1"}

// ran is what the guest was asked to run as the managed command of m.
func ran(t *testing.T, g *fakeHelper, m runtime.ManagedExec) guest.ProcessSpec {
	t.Helper()
	for _, spec := range g.spawned() {
		if spec.ID == m.Identity().ExecID {
			return spec
		}
	}
	t.Fatalf("the guest was never asked to run %s", m.Identity().ExecID)
	return guest.ProcessSpec{}
}

func TestAManagedCommandRunsInAVMOnAnotherMachine(t *testing.T) {
	for _, tty := range []bool{false, true} {
		h := newHarness(t)
		hosts := newFakeHosts("run-a")
		r, id := bootedRemoteRun(t, h, hosts)
		var claimed runtime.ExecIdentity
		spec := keeperSpec
		spec.Created = func(identity runtime.ExecIdentity) error { claimed = identity; return nil }
		start := r.StartExecPipe
		if tty {
			spec.Cols, spec.Rows, start = 80, 24, r.StartExecTTY
		}
		m, err := start(t.Context(), id, spec)
		if err != nil {
			t.Fatalf("tty %v: %v", tty, err)
		}
		got := ran(t, h.guest("run-a"), m)
		if got.User != "0" || got.Dir != "/workspace" || (got.TTY != nil) != tty || !got.NoNewPrivileges || !slices.Contains(got.Env, "TOKEN=s3cret") {
			t.Errorf("tty %v: ran %+v", tty, got)
		}
		if claimed != m.Identity() || claimed.ContainerID != id {
			t.Errorf("tty %v: claimed %+v, identity %+v", tty, claimed, m.Identity())
		}
		if _, err = h.engine.load("run-a"); !errors.Is(err, runtime.ErrNotFound) {
			t.Errorf("tty %v: the command made a record here: %v", tty, err)
		}

		// The server starts again and takes the command up.
		r = remoteRuntime(t, h, hosts)
		if m, err = r.RecoverExec(t.Context(), claimed); err != nil {
			t.Fatalf("tty %v: recover: %v", tty, err)
		}
		if st, stopErr := m.Stop(t.Context(), time.Second); stopErr != nil || st.Code != 143 {
			t.Fatalf("tty %v: stop = %+v, %v", tty, st, stopErr)
		}
		g := h.guest("run-a")
		g.mu.Lock()
		delete(g.procs, claimed.ExecID)
		g.mu.Unlock()
		if m, err = r.RecoverExec(t.Context(), claimed); err != nil {
			t.Fatalf("tty %v: recover an ended command: %v", tty, err)
		}
		if st, stErr := m.Status(t.Context()); stErr != nil || !st.Exited || *st.ExitCode != 143 {
			t.Errorf("tty %v: status = %+v, %v", tty, st, stErr)
		}
	}
}

// Only a VM that does not run says its command is gone. The caller of a
// recovery starts the command again then, so a machine out of reach and a
// guest that is held still must not read the same.
func TestRecoveryOnAnotherMachineTellsGoneFromUnknown(t *testing.T) {
	for _, tc := range []struct {
		name  string
		upset func(*fakeHosts)
		gone  bool
	}{
		{"unreachable", func(f *fakeHosts) { f.listFails = 1 }, false},
		{"paused", func(f *fakeHosts) { f.vms["run-a"].Paused = true }, false},
		{"frozen group", func(f *fakeHosts) { f.groupFrozen = true }, false},
		{"no user", func(f *fakeHosts) { f.vms["run-a"].User = "" }, false},
		{"ended", func(f *fakeHosts) { f.vms["run-a"].Exited = true }, true},
		{"not listed", func(f *fakeHosts) { delete(f.vms, "run-a") }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			hosts := newFakeHosts("run-a")
			r, id := bootedRemoteRun(t, h, hosts)
			m, err := r.StartExecPipe(t.Context(), id, keeperSpec)
			if err != nil {
				t.Fatal(err)
			}
			before := len(h.guest("run-a").spawned())
			hosts.mu.Lock()
			tc.upset(hosts)
			hosts.mu.Unlock()
			_, err = r.RecoverExec(t.Context(), m.Identity())
			if !errors.Is(err, runtime.ErrExecUnavailable) || errors.Is(err, runtime.ErrNotFound) != tc.gone {
				t.Errorf("recover = %v; want unavailable, and gone %v", err, tc.gone)
			}
			hosts.mu.Lock()
			if tc.name == "unreachable" {
				hosts.listFails = 2
			}
			hosts.mu.Unlock()
			if _, err = r.StartExecPipe(t.Context(), id, keeperSpec); err == nil {
				t.Error("a command started")
			}
			if _, err = r.DialSocket(t.Context(), id, "/run/keeper.sock"); err == nil {
				t.Error("a socket was dialed")
			}
			if after := len(h.guest("run-a").spawned()); after != before {
				t.Errorf("%d processes were started", after-before)
			}
		})
	}
}

// A machine lists a secret by its name alone. The server that made the VM
// still has the value; one that started since has not, and starts nothing
// without it, but still finds and stops what runs.
func TestAManagedCommandNeverRunsWithoutItsSecrets(t *testing.T) {
	h := newHarness(t)
	hosts := newFakeHosts("run-a")
	r, id := bootedRemoteRun(t, h, hosts)
	hosts.mu.Lock()
	listed := slices.Clone(hosts.vms["run-a"].Env)
	listed[slices.Index(listed, "TOKEN=s3cret")] = "TOKEN"
	hosts.vms["run-a"].Env = listed
	hosts.mu.Unlock()
	info, err := r.Inspect(t.Context(), id)
	if err != nil || runtime.EnvValue(info.Env, "TOKEN") != "s3cret" {
		t.Fatalf("an exec overlay would overwrite the launch secret: %v", err)
	}
	m, err := r.StartExecPipe(t.Context(), id, keeperSpec)
	if err != nil {
		t.Fatal(err)
	}
	g := h.guest("run-a")
	if got := ran(t, g, m); !slices.Contains(got.Env, "TOKEN=s3cret") {
		t.Errorf("the command ran without its secret: %v", got.Env)
	}

	r = remoteRuntime(t, h, hosts)
	if info, err = r.Inspect(t.Context(), id); err != nil || !slices.Contains(info.Env, "TOKEN") {
		t.Fatalf("the host should disclose only the secret name to a new controller: %v", err)
	}
	before := len(g.spawned())
	if _, err = r.StartExecPipe(t.Context(), id, keeperSpec); !errors.Is(err, runtime.ErrExecUnavailable) || !strings.Contains(err.Error(), "TOKEN") {
		t.Errorf("start with no value for TOKEN = %v", err)
	}
	if after := len(g.spawned()); after != before {
		t.Errorf("%d processes were started without the secret", after-before)
	}
	recovered, err := r.RecoverExec(t.Context(), m.Identity())
	if err != nil {
		t.Fatal(err)
	}
	if st, stopErr := recovered.Stop(t.Context(), time.Second); stopErr != nil || st.Code != 143 {
		t.Errorf("stop = %+v, %v", st, stopErr)
	}
}

// The VM that takes over is another one on any machine, the same included:
// its generation tells it apart.
func TestAManagedCommandIsNotControlledInTheVMThatReplacedItsOwn(t *testing.T) {
	for _, next := range []HostRun{
		{Run: "run-a", Host: "machine-2", Generation: 4},
		{Run: "run-a", Host: "machine-1", Generation: 5},
	} {
		t.Run(string(next.Host), func(t *testing.T) {
			h := newHarness(t)
			hosts := newFakeHosts("run-a")
			r, id := bootedRemoteRun(t, h, hosts)
			m, err := r.StartExecPipe(t.Context(), id, keeperSpec)
			if err != nil {
				t.Fatal(err)
			}
			hosts.move(next.Host, next.Generation)
			if v, ok := r.remote.on("run-a"); !ok || v.host != next.Host || v.generation != next.Generation {
				t.Fatalf("the session's VM is %+v, want the one on %s at generation %d", v, next.Host, next.Generation)
			}
			if _, err = m.Stop(t.Context(), time.Second); !errors.Is(err, errReplaced) || !errors.Is(err, runtime.ErrExecUnavailable) {
				t.Errorf("stop after the VM was replaced = %v", err)
			}
			g := h.guest("run-a")
			g.mu.Lock()
			defer g.mu.Unlock()
			if slices.Contains(g.actions, "stop") {
				t.Error("the VM that took over was asked to stop the command")
			}
		})
	}
}

// dialedHosts records what its streams were asked to lead to.
type dialedHosts struct {
	*fakeHosts
	dialed []HostRun
}

func (f *dialedHosts) DialGuest(_ context.Context, at HostRun, _ uint32) (net.Conn, error) {
	f.dialed = append(f.dialed, at)
	return nil, errors.New("this test has no tunnel")
}

// A client of a VM that was made again elsewhere still names the VM it was
// made for when it dials again, so its machine can refuse it.
func TestAStreamNamesTheVMItsClientWasMadeFor(t *testing.T) {
	hosts := &dialedHosts{fakeHosts: newFakeHosts("run-a")}
	m := mustRemote(t, hosts)
	hosts.moved("run-a", "machine-1", 3)
	old, _ := m.on("run-a")
	redial := m.dialer(old, guest.APIPort)
	_, _ = redial(t.Context())
	hosts.move("machine-2", 4)
	_, _ = redial(t.Context())
	now, _ := m.on("run-a")
	_, _ = m.dialer(now, guest.APIPort)(t.Context())
	first, second := HostRun{Run: "run-a", Host: "machine-1", Generation: 3}, HostRun{Run: "run-a", Host: "machine-2", Generation: 4}
	if want := []HostRun{first, first, second}; !slices.Equal(hosts.dialed, want) {
		t.Errorf("dialed %+v, want %+v", hosts.dialed, want)
	}
}

// keeperGuest is a guest in which a real keeper listens on socket.
type keeperGuest struct {
	*fakeHelper
	keeper *acpkeeper.Keeper
	socket string
}

func (g keeperGuest) Connect(ctx context.Context, id, path string) (process, error) {
	if path != g.socket {
		return g.fakeHelper.Connect(ctx, id, path)
	}
	near, far := net.Pipe()
	go g.keeper.ServeConn(far)
	return keeperConn{conn: near}, nil
}

type keeperConn struct {
	missingProc
	conn net.Conn
}

func (c keeperConn) Attach(bool) runtime.Attachment {
	return &fakeAttachment{stdout: c.conn, stderr: strings.NewReader(""), stdin: c.conn, closed: func() { _ = c.conn.Close() }}
}

func (keeperConn) CloseStdin(context.Context) error { return nil }

// The agent's keeper in a VM on another machine is attached to over the
// VM's own stream, carries both ways, refuses another token, and is
// attached to again by a server that started since.
func TestAnAgentsKeeperIsReachedOnAnotherMachine(t *testing.T) {
	const socket = "/run/keeper.sock"
	h := newHarness(t)
	hosts := newFakeHosts("run-a")
	r, id := bootedRemoteRun(t, h, hosts)
	agentIn, toAgent := io.Pipe()
	fromAgent, agentOut := io.Pipe()
	defer func() { _ = agentIn.Close(); _ = agentOut.Close() }()
	keeper := acpkeeper.New(acpkeeper.Config{Token: "token", AgentIn: toAgent})
	go func() { _ = keeper.Pump(fromAgent) }()
	through := func(r *Runtime) {
		r.remote.newHelper = func(guest.Dialer) (helper, error) {
			return keeperGuest{fakeHelper: h.guest("run-a"), keeper: keeper, socket: socket}, nil
		}
	}
	// The boot opened no client yet, so the first one is the keeper's.
	through(r)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	attach := func(r *Runtime, gen uint64, token string) (*acpkeeper.Client, error) {
		conn, err := r.DialSocket(ctx, id, socket)
		if err != nil {
			t.Fatal(err)
		}
		return acpkeeper.Attach(ctx, conn, acpkeeper.Hello{Gen: gen, Token: token})
	}
	client, err := attach(r, 1, "token")
	if err != nil {
		t.Fatal(err)
	}
	const up, down = `{"jsonrpc":"2.0","method":"test/up"}`, `{"jsonrpc":"2.0","method":"test/down"}`
	go func() { _, _ = io.WriteString(client.Writer(), up+"\n") }()
	if line, readErr := bufio.NewReader(agentIn).ReadString('\n'); readErr != nil || !strings.Contains(line, "test/up") {
		t.Fatalf("the agent read %q, %v", line, readErr)
	}
	go func() { _, _ = io.WriteString(agentOut, down+"\n") }()
	if line, readErr := bufio.NewReader(client.Reader()).ReadString('\n'); readErr != nil || !strings.Contains(line, "test/down") {
		t.Fatalf("the server read %q, %v", line, readErr)
	}
	_ = client.Close()

	r = remoteRuntime(t, h, hosts)
	through(r)
	var refused *acpkeeper.RefusedError
	if _, err = attach(r, 2, "another token"); !errors.As(err, &refused) {
		t.Errorf("attach with another token = %v, want a refusal", err)
	}
	if client, err = attach(r, 2, "token"); err != nil {
		t.Fatalf("attach after a restart: %v", err)
	}
	_ = client.Close()
}
