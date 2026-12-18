package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// lifecycleRuntime holds no container and no image, which is all a served
// server without sessions asks of its runtime.
type lifecycleRuntime struct{ carryRuntime }

func (lifecycleRuntime) ListImageTags(context.Context, string) ([]string, error) { return nil, nil }

func (lifecycleRuntime) ListUntaggedImages(context.Context, string) ([]string, error) {
	return nil, nil
}

// lifecycleServer is a served Server with a lifecycle socket.
type lifecycleServer struct {
	s       *Server
	client  *http.Client
	ran     chan error
	stopped chan struct{}
	cancel  context.CancelFunc
}

// serveLifecycle starts a server over root that stops when its lifecycle
// socket lets it sleep, and waits until it is ready.
func serveLifecycle(t *testing.T, root string, sleepAfter time.Duration) *lifecycleServer {
	t.Helper()
	sock := filepath.Join(root, "lifecycle.sock")
	ctx, cancel := context.WithCancel(t.Context())
	l := &lifecycleServer{ran: make(chan error, 1), stopped: make(chan struct{}), cancel: cancel}
	s, err := New(ctx, Config{DataDir: root, Addr: "127.0.0.1:0", Runtime: lifecycleRuntime{}, StandardImage: "busybox:1.36",
		LifecycleSocket: sock, SleepAfter: sleepAfter, Sleep: func() { close(l.stopped); cancel() }})
	if err != nil {
		t.Fatal(err)
	}
	s.lifecycle.sample = 20 * time.Millisecond
	l.s = s
	l.client = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", sock)
	}}}
	go func() { l.ran <- s.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-l.ran:
		case <-time.After(30 * time.Second):
			t.Error("the server did not stop")
		}
	})
	deadline := time.Now().Add(30 * time.Second)
	for {
		resp, err := l.client.Get("http://lifecycle/v1/ready")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return l
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server was not ready within 30s: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (l *lifecycleServer) idle(t *testing.T) LifecycleStatus {
	t.Helper()
	resp, err := l.client.Get("http://lifecycle/v1/idle")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out LifecycleStatus
	if err = json.NewDecoder(resp.Body).Decode(&out); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/idle: %s, %v", resp.Status, err)
	}
	return out
}

func (l *lifecycleServer) sleep(t *testing.T) (int, LifecycleSleep) {
	t.Helper()
	resp, err := l.client.Post("http://lifecycle/v1/sleep", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out LifecycleSleep
	if err = json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("POST /v1/sleep: %s, %v", resp.Status, err)
	}
	return resp.StatusCode, out
}

// quiet waits for the server to be quiet for its whole period.
func (l *lifecycleServer) quiet(t *testing.T) LifecycleStatus {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		got := l.idle(t)
		if got.Sleepable {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server was never quiet for its period: %+v", got)
		}
	}
}

