package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/browser"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type observingGit struct {
	*fakeGit
	mu    sync.Mutex
	reads []gitengine.CheckoutObservation
	errs  []error
}

func (g *observingGit) ObserveRun(context.Context, domain.RunID) (gitengine.CheckoutObservation, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	seen, err := g.reads[0], g.errs[0]
	g.reads, g.errs = g.reads[1:], g.errs[1:]
	return seen, err
}

// A screenshot records the checkout only when both reads around it
// succeeded at the same HEAD; it is dirty unless both found it clean.
func TestScreenshotRecordsTheCheckoutOnlyFromBothReads(t *testing.T) {
	clean := gitengine.CheckoutObservation{Head: "c1", Clean: true}
	dirty := gitengine.CheckoutObservation{Head: "c1"}
	moved := gitengine.CheckoutObservation{Head: "c2", Clean: true}
	failed := errors.New("read failed")
	for name, tc := range map[string]struct {
		reads     []gitengine.CheckoutObservation
		errs      []error
		head      string
		wantDirty *bool
	}{
		"clean both times":   {reads: []gitengine.CheckoutObservation{clean, clean}, errs: []error{nil, nil}, head: "c1", wantDirty: new(false)},
		"dirty once":         {reads: []gitengine.CheckoutObservation{clean, dirty}, errs: []error{nil, nil}, head: "c1", wantDirty: new(true)},
		"HEAD moved":         {reads: []gitengine.CheckoutObservation{clean, moved}, errs: []error{nil, nil}},
		"a read failed":      {reads: []gitengine.CheckoutObservation{clean, {}}, errs: []error{nil, failed}},
		"the first one fail": {reads: []gitengine.CheckoutObservation{{}, clean}, errs: []error{failed, nil}},
	} {
		t.Run(name, func(t *testing.T) {
			s := &Scheduler{cfg: Config{Git: &observingGit{fakeGit: &fakeGit{}, reads: tc.reads, errs: tc.errs}}}
			seen := s.observeAround(t.Context(), "run1")()
			if seen.head != tc.head || (seen.dirty == nil) != (tc.wantDirty == nil) || seen.dirty != nil && *seen.dirty != *tc.wantDirty {
				t.Fatalf("seen %q, %v; want %q, %v", seen.head, seen.dirty, tc.head, tc.wantDirty)
			}
		})
	}
	s := &Scheduler{cfg: Config{Git: &fakeGit{}}}
	if seen := s.observeAround(t.Context(), "run1")(); seen.head != "" || seen.dirty != nil {
		t.Fatalf("an engine that cannot observe = %+v, want unknown", seen)
	}
}

// loggingObserver logs each read of a checkout as it ends, the first one
// slow.
type loggingObserver struct {
	*fakeGit
	mu  sync.Mutex
	log []string
}

func (g *loggingObserver) ObserveRun(context.Context, domain.RunID) (gitengine.CheckoutObservation, error) {
	g.mu.Lock()
	first := len(g.log) == 0
	g.mu.Unlock()
	if first {
		time.Sleep(100 * time.Millisecond)
	}
	g.note("read")
	return gitengine.CheckoutObservation{Head: "c1", Clean: true}, nil
}

func (g *loggingObserver) note(event string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.log = append(g.log, event)
}

// The first read ends before the screenshot's pixels are taken, however
// slow it is, and the second follows them.
func TestScreenshotPixelsComeBetweenTheReads(t *testing.T) {
	git := &loggingObserver{fakeGit: &fakeGit{}}
	s := &Scheduler{cfg: Config{Git: git}}
	observed := s.observeAround(t.Context(), "run1")
	git.note("pixels")
	if seen := observed(); seen.head != "c1" || seen.dirty == nil || *seen.dirty {
		t.Fatalf("seen %+v, want clean at c1", seen)
	}
	if got := strings.Join(git.log, ","); got != "read,pixels,read" {
		t.Fatalf("order %s, want read,pixels,read", got)
	}
}

// A browser screenshot reads the checkout again as soon as its pixels are
// taken, before the call's authority is checked again.
func TestBrowserScreenshotReadsBeforeTheAuthorityCheck(t *testing.T) {
	git := &loggingObserver{fakeGit: &fakeGit{}}
	s := &Scheduler{cfg: Config{Git: git}}
	_, seen, err := s.shotBetweenReads(t.Context(), "run1",
		func() (browser.Capture, error) { git.note("pixels"); return browser.Capture{}, nil },
		func() error { git.note("auth"); return nil })
	if err != nil || seen.head != "c1" {
		t.Fatalf("shot = %+v, %v; want clean at c1", seen, err)
	}
	if got := strings.Join(git.log, ","); got != "read,pixels,read,auth" {
		t.Fatalf("order %s, want read,pixels,read,auth", got)
	}
}

// A terminal screenshot through a scheduler New built reads the checkout
// around the frozen screen, before the browser that renders it starts: a
// browser that cannot start still finds both reads done.
func TestTerminalScreenshotReadsAroundTheScreenNotTheRendering(t *testing.T) {
	git := &loggingObserver{}
	e := newTerminalTestEnv(t, func(c *Config) {
		git.fakeGit = c.Git.(*fakeGit)
		c.Git = git
	})
	run, _ := e.launchFake(t, "terminal screenshot")
	terminal := startTestTerminal(t, e, run.ID, "agent")
	raw, err := json.Marshal(protocol.DevTerminalScreenshotParams{DevTerminalTarget: terminalTestTarget(terminal)})
	if err != nil {
		t.Fatal(err)
	}
	git.mu.Lock()
	git.log = []string{"start"}
	git.mu.Unlock()
	_, captureErr := e.sched.captureTerminal(t.Context(), run.ID, raw, func() error { return nil })
	git.mu.Lock()
	defer git.mu.Unlock()
	if got := strings.Join(git.log, ","); got != "start,read,read" {
		t.Fatalf("reads %s (screenshot: %v), want two reads before the browser", got, captureErr)
	}
}
