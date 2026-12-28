package shadow

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// PickView is what a surface may show of an item's pick.
type PickView struct {
	Pick, Reason string
	Evidence     []Ref
	Hidden       bool
	RevealedAt   *time.Time
	CallID       string
	// Note says why the reason is withheld.
	Note string
}

// answers are the closes that answer an item.
var answers = map[string]bool{"answered": true, "answered_late": true}

const noteUnreached = "Your Assistant's reason cites a workspace you no longer reach."

// View returns the viewer's picks for keys. It is the only way a surface
// gets a pick: a pick of an item in a workspace the viewer no longer
// reaches is left out, a hidden pick of an open item comes back as Hidden
// and nothing else, and evidence the viewer no longer reaches is left out
// with the reason.
func (r *Recorder) View(ctx context.Context, viewer domain.MemberID, keys []string) (map[string]PickView, error) {
	rows, err := r.Store.Picks(ctx, viewer, keys)
	if err != nil {
		return nil, fmt.Errorf("shadow: view picks: %w", err)
	}
	out := make(map[string]PickView, len(rows))
	for k, row := range rows {
		v, ok, err := r.view(ctx, viewer, row)
		if err != nil {
			return nil, err
		}
		if ok {
			out[k] = v
		}
	}
	return out, nil
}

// AssistantView returns the picks the Assistant's own reads may show:
// those of closed items only, so it cannot tell which open items were
// drawn hidden.
func (r *Recorder) AssistantView(ctx context.Context, member domain.MemberID, keys []string) (map[string]PickView, error) {
	rows, err := r.Store.Picks(ctx, member, keys)
	if err != nil {
		return nil, fmt.Errorf("shadow: view picks: %w", err)
	}
	out := map[string]PickView{}
	for k, row := range rows {
		if row.RevealedAt == nil {
			continue
		}
		v, ok, err := r.view(ctx, member, row)
		if err != nil {
			return nil, err
		}
		if ok {
			out[k] = v
		}
	}
	return out, nil
}

// view is what viewer may see of row, and false when its item is in a
// workspace viewer no longer reaches.
func (r *Recorder) view(ctx context.Context, viewer domain.MemberID, row PickRow) (PickView, bool, error) {
	reached, err := r.Reach.ReachesWorkspace(ctx, viewer, row.Item.Workspace)
	if err != nil {
		return PickView{}, false, fmt.Errorf("shadow: view pick %s: %w", row.Item.Key, err)
	}
	if !reached {
		return PickView{}, false, nil
	}
	if row.Hidden && row.RevealedAt == nil {
		return PickView{Hidden: true}, true, nil
	}
	v := PickView{Pick: row.Pick, Reason: row.Reason, Hidden: row.Hidden, RevealedAt: row.RevealedAt, CallID: row.CallID}
	for _, ref := range row.Evidence {
		ok, err := r.Reach.Reaches(ctx, viewer, ref)
		if err != nil {
			return PickView{}, false, fmt.Errorf("shadow: view pick %s: %w", row.Item.Key, err)
		}
		if ok {
			v.Evidence = append(v.Evidence, ref)
		} else {
			v.Reason, v.Note = "", noteUnreached
		}
	}
	return v, true, nil
}

// ListQuery pages a member's records.
type ListQuery struct {
	// Workspace narrows to one workspace; "" is every workspace the member
	// reaches.
	Workspace domain.WorkspaceID
	// Open: nil is both, true only open items, false only closed ones.
	Open  *bool
	Since time.Time
	// Before is List's next cursor.
	Before string
	// Limit is 50 when 0, at most 100.
	Limit int
}

// MaxListLimit is the largest page List returns.
const MaxListLimit = 100

// Record is one item's record as a list shows it.
type Record struct {
	Item         Item
	View         PickView
	Wake         string
	Level        contextlevel.Level
	LevelVerdict contextlevel.Verdict
	Door         string
	CardID       string
	ClosedAs     string
	Answer       string
	AnswerActor  string
	Agreement    string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// List pages the member's records, newest first, and returns the cursor
// of the next page, "" after the last.
func (r *Recorder) List(ctx context.Context, member domain.MemberID, q ListQuery) ([]Record, string, error) {
	switch {
	case q.Limit == 0:
		q.Limit = 50
	case q.Limit < 0 || q.Limit > MaxListLimit:
		return nil, "", fmt.Errorf("shadow: list limit %d is outside 1 to %d", q.Limit, MaxListLimit)
	}
	rows, next, err := r.Store.ListPicks(ctx, member, q)
	if err != nil {
		return nil, "", fmt.Errorf("shadow: list picks: %w", err)
	}
	out := make([]Record, 0, len(rows))
	for _, row := range rows {
		v, ok, err := r.view(ctx, member, row)
		if err != nil {
			return nil, "", err
		}
		if !ok {
			continue
		}
		rec := Record{Item: row.Item, View: v, Wake: row.Wake, Level: row.Level, LevelVerdict: row.Verdict,
			Door: row.Door, CardID: row.CardID, ClosedAs: row.ClosedAs, AnswerActor: row.Actor, Agreement: row.Agreement,
			CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
		if row.RevealedAt != nil {
			rec.Answer = row.Answer
		}
		out = append(out, rec)
	}
	return out, next, nil
}

// Handled returns the need keys a wake recorded a pick or parked a card
// for: a question as question:<id>, a permission request as
// input:<run>:<request>, a parked call as the need it answers.
func (r *Recorder) Handled(ctx context.Context, member domain.MemberID, wake string) (map[string]bool, error) {
	items, err := r.Store.WakeItems(ctx, member, wake, []string{DoorRecorded, DoorPark})
	if err != nil {
		return nil, fmt.Errorf("shadow: items wake %s handled: %w", wake, err)
	}
	out := map[string]bool{}
	for _, it := range items {
		switch {
		case it.Door == DoorPark:
			out[it.Need] = true
		case strings.HasPrefix(it.Key, "question:"):
			out[it.Key] = true
		case strings.HasPrefix(it.Key, "permission:"):
			out["input:"+strings.TrimPrefix(it.Key, "permission:")] = true
		}
	}
	return out, nil
}

// Agreement compares a close with the pick of an item picked at version
// picked: same or different only for a person's own answer at that
// version to a question or permission item never revealed before;
// otherwise none. A dismissal, withdrawal or replacement answers nothing.
func Agreement(key, pick string, picked int, seen bool, c Close) string {
	if !drawable(key) || !answers[c.As] || c.Actor != ActorPerson || strings.HasPrefix(c.Voucher, "always:") || c.Version != picked || seen {
		return "none"
	}
	if c.Answer == pick {
		return "same"
	}
	return "different"
}
