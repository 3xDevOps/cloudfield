package protocol

import (
	"time"

	"github.com/3xDevOps/cloudfield/internal/store"
)

// The knowledge methods (docs/knowledge.md). No help, skill text, tool list
// or capability names them until Release 1 of the knowledge layer is on.
const (
	MethodKnowledgeList       = "knowledge.list"
	MethodKnowledgeSearch     = "knowledge.search"
	MethodKnowledgeShow       = "knowledge.show"
	MethodKnowledgeWrite      = "knowledge.write"
	MethodKnowledgePropose    = "knowledge.propose"
	MethodKnowledgeActivate   = "knowledge.activate"
	MethodKnowledgeSupersede  = "knowledge.supersede"
	MethodKnowledgeInvalidate = "knowledge.invalidate"
	MethodKnowledgeRestore    = "knowledge.restore"
	MethodKnowledgeContext    = "knowledge.context"
	MethodKnowledgeDelivery   = "knowledge.delivery"
)

// The byte budgets of a context pack's blocks and of the whole pack on a
// quoted argv route, and the most recorded decisions its reference block
// names (sections 5 and 7.1.3 of the knowledge layer plan).
const (
	KnowledgeAuthorityBytes    = 8 << 10
	KnowledgeReferenceBytes    = 2 << 10
	KnowledgeArgvBytes         = 12 << 10
	KnowledgeReferenceMaxItems = 10
)

// KnowledgeTypePreference names a member's private preference, which the
// knowledge methods return only to that member.
const KnowledgeTypePreference = "preference"

// KnowledgeItem is one item at its current version. A preference has its
// id, workspace, words and source, and state active or stopped.
type KnowledgeItem struct {
	ID           string   `json:"id"`
	Type         string   `json:"type"`
	Directive    bool     `json:"directive,omitempty"`
	WorkspaceID  string   `json:"workspace_id"`
	Scope        string   `json:"scope"`
	ScopeRef     string   `json:"scope_ref,omitempty"`
	State        string   `json:"state"`
	StateBy      string   `json:"state_by,omitempty"`
	StateReason  string   `json:"state_reason,omitempty"`
	Trust        string   `json:"trust,omitempty"`
	Version      int      `json:"version"`
	SupersededBy string   `json:"superseded_by,omitempty"`
	OwnerID      string   `json:"owner_id,omitempty"`
	PinnedBy     string   `json:"pinned_by,omitempty"`
	PinnedAt     *string  `json:"pinned_at,omitempty"`
	ExpiresAt    *string  `json:"expires_at,omitempty"`
	NoteKind     string   `json:"note_kind,omitempty"`
	Title        string   `json:"title"`
	Body         string   `json:"body"`
	Files        []string `json:"files,omitempty"`
	Source       string   `json:"source"`
	AuthorID     string   `json:"author_id,omitempty"`
	RunID        string   `json:"run_id,omitempty"`
	Harness      string   `json:"harness,omitempty"`
	ApprovedBy   string   `json:"approved_by,omitempty"`
	ApprovedAt   *string  `json:"approved_at,omitempty"`
	CreatedAt    string   `json:"created_at"`
	UpdatedAt    string   `json:"updated_at"`
}

// KnowledgeVersion is one version of an item's text and its provenance.
type KnowledgeVersion struct {
	Version    int     `json:"version"`
	Title      string  `json:"title"`
	Body       string  `json:"body"`
	Source     string  `json:"source"`
	AuthorID   string  `json:"author_id,omitempty"`
	RunID      string  `json:"run_id,omitempty"`
	Harness    string  `json:"harness,omitempty"`
	ApprovedBy string  `json:"approved_by,omitempty"`
	ApprovedAt *string `json:"approved_at,omitempty"`
	CreatedAt  string  `json:"created_at"`
}

func KnowledgeVersionFromStore(v *store.KnowledgeVersion) KnowledgeVersion {
	return KnowledgeVersion{Version: v.Version, Title: v.Title, Body: v.Body, Source: string(v.Source), AuthorID: string(v.AuthorID),
		RunID: string(v.RunID), Harness: v.Harness, ApprovedBy: string(v.ApprovedBy), ApprovedAt: rfc3339Ptr(v.ApprovedAt),
		CreatedAt: rfc3339(v.CreatedAt)}
}

func KnowledgeItemFromStore(i *store.KnowledgeItem) KnowledgeItem {
	v := i.Current
	// A go superseding a directive is sent back with this expiry, so it
	// keeps every digit the store holds.
	var expires *string
	if i.ExpiresAt != nil {
		at := i.ExpiresAt.UTC().Format(time.RFC3339Nano)
		expires = &at
	}
	return KnowledgeItem{
		ID: i.ID, Type: string(i.Type), Directive: i.Directive, WorkspaceID: string(i.WorkspaceID), Scope: string(i.ScopeKind),
		ScopeRef: i.ScopeRef, State: string(i.State), StateBy: string(i.StateBy), StateReason: i.StateReason, Trust: string(i.Trust),
		Version: i.Version, SupersededBy: i.SupersededBy, OwnerID: string(i.OwnerID), PinnedBy: string(i.PinnedBy),
		PinnedAt: rfc3339Ptr(i.PinnedAt), ExpiresAt: expires, NoteKind: string(i.NoteKind),
		Title: v.Title, Body: v.Body, Files: append([]string(nil), v.Files...), Source: string(v.Source), AuthorID: string(v.AuthorID),
		RunID: string(v.RunID), Harness: v.Harness, ApprovedBy: string(v.ApprovedBy), ApprovedAt: rfc3339Ptr(v.ApprovedAt),
		CreatedAt: rfc3339(i.CreatedAt), UpdatedAt: rfc3339(i.UpdatedAt),
	}
}

