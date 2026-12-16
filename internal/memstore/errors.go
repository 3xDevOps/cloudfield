package memstore

import (
	"errors"
	"fmt"
	"time"
)

// StaleError refuses a change sent with a version that is no longer the
// entry's.
type StaleError struct{ ID string }

func (e *StaleError) Error() string {
	return fmt.Sprintf("entry %s changed since you saw it, so nothing was changed; reload it", e.ID)
}

// UndoWindow is how long after a change Undo can take it back.
const UndoWindow = 24 * time.Hour

// UndoError refuses an Undo of a change that is no longer the entry's
// latest, or is older than UndoWindow.
type UndoError struct{ Path string }

func (e *UndoError) Error() string {
	return fmt.Sprintf("`%s` changed after this, or the change is more than 24 hours old; open it in Settings → Memory to change it", e.Path)
}

// NotFoundError is the one answer for a missing entry and another
// member's entry.
type NotFoundError struct{ ID string }

func (e *NotFoundError) Error() string { return fmt.Sprintf("entry %s not found", e.ID) }

var (
	ErrEditRule        = errors.New("a rule is changed on the Rules page")
	ErrEditDecision    = errors.New("decisions are written by the server from records; nothing to edit")
	ErrPageAddFolder   = errors.New("entries are added in lessons/, procedures/, context/, promises/ or private/; add a rule on the Rules page")
	ErrReviewAction    = errors.New("action must be keep or retire")
	ErrWakePrivate     = errors.New("private notes are never read or written in a wake turn")
	ErrSwitchOff       = errors.New("the Assistant's memory is not switched on on this server")
	ErrNoDevice        = errors.New("memory is changed only by you in the Cloudfield app or CLI on a signed-in device")
	ErrConnector       = errors.New("memory is private: only you can read or change it, in the Cloudfield app")
	ErrNotQuarantined  = errors.New("memstore: the entry is not quarantined")
	ErrEditQuarantined = errors.New("a quarantined entry is kept or dropped, not edited")
)

// CheckWrite checks a write's path, body and author against the folder
// rules: decisions are the server's, rules come from the person.
func CheckWrite(w Write) error {
	if w.Kind.Folder() == "" || w.Slug == "" || len(w.Slug) > MaxSlug {
		return &PathError{Path: Path(w.Kind, w.Slug)}
	}
	if n := len(w.Body); n == 0 || n > MaxBody {
		return &LimitError{Limit: LimitBody, Count: n}
	}
	if len(w.Reason) > MaxReason {
		return fmt.Errorf("memstore: the reason is %d bytes; the limit is %d", len(w.Reason), MaxReason)
	}
	switch w.Kind {
	case KindPrivate:
		if w.SourceKind == SourceWake {
			return ErrWakePrivate
		}
	case KindDecision:
		if w.WrittenBy != ByServer {
			return ErrEditDecision
		}
	case KindRule:
		if w.Trust != LevelPerson {
			return ErrEditRule
		}
	}
	return nil
}
