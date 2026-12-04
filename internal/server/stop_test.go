package server

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestAStopLogsEachOfItsStepsWithItsTime(t *testing.T) {
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	s, err := New(t.Context(), Config{DataDir: t.TempDir(), Runtime: workspaceDeletionRuntime{}, StandardImage: "busybox:1.36"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	last := -1
	for _, step := range []string{
		"terminals", "ssh", `"scheduler: background work"`, `"scheduler: enhanced agents"`, `"scheduler: session terminals"`,
		"scheduler", `"service serverupdate"`, `"git engine"`, `"event log"`, "store",
	} {
		at := strings.Index(logged.String(), `msg="stop: step done" step=`+step+" took=")
		if at < 0 {
			t.Fatalf("the stop did not log step %s with its time:\n%s", step, logged.String())
		}
		if at < last {
			t.Fatalf("the stop logged step %s out of order:\n%s", step, logged.String())
		}
		last = at
	}
}