// KnowledgeItemFromPreference presents a member's preference as an item.
func KnowledgeItemFromPreference(p store.Preference) KnowledgeItem {
	state := "active"
	if !p.Enabled {
		state = "stopped"
	}
	return KnowledgeItem{ID: p.ID, Type: KnowledgeTypePreference, WorkspaceID: p.WorkspaceID, Scope: string(store.KnowledgeScopeMember),
		ScopeRef: string(p.MemberID), State: state, Version: 1, OwnerID: string(p.MemberID), Body: p.Text, Source: p.Source,
		AuthorID: string(p.MemberID), CreatedAt: rfc3339(p.CreatedAt), UpdatedAt: rfc3339(p.UpdatedAt)}
}

// KnowledgeListParams lists a workspace's items of Type, any when empty,
// in State (active, proposed, superseded, invalidated or expired; active
// when empty), newest first. Type preference lists the caller's own
// preferences, in state active or stopped, on a member's own connection only.
type KnowledgeListParams struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
	Type        string `json:"type,omitempty"`
	State       string `json:"state,omitempty"`
	Limit       int    `json:"limit,omitempty"`
}

// KnowledgeSearchParams matches Words against the active items' titles,
// bodies and files, best first. Sessions searches session outcomes only.
type KnowledgeSearchParams struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
	Words       string `json:"words"`
	Type        string `json:"type,omitempty"`
	Sessions    bool   `json:"sessions,omitempty"`
	Limit       int    `json:"limit,omitempty"`
}

type KnowledgeListResult struct {
	Items []KnowledgeItem `json:"items"`
}

type KnowledgeShowParams struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
	ID          string `json:"id"`
}

// KnowledgeShowResult is an item and every version of it, oldest first.
type KnowledgeShowResult struct {
	Item     KnowledgeItem      `json:"item"`
	Versions []KnowledgeVersion `json:"versions"`
}

// KnowledgeWriteParams writes a rule, or a directive: a rule that expires
// at ExpiresAt, within 24 hours. Scope is workspace when empty, or member,
// run, repository or path with ScopeRef naming the member, session,
// repository or newline-joined globs. With ID it is the next version of
// that item, refused unless it is still at ExpectedVersion. A session's
// write, and knowledge.propose, waits as a proposal for a person.
type KnowledgeWriteParams struct {
	WorkspaceID     string     `json:"workspace_id,omitempty"`
	ID              string     `json:"id,omitempty"`
	ExpectedVersion int        `json:"expected_version,omitempty"`
	Type            string     `json:"type"`
	Text            string     `json:"text"`
	Scope           string     `json:"scope,omitempty"`
	ScopeRef        string     `json:"scope_ref,omitempty"`
	Directive       bool       `json:"directive,omitempty"`
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
}

type KnowledgeItemResult struct {
	Item KnowledgeItem `json:"item"`
}

// KnowledgeActivateParams makes a proposal active at Version, the version
// the person reviewed.
type KnowledgeActivateParams struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
	ID          string `json:"id"`
	Version     int    `json:"version"`
}