// stops waits for the server to stop by itself and return no error.
func (l *lifecycleServer) stops(t *testing.T) {
	t.Helper()
	select {
	case <-l.stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the server was not told to stop")
	}
	select {
	case err := <-l.ran:
		l.ran <- err
		if err != nil {
			t.Fatalf("the server stopped with %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the server did not stop")
	}
}

func lifecycleRoot(t *testing.T) string {
	t.Helper()
	root, err := os.MkdirTemp("", "cf-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	return root
}

// A server sleeps only once nothing holds it and nothing has used it for
// the quiet period; a refusal leaves it serving, and the stop is clean.
func TestLifecycleSleepsOnlyAQuietServer(t *testing.T) {
	root := lifecycleRoot(t)
	const sleepAfter = time.Second
	l := serveLifecycle(t, root, sleepAfter)
	ctx := t.Context()

	first := l.idle(t)
	if !first.Ready || !first.Idle || first.Sleepable || first.ActiveSinceStart || first.ServerID == "" ||
		first.SleepAfterSeconds != 1 || first.NextWakeAt != nil || first.DurableMark == "" || len(first.Busy) != 0 {
		t.Fatalf("a server just started: %+v", first)
	}
	if status, out := l.sleep(t); status != http.StatusConflict || out.Sleeping || len(out.Busy) != 1 || !strings.HasPrefix(out.Busy[0], "quiet for ") {
		t.Fatalf("a sleep before the quiet period: %d %+v", status, out)
	}

	ada := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Role: domain.RoleSuperAdmin}
	if err := l.s.db.CreateMember(ctx, ada); err != nil {
		t.Fatal(err)
	}
	ws := &domain.Workspace{Name: "w", BaseBranch: "main", OwnerID: ada.ID}
	if err := l.s.db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: ws.ID, MemberID: ada.ID, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, InPerson: true}
	if err := l.s.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	time.Sleep(sleepAfter + 200*time.Millisecond)
	held := l.idle(t)
	if held.Idle || held.Sleepable || !held.ActiveSinceStart || held.QuietSeconds != 0 || strings.Join(held.Busy, "; ") != "1 session is awake" {
		t.Fatalf("with a session awake: %+v", held)
	}
	if status, out := l.sleep(t); status != http.StatusConflict || out.Sleeping || strings.Join(out.Busy, "; ") != "1 session is awake" {
		t.Fatalf("a sleep with a session awake: %d %+v", status, out)
	}
	// The refusal left the server open: a member's call is answered.
	if _, perr := l.s.ssh.Local(ada.ID).Call(ctx, protocol.MethodRunGet, mustJSON(t, protocol.RunIDParams{RunID: string(run.ID)})); perr != nil {
		t.Fatalf("a call after a refused sleep: %v", perr)
	}

	now := time.Now()
	if _, err := l.s.db.UpdateRunStatus(ctx, run.ID, domain.RunCompleted, "", "", nil, &now); err != nil {
		t.Fatal(err)
	}
	if status, out := l.sleep(t); status != http.StatusConflict || len(out.Busy) != 1 || !strings.HasPrefix(out.Busy[0], "quiet for ") {
		t.Fatalf("a sleep right after the session ended: %d %+v", status, out)
	}
	if got := l.quiet(t); got.QuietSeconds < 1 {
		t.Fatalf("after the quiet period: %+v", got)
	}
	status, out := l.sleep(t)
	if status != http.StatusOK || !out.Sleeping || out.DurableMark == "" || out.NextWakeAt != nil || len(out.Busy) != 0 {
		t.Fatalf("a sleep of a quiet server: %d %+v", status, out)
	}
	l.stops(t)
	if _, err := os.Stat(filepath.Join(root, "lifecycle.sock")); !os.IsNotExist(err) {
		t.Fatalf("the socket after the stop: %v", err)
	}
	if st, err := os.Stat(StorePath(root) + "-wal"); err == nil && st.Size() != 0 {
		t.Fatalf("the write-ahead log holds %d bytes after the stop", st.Size())
	}
}

// The quiet clock of a sleep carries into the next start, where only use
// resets it; a start after any other stop counts from its own beginning.
func TestLifecycleKeepsTheQuietClockAcrossASleep(t *testing.T) {
	root := lifecycleRoot(t)
	const sleepAfter = 2 * time.Second
	l := serveLifecycle(t, root, sleepAfter)
	l.quiet(t)
	if status, out := l.sleep(t); status != http.StatusOK {
		t.Fatalf("the first sleep: %d %+v", status, out)
	}
	l.stops(t)

	l = serveLifecycle(t, root, time.Hour)
	if got := l.idle(t); got.ActiveSinceStart || got.QuietSeconds < 2 || got.Sleepable {
		t.Fatalf("a start after a sleep, an hour's quiet asked: %+v", got)
	}
	l.cancel()
	<-l.ran
	l.ran <- nil

	l = serveLifecycle(t, root, sleepAfter)
	if got := l.idle(t); got.QuietSeconds >= 2 || got.Sleepable {
		t.Fatalf("a start after a plain stop: %+v", got)
	}
}

// A start resumes the clock of the sleep before it and sleeps again at
// once when nothing used it, and not after a member's call.
func TestLifecycleSleepsAgainAfterAnUnusedStart(t *testing.T) {
	root := lifecycleRoot(t)
	const sleepAfter = 2 * time.Second
	l := serveLifecycle(t, root, sleepAfter)
	ada := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Role: domain.RoleSuperAdmin}
	if err := l.s.db.CreateMember(t.Context(), ada); err != nil {
		t.Fatal(err)
	}
	l.quiet(t)
	if status, out := l.sleep(t); status != http.StatusOK {
		t.Fatalf("the first sleep: %d %+v", status, out)
	}
	l.stops(t)

	l = serveLifecycle(t, root, sleepAfter)
	if status, out := l.sleep(t); status != http.StatusOK {
		t.Fatalf("a sleep right after an unused start: %d %+v", status, out)
	}
	l.stops(t)

	l = serveLifecycle(t, root, sleepAfter)
	if _, perr := l.s.ssh.Local(ada.ID).Call(t.Context(), protocol.MethodRunList, mustJSON(t, map[string]any{})); perr != nil {
		t.Fatalf("a member's call: %v", perr)
	}
	status, out := l.sleep(t)
	if status != http.StatusConflict || len(out.Busy) != 1 || !strings.HasPrefix(out.Busy[0], "quiet for ") {
		t.Fatalf("a sleep right after a member's call: %d %+v", status, out)
	}
	if got := l.idle(t); !got.ActiveSinceStart {
		t.Fatalf("after a member's call: %+v", got)
	}
}

