package scheduler

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// TestTerminalOfActsOnlyOnItsContainer: a stop or reset for one container
// refuses, under the terminal's lock, once another has replaced it, and
// leaves the replacement running.
func TestTerminalOfActsOnlyOnItsContainer(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	first, err := e.sched.EnsureTerminal(t.Context(), e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	card, err := e.sched.TerminalStatus(t.Context(), e.member.ID)
	if err != nil || card.Container != first.ContainerID || card.Generation == "" {
		t.Fatalf("status = %+v, %v; want container %s and a generation", card, err, first.ContainerID)
	}
	if err = e.sched.ResetEnvironment(t.Context(), e.member.ID); err != nil {
		t.Fatal(err)
	}
	second, err := e.sched.EnsureTerminal(t.Context(), e.member.ID)
	if err != nil || second.ContainerID == first.ContainerID {
		t.Fatalf("restart = %+v, %v; want a new container", second, err)
	}
	if err = e.sched.StopTerminalOf(t.Context(), e.member.ID, card.Generation); !errors.Is(err, ErrEnvironmentChanged) {
		t.Errorf("stop of the old container = %v, want ErrEnvironmentChanged", err)
	}
	if err = e.sched.ResetEnvironmentOf(t.Context(), e.member.ID, card.Generation); !errors.Is(err, ErrEnvironmentChanged) {
		t.Errorf("reset of the old container = %v, want ErrEnvironmentChanged", err)
	}
	if _, getErr := e.rt.get(runtime.ID(second.ContainerID)); getErr != nil {
		t.Fatalf("replacement after refused calls = %v, want it kept", getErr)
	}
	now, err := e.sched.TerminalStatus(t.Context(), e.member.ID)
	if err != nil || !now.Running || now.Container != second.ContainerID {
		t.Fatalf("status after refused calls = %+v, %v; want %s still running", now, err, second.ContainerID)
	}
	if err = e.sched.StopTerminalOf(t.Context(), e.member.ID, now.Generation); err != nil {
		t.Fatalf("stop of the current container = %v", err)
	}
}

// TestDailyStopRejectsANewTerminalTab: a stop for the environment as it
// was before a tab was opened, or reopened under the same name, refuses
// and leaves the tab open.
func TestDailyStopRejectsANewTerminalTab(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	if _, err := e.sched.EnsureTerminal(t.Context(), e.member.ID); err != nil {
		t.Fatal(err)
	}
	tab := ptyhost.TerminalSession(e.member.ID, "logs")
	for _, reopen := range []bool{false, true} {
		if reopen {
			if err := e.pty.StopSession(t.Context(), tab); err != nil {
				t.Fatal(err)
			}
			// The fake PTY marks the tab ended when its reader sees EOF.
			waitFor(t, "the old logs tab to close", func() bool {
				return !slices.Contains(e.pty.ActiveSessions(terminalPrefix(e.member.ID)), tab)
			})
		}
		card, err := e.sched.TerminalStatus(t.Context(), e.member.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err = e.sched.EnsureTerminalTab(t.Context(), e.member.ID, "logs", 80, 24); err != nil {
			t.Fatal(err)
		}
		if err = e.sched.StopTerminalOf(t.Context(), e.member.ID, card.Generation); !errors.Is(err, ErrEnvironmentChanged) {
			t.Errorf("stop for the tabs before the tab opened (reopened %v) = %v, want ErrEnvironmentChanged", reopen, err)
		}
		if !slices.Contains(e.pty.ActiveSessions(terminalPrefix(e.member.ID)), tab) {
			t.Fatalf("tab after the refused stop (reopened %v) is closed, want it open", reopen)
		}
	}
}

// TestDraftRunningEnvironmentNeverStarts: a draft of a stopped environment
// refuses and starts nothing.
func TestDraftRunningEnvironmentNeverStarts(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	if _, err := e.sched.DraftRunningEnvironment(t.Context(), e.member.ID, time.Now()); !errors.Is(err, ErrTerminalNotRunning) {
		t.Fatalf("draft of a stopped environment = %v, want ErrTerminalNotRunning", err)
	}
	if status, err := e.sched.TerminalStatus(t.Context(), e.member.ID); err != nil || status.Running || status.Container != "" {
		t.Fatalf("status after the draft = %+v, %v; want nothing started", status, err)
	}
}

// TestResetCardMadeBeforeAnOpenNeverDestroysTheNewContainer: a stop or
// reset for the environment as it was before an open acts on nothing the
// open made, running or stopped since.
func TestResetCardMadeBeforeAnOpenNeverDestroysTheNewContainer(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	card, err := e.sched.TerminalStatus(t.Context(), e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := e.sched.EnsureTerminal(t.Context(), e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.sched.StopTerminalOf(t.Context(), e.member.ID, card.Generation); !errors.Is(err, ErrEnvironmentChanged) {
		t.Errorf("stop for the environment before the open = %v, want ErrEnvironmentChanged", err)
	}
	if err = e.sched.StopTerminal(t.Context(), e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.ResetEnvironmentOf(t.Context(), e.member.ID, card.Generation); !errors.Is(err, ErrEnvironmentChanged) {
		t.Errorf("reset for the environment before the open = %v, want ErrEnvironmentChanged", err)
	}
	if _, err = e.rt.get(runtime.ID(opened.ContainerID)); err != nil {
		t.Fatalf("container the open made = %v, want it kept", err)
	}
}

// TestResetDuringASaveKeepsTheNewImage: a reset for the environment as it
// was before a save waits for the save to finish, then refuses, and the
// saved image stays.
func TestResetDuringASaveKeepsTheNewImage(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	if _, err := e.sched.EnsureTerminal(t.Context(), e.member.ID); err != nil {
		t.Fatal(err)
	}
	inCheck, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.rt.exportHook = func() {
		once.Do(func() { close(inCheck) })
		<-release
	}
	type result struct {
		tag string
		err error
	}
	saved := make(chan result, 1)
	go func() {
		tag, err := e.sched.SaveEnvironment(context.WithoutCancel(t.Context()), e.member.ID)
		saved <- result{tag, err}
	}()
	<-inCheck
	card, err := e.sched.TerminalStatus(t.Context(), e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	reset := make(chan error, 1)
	go func() {
		reset <- e.sched.ResetEnvironmentOf(context.WithoutCancel(t.Context()), e.member.ID, card.Generation)
	}()
	close(release)
	save := <-saved
	if save.err != nil {
		t.Fatal(save.err)
	}
	if err = <-reset; !errors.Is(err, ErrEnvironmentChanged) {
		t.Errorf("reset for the environment before the save = %v, want ErrEnvironmentChanged", err)
	}
	member, err := e.db.GetMember(t.Context(), e.member.ID)
	if err != nil || member.Image != save.tag || !e.rt.hasImage(save.tag) {
		t.Fatalf("saved image after the refused reset = %q (exists %v), %v; want %q kept", member.Image, e.rt.hasImage(save.tag), err, save.tag)
	}
}
