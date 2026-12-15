package gitengine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

// Refusals keeps the refusal of each checkout's objects that stops its
// diff, by checkout key, for the session it is of (store.DB).
type Refusals interface {
	SetCheckoutRefused(ctx context.Context, run, key domain.RunID, since time.Time, reason, reported string) error
	EndCheckoutRefusal(ctx context.Context, key domain.RunID) error
	DeleteCheckoutRefusal(ctx context.Context, key domain.RunID) error
}

// noteRefusal records state, checkout key's not-current state, if it is a
// refusal, which begins at since unless one already stands; nil is a
// current diff, which alone ends one: a check that runs or waits to run
// again does not. Callers note it before they publish the state, so a
// reader the event wakes finds it.
func (e *Engine) noteRefusal(key domain.RunID, state *events.DiffNotCurrent, since time.Time) error {
	if e.cfg.Refusals == nil || state != nil && !state.Refused {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), snapshotTimeout)
	defer cancel()
	if state == nil {
		return e.cfg.Refusals.EndCheckoutRefusal(ctx, key)
	}
	run := key
	if parent, extra := domain.ParentRun(key); extra {
		run = parent
	}
	return e.cfg.Refusals.SetCheckoutRefused(ctx, run, key, since, state.Error, state.Reported)
}

// ReasonText is err, a refusal or why a checkout is kept or could not be
// checked, as a person reads it: from the outermost error that begins with
// ErrObjectsRefused, without the server's steps before it, or err's whole
// text when none begins so; either without the package's prefix of each
// error in it.
func ReasonText(err error) string {
	for e := err; e != nil; {
		if strings.HasPrefix(strings.TrimPrefix(e.Error(), "gitengine: "), ErrObjectsRefused.Error()) {
			return unprefixed(e)
		}
		var next error
		for _, inner := range wrapped(e) {
			if errors.Is(inner, ErrObjectsRefused) {
				next = inner
				break
			}
		}
		e = next
	}
	return unprefixed(err)
}

// reportedText is err, a failed snapshot, as a session VM's guest reports
// it: ReasonText without ErrObjectsRefused's words, which the refusal's
// mark carries, so the server's sentence and the guest's fit a push.
func reportedText(err error) string {
	return strings.TrimPrefix(ReasonText(err), ErrObjectsRefused.Error()+": ")
}

// unprefixed is err's text without the package's prefix where its own text
// and that of each error it wraps begin; text quoted in them stays whole.
func unprefixed(err error) string {
	text, done := err.Error(), ""
	for _, inner := range wrapped(err) {
		if inner == nil {
			continue
		}
		if at := strings.Index(text, inner.Error()); at >= 0 {
			done += text[:at] + unprefixed(inner)
			text = text[at+len(inner.Error()):]
		}
	}
	return strings.TrimPrefix(done+text, "gitengine: ")
}

// wrapped are the errors err wraps.
func wrapped(err error) []error {
	switch u := err.(type) {
	case interface{ Unwrap() error }:
		return []error{u.Unwrap()}
	case interface{ Unwrap() []error }:
		return u.Unwrap()
	}
	return nil
}

// forgetNotCurrent removes checkout key's not-current state file and its
// refusal kept with the session, so a checkout made again at key starts
// without them.
func (e *Engine) forgetNotCurrent(ctx context.Context, key domain.RunID) error {
	store, err := e.snapshotStorePath(key)
	if err == nil {
		err = os.Remove(filepath.Join(store, notCurrentFile))
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("gitengine: remove the not-current state of session %s: %w", key, err)
	}
	if e.cfg.Refusals != nil {
		return e.cfg.Refusals.DeleteCheckoutRefusal(ctx, key)
	}
	return nil
}
