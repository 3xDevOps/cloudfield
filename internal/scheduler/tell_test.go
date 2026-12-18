package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// quietCoordinator keeps the quiet notices sessions are sent, one per key.
type quietCoordinator struct {
	*fakeCoordinator
	mu      sync.Mutex
	notices map[domain.RunID][]string
	keys    map[string]string
}

func (c *quietCoordinator) NotifyQuiet(_ context.Context, run domain.RunID, body, key string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key = string(run) + "/" + key
	if id, ok := c.keys[key]; ok {
		return id, nil
	}
	c.keys[key] = fmt.Sprintf("msg-%d", len(c.keys)+1)
	c.notices[run] = append(c.notices[run], body)
	return c.keys[key], nil
}

func (c *quietCoordinator) noticesOf(run domain.RunID) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.notices[run]
}

// tellEnv is an env whose sessions' memory events are the files written
// under the returned directory, and whose clock is ahead by the returned
// duration.
func tellEnv(t *testing.T, on bool) (*testEnv, *quietCoordinator, func(counters string), *time.Duration) {
	t.Helper()
	ahead := new(time.Duration)
	e := newTestEnv(t, func(cfg *Config) {
		cfg.ServerBinary = fakeServerBinary(t, "#!/bin/sh\necho aether\n")
		cfg.Runtime = pidRuntime{cfg.Runtime.(*fakeRuntime)}
		cfg.LimitNotices = on
		cfg.Now = func() time.Time { return time.Now().Add(*ahead) }
	})
	c := &quietCoordinator{fakeCoordinator: &fakeCoordinator{root: filepath.Join(t.TempDir(), "coord")}, notices: map[domain.RunID][]string{}, keys: map[string]string{}}
	e.sched.UseCoordination(c, filepath.Join(t.TempDir(), "bin"))
	proc, cg := t.TempDir(), t.TempDir()
	dir := filepath.Join(cg, "run.scope")
	for _, d := range []string{filepath.Join(proc, "7"), dir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(proc, "7", "cgroup"), "0::/run.scope\n")
	write(filepath.Join(dir, "memory.max"), "8589934592\n")
	w := &e.sched.oom
	w.enable()
	w.enabled, w.cgroup, w.proc = true, cg, proc
	return e, c, func(counters string) { write(filepath.Join(dir, "memory.events"), counters) }, ahead
}

func TestAMemoryKillTellsTheAgentOncePerLimit(t *testing.T) {
	t.Parallel()
	e, c, events, _ := tellEnv(t, true)
	run := e.idleSession(t)
	target := oomTarget{e.cid(t, run.ID), e.ws.ID, run.ID}
	check := func(counters string) {
		events(counters)
		e.sched.checkOOMKill(t.Context(), target)
	}
	check("oom 0\noom_kill 0\n")
	check("oom 0\noom_kill 1\n")
	if got := c.noticesOf(run.ID); len(got) != 0 {
		t.Fatalf("a kill by the host's OOM killer told the agent %q", got)
	}
	check("oom 1\noom_kill 2\n")
	check("oom 2\noom_kill 4\n")
	got := c.noticesOf(run.ID)
	want := "Out of memory: the kernel killed a process in this session at its 8.0 GiB memory limit. " +
		"Check what still runs: it may have been a command, a terminal's job or a nested container. " +
		"This server has no larger size for a running session: use less memory at once, or ask a person, since an admin can raise the limit of new sessions.\n" +
		"Next: " + e.sched.RunCLI(t.Context(), run.ID) + " size"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("the agent was told %q, want once:\n%s", got, want)
	}
	size, err := e.sched.RunSize(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if size.Size != "base" || len(size.Sizes) != 1 || size.Sizes[0].Name != "base" || size.Sizes[0].MemoryBytes != e.sched.cfg.RunMemoryBytes || size.Sizes[0].VCPUs != e.sched.cfg.RunCPULimit {
		t.Fatalf("the size look = %+v, want the launch size with the server's ceilings", size)
	}
	if len(size.Episodes) != 1 || size.Episodes[0] != (protocol.RunLimitEpisode{
		Kind: "memory", Limit: 8 << 30, Count: 3, Told: true, FirstAt: size.Episodes[0].FirstAt, LastAt: size.Episodes[0].LastAt,
	}) || size.Episodes[0].FirstAt == "" {
		t.Fatalf("the episodes = %+v, want one of 3 kills at 8 GiB, told", size.Episodes)
	}
}

