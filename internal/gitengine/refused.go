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

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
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
// ErrObjectsRefused, or from a check that runs again, which says when,
// without the server's steps before it, or err's whole text when none
// begins so; either without the package's prefix of each error in it. A
// failure the VM's git service answered with is that service's own words.
func ReasonText(err error) string {
	for e := err; e != nil; {
		if _, again := e.(checkAgain); again || strings.HasPrefix(strings.TrimPrefix(e.Error(), "gitengine: "), ErrObjectsRefused.Error()) {
			return unprefixed(e.Error())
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
	var failure *guest.GitError
	if errors.As(err, &failure) {
		return failure.Message
	}
	var answer interface{ GRPCStatus() *status.Status }
	if errors.As(err, &answer) && answer.GRPCStatus().Code() == codes.Internal {
		return answer.GRPCStatus().Message()
	}
	return unprefixed(err.Error())
}

// reportedText is err, a failed snapshot, as a session VM's guest reports
// it: ReasonText without ErrObjectsRefused's words, which the refusal's
// mark carries, so the server's sentence and the guest's fit a push.
func reportedText(err error) string {
	return strings.TrimPrefix(ReasonText(err), ErrObjectsRefused.Error()+": ")
}

// unprefixed is text, an error's, also one read back flat, without the
// package's prefix at its start and after each ": " outside double
// quotes, where each error in it begins; a quoted name stays whole.
func unprefixed(text string) string {
	const prefix = "gitengine: "
	var b strings.Builder
	quoted := false
	for i := 0; i < len(text); i++ {
		if !quoted && (i == 0 || strings.HasSuffix(text[:i], ": ")) && strings.HasPrefix(text[i:], prefix) {
			i += len(prefix) - 1
			continue
		}
		switch {
		case quoted && text[i] == '\\' && i+1 < len(text):
			b.WriteByte(text[i])
			i++
		case text[i] == '"':
			quoted = !quoted
		}
		b.WriteByte(text[i])
	}
	return b.String()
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