// leavingClients refuses to close to clients for one that has left by the
// time it is counted.
type leavingClients struct {
	lifecycleClients
	refused int
}

func (c *leavingClients) Use() (int, time.Time) {
	_, last := c.lifecycleClients.Use()
	return 0, last
}

func (c *leavingClients) CloseToClients() bool {
	c.refused++
	return false
}

// A close to clients that was refused holds the sleep even when no client
// is counted any more, and leaves the server open and admitting.
func TestLifecycleRefusedCloseHoldsTheSleep(t *testing.T) {
	root := lifecycleRoot(t)
	l := serveLifecycle(t, root, 100*time.Millisecond)
	l.quiet(t)
	real := l.s.lifecycle.clients
	leaving := &leavingClients{lifecycleClients: real}
	l.s.lifecycle.turn.Lock()
	l.s.lifecycle.clients = leaving
	l.s.lifecycle.turn.Unlock()
	status, out := l.sleep(t)
	if status != http.StatusConflict || out.Sleeping || strings.Join(out.Busy, "; ") != "a client connection or call was open" {
		t.Fatalf("a sleep whose close to clients was refused: %d %+v", status, out)
	}
	if leaving.refused != 1 {
		t.Fatalf("closes asked: %d, want 1", leaving.refused)
	}
	select {
	case <-l.stopped:
		t.Fatal("the server was told to stop")
	default:
	}
	if holds, reopen := l.s.sched.SleepHolds(t.Context(), true); len(holds) != 0 || reopen == nil {
		t.Fatalf("admission after the refusal: holds %q, closed %v; want it open", holds, reopen != nil)
	} else {
		reopen()
	}
	if !l.s.ssh.CloseToClients() {
		t.Fatal("the SSH server after the refusal: not open")
	}
	l.s.ssh.OpenToClients()
}

// A sleep whose durable mark cannot be read is refused: the server serves
// on, admits again and leaves no quiet clock behind.
func TestLifecycleSleepNeedsADurableMark(t *testing.T) {
	root := lifecycleRoot(t)
	l := serveLifecycle(t, root, 100*time.Millisecond)
	l.quiet(t)
	db := StorePath(root)
	if err := os.Rename(db, db+".away"); err != nil {
		t.Fatal(err)
	}
	if got := l.idle(t); got.Idle || got.Sleepable || got.DurableMark != "" || len(got.Busy) != 1 || !strings.HasPrefix(got.Busy[0], "state unknown: ") {
		t.Fatalf("idle without a durable mark: %+v", got)
	}
	status, out := l.sleep(t)
	if status != http.StatusConflict || out.Sleeping || out.DurableMark != "" || len(out.Busy) != 1 || !strings.HasPrefix(out.Busy[0], "state unknown: ") {
		t.Fatalf("a sleep without a durable mark: %d %+v", status, out)
	}
	select {
	case <-l.stopped:
		t.Fatal("the server was told to stop")
	default:
	}
	if _, err := os.Stat(filepath.Join(root, sleepClockFile)); !os.IsNotExist(err) {
		t.Fatalf("the quiet clock after a refused sleep: %v", err)
	}
	if err := os.Rename(db+".away", db); err != nil {
		t.Fatal(err)
	}
	if status, out = l.sleep(t); status != http.StatusOK || out.DurableMark == "" {
		t.Fatalf("a sleep once the mark can be read: %d %+v", status, out)
	}
	l.stops(t)
}

// A write-ahead log that cannot be read leaves no mark; one that is absent
// counts as empty.
func TestDurableMark(t *testing.T) {
	root := t.TempDir()
	db := StorePath(root)
	if err := os.MkdirAll(filepath.Dir(db), 0700); err != nil {
		t.Fatal(err)
	}
	if mark, err := durableMark(root); err == nil {
		t.Fatalf("without a database: %q", mark)
	}
	if err := os.WriteFile(db, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	mark, err := durableMark(root)
	if err != nil || !strings.HasSuffix(mark, "-1-0") {
		t.Fatalf("without a write-ahead log: %q, %v", mark, err)
	}
	if err = os.Symlink(db+"-wal", db+"-wal"); err != nil {
		t.Fatal(err)
	}
	if mark, err = durableMark(root); err == nil {
		t.Fatalf("with a write-ahead log that cannot be read: %q", mark)
	}
}
