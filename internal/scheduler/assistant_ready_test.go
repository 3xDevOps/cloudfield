package scheduler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// newReadyEnv is a member whose assistant has a sign-in it can start with.
func newReadyEnv(t *testing.T) (*testEnv, func() runtime.ID) {
	t.Helper()
	assistantDir := filepath.Join(t.TempDir(), "assistant")
	e := newTestEnv(t, func(c *Config) {
		c.ServerBinary = fakeServerBinary(t, "current build")
		c.AssistantDir = assistantDir
		_, c.AssistantIssuer = newFakeIssuer(t)
	})
	withCoordination(t, e)
	writeHomeFile(t, AssistantHomeDir(assistantDir, e.member.ID), ".claude/.credentials.json", `{"claudeAiOauth":{"accessToken":"synthetic","refreshToken":"alice~0"}}`)
	if err := e.sched.markAssistantSignIn(e.member.ID, "claude"); err != nil {
		t.Fatal(err)
	}
	start := func() runtime.ID {
		t.Helper()
		cid, err := e.sched.freshAssistantContainer(t.Context(), e.member.ID, "claude", func() {}, "")
		if err != nil {
			t.Fatalf("start the assistant: %v", err)
		}
		return cid
	}
	return e, start
}

func (e *testEnv) prepareAssistant(t *testing.T) runtime.ID {
	t.Helper()
	if err := e.sched.PrepareAssistantContainer(t.Context(), e.member.ID); err != nil {
		t.Fatalf("PrepareAssistantContainer: %v", err)
	}
	r := e.sched.readyAssistant(e.member.ID)
	if r == nil {
		t.Fatal("no ready container after PrepareAssistantContainer")
	}
	return r.id
}

func (e *testEnv) gone(id runtime.ID) bool {
	_, err := e.rt.get(id)
	return err != nil
}

// TestAStartTakesTheReadyContainer starts the assistant in the ready
// container, which the two keys take turns with, and destroys the one it
// ran in before.
func TestAStartTakesTheReadyContainer(t *testing.T) {
	t.Parallel()
	e, start := newReadyEnv(t)
	record := assistantReadyRecord(e.sched.cfg.AssistantDir, e.member.ID)
	previous := start()
	for i := range 3 {
		ready := e.prepareAssistant(t)
		if got := e.prepareAssistant(t); got != ready {
			t.Fatalf("a second prepare made %s beside %s", got, ready)
		}
		if key, err := os.ReadFile(record); err != nil || string(key) != e.sched.readyAssistant(e.member.ID).key {
			t.Fatalf("record %q, %v", key, err)
		}
		cid := start()
		if cid != ready {
			t.Fatalf("start %d ran in %s, want the ready %s", i, cid, ready)
		}
		if !e.gone(previous) {
			t.Fatalf("start %d left the container before it", i)
		}
		if _, err := os.Stat(record); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the taken container is still recorded as ready: %v", err)
		}
		previous = cid
	}
}

// TestAStartWithoutAUsableReadyContainerCreatesOne starts in a new container
// when none is ready and when the ready one no longer matches the plan.
func TestAStartWithoutAUsableReadyContainerCreatesOne(t *testing.T) {
	t.Parallel()
	e, start := newReadyEnv(t)
	first := start()
	second := start()
	if second == first || !e.gone(first) {
		t.Fatalf("a start without a ready container ran in %s after %s", second, first)
	}
	ready := e.prepareAssistant(t)
	e.sched.cfg.RunPidsLimit++
	third := start()
	if third == ready || !e.gone(ready) || !e.gone(second) {
		t.Fatalf("a start ran in %s, the ready container from an older plan was %s", third, ready)
	}
	if e.sched.readyAssistant(e.member.ID) != nil {
		t.Fatal("the stale ready container is still kept")
	}
}

// TestAStartAfterTheImageMovedCreatesOne starts in a new container when the
// standard image's tag names another image than the ready container was
// made from.
func TestAStartAfterTheImageMovedCreatesOne(t *testing.T) {
	t.Parallel()
	e, start := newReadyEnv(t)
	running := start()
	ready := e.prepareAssistant(t)
	e.rt.mu.Lock()
	e.rt.imageIDs = map[string]string{e.sched.cfg.StandardImage: "id-of-a-later-build"}
	e.rt.mu.Unlock()
	cid := start()
	if cid == ready || !e.gone(ready) || !e.gone(running) {
		t.Fatalf("a start ran in %s; the ready container from the earlier image was %s", cid, ready)
	}
	info, err := e.rt.Inspect(t.Context(), cid)
	if err != nil || info.ImageID != "id-of-a-later-build" {
		t.Fatalf("the new container's image %q, %v; want id-of-a-later-build", info.ImageID, err)
	}
	if e.sched.readyAssistant(e.member.ID) != nil {
		t.Fatal("the ready container from the earlier image is still kept")
	}
}

