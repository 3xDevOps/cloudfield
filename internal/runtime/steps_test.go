package runtime

import (
	"bytes"
	"context"
	"log/slog"
	"regexp"
	"slices"
	"testing"
	"time"
)

func TestStepsLogOneLineInOrder(t *testing.T) {
	var out bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	Step(context.Background(), "untimed")
	LogSteps(context.Background(), "nothing")
	if out.Len() != 0 {
		t.Fatalf("a context without steps logged %q", out.String())
	}

	ctx := WithSteps(context.Background())
	if WithSteps(ctx) != ctx {
		t.Error("WithSteps replaced the steps a context already times")
	}
	Step(ctx, "first")
	StepAt(ctx, "earlier", time.Now().Add(-time.Hour))
	StepAt(ctx, "second", time.Now().Add(250*time.Millisecond))
	LogSteps(ctx, "launch steps", "run", "run-a")
	want := regexp.MustCompile(`msg="launch steps" run=run-a total_ms=\S+ first_ms=\S+ second_ms=2\d\d\S*\n$`)
	if !want.Match(out.Bytes()) {
		t.Errorf("logged %q, want it to match %s", out.String(), want)
	}
}

// A field within a step ends no step, and a part timed beside the steps
// runs from where its own context began, whatever step ended since, until
// JoinParts puts it on a line.
func TestFieldsWithinAStepAndPartsBesideTheSteps(t *testing.T) {
	var out bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	ctx := WithSteps(context.Background())
	parted := WithParts(ctx)
	beside := WithPartsBeside(ctx)
	time.Sleep(100 * time.Millisecond)
	Step(ctx, "first")
	Within(ctx, "inner", 40*time.Millisecond)
	Step(beside, "untimed")
	Part(beside, "apart")
	time.Sleep(100 * time.Millisecond)
	Part(parted, "own")
	JoinParts(parted, beside)
	Step(ctx, "second")
	LogSteps(parted, "agent start")
	want := regexp.MustCompile(`msg="agent start" total_ms=\S+ first_ms=1\d\d\S* inner_ms=40 second_ms=1\d\d\S* own_ms=1\d\d\S* apart_ms=1\d\d\S*\n$`)
	if !want.Match(out.Bytes()) {
		t.Errorf("logged %q, want it to match %s", out.String(), want)
	}
}

// A part runs from the later of the last step and the part before it, and
// the step it is part of keeps its own time. A context the parts were not
// timed on logs none of them.
func TestPartsLogAfterTheSteps(t *testing.T) {
	var out bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	ctx := WithSteps(context.Background())
	parted := WithParts(ctx)
	Part(ctx, "untimed")
	time.Sleep(200 * time.Millisecond)
	Step(ctx, "first")
	Part(parted, "inside", "count", 2)
	time.Sleep(100 * time.Millisecond)
	Part(parted, "next")
	Step(parted, "second")
	LogSteps(ctx, "launch steps")
	LogSteps(parted, "agent start")
	want := regexp.MustCompile(`msg="launch steps" total_ms=\S+ first_ms=\S+ second_ms=1\d\d\S*\n.*msg="agent start" total_ms=\S+ first_ms=2\d\d\S* second_ms=1\d\d\S* inside_ms=\d?\d(\.\d)? count=2 next_ms=1\d\d\S*\n$`)
	if !want.Match(out.Bytes()) {
		t.Errorf("logged %q, want it to match %s", out.String(), want)
	}
}

// An observer hears every step as it ends, in order, also one that ended
// before the last and one in a context that times no steps; a field within
// a step and a part are no steps.
func TestAStepObserverHearsEachStepAsItEnds(t *testing.T) {
	var heard []string
	observe := func(name string) { heard = append(heard, name) }
	untimed := WithStepObserver(context.Background(), observe)
	Step(untimed, "untimed")
	ctx := WithParts(WithSteps(WithStepObserver(context.Background(), observe)))
	Step(ctx, "first")
	StepAt(ctx, "earlier", time.Now().Add(-time.Hour))
	Within(ctx, "inner", time.Millisecond)
	Part(ctx, "part")
	Step(WithSteps(ctx), "second")
	Step(WithSteps(context.Background()), "unobserved")
	if want := []string{"untimed", "first", "earlier", "second"}; !slices.Equal(heard, want) {
		t.Errorf("heard %q, want %q", heard, want)
	}
}
