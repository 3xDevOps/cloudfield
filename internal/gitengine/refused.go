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

// refusalText is err, a refusal or why a checkout is kept, as a person
// reads it: from the outermost error that begins with ErrObjectsRefused,
// without the server's steps before it, or err's whole text when none
// begins so; either without the package's prefixes.
func refusalText(err error) string {
	for e := err; e != nil; {
		if text := strings.TrimPrefix(e.Error(), "gitengine: "); strings.HasPrefix(text, ErrObjectsRefused.Error()) {
			return strings.ReplaceAll(text, "gitengine: ", "")
		}
		switch u := e.(type) {
		case interface{ Unwrap() error }:
			e = u.Unwrap()
		case interface{ Unwrap() []error }:
			e = nil
			for _, inner := range u.Unwrap() {
				if errors.Is(inner, ErrObjectsRefused) {
					e = inner
					break
				}
			}
		default:
			e = nil
		}
	}
	return strings.ReplaceAll(err.Error(), "gitengine: ", "")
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
