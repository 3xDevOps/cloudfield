//go:build integration

package server

import (
	"context"
	"encoding/json"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

func TestIntegrationUsage(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	env := startEnhancedServer(ctx, t, func(cfg *Config) {
		cfg.UsageMetrics = true
		if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
			t.Fatal(err)
		}
		db, err := storetest.Open(StorePath(cfg.DataDir))
		if err != nil {
			t.Fatal(err)
		}
		for _, login := range []string{"one@example.test", "two@example.test", "three@example.test"} {
			if err = db.CreateMember(ctx, &domain.Member{DisplayName: login, TailnetLogin: login, Role: domain.RoleSuperAdmin}); err != nil {
				t.Fatal(err)
			}
		}
		if err = db.CreateWorkspace(ctx, &domain.Workspace{Name: "existing", BaseBranch: "main"}); err != nil {
			t.Fatal(err)
		}
		if err = db.Close(); err != nil {
			t.Fatal(err)
		}
	})
	defer env.stop(t)
	socket := filepath.Join(env.data, "usage.sock")
	info, err := os.Stat(socket)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode %s", info.Mode())
	}
	client := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}
	defer client.CloseIdleConnections()
	read := func() (seconds float64, peak int) {
		t.Helper()
		resp, readErr := client.Get("http://localhost/v1/usage")
		if readErr != nil {
			t.Fatal(readErr)
		}
		defer func() { _ = resp.Body.Close() }()
		var report struct {
			Version int
			Rows    []store.UsageTotal
		}
		if readErr = json.NewDecoder(resp.Body).Decode(&report); readErr != nil || report.Version != 1 {
			t.Fatalf("report %+v: %v", report, readErr)
		}
		for _, r := range report.Rows {
			if r.Period != "day" {
				t.Fatalf("expected daily row: %+v", r)
			}
			seconds += r.AwakeSessionHours * 3600
			peak = max(peak, r.PeakAwake)
		}
		return seconds, peak
	}
	var launched protocol.RunResult
	env.call(t, protocol.MethodRunLaunch, protocol.RunLaunchParams{WorkspaceID: string(env.ws.ID), Harness: "fake", Mode: string(domain.LaunchACP), Task: "say pong"}, &launched)
	id := launched.Run.ID
	waitTurns(ctx, t, env.srv, domain.RunID(id), 1)
	initial, _ := read()
	start := time.Now()
	last := start
	var polled time.Duration
	for time.Since(start) < 3*time.Second {
		time.Sleep(20 * time.Millisecond)
		state := env.srv.sched.Sandbox(domain.RunID(id))
		now := time.Now()
		if state.State == protocol.SandboxAwake {
			polled += now.Sub(last)
		}
		last = now
	}
	final, peak := read()
	delta := final - initial
	t.Logf("peak %d, poll %.6f session-seconds, report %.6f", peak, polled.Seconds(), delta)
	if peak != 1 || polled == 0 || math.Abs(delta-polled.Seconds()) > 0.05*polled.Seconds() {
		t.Fatal("awake count or session-hours disagree with the sandbox poll")
	}
	env.closeRun(ctx, t, id)
	open, err := env.srv.db.UsageAwake(ctx)
	if err != nil || len(open) != 0 {
		t.Fatalf("after close %v: %v", open, err)
	}
}
