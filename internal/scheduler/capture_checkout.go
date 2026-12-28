package scheduler

import (
	"context"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/browser"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
)

type checkoutObserver interface {
	ObserveRun(ctx context.Context, run domain.RunID) (gitengine.CheckoutObservation, error)
}

// observeTimeout bounds one read of a checkout around a screenshot.
const observeTimeout = 2 * time.Second

// checkoutSeen is the checkout a screenshot was taken at: Head with Dirty
// set when both reads around it succeeded at the same HEAD, else unknown.
type checkoutSeen struct {
	head  string
	dirty *bool
}

// observeAround reads id's checkout and returns once the read is done; the
// function it returns reads it again, to be called as soon as the
// screenshot's pixels are fixed, and returns what both reads saw. Neither
// read runs under a shared lock.
func (s *Scheduler) observeAround(ctx context.Context, id domain.RunID) func() checkoutSeen {
	observer, ok := s.cfg.Git.(checkoutObserver)
	if !ok {
		return func() checkoutSeen { return checkoutSeen{} }
	}
	read := func() (gitengine.CheckoutObservation, error) {
		bounded, cancel := context.WithTimeout(ctx, observeTimeout)
		defer cancel()
		return observer.ObserveRun(bounded, id)
	}
	first, firstErr := read()
	return func() checkoutSeen {
		after, err := read()
		if err != nil || firstErr != nil || first.Head != after.Head {
			return checkoutSeen{}
		}
		dirty := !first.Clean || !after.Clean
		return checkoutSeen{head: after.Head, dirty: &dirty}
	}
}

// shotBetweenReads takes a browser screenshot with shoot between two reads
// of id's checkout: the second read starts as soon as shoot returns, before
// auth checks the call's authority again.
func (s *Scheduler) shotBetweenReads(ctx context.Context, id domain.RunID, shoot func() (browser.Capture, error), auth func() error) (browser.Capture, checkoutSeen, error) {
	observed := s.observeAround(ctx, id)
	capture, err := shoot()
	if err != nil {
		return browser.Capture{}, checkoutSeen{}, err
	}
	seen := observed()
	if err = auth(); err != nil {
		return browser.Capture{}, checkoutSeen{}, err
	}
	return capture, seen, nil
}
