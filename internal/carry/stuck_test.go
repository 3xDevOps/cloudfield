package carry_test

import (
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

var t0 = time.Unix(1_800_000_000, 0)

func repeat(t *testing.T, q carry.Asked, answered []carry.Asked) bool {
	t.Helper()
	ok, err := carry.Repeat(q, answered)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func quiet(t *testing.T, now, since time.Time, acts []carry.Activity, waiting bool) bool {
	t.Helper()
	ok, err := carry.Quiet(now, since, acts, waiting)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestRepeatQuestionAfterAnAnswerIsStuck(t *testing.T) {
	answered := []carry.Asked{{Tree: "run-1", Text: "Deploy  to staging?", Options: []string{"yes", "no"}, At: t0}}
	q := carry.Asked{Tree: "run-1", Text: "deploy to Staging?", Options: []string{"no", "yes"}, At: t0.Add(time.Hour)}
	if !repeat(t, q, answered) {
		t.Fatal("the same question again is not a repeat")
	}
	for name, other := range map[string]carry.Asked{
		"another tree":      {Tree: "run-2", Text: q.Text, Options: q.Options, At: q.At},
		"other words":       {Tree: "run-1", Text: "deploy to production?", Options: q.Options, At: q.At},
		"other options":     {Tree: "run-1", Text: q.Text, Options: []string{"yes"}, At: q.At},
		"after 24 hours":    {Tree: "run-1", Text: q.Text, Options: q.Options, At: t0.Add(25 * time.Hour)},
		"before the answer": {Tree: "run-1", Text: q.Text, Options: q.Options, At: t0.Add(-time.Minute)},
	} {
		if repeat(t, other, answered) {
			t.Fatalf("%s is a repeat", name)
		}
	}
	if _, err := carry.Repeat(carry.Asked{Tree: "run-1", Text: q.Text}, answered); err == nil {
		t.Fatal("a question with no time")
	}
	if _, err := carry.Repeat(q, []carry.Asked{{Tree: "run-1", Text: q.Text, Options: q.Options}}); err == nil {
		t.Fatal("an answer with no time")
	}
	com := passing()
	com.Stuck = reason.Repeat
	if v := check(t, com); v.Code != reason.Repeat {
		t.Fatalf("the answer condition: %+v", v)
	}
	if got := carry.StuckLine(carry.StuckRepeat, "shop api"); got != "“shop api” asked the same question again after I answered it." {
		t.Fatal(got)
	}
}

func TestSameFailureTwiceIsStuck(t *testing.T) {
	fail := func(why string) carry.Step { return carry.Step{Failed: true, Reason: why} }
	act := carry.Step{Assistant: true}
	for _, c := range []struct {
		name  string
		steps []carry.Step
		want  bool
	}{
		{"same reason with an action between", []carry.Step{fail("x"), act, fail("x")}, true},
		{"same reason, no action between", []carry.Step{act, fail("x"), fail("x")}, false},
		{"other reasons", []carry.Step{fail("y"), act, fail("x")}, false},
		{"an earlier pair only", []carry.Step{fail("x"), act, fail("x"), act, fail("y")}, false},
		{"one failure", []carry.Step{act, fail("x")}, false},
	} {
		if got := carry.SameFailureTwice(c.steps); got != c.want {
			t.Fatalf("%s: %v", c.name, got)
		}
	}
	if got := carry.StuckLine(carry.StuckFailure, "shop api", "exit status 1"); got != "“shop api” failed the same way twice: exit status 1." {
		t.Fatal(got)
	}
}

func TestQuietNinetyMinutesOutsideAWaitIsStuck(t *testing.T) {
	now := t0.Add(2 * time.Hour)
	recent := now.Add(-30 * time.Minute)
	if !quiet(t, now, t0, nil, false) {
		t.Fatal("two hours with nothing is not quiet")
	}
	if quiet(t, t0.Add(89*time.Minute), t0, nil, false) {
		t.Fatal("quiet before 90 minutes")
	}
	notProgress := []carry.Activity{
		{At: recent, Kind: carry.ActivityMessage, Actor: "assistant_level"},
		{At: recent, Kind: carry.ActivityMessage, Actor: "connector"},
	}
	if !quiet(t, now, t0, notProgress, false) {
		t.Fatal("a message from another member's Assistant counted as progress")
	}
	for _, a := range []carry.Activity{
		{At: recent, Kind: carry.ActivityStatus},
		{At: recent, Kind: carry.ActivityItem},
		{At: recent, Kind: carry.ActivityCommit},
		{At: recent, Kind: carry.ActivityMessage, Actor: "person"},
		{At: recent, Kind: carry.ActivityMessage, FromSession: true},
	} {
		if quiet(t, now, t0, append(slices.Clone(notProgress), a), false) {
			t.Fatalf("%+v is not progress", a)
		}
	}
	for name, c := range map[string]struct {
		now, since time.Time
		acts       []carry.Activity
	}{
		"no clock":          {time.Time{}, t0, nil},
		"no start":          {now, time.Time{}, nil},
		"an untimed change": {now, t0, []carry.Activity{{Kind: carry.ActivityStatus}}},
		"an unknown kind":   {now, t0, []carry.Activity{{At: recent, Kind: ""}}},
	} {
		if _, err := carry.Quiet(c.now, c.since, c.acts, false); err == nil {
			t.Fatalf("%s: no error", name)
		}
	}
	if got := carry.StuckLine(carry.StuckQuiet, "shop api"); got != "“shop api” has shown no progress for 90 minutes and isn't waiting on anything." {
		t.Fatal(got)
	}
}

func TestDeclaredWaitIsNotStuck(t *testing.T) {
	if quiet(t, t0.Add(5*time.Hour), t0, nil, true) {
		t.Fatal("a session in a declared wait is stuck")
	}
}

func TestThreeRefusalsWithoutAnAcceptedPushAreStuck(t *testing.T) {
	refused := func(root string, min int, line string) carry.TreeEvent {
		return carry.TreeEvent{Root: domain.RunID(root), At: t0.Add(time.Duration(min) * time.Minute), Line: line}
	}
	accepted := func(root string, min int) carry.TreeEvent {
		return carry.TreeEvent{Root: domain.RunID(root), At: t0.Add(time.Duration(min) * time.Minute), Accepted: true}
	}
	three := []carry.TreeEvent{refused("run-1", 3, "c"), refused("run-1", 1, "a"), refused("run-1", 2, "b")}
	if got := carry.Refusals("run-1", three); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("three refusals: %v", got)
	}
	if got := carry.Refusals("run-1", append(slices.Clone(three), accepted("run-1", 2))); got != nil {
		t.Fatalf("an accepted push between: %v", got)
	}
	if got := carry.Refusals("run-1", append(slices.Clone(three), accepted("run-1", 0))); len(got) != 3 {
		t.Fatalf("an accepted push before: %v", got)
	}
	twoTrees := []carry.TreeEvent{refused("run-1", 1, "a"), refused("run-2", 2, "b"), refused("run-1", 3, "c")}
	if got := carry.Refusals("run-1", twoTrees); got != nil {
		t.Fatalf("two trees added up: %v", got)
	}
	if got := carry.StuckLine(carry.StuckRefusals, "shop api", "a", "b", "c"); got != "“shop api” tried to push 3 times and Cloudfield refused each: a; b; c." {
		t.Fatal(got)
	}
	if got := carry.StuckKey("run-1", carry.StuckRefusals, 7); got != "stuck:run-1:stuck_refusals:7" {
		t.Fatal(got)
	}
}
