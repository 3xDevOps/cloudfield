package scheduler

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// guestView serves the mounts plan takes from the member home at homePath
// through the file service, as the plan's VM is served them from its start
// on, and returns a client of it and each share's index by its subpath.
func guestView(t *testing.T, plan *EnvironmentPlan, homePath string) (guestpb.HomeClient, map[string]int) {
	t.Helper()
	cfg := home.Config{UID: uint32(os.Getuid()), GID: uint32(os.Getgid())}
	shares := map[string]int{}
	for _, m := range plan.Mounts {
		if m.HostPath != homePath {
			continue
		}
		shares[m.Subpath] = len(cfg.Shares)
		cfg.Shares = append(cfg.Shares, home.Share{Source: m.HostPath, Subpath: m.Subpath, ReadOnly: m.ReadOnly, NoSymlinks: m.NoSymlinks, Hidden: m.Hidden})
	}
	socket := filepath.Join(t.TempDir(), "home.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = home.Serve(l, cfg, home.Reserve{MinFree: -1}, "") }()
	t.Cleanup(func() { _ = l.Close() })
	conn, err := grpc.NewClient("passthrough:///home", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return guestpb.NewHomeClient(conn), shares
}

// liveSession registers a session of agent on member's home as a launch
// registers one before it plans its mounts, and returns what ends it.
func liveSession(t *testing.T, s *Scheduler, run domain.RunID, member domain.MemberID, agent string) (end func()) {
	t.Helper()
	end = func() {
		s.mu.Lock()
		delete(s.runs, run)
		s.mu.Unlock()
	}
	s.mu.Lock()
	s.runs[run] = &supervised{runID: run, memberID: member, harness: agent, done: make(chan struct{})}
	s.mu.Unlock()
	t.Cleanup(end)
	return end
}

func defined(t *testing.T, e *testEnv) []string {
	t.Helper()
	rows, err := e.db.ListHarnessDefinitions(t.Context(), e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row.Name)
	}
	slices.Sort(names)
	return names
}

// A running scoped session mounts ~/.local/lib read-only from its start,
// and a session that is starting may have planned the same. A member who
// then defines an agent that keeps its login under that folder is refused
// while such a session lives, and nothing is saved: the session would read
// the login. An agent that keeps its login where no session reads is
// defined beside it, and the refused one once the session has ended; a
// session started after that does not mount the login.
func TestAnAgentWhoseLoginARunningScopedSessionReadsIsNotDefined(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) {
		c.Runtime = vmFakeRuntime{c.Runtime.(*fakeRuntime)}
		c.ScopedSessions, c.VMUnloadAfter = true, time.Hour
	})
	homePath, err := e.sched.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	const login = ".local/lib/mine/token"
	writeHomeFile(t, homePath, ".claude/.credentials.json", signedIn())
	writeHomeFile(t, homePath, login, "made-up file that is no login yet\n")
	claude, _ := harness.Lookup("claude")
	start := func(run domain.RunID) *EnvironmentPlan {
		t.Helper()
		plan, planErr := e.sched.BuildEnvironmentPlan(t.Context(), &domain.Run{ID: run, MemberID: e.member.ID}, e.ws, e.member, claude, EnvironmentPurposeRun)
		if planErr != nil {
			t.Fatalf("the session %s: %v", run, planErr)
		}
		return plan
	}
	guest, shares := guestView(t, start("run-before"), homePath)
	lib, mounted := shares[".local/lib"]
	if !mounted {
		t.Fatalf("the session does not mount ~/.local/lib, which this test keeps the login under: %v", shares)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	r, err := guest.Read(ctx, &guestpb.HomeReadRequest{Path: strconv.Itoa(lib) + "/mine/token", Size: 256}, grpc.WaitForReady(true))
	if err != nil || syscall.Errno(r.GetErrno()) != 0 {
		t.Fatalf("the running session reads the file as %v, %v; want it read, which is why the definition must be refused", r, err)
	}
	end := liveSession(t, e.sched, "run-before", e.member.ID, "claude")
	define := func(name, rel string) error {
		return e.sched.DefineAgent(t.Context(), e.member.ID, name, []string{"/root/" + rel}, func() error {
			registerAgent(t, e.db, e.member.ID, name, "/root/"+rel)
			return nil
		})
	}

	err = define("mine", login)
	if !errors.Is(err, ErrScopedSessions) || !strings.Contains(err.Error(), "claude") || !strings.Contains(err.Error(), "~/"+login) {
		t.Errorf("defining an agent whose login the running session reads = %v; want the scoped sessions refusal that names claude and ~/%s", err, login)
	}
	if got := defined(t, e); len(got) != 0 {
		t.Errorf("the refused definition was saved: %v", got)
	}
	if err = define("elsewhere", ".elsewhere/token"); err != nil {
		t.Errorf("defining an agent whose login no session reads, beside the running session: %v", err)
	}
	if err = define("elsewhere", ".elsewhere/token"); err != nil {
		t.Errorf("defining that agent again, unchanged: %v", err)
	}

	end()
	if err = define("mine", login); err != nil {
		t.Fatalf("defining the agent once the session has ended: %v", err)
	}
	if got := defined(t, e); !slices.Equal(got, []string{"elsewhere", "mine"}) {
		t.Errorf("the saved definitions = %v; want elsewhere and mine", got)
	}
	if slices.ContainsFunc(start("run-after").Mounts, func(m runtime.Mount) bool {
		return m.HostPath == homePath && (m.Subpath == login || beneath(login, m.Subpath))
	}) {
		t.Error("a session started after the definition mounts the login")
	}
}

// A sign-in's sandbox reads ~/.local/lib too, so a sign-in that is open
// refuses the same definition.
func TestAnAgentWhoseLoginAnOpenScopedSignInReadsIsNotDefined(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) {
		c.Runtime = vmFakeRuntime{c.Runtime.(*fakeRuntime)}
		c.ScopedSessions = true
	})
	e.sched.mu.Lock()
	e.sched.loginSignIns = map[domain.LoginID]*loginSignIn{"login-open": {member: e.member.ID, agent: "claude", id: "login-open"}}
	e.sched.mu.Unlock()
	t.Cleanup(func() {
		e.sched.mu.Lock()
		delete(e.sched.loginSignIns, "login-open")
		e.sched.mu.Unlock()
	})
	const login = ".local/lib/mine/token"
	err := e.sched.DefineAgent(t.Context(), e.member.ID, "mine", []string{"/root/" + login}, func() error {
		t.Error("the refused definition was saved")
		return nil
	})
	if !errors.Is(err, ErrScopedSessions) || !strings.Contains(err.Error(), "claude") || !strings.Contains(err.Error(), "~/"+login) {
		t.Errorf("defining an agent whose login the open sign-in reads = %v; want the scoped sessions refusal that names claude and ~/%s", err, login)
	}
}

// Without scoped sessions a session holds the whole home, and a definition
// is saved whatever runs.
func TestAnAgentIsDefinedBesideARunningSessionWithoutScopedSessions(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	liveSession(t, e.sched, "run-before", e.member.ID, "claude")
	if err := e.sched.DefineAgent(t.Context(), e.member.ID, "mine", []string{"/root/.local/lib/mine/token"}, func() error {
		registerAgent(t, e.db, e.member.ID, "mine", "/root/.local/lib/mine/token")
		return nil
	}); err != nil {
		t.Fatalf("DefineAgent: %v", err)
	}
	if got := defined(t, e); !slices.Equal(got, []string{"mine"}) {
		t.Errorf("the saved definitions = %v; want mine", got)
	}
}
