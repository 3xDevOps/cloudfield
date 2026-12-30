package domain

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// RunInputRequest identifies a pending native interaction without exposing its
// prompt, answers, paths, or transcript. Identity includes session and kind.
// Title is set only on a sudo request, which Cloudfield holds itself.
type RunInputRequest struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	Kind      string `json:"kind"`
	Title     string `json:"title,omitempty"`
	// For is the member a carried session's request or a size request
	// waits on.
	For MemberID `json:"for,omitempty"`
	// Only the addressed member's attention response includes the impact.
	Body string `json:"-"`
}

// A Default run's sudo command waiting for a person is a "permission"
// request with SudoSessionID, an ID starting with SudoRequestPrefix, and
// the options SudoAllow and SudoDeny.
const (
	SudoSessionID     = "cloudfield-sudo"
	SudoRequestPrefix = "sudo-"
	SudoAllow         = "allow-once"
	SudoDeny          = "deny-once"
)

// A carried session's request to its person is a "permission" request with
// CarrySessionID, an ID starting with CarryRequestPrefix, the options
// SudoAllow and SudoDeny, and For naming who may allow it.
const (
	CarrySessionID     = "cloudfield-carry"
	CarryRequestPrefix = "carry-"
)

// A request to allow a session's size change is a "permission" request with
// SizeSessionID, an ID starting with SizeRequestPrefix, the options
// SudoAllow and SudoDeny, a Body, and For naming the one member who answers.
const (
	SizeSessionID     = "cloudfield-size"
	SizeRequestPrefix = "size-"
)

// RunInputUpdate changes only input state, never execution state. Clear closes
// one terminated session; replace is the adapter's complete authoritative set.
type RunInputUpdate struct {
	Operation string            `json:"operation"`
	SessionID string            `json:"session_id,omitempty"`
	Kind      string            `json:"kind,omitempty"`
	ID        string            `json:"id,omitempty"`
	Requests  []RunInputRequest `json:"requests,omitempty"`
}

const (
	MaxRunInputRequests = 128
	MaxRunInputIDBytes  = 256
)

// ValidateRunInputUpdates bounds semi-trusted reporter metadata before it reaches
// persistence. Identifiers are opaque: reject rather than truncate or normalize
// them, since either could make a close resolve an unrelated request.
func ValidateRunInputUpdates(updates []RunInputUpdate) error {
	if len(updates) > MaxRunInputRequests {
		return fmt.Errorf("input_updates exceeds %d updates", MaxRunInputRequests)
	}
	for _, update := range updates {
		switch update.Operation {
		case "open", "close":
			if err := validateRunInputRequest(RunInputRequest{ID: update.ID, SessionID: update.SessionID, Kind: update.Kind}); err != nil {
				return err
			}
			if len(update.Requests) != 0 {
				return fmt.Errorf("%s input update cannot include requests", update.Operation)
			}
		case "clear":
			if !validRunInputID(update.SessionID) || update.ID != "" || update.Kind != "" || len(update.Requests) != 0 {
				return fmt.Errorf("clear input update requires only a valid session_id")
			}
		case "replace":
			if update.SessionID != "" || update.ID != "" || update.Kind != "" {
				return fmt.Errorf("replace input update requires only requests")
			}
			if len(update.Requests) > MaxRunInputRequests {
				return fmt.Errorf("input requests exceeds %d requests", MaxRunInputRequests)
			}
			for _, request := range update.Requests {
				if err := validateRunInputRequest(request); err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("unknown input operation %q", update.Operation)
		}
	}
	return nil
}

func validateRunInputRequest(request RunInputRequest) error {
	if !validRunInputID(request.ID) || !validRunInputID(request.SessionID) {
		return fmt.Errorf("input request requires valid id and session_id (1-%d bytes, no control characters)", MaxRunInputIDBytes)
	}
	if request.SessionID == SudoSessionID || request.Title != "" {
		return fmt.Errorf("input request session_id %q and title belong to Cloudfield's sudo requests", SudoSessionID)
	}
	if request.SessionID == CarrySessionID || request.For != "" {
		return fmt.Errorf("input request session_id %q and for belong to Cloudfield's carry requests", CarrySessionID)
	}
	if request.SessionID == SizeSessionID || request.Body != "" {
		return fmt.Errorf("input request session_id %q and body belong to Cloudfield's size requests", SizeSessionID)
	}
	switch request.Kind {
	case "question", "permission", "form", "extension_ui":
		return nil
	default:
		return fmt.Errorf("unknown input kind %q", request.Kind)
	}
}

func validRunInputID(id string) bool {
	if len(id) == 0 || len(id) > MaxRunInputIDBytes || !utf8.ValidString(id) || strings.TrimSpace(id) == "" {
		return false
	}
	for _, r := range id {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