// TestTheReadyContainerIsReleased destroys the ready container when its
// window ends, when the member's assistant is removed, and at a server start
// for one an earlier process recorded; the running container stays.
func TestTheReadyContainerIsReleased(t *testing.T) {
	t.Parallel()
	e, start := newReadyEnv(t)
	record := assistantReadyRecord(e.sched.cfg.AssistantDir, e.member.ID)
	running := start()

	ready := e.prepareAssistant(t)
	lock := e.sched.assistantLock(e.member.ID)
	r := e.sched.readyAssistant(e.member.ID)
	// A timer that fires before until, as after a later prepare, keeps it.
	r.timer.Reset(0)
	time.Sleep(200 * time.Millisecond)
	if e.gone(ready) {
		t.Fatal("the ready container was released inside its window")
	}
	lock.Lock()
	r.until = time.Now()
	r.timer.Reset(0)
	lock.Unlock()
	// The release runs under the lock, so a free lock means it finished.
	waitFor(t, "the window's end to release the ready container", func() bool {
		lock.Lock()
		defer lock.Unlock()
		return e.sched.readyAssistant(e.member.ID) == nil
	})
	if !e.gone(ready) {
		t.Fatal("the released container still exists")
	}
	if _, err := os.Stat(record); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the released container is still recorded: %v", err)
	}

	ready = e.prepareAssistant(t)
	e.sched.readyAssistant(e.member.ID).timer.Stop()
	e.sched.setReadyAssistant(e.member.ID, nil)
	if err := e.sched.ReleaseReadyAssistantContainers(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !e.gone(ready) || e.gone(running) {
		t.Fatalf("after a restart: ready gone %v, running gone %v; want only the ready one gone", e.gone(ready), e.gone(running))
	}

	ready = e.prepareAssistant(t)
	if err := e.sched.RemoveAssistant(t.Context(), e.member.ID); err != nil {
		t.Fatal(err)
	}
	if !e.gone(ready) || !e.gone(running) || e.sched.readyAssistant(e.member.ID) != nil {
		t.Fatal("RemoveAssistant left a container")
	}
}

// TestTurningTheAssistantOffRemovesItsContainers: the container the
// assistant ran in, the ready one and an install's are destroyed, the
// install's even while an install holds the lock, and its home stays.
func TestTurningTheAssistantOffRemovesItsContainers(t *testing.T) {
	t.Parallel()
	e, start := newReadyEnv(t)
	running := start()
	ready := e.prepareAssistant(t)
	install, err := e.rt.Create(t.Context(), runtime.Spec{Name: "install", Image: "busybox", Command: assistantIdle, CreationKey: assistantInstallCreationKey(e.member.ID)})
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(AssistantHomeDir(e.sched.cfg.AssistantDir, e.member.ID), ".claude/.credentials.json")
	lock := e.sched.assistantLock(e.member.ID)
	lock.Lock()
	unlock := sync.OnceFunc(lock.Unlock)
	defer unlock()
	done := make(chan error, 1)
	go func() { done <- e.sched.StopAssistantContainers(t.Context(), e.member.ID) }()
	waitFor(t, "the install's container to go while the lock is held", func() bool { return e.gone(install) })
	unlock()
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if !e.gone(running) || !e.gone(ready) || e.sched.readyAssistant(e.member.ID) != nil {
		t.Fatalf("turned off: running gone %v, ready gone %v; want both gone", e.gone(running), e.gone(ready))
	}
	if _, err := os.Stat(assistantReadyRecord(e.sched.cfg.AssistantDir, e.member.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the released container is still recorded: %v", err)
	}
	if _, err := os.Stat(home); err != nil {
		t.Fatalf("the home lost its files: %v", err)
	}
}

// TestTurningTheAssistantOffOutlastsAnInstall: a turn-off whose deadline
// ends while a cold start's install holds the lock still destroys the
// container the start creates once the install is done.
func TestTurningTheAssistantOffOutlastsAnInstall(t *testing.T) {
	t.Parallel()
	e, _ := newReadyEnv(t)
	lock := e.sched.assistantLock(e.member.ID)
	lock.Lock()
	unlock := sync.OnceFunc(lock.Unlock)
	defer unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- e.sched.StopAssistantContainers(ctx, e.member.ID) }()
	time.Sleep(50 * time.Millisecond)
	install, err := e.rt.Create(t.Context(), runtime.Spec{Name: "install", Image: "busybox", Command: assistantIdle, CreationKey: assistantInstallCreationKey(e.member.ID)})
	if err != nil {
		t.Fatal(err)
	}
	<-ctx.Done()
	if err = e.rt.Destroy(t.Context(), install); err != nil {
		t.Fatal(err)
	}
	signIn, err := e.rt.Create(t.Context(), runtime.Spec{Name: "sign-in", Image: "busybox", Command: assistantIdle, CreationKey: assistantCreationKey(e.member.ID)})
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if !e.gone(signIn) {
		t.Fatal("the container the start created after its install outlived turning the assistant off")
	}
}

// TestAnAssistantContainerIsRemovedOnlyWhenTheRuntimeHasNoRecord: only a
// container the runtime does not find counts as removed; one it cannot
// inspect does not.
func TestAnAssistantContainerIsRemovedOnlyWhenTheRuntimeHasNoRecord(t *testing.T) {
	t.Parallel()
	e, start := newReadyEnv(t)
	cid := start()
	if removed, err := e.sched.AssistantContainerRemoved(t.Context(), cid); removed || err != nil {
		t.Fatalf("a running container: removed %v, %v", removed, err)
	}
	daemon := errors.New("Cannot connect to the Docker daemon")
	e.rt.mu.Lock()
	e.rt.waitErr = daemon
	e.rt.mu.Unlock()
	if removed, err := e.sched.AssistantContainerRemoved(t.Context(), cid); removed || !errors.Is(err, daemon) {
		t.Fatalf("a container the runtime cannot inspect: removed %v, %v; want not removed and the error", removed, err)
	}
	e.rt.mu.Lock()
	e.rt.waitErr = nil
	e.rt.mu.Unlock()
	if err := e.rt.Destroy(t.Context(), cid); err != nil {
		t.Fatal(err)
	}
	if removed, err := e.sched.AssistantContainerRemoved(t.Context(), cid); !removed || err != nil {
		t.Fatalf("a destroyed container: removed %v, %v; want removed", removed, err)
	}
}
