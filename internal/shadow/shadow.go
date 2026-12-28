// Package shadow keeps what the Assistant did in a wake turn: each call it
// made on an item, with its pick, reason and evidence, and whether the pick
// is hidden from every surface until the item closes.
package shadow

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Door outcomes a call is recorded with.
const (
	DoorPass     = "pass"
	DoorPark     = "park"
	DoorRecorded = "recorded"
)

// Limits on what a call records.
const (
	MaxReasonBytes = 512
	MaxParamsBytes = 16 << 10
	MaxEvidence    = 8
	// hiddenOneIn is the share of question and permission items whose pick
	// is hidden until the item closes.
	hiddenOneIn = 5
)

// FactsVersion is the schema of the facts a call records.
const FactsVersion = 1

// The close actors. Only ActorPerson's answer is compared with the pick;
// "" is another member's.
const (
	ActorPerson    = "person"
	ActorAssistant = "assistant"
	ActorConnector = "connector"
)

// QuestionItem, PermissionItem and CallItem are the item keys of a
// question, a permission request and a parked call's card.
func QuestionItem(id string) string { return "question:" + id }

func PermissionItem(run domain.RunID, request string) string {
	return "permission:" + string(run) + ":" + request
}

func CallItem(card string) string { return "call:" + card }

// Item is what a call was about.
type Item struct {
	Member    domain.MemberID
	Key       string
	Workspace domain.WorkspaceID
	Run, Tree domain.RunID
	Version   int
}

// Ref is one piece of evidence the model named.
type Ref struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	At   string `json:"at,omitempty"`
}

// Cite is a rule, entry or preference the model named.
type Cite struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Version int    `json:"version"`
}

// Facts is the server's typed snapshot at the call, by key.
type Facts map[string]json.RawMessage

// Call is one call a wake turn made on an item.
type Call struct {
	Item Item
	// Wake is the turn the server started the call in, never a value the
	// model sent. Context, Level and Trees are that turn's, read from its
	// stored context where the call is written.
	Wake         string
	Context      string
	Level        contextlevel.Level
	Trees        []domain.RunID
	LevelVerdict contextlevel.Verdict
	Method       string
	Params       json.RawMessage
	Door         string
	CardID       string
	// Need is the need key of the event a parked call answers, as the
	// server resolved it from the turn; "" for any other door.
	Need         string
	Pick, Reason string
	Evidence     []Ref
	Cites        []Cite
	Loaded       []Cite
	Facts        Facts
}

// Row is a call as stored, after the checks.
type Row struct {
	Call
	ID              string
	Hidden          bool
	EvidenceDropped int
	CitesDropped    int
	CreatedAt       time.Time
}

