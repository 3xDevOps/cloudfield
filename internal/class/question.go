package class

import (
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// QuestionFacts are what a question itself says, as stored.
type QuestionFacts struct {
	// Run is the asking session.
	Run         domain.RunID
	Source      string // ask | report | needs-input
	InPerson    bool
	HasPictures bool
	Grouped     bool
	Version     int
	HasOptions  bool
	// Default is the asking session's default option, "" for none.
	Default string
	Touches []Touch
}

var touchClass = map[Touch]struct {
	class Class
	code  reason.Reason
}{
	TouchUsers:        {Outward, reason.TouchesUsers},
	TouchIrreversible: {Irreversible, reason.TouchesIrreversible},
	TouchSpend:        {Spend, reason.TouchesSpend},
	TouchTeammate:     {Teammate, reason.TouchesTeammate},
}

// OfQuestion is the verdict stored for a question, written when it is asked
// and again for every new version.
func OfQuestion(q QuestionFacts) Verdict {
	var v Verdict
	if q.InPerson {
		v = v.Raise(only(Authority, Reason{Code: reason.InPerson}))
	}
	if q.HasPictures {
		v = v.Raise(only(Plain, Reason{Code: reason.Pictures}))
	}
	if q.Grouped {
		v = v.Raise(only(Plain, Reason{Code: reason.Group}))
	}
	if q.Version > 1 {
		v = v.Raise(only(Plain, Reason{Code: reason.LaterVersion}))
	}
	for _, t := range q.Touches {
		tc, ok := touchClass[t]
		if !ok {
			tc.class, tc.code = Authority, reason.FactsUnreadable
		}
		v = v.Raise(Of(tc.class, Reason{Code: tc.code, Detail: string(t)}))
	}
	if !q.HasOptions {
		v = v.Raise(Of(Irreversible, Reason{Code: reason.NoOptions}))
	}
	return v
}

// Reading is the Assistant's own reading of an item: Bring asks the person
// whatever the class.
type Reading struct {
	Bring bool
	Why   string
}

// QuestionClass is the verdict when a question is decided: the stored
// verdict raised by facts about its session read now and by the reading.
func QuestionClass(stored Verdict, t RunFacts, member domain.MemberID, r Reading) Verdict {
	return stored.Raise(targetNow(t, member, r))
}

func targetNow(t RunFacts, member domain.MemberID, r Reading) Verdict {
	v := target(t, member)
	if t.AdoptionNeeded {
		v = v.Raise(Of(Teammate, Reason{Code: reason.NotAdopted}))
	}
	return v.Raise(bring(r))
}

func bring(r Reading) Verdict {
	if !r.Bring {
		return Verdict{}
	}
	return Of(Irreversible, Reason{Code: reason.AssistantBring, Detail: r.Why})
}
