package class

import (
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
)

// Actor is the client that answers for a person.
type Actor string

const (
	ActorPerson         Actor = "person"
	ActorAssistantCard  Actor = "assistant_card"
	ActorAssistantRule  Actor = "assistant_rule"
	ActorAssistantLevel Actor = "assistant_level"
	ActorDefault        Actor = "default"
	ActorConnector      Actor = "connector"
)

// VoucherAlways starts the voucher of a person's Always allow reply.
const VoucherAlways = "always:"

// Item kinds the floor is asked about.
const (
	ItemQuestion         = "question"
	ItemPermission       = "permission"
	ItemRoomQuestion     = "room_question"
	ItemNeedsInputPrompt = "needs_input_prompt"
)

// Item is what an answer would close.
type Item struct {
	Kind    string
	Verdict Verdict
	Option  string
}

// Refusal is why the floor refused an answer. PersonOnly: only a person
// answers the item; otherwise it is only never answered alone.
type Refusal struct {
	Reason     Reason
	PersonOnly bool
}

// always are the reasons that hold whether or not step 1 is on: those of
// the person-only questions that came before carrying, requests a carried
// session raises to its person, and a lasting permission policy, which only
// a person sets.
var always = map[reason.Reason]bool{
	reason.InPerson:          true,
	reason.Pictures:          true,
	reason.Group:             true,
	reason.LaterVersion:      true,
	reason.Backfill:          true,
	reason.CarryRequest:      true,
	reason.LastingPermission: true,
}

var personOnly = map[reason.Reason]bool{
	reason.InPerson:           true,
	reason.Pictures:           true,
	reason.Group:              true,
	reason.LaterVersion:       true,
	reason.Backfill:           true,
	reason.CarryRequest:       true,
	reason.LastingPermission:  true,
	reason.ElevatedPermission: true,
	reason.LinkRequest:        true,
	reason.FormRequest:        true,
}

// Floor is the check the carry judge calls before the Assistant answers for
// a person at its level. step1 is the assistant-carry-answers option; without it
// only the reasons in always hold.
//
// A person passes, an Always allow reply passes all but a person-only item,
// and the deadline default passes: it is the asking session's own choice. A
// person-only item is refused to every other actor. A floor item is refused
// to every actor that acts alone; an Assistant card passes it, as the
// person approved the card. An unknown actor is refused.
func Floor(actor Actor, voucher string, it Item, step1 bool) *Refusal {
	v := it.Verdict
	var po *Reason
	for i, r := range v.Reasons {
		if personOnly[r.Code] && (step1 || always[r.Code]) {
			po = &v.Reasons[i]
			break
		}
	}
	if v.PersonOnly && po == nil && step1 {
		first := v.First()
		po = &first
	}
	switch actor {
	case ActorPerson:
		if po != nil && strings.HasPrefix(voucher, VoucherAlways) {
			return &Refusal{Reason: *po, PersonOnly: true}
		}
		return nil
	case ActorDefault:
		return nil
	case ActorAssistantCard, ActorAssistantRule, ActorAssistantLevel, ActorConnector:
	default:
		return &Refusal{Reason: Reason{Code: reason.UnknownActor, Detail: string(actor)}}
	}
	if po != nil {
		return &Refusal{Reason: *po, PersonOnly: true}
	}
	if actor == ActorAssistantCard || !step1 || v.Kind() != KindFloor {
		return nil
	}
	return &Refusal{Reason: v.First()}
}
