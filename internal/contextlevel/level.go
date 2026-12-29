// Package contextlevel keeps where the text an Assistant context holds came
// from, and decides which words that context may send without a card.
package contextlevel

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Level is how far the text a context holds can be trusted, lowest first.
type Level int

const (
	Outside Level = iota + 1
	Team
	Own
	Server
	Person
)

var levelNames = [...]string{Outside: "outside", Team: "team", Own: "own", Server: "server", Person: "person"}

func (l Level) Valid() bool { return l >= Outside && l <= Person }

func (l Level) String() string {
	if !l.Valid() {
		return fmt.Sprintf("level(%d)", int(l))
	}
	return levelNames[l]
}

// ParseLevel reads a level's text form.
func ParseLevel(s string) (Level, error) {
	for l := Outside; l <= Person; l++ {
		if levelNames[l] == s {
			return l, nil
		}
	}
	return 0, fmt.Errorf("contextlevel: unknown level %q", s)
}

// Context kinds.
const (
	KindConversation = "conversation"
	KindWake         = "wake"
)

// Ref names a context: a member's conversation at a generation, or one
// wake turn.
type Ref struct {
	Member     domain.MemberID
	Kind       string
	Generation int64
	Wake       string
}

// Validate refuses a ref that names no single context.
func (r Ref) Validate() error {
	switch {
	case r.Member == "":
		return fmt.Errorf("contextlevel: a context needs a member")
	case r.Kind == KindConversation && r.Wake == "":
		return nil
	case r.Kind == KindWake && r.Wake != "" && r.Generation == 0:
		return nil
	}
	return fmt.Errorf("contextlevel: context ref %+v names no conversation or wake", r)
}

// MaxTrees is how many own trees a context keeps by id; past it the
// context counts as having read several.
const MaxTrees = 32

// Seen is what one input brought into a context.
type Seen struct {
	Level Level
	// Trees are the session trees whose own text the input holds. Own text
	// with no tree counts as several.
	Trees   []domain.RunID
	Several bool
	// Method and Ref name the input for the record of drops: a method, a
	// prompt such as "prompt:connector", "tool:<agent tool>" or "start".
	Method, Ref string
	// Prompt marks an input that is not a tool result or an agent tool
	// call; it lowers Level but never ReadLevel.
	Prompt bool
	Cause  Cause
}

// Cause is what kind of input brought a context to its Level, when a card
// says it: "" for a read, CauseError for a call's error reply.
type Cause string

const CauseError Cause = "error"

// State is a context's stored levels.
type State struct {
	Level Level
	// ReadLevel is lowered only by tool results and agent tool calls.
	ReadLevel Level
	// Trees are kept only while Level is Own.
	Trees   []domain.RunID
	Several bool
	// Cause is the Cause of the input that first brought Level to its
	// value.
	Cause Cause
}

// Unknown is the state of a context with no stored row.
var Unknown = State{Level: Outside, ReadLevel: Outside}

// OneTree returns the one tree an own context has read, if it read exactly
// one.
func (s State) OneTree() (domain.RunID, bool) {
	if s.Level != Own || s.Several || len(s.Trees) != 1 {
		return "", false
	}
	return s.Trees[0], true
}

// Start is the state a new context opens at.
func Start(s Seen) State {
	return Combine(State{Level: Person, ReadLevel: Person}, s)
}

// Combine lowers cur by what s brought. Levels only drop.
func Combine(cur State, s Seen) State {
	if !s.Level.Valid() {
		s.Level = Outside
	}
	next := cur
	next.Level = min(cur.Level, s.Level)
	if next.Level < cur.Level {
		next.Cause = s.Cause
	}
	if !s.Prompt {
		next.ReadLevel = min(cur.ReadLevel, s.Level)
	}
	if next.Level != Own {
		next.Trees, next.Several = nil, false
		return next
	}
	if cur.Level != Own {
		next.Trees, next.Several = nil, false
	} else {
		next.Trees = slices.Clone(cur.Trees)
	}
	if s.Level == Own {
		next.Trees = append(next.Trees, s.Trees...)
		next.Several = next.Several || s.Several || len(s.Trees) == 0
	}
	slices.Sort(next.Trees)
	next.Trees = slices.Compact(next.Trees)
	if len(next.Trees) > 1 {
		next.Several = true
	}
	if len(next.Trees) > MaxTrees {
		next.Trees = next.Trees[:MaxTrees]
	}
	return next
}

// Drop kinds: which of a context's two levels dropped.
const (
	DropLevel = "level"
	DropRead  = "read"
)

// Drop is the first input that brought a context to a level.
type Drop struct {
	Kind   string
	Level  Level
	Method string
	Ref    string
	At     time.Time
}

// ErrStale refuses to open a conversation at a generation earlier than
// the member's latest, opened or reset to.
var ErrStale = errors.New("contextlevel: a later conversation was opened")

// Store keeps contexts. A context with no row counts as Unknown.
type Store interface {
	// Open starts a context at start. For a conversation it ends the
	// member's open conversation contexts of earlier generations, and
	// fails ErrStale for a generation earlier than the latest; a ref that
	// exists keeps its stored state and returns nil.
	Open(ctx context.Context, r Ref, start Seen) error
	// Lower lowers the context by s and returns its state after.
	Lower(ctx context.Context, r Ref, s Seen) (State, error)
	Current(ctx context.Context, r Ref) (State, error)
	// Drops lists what brought the context down, oldest first.
	Drops(ctx context.Context, r Ref) ([]Drop, error)
}