func TestLimitNoticesAreOffByDefault(t *testing.T) {
	t.Parallel()
	e, c, events, ahead := tellEnv(t, false)
	run := e.idleSession(t)
	target := oomTarget{e.cid(t, run.ID), e.ws.ID, run.ID}
	events("oom 0\noom_kill 0\n")
	e.sched.checkOOMKill(t.Context(), target)
	events("oom 1\noom_kill 1\n")
	e.sched.checkOOMKill(t.Context(), target)
	e.sched.CPUHeld(t.Context(), run.ID, 4, true)
	*ahead = cpuHeldBeforeTold
	e.sched.CPUHeld(t.Context(), run.ID, 4, true)
	if got := c.noticesOf(run.ID); len(got) != 0 {
		t.Fatalf("with limit notices off the agent was told %q", got)
	}
	if episodes, err := e.db.ListLimitEpisodes(t.Context(), run.ID); err != nil || len(episodes) != 0 {
		t.Fatalf("with limit notices off the episodes = %+v, %v, want none", episodes, err)
	}
	var refused *protocol.Error
	if _, err := e.sched.RunSize(t.Context(), run.ID); !errors.As(err, &refused) || refused.Code != protocol.CodeUnavailable || !strings.Contains(refused.Message, "limit-notices") {
		t.Fatalf("the size look = %v, want unavailable naming the option", err)
	}
}

func TestASessionHeldAtAVCPULimitForTenMinutesIsToldOnce(t *testing.T) {
	t.Parallel()
	e, c, _, ahead := tellEnv(t, true)
	run := e.idleSession(t)
	sample := func(at time.Duration, held bool) {
		*ahead = at
		e.sched.CPUHeld(t.Context(), run.ID, 4, held)
	}
	episodes := func() []protocol.RunLimitEpisode {
		t.Helper()
		size, err := e.sched.RunSize(t.Context(), run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return size.Episodes
	}
	sample(0, true)
	sample(9*time.Minute, true)
	sample(9*time.Minute+30*time.Second, false)
	sample(10*time.Minute, true)
	sample(19*time.Minute, true)
	if got := c.noticesOf(run.ID); len(got) != 0 || len(episodes()) != 0 {
		t.Fatalf("two holds of 9 minutes told the agent %q with episodes %+v", got, episodes())
	}
	sample(20*time.Minute, true)
	sample(40*time.Minute, true)
	want := "Held: this session's team is at its 4 vCPUs, and has been for 10 minutes. Nothing failed: commands run slower until the team uses less CPU.\n" +
		"Next: " + e.sched.RunCLI(t.Context(), run.ID) + " size"
	if got := c.noticesOf(run.ID); len(got) != 1 || got[0] != want {
		t.Fatalf("the agent was told %q, want once:\n%s", got, want)
	}
	if got := episodes(); len(got) != 1 || got[0].Kind != "cpu" || got[0].Limit != 4000 || got[0].Count != 1 || !got[0].Told {
		t.Fatalf("the episodes = %+v, want one hold at 4 vCPUs, told", got)
	}
	sample(41*time.Minute, false)
	sample(42*time.Minute, true)
	sample(52*time.Minute, true)
	if got := episodes(); len(c.noticesOf(run.ID)) != 1 || len(got) != 1 || got[0].Count != 2 {
		t.Fatalf("a second hold: %d notices, episodes %+v, want the one notice and a count of 2", len(c.noticesOf(run.ID)), got)
	}
}
