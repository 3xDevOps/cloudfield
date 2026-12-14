package scheduler

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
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
