package scheduler

import (
	"sync"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func TestUsageAwakeChanges(t *testing.T) {
	var mu sync.Mutex
	var got []AwakeChange
	e := newTestEnv(t, func(cfg *Config) {
		cfg.AwakeChanged = func(c AwakeChange) {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, c)
		}
	})
	ctx := t.Context()
	r, _ := e.launchFake(t, "first")
	e.sched.noteAwake("observed")
	if err := e.sched.Pause(ctx, r.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 2})
	if err := e.sched.Resume(ctx, r.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	hold, err := e.sched.admitAwake(ctx, domain.StartAsk{Run: "other", Member: e.member.ID})
	if err != nil {
		t.Fatal(err)
	}
	hold.release()
	e.sched.noteAwake("observed")
	mu.Lock()
	defer mu.Unlock()
	want := []struct {
		run      domain.RunID
		from, to string
	}{
		{r.ID, "none", "awake"},
		{r.ID, "awake", "asleep"},
		{r.ID, "asleep", "awake"},
		{"other", "none", "awake"},
		{"other", "awake", "none"},
	}
	if len(got) != len(want) {
		t.Fatalf("changes: %+v", got)
	}
	for i, w := range want {
		c := got[i]
		if c.Run != w.run || c.Member != e.member.ID || c.From != w.from || c.To != w.to || c.At.IsZero() || c.Cause == "" || i > 0 && c.At.Before(got[i-1].At) {
			t.Errorf("change %d: %+v, want %+v", i, c, w)
		}
	}
}
