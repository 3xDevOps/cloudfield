package contextlevel

import (
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Audience is who reads a free-text parameter's words.
type Audience int

const (
	// ToMember is text only the member and their Assistant read.
	ToMember Audience = iota + 1
	// ToOwnTree is one of the member's session trees, named by Tree.
	ToOwnTree
	// ToOwnAny is the member's sessions, no single tree.
	ToOwnAny
	// ToTeam is a teammate, another member's session or a shared timeline.
	ToTeam
	// Outward leaves Cloudfield.
	Outward
)

// AudienceOf is one non-empty free-text parameter of a call and who would
// read it.
type AudienceOf struct {
	Param    string
	Audience Audience
	Tree     domain.RunID
}

// Verdict is what the level makes of a call.
type Verdict int

const (
	// None: the level does not stop the call.
	None Verdict = iota
	// Card: a card in a conversation, a park in a wake.
	Card
)

func (v Verdict) String() string {
	if v == None {
		return "none"
	}
	return "card"
}

// ClassPlain is the call class a team or outside context may make on the
// member's own carried session without a card.
const ClassPlain = "plain"

const (
	noteOutside = "Asked because this conversation has read text from outside your team."
	noteFailed  = "Asked because an earlier action failed and its error message came from outside your team."
	noteTeam    = "Asked because this conversation has read a teammate's words."
	noteSeveral = "Asked because this conversation has read more than one of your sessions, and these words would go to another."
	noteOneTree = "Asked because this conversation would send words from one session to another."
)

// Decide applies the level matrix to a call made from a context in state
// s. texts are the call's non-empty free-text parameters; a call with none
// is typed. named reports whether an enforced rule names team words. The
// note says why a card asks.
func Decide(s State, class string, ownCarried bool, texts []AudienceOf, named func(AudienceOf) bool) (Verdict, string) {
	switch s.Level {
	case Person, Server:
		for _, t := range texts {
			if t.Audience < ToMember || t.Audience > Outward {
				return Card, noteOutside
			}
		}
		return None, ""
	case Own:
		note := noteOneTree
		tree, one := s.OneTree()
		if !one {
			note = noteSeveral
		}
		for _, t := range texts {
			switch {
			case t.Audience == ToMember:
			case t.Audience == ToOwnTree && one && t.Tree != "" && t.Tree == tree:
			case t.Audience == ToTeam && named != nil && named(t):
			default:
				return Card, note
			}
		}
		return None, ""
	case Team, Outside:
		note := noteTeam
		switch {
		case s.Level == Outside && s.Cause == CauseError:
			note = noteFailed
		case s.Level == Outside:
			note = noteOutside
		}
		if len(texts) == 0 && class == ClassPlain && ownCarried {
			return None, ""
		}
		return Card, note
	}
	return Card, noteOutside
}

// WakeNote is a card note as a wake's parked card says it.
func WakeNote(note string) string {
	return strings.Replace(note, "this conversation", "this turn your Assistant started on its own", 1)
}