// KnowledgeSupersedeParams replaces active item ID with a new one of its
// type and scope holding Text, such as a "go" lifting a "hold".
type KnowledgeSupersedeParams struct {
	WorkspaceID string     `json:"workspace_id,omitempty"`
	ID          string     `json:"id"`
	Text        string     `json:"text"`
	Directive   bool       `json:"directive,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
}

type KnowledgeSupersedeResult struct {
	Item       KnowledgeItem `json:"item"`
	Superseded KnowledgeItem `json:"superseded"`
}

// KnowledgeInvalidateParams withdraws an active item or rejects a
// proposal, keeping its versions; Reason is shown with it.
type KnowledgeInvalidateParams struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
	ID          string `json:"id"`
	Reason      string `json:"reason,omitempty"`
}

type KnowledgeRestoreParams struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
	ID          string `json:"id"`
}

// KnowledgeContextParams asks for the context pack session RunID would get
// now. Reading it records no delivery.
type KnowledgeContextParams struct {
	RunID string `json:"run_id"`
}

// KnowledgeContextResult is a context pack: its text, the SHA-256 of its
// authority block, whether that block was over budget, and one line per
// item or session it names.
type KnowledgeContextResult struct {
	Text     string                 `json:"text"`
	Hash     string                 `json:"hash"`
	Overflow bool                   `json:"overflow,omitempty"`
	Lines    []KnowledgeContextLine `json:"lines"`
}

// KnowledgeContextLine is why the pack names ID, an item version or, with
// Session, a session, in Block, authority or reference, and how: Shown is
// full, indexed (over budget, named by id), title, or omitted (left out to
// fit the budget).
type KnowledgeContextLine struct {
	ID      string `json:"id"`
	Version int    `json:"version,omitempty"`
	Session bool   `json:"session,omitempty"`
	Block   string `json:"block"`
	Shown   string `json:"shown"`
	Why     string `json:"why"`
}

// KnowledgeDeliveryParams asks for the newest context pack session RunID
// was given; with Text, also its text, when the caller may read it.
type KnowledgeDeliveryParams struct {
	RunID string `json:"run_id"`
	Text  bool   `json:"text,omitempty"`
}

// KnowledgeDeliveryResult is what the session's Context section shows.
// SwitchedOn is the workspace's knowledge switch; off, nothing else is
// set. Delivery is the session's newest pack, nil when it has none.
type KnowledgeDeliveryResult struct {
	SwitchedOn bool               `json:"switched_on"`
	Delivery   *KnowledgeDelivery `json:"delivery,omitempty"`
}

// Why a pack's text is not given to the caller: the session changed hands
// and the caller is neither the member the pack was made for nor a
// workspace admin; the session changed hands, the pack, recorded before
// v147, names no member, and the caller is no workspace admin; the caller
// is neither its owner nor a workspace admin; or the pack names a line the
// caller cannot read.
const (
	KnowledgeTextMadeForAnother = "made_for_another"
	KnowledgeTextHandedOff      = "handed_off"
	KnowledgeTextNotOwner       = "not_owner"
	KnowledgeTextUnreadable     = "unreadable"
)

// Whether a pack reached the agent: its route carried it; its write
// failed; its write has not completed; it waits for the session's first
// message; that message never carried it (StateReason says why); or the
// open that recorded it sent the agent nothing.
const (
	KnowledgeGiven        = "given"
	KnowledgeWriteFailed  = "failed"
	KnowledgeNotWritten   = "not_written"
	KnowledgeFirstMessage = "first_message"
	KnowledgeNotGiven     = "not_given"
	KnowledgeNotReached   = "not_reached"
)

// KnowledgeDelivery is one pack a session was given: its version (Seq),
// what gave it (Event: launch or open), its route (Channel), where
// its context.md write stands (FileState, FileError, as the store records
// them), and State, whether it reached the agent (KnowledgeGiven and its
// siblings), with StateReason for KnowledgeNotGiven. Text is the pack as the route carried it, set only when
// asked for and TextWithheld is empty: workspace admins may read it, and
// the session's owner while the session was never handed off, each only
// when they may read every line. Purged is a pack a purge deleted.
// Overflow counts the authority items over budget among Lines, and
// CountedOnly those of them whose id the pack did not name. Lines
// are the items and sessions the pack named that the caller may read, in
// the pack's order; Unreadable counts items outside what the caller
// reaches and, for the member the pack was made for, items no longer
// stored. Another member's own items are neither listed nor counted.
type KnowledgeDelivery struct {
	Seq          int                     `json:"seq"`
	Event        string                  `json:"event"`
	Channel      string                  `json:"channel"`
	CreatedAt    string                  `json:"created_at"`
	FileState    string                  `json:"file_state"`
	FileError    string                  `json:"file_error,omitempty"`
	State        string                  `json:"state"`
	StateReason  string                  `json:"state_reason,omitempty"`
	Text         string                  `json:"text,omitempty"`
	TextWithheld string                  `json:"text_withheld,omitempty"`
	Purged       bool                    `json:"purged,omitempty"`
	Overflow     int                     `json:"overflow,omitempty"`
	CountedOnly  int                     `json:"counted_only,omitempty"`
	Lines        []KnowledgeDeliveryLine `json:"lines"`
	Unreadable   int                     `json:"unreadable,omitempty"`
}

// KnowledgeDeliveryLine is one item version or, with Session, one session
// a pack named: its block and how it was shown (KnowledgeContextLine),
// why, and HeldBack, why it was not given in full ("" when it was). An
// item carries its Kind (rule, directive, decision, knowledge), the
// delivered version's Title and where it came from: ApprovedBy and
// Author by name, AuthorSession, Harness and Model. Removed is a version
// no longer stored. A session carries its task's first line as Title.
type KnowledgeDeliveryLine struct {
	ID            string `json:"id"`
	Version       int    `json:"version,omitempty"`
	Session       bool   `json:"session,omitempty"`
	Block         string `json:"block"`
	Shown         string `json:"shown"`
	Why           string `json:"why"`
	HeldBack      string `json:"held_back,omitempty"`
	Kind          string `json:"kind,omitempty"`
	Title         string `json:"title,omitempty"`
	ApprovedBy    string `json:"approved_by,omitempty"`
	Author        string `json:"author,omitempty"`
	AuthorSession string `json:"author_session,omitempty"`
	Harness       string `json:"harness,omitempty"`
	Model         string `json:"model,omitempty"`
	Removed       bool   `json:"removed,omitempty"`
}
