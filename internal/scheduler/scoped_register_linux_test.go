package scheduler

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
	"github.com/3xDevOps/cloudfield/internal/guest/home"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/runtime"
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

// A running scoped session mounts ~/.local/lib read-only from its start.
// A member who then defines an agent that keeps its login under that
// folder has made a login the session was started able to read. Once the
// definition is saved, the running session must not read that login,
// neither what the file held then nor what a sign-in writes there after.
// A session started after the definition does not mount it.
func TestARunningScopedSessionDoesNotReadALoginDefinedUnderItsMounts(t *testing.T) {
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
	writeHomeFile(t, homePath, ".local/lib/mine/notes", "made-up notes\n")
	writeHomeFile(t, homePath, login, "made-up login before the definition\n")
	claude, _ := harness.Lookup("claude")
	start := func(run domain.RunID) (*EnvironmentPlan, error) {
		return e.sched.BuildEnvironmentPlan(t.Context(), &domain.Run{ID: run, MemberID: e.member.ID}, e.ws, e.member, claude, EnvironmentPurposeRun)
	}
	running, err := start("run-before")
	if err != nil {
		t.Fatalf("the session started before the definition: %v", err)
	}
	guest, shares := guestView(t, running, homePath)
	lib, mounted := shares[".local/lib"]
	if !mounted {
		t.Fatalf("the session does not mount ~/.local/lib, which this test keeps the login under: %v", shares)
	}
	path := strconv.Itoa(lib) + "/mine/token"
	read := func() (string, syscall.Errno) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		r, readErr := guest.Read(ctx, &guestpb.HomeReadRequest{Path: path, Size: 256}, grpc.WaitForReady(true))
		if readErr != nil {
			t.Fatal(readErr)
		}
		return string(r.GetData()), syscall.Errno(r.GetErrno())
	}
	if data, errno := read(); errno != 0 || data != "made-up login before the definition\n" {
		t.Fatalf("before the definition the session reads %q, %v; want the file, which is no login yet", data, errno)
	}

	if err = e.sched.DefineAgent(t.Context(), e.member.ID, "mine", []string{"/root/" + login}, func() error {
		registerAgent(t, e.db, e.member.ID, "mine", "/root/"+login)
		return nil
	}); err != nil {
		// A refusal keeps the login from the running session too.
		t.Logf("the definition was refused: %v", err)
		return
	}
	if data, errno := read(); errno == 0 {
		t.Errorf("after the definition was saved the running session still reads the login: %q", data)
	}
	writeHomeFile(t, homePath, login, "made-up login a sign-in wrote after the definition\n")
	if data, errno := read(); errno == 0 {
		t.Errorf("the running session reads what a sign-in wrote to the login after the definition: %q", data)
	}

	later, err := start("run-after")
	if err != nil {
		t.Fatalf("a session started after the definition: %v", err)
	}
	if slices.ContainsFunc(later.Mounts, func(m runtime.Mount) bool {
		return m.HostPath == homePath && (m.Subpath == login || beneath(login, m.Subpath))
	}) {
		t.Error("a session started after the definition mounts the login")
	}
}
