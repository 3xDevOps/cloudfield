package protocol

import (
	"strings"
	"testing"
	"time"
)

func TestParseWaitSpec(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]WaitSpec{
		"pr:acme/app#7:merged":                    {Spec: "pr:acme/app#7:merged", Kind: WaitKindPRMerged, Repo: "acme/app", Number: 7},
		"pr:Acme/My.App_2#123:checks":             {Spec: "pr:acme/my.app_2#123:checks", Kind: WaitKindPRChecks, Repo: "acme/my.app_2", Number: 123},
		"run:run-7k2m9q4xbd:finished":             {Spec: "run:run-7k2m9q4xbd:finished", Kind: WaitKindRunFinished, RunID: "run-7k2m9q4xbd"},
		"run:01hzx3k9v8q2w5e7r4t6y1u0aa:finished": {Spec: "run:01hzx3k9v8q2w5e7r4t6y1u0aa:finished", Kind: WaitKindRunFinished, RunID: "01hzx3k9v8q2w5e7r4t6y1u0aa"},
		"run:run-7k2m9q4xbd:reported":             {Spec: "run:run-7k2m9q4xbd:reported", Kind: WaitKindRunReported, RunID: "run-7k2m9q4xbd"},
		"checks:Acme/App@Release/v1.2":            {Spec: "checks:acme/app@Release/v1.2", Kind: WaitKindCommitChecks, Repo: "acme/app"},
		"terminal:tab-1:exited":                   {Spec: "terminal:tab-1:exited", Kind: WaitKindTerminalExited, Terminal: "tab-1"},
		"time:2h30m":                              {Spec: "time:2h30m", Kind: WaitKindTime, when: "2h30m"},
		"checks:acme/app@main,deadline=2h":        {Spec: "checks:acme/app@main", Kind: WaitKindCommitChecks, Repo: "acme/app", Deadline: "2h"},
	} {
		got, err := ParseWaitSpec(raw)
		if err != nil || got != want {
			t.Errorf("ParseWaitSpec(%q) = %+v, %v; want %+v", raw, got, err, want)
		}
	}
	for _, raw := range []string{
		"", "pr:acme/app#7", "pr:acme/app#07:merged", "pr:acme/app#0:merged", "pr:acme#7:merged", "PR:acme/app#7:merged",
		"pr:acme/app#7:Merged", "pr:acme/app#7:closed", "run:run-x:done", "run:Run-X:finished", " run:run-x:finished",
		"pr:acme/app#7:merged\n", "https://github.com/acme/app/pull/7", "ci finishes",
		"pr:acme/app#7:checks@abc12", "pr:acme/app#7:checks@ABC1234", "pr:acme/app#7:merged@abc1234",
		"pr:-acme/app#7:merged", "pr:acme-/app#7:merged", "pr:acme/.#7:merged", "pr:acme/..#7:merged",
		"pr:" + strings.Repeat("a", 40) + "/app#7:merged", "pr:acme/" + strings.Repeat("a", 101) + "#7:merged",
		"checks:acme/app", "checks:acme/app@", "checks:acme/app@a b", "checks:acme/app@../main", "checks:acme/app@a//b", "checks:acme/app@/a",
		"checks:acme/app@" + strings.Repeat("a", 201), "terminal:Tab:exited", "terminal:tab-1", "terminal:tab-1:exited:0",
		"time:", "time:soon", "time:0s", "time:-5m", "time:20", "time:25:00Z", "time:02:00", "time:2026-12-23",
		"time:20m,deadline=1h", "run:run-x:finished,deadline=", "run:run-x:finished,deadline=soon", "run:run-x:finished,deadline=1h,deadline=2h",
		"run:run-x:finished,", ",deadline=1h",
	} {
		_, err := ParseWaitSpec(raw)
		if err == nil || !strings.Contains(err.Error(), WaitGrammar) || !strings.Contains(err.Error(), "until ") {
			t.Errorf("ParseWaitSpec(%q) error = %v, want one naming it and the grammar", raw, err)
		}
	}
}

func TestWaitSpecDue(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 23, 2, 0, 0, 0, time.UTC)
	for raw, want := range map[string]time.Time{
		"time:20m":                       now.Add(20 * time.Minute),
		"time:24h":                       now.Add(24 * time.Hour),
		"time:02:01Z":                    now.Add(time.Minute),
		"time:02:00Z":                    now.Add(24 * time.Hour),
		"time:01:59Z":                    now.Add(24*time.Hour - time.Minute),
		"time:2026-12-23T05:00:00+02:00": now.Add(time.Hour),
		"time:2026-12-22T05:00:00Z":      now,
		"time:24h1s":                     {},
		"time:2026-12-24T02:00:01Z":      {},

		"run:run-x:finished":                                  now.Add(7 * 24 * time.Hour),
		"checks:acme/app@main":                                now.Add(24 * time.Hour),
		"checks:acme/app@main,deadline=168h":                  now.Add(7 * 24 * time.Hour),
		"terminal:build:exited,deadline=03:00Z":               now.Add(time.Hour),
		"terminal:build:exited,deadline=2026-12-24T02:00:00Z": now.Add(24 * time.Hour),
	} {
		spec, err := ParseWaitSpec(raw)
		if err != nil {
			t.Fatal(err)
		}
		due, err := spec.Due(now)
		if want.IsZero() {
			if err == nil || !strings.Contains(err.Error(), "at most 24 hours ahead") {
				t.Errorf("%s = %v, %v; want a refusal that says the limit", raw, due, err)
			}
			continue
		}
		if err != nil || !due.Equal(want) {
			t.Errorf("%s = %v, %v; want %v", raw, due, err, want)
		}
	}
}
