package gitengine

import (
	"cmp"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

// refusedSince sets a refused state's RefusedSince: last's while last was
// a refusal too, else now.
func refusedSince(state, last *events.DiffNotCurrent) {
	if !state.Refused {
		return
	}
	state.RefusedSince = time.Now().UTC()
	if last != nil && last.Refused {
		state.RefusedSince = cmp.Or(last.RefusedSince, last.Since)
	}
}

// noteRefused records state, the not-current state of checkout key's diff,
// while it marks a refusal (DiffNotCurrent.Refused), and forgets it
// otherwise. Callers note it before they publish the state, so a reader the
// event wakes finds it.
func (e *Engine) noteRefused(key domain.RunID, state *events.DiffNotCurrent) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if state == nil || !state.Refused {
		delete(e.objectsRefused, key)
		return
	}
	if e.objectsRefused == nil {
		e.objectsRefused = make(map[domain.RunID]events.DiffNotCurrent)
	}
	e.objectsRefused[key] = *state
}

// ObjectsRefused is the not-current state of a watched checkout of run
// whose diff a refusal stopped, and that checkout's repository, empty for
// the session's own; ok is false while none is. Of several, it is the one
// first in key order.
func (e *Engine) ObjectsRefused(run domain.RunID) (repo domain.WorkspaceID, state events.DiffNotCurrent, ok bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var first domain.RunID
	for key, st := range e.objectsRefused {
		owner, _, of := e.registry[key].events(key)
		if owner == run && (!ok || key < first) {
			first, repo, state, ok = key, of, st, true
		}
	}
	return repo, state, ok
}
