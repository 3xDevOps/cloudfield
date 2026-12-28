package scheduler

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/harness"
)

// TestFakeAssistantNeedsTheTestVariable starts the claude assistant with
// CLOUDFIELD_FAKE_ASSISTANT unset, then set: only the variable swaps the
// shipped adapter for the scripted one and skips its install and sign-in.
func TestFakeAssistantNeedsTheTestVariable(t *testing.T) {
	assistantDir := filepath.Join(t.TempDir(), "assistant")
	e := newTestEnv(t, func(c *Config) {
		c.ServerBinary = fakeServerBinary(t, "current build")
		c.AssistantDir = assistantDir
	})
	withCoordination(t, e)
	claude, _ := harness.Lookup("claude")
	codex, _ := harness.Lookup("codex")
	start := func() (installs int, err error) {
		_, err = e.sched.freshAssistantContainer(t.Context(), e.member.ID, "claude", func() { installs++ }, "")
		return installs, err
	}
	for _, name := range envname.Names(fakeAssistantEnv) {
		t.Setenv(name, "")
	}

	launch, err := e.sched.AssistantAdapter("claude")
	if err != nil || !slices.Equal(launch.Argv, claude.ACPArgs) {
		t.Fatalf("unset: argv %q, %v; want the shipped %q", launch.Argv, err, claude.ACPArgs)
	}
	if found, foundErr := e.sched.AssistantLoginFound(e.member.ID, "claude"); foundErr != nil || found {
		t.Fatalf("unset: login found %v, %v; want none", found, foundErr)
	}
	if installs, startErr := start(); installs != 1 || !errors.Is(startErr, ErrAssistantNotSignedIn) {
		t.Fatalf("unset: start installed %d times, %v; want one install and %v", installs, startErr, ErrAssistantNotSignedIn)
	}

	t.Setenv(fakeAssistantEnv, "1")
	launch, err = e.sched.AssistantAdapter("claude")
	if err != nil || !slices.Equal(launch.Argv, []string{"acp-mock", "--assistant"}) || launch.Mode != claude.ACPMode {
		t.Fatalf("set: argv %q mode %q, %v; want acp-mock --assistant in mode %q", launch.Argv, launch.Mode, err, claude.ACPMode)
	}
	if launch, err = e.sched.AssistantAdapter("codex"); err != nil || !slices.Equal(launch.Argv, codex.ACPArgs) {
		t.Fatalf("set: codex argv %q, %v; want the shipped %q", launch.Argv, err, codex.ACPArgs)
	}
	if found, foundErr := e.sched.AssistantLoginFound(e.member.ID, "claude"); foundErr != nil || !found {
		t.Fatalf("set: login found %v, %v; want found", found, foundErr)
	}
	if recorded, recordedErr := e.sched.AssistantSignInRecorded(e.member.ID); recordedErr != nil || !recorded {
		t.Fatalf("set: sign-in recorded %v, %v; want recorded", recorded, recordedErr)
	}
	runs := len(e.rt.execRuns())
	if installs, startErr := start(); installs != 0 || startErr != nil || len(e.rt.execRuns()) != runs {
		t.Fatalf("set: start installed %d times, ran %d execs, %v; want no install and no sign-in check", installs, len(e.rt.execRuns())-runs, startErr)
	}
}