// PickRow is an item's pick as stored.
type PickRow struct {
	Item       Item
	Hidden     bool
	Pick       string
	Reason     string
	CallID     string
	Evidence   []Ref
	Wake       string
	Level      contextlevel.Level
	Verdict    contextlevel.Verdict
	Door       string
	CardID     string
	RevealedAt *time.Time
	ClosedAs   string
	Answer     string
	Actor      string
	Agreement  string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// Close is how an item closed.
type Close struct {
	As      string
	Answer  string
	Actor   string
	Voucher string
	Version int
	At      time.Time
}

// Store keeps the record.
type Store interface {
	// RecordCall writes the item's pick and the call in one transaction.
	// hidden is used only when the item's pick row is first inserted. An
	// item already closed is refused.
	RecordCall(ctx context.Context, r Row) error
	// Picks returns the member's picks for keys, by key.
	Picks(ctx context.Context, member domain.MemberID, keys []string) (map[string]PickRow, error)
	// ListPicks pages the member's picks, newest first.
	ListPicks(ctx context.Context, member domain.MemberID, q ListQuery) ([]PickRow, string, error)
	// WakeItems lists the items a wake recorded a call for with one of
	// doors.
	WakeItems(ctx context.Context, member domain.MemberID, wake string, doors []string) ([]WakeItem, error)
}

// WakeItem is an item a wake recorded a call for, and the need a parked
// call answers.
type WakeItem struct {
	Key, Door, Need string
}

// Reach answers what a member may see.
type Reach interface {
	// ItemIsMembers reports whether item is the member's: a question
	// whose recipient is the member, a request on a session the member
	// owns and nobody else controls, or a card of the member's.
	ItemIsMembers(ctx context.Context, item Item) (bool, error)
	// Reaches reports whether ref resolves and the member reaches it.
	Reaches(ctx context.Context, member domain.MemberID, ref Ref) (bool, error)
	// Cites reports whether c names a row of the member.
	Cites(ctx context.Context, member domain.MemberID, c Cite) (bool, error)
	ReachesWorkspace(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (bool, error)
}

// Recorder writes and reads the record.
type Recorder struct {
	Store Store
	Reach Reach
	// Rand is the hidden draw's source: crypto/rand.Reader unless a test or
	// the proof's seed tool sets it. No server option sets it.
	Rand io.Reader
	// Admit writes a permission request's call while its session's
	// controller cannot change; a request is never recorded without it.
	Admit Admit
}

// Admit runs write while run's controller cannot change, and refuses
// ErrNotYours while a member other than member controls run.
type Admit func(run domain.RunID, member domain.MemberID, write func() error) error

// LeaseAdmit admits through the server's control leases.
func LeaseAdmit(leases *control.Service) Admit {
	return func(run domain.RunID, member domain.MemberID, write func() error) error {
		return leases.AdmitSnapshot(string(run), func(s control.Snapshot, held bool) error {
			if held && s.MemberID != member {
				return fmt.Errorf("%s is controlled by another member, so it is %w", run, ErrNotYours)
			}
			return write()
		})
	}
}

// ErrNotYours refuses a call on an item that is not the member's.
var ErrNotYours = errors.New("not yours")

// ErrNotTurn refuses a call that is not from a wake turn of the item's
// member.
var ErrNotTurn = errors.New("not from a turn your Assistant started on its own")

// ErrNotThisTurn refuses a call on a need the turn's own batch does not
// hold for the member.
var ErrNotThisTurn = errors.New("not a need this turn prepares for")

// Record checks c and writes it with its item's pick, and returns the
// call's id.
func (r *Recorder) Record(ctx context.Context, c Call) (string, error) {
	m := c.Method
	if c.Wake == "" {
		return "", errors.New("shadow: only a wake turn's calls are recorded")
	}
	switch c.Door {
	case DoorRecorded:
		if c.CardID != "" || c.Need != "" || !drawable(c.Item.Key) {
			return "", fmt.Errorf("shadow: %s: a recorded answer is on a question or permission request and raises no card", m)
		}
	case DoorPark:
		if c.CardID == "" || c.Item.Key != CallItem(c.CardID) {
			return "", fmt.Errorf("shadow: %s: a parked call is recorded on its own card's item", m)
		}
		if c.Need == "" {
			return "", fmt.Errorf("shadow: %s: a parked call names the need it answers", m)
		}
	case DoorPass:
		if c.Need != "" {
			return "", fmt.Errorf("shadow: %s: only a parked call names a need", m)
		}
	default:
		return "", fmt.Errorf("shadow: %s: a call the door answered %q is not recorded here", m, c.Door)
	}
	if len(c.Reason) > MaxReasonBytes {
		return "", fmt.Errorf("%s: reason exceeds %d bytes", m, MaxReasonBytes)
	}
	if !validReason(c.Reason) {
		return "", fmt.Errorf("%s: reason holds a control character or is not UTF-8", m)
	}
	if len(c.Params) > MaxParamsBytes {
		return "", fmt.Errorf("%s: the call's arguments exceed 16 KiB", m)
	}
	failed := func(err error) (string, error) {
		return "", fmt.Errorf("%s: recording your Assistant's pick failed: %w", m, err)
	}
	mine, err := r.Reach.ItemIsMembers(ctx, c.Item)
	if err != nil {
		return failed(err)
	}
	if !mine {
		return "", fmt.Errorf("%s: %s is %w, so your Assistant prepares nothing for it", m, c.Item.Key, ErrNotYours)
	}
	row := Row{Call: c, CreatedAt: time.Now().UTC()}
	row.Evidence, row.Cites = nil, nil
	for _, ref := range c.Evidence {
		ok, rerr := r.Reach.Reaches(ctx, c.Item.Member, ref)
		if rerr != nil {
			return failed(rerr)
		}
		if ok && len(row.Evidence) < MaxEvidence {
			row.Evidence = append(row.Evidence, ref)
		} else {
			row.EvidenceDropped++
		}
	}
	for _, cite := range c.Cites {
		ok, cerr := r.Reach.Cites(ctx, c.Item.Member, cite)
		if cerr != nil {
			return failed(cerr)
		}
		if ok {
			row.Cites = append(row.Cites, cite)
		} else {
			row.CitesDropped++
		}
	}
	if drawable(c.Item.Key) {
		if row.Hidden, err = hiddenDraw(r.Rand); err != nil {
			return failed(err)
		}
	}
	if row.Params, err = checkedParams(c.Params, row.Evidence, row.Cites); err != nil {
		return "", fmt.Errorf("%s: %w", m, err)
	}
	if row.ID, err = newCallID(); err != nil {
		return failed(err)
	}
	write := func() error { return r.Store.RecordCall(ctx, row) }
	if strings.HasPrefix(c.Item.Key, "permission:") {
		if r.Admit == nil {
			return failed(errors.New("no control lease admission for a session's request"))
		}
		err = r.Admit(c.Item.Run, c.Item.Member, write)
	} else {
		err = write()
	}
	if err != nil {
		return failed(err)
	}
	return row.ID, nil
}

// checkedParams is params with its evidence and cites replaced by the
// ones that passed the checks, so a dropped reference is kept nowhere.
func checkedParams(params json.RawMessage, evidence []Ref, cites []Cite) (json.RawMessage, error) {
	if len(params) == 0 {
		return params, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(params, &fields); err != nil || fields == nil {
		return nil, errors.New("the call's arguments are not a JSON object")
	}
	for name := range fields {
		if strings.EqualFold(name, "evidence") || strings.EqualFold(name, "cites") {
			delete(fields, name)
		}
	}
	if len(evidence) > 0 {
		b, err := json.Marshal(evidence)
		if err != nil {
			return nil, err
		}
		fields["evidence"] = b
	}
	if len(cites) > 0 {
		b, err := json.Marshal(cites)
		if err != nil {
			return nil, err
		}
		fields["cites"] = b
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	if len(out) > MaxParamsBytes {
		return nil, errors.New("the call's arguments exceed 16 KiB")
	}
	return out, nil
}

func newCallID() (string, error) {
	const alphabet = "0123456789abcdefghjkmnpqrstvwxyz"
	var b [10]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate call id: %w", err)
	}
	for i := range b {
		b[i] = alphabet[b[i]&0x1f]
	}
	return "shc-" + string(b[:]), nil
}

func validReason(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func hiddenDraw(src io.Reader) (bool, error) {
	if src == nil {
		src = rand.Reader
	}
	n, err := rand.Int(src, big.NewInt(hiddenOneIn))
	if err != nil {
		return false, fmt.Errorf("shadow: hidden draw: %w", err)
	}
	return n.Sign() == 0, nil
}

// drawable reports whether an item's pick may be hidden: a question's or
// a permission request's, never a call's, whose card shows it.
func drawable(key string) bool {
	return strings.HasPrefix(key, "question:") || strings.HasPrefix(key, "permission:")
}
