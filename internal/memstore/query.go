package memstore

import (
	"errors"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// AudienceKind is who an entry is read for.
type AudienceKind int

const (
	audienceNone AudienceKind = iota
	AudienceKindPage
	AudienceKindConversation
	AudienceKindWake
	AudienceKindExport
	AudienceKindStanding
	AudienceKindTeammate
)

// Audience is required on every read; its zero value refuses the read.
type Audience struct {
	Kind AudienceKind
	// Session is the Assistant conversation that reads, for
	// AudienceKindConversation.
	Session string
	// Private includes private/ in an export.
	Private bool
}

var (
	// AudiencePage sees everything of the member.
	AudiencePage = Audience{Kind: AudienceKindPage}
	// AudienceWake sees no private/, no touched_private and no quarantined
	// entry.
	AudienceWake = Audience{Kind: AudienceKindWake}
	// AudienceStanding sees active entries only, no private/ and no
	// quarantined entry: what MEMORY.md renders.
	AudienceStanding = Audience{Kind: AudienceKindStanding}
)

// AudienceConversation is the member's own conversation session; it reads
// a quarantined entry by id or path, never in a list or search.
func AudienceConversation(session string) Audience {
	return Audience{Kind: AudienceKindConversation, Session: session}
}

// AudienceExport sees private/ only when private is ticked.
func AudienceExport(private bool) Audience {
	return Audience{Kind: AudienceKindExport, Private: private}
}

// ErrNoAudience refuses a read that names no audience.
var ErrNoAudience = errors.New("memstore: a read needs an audience")

// Write is one create or new version at a path.
type Write struct {
	Kind        Kind
	Slug        string
	Body        string
	Reason      string
	ReasonBy    string
	WrittenBy   string
	ChangedBy   string
	SourceKind  string
	SourceRef   string
	Trust       Level
	State       State // empty: StateOnWrite(Trust)
	Share       Share // empty: private for private/, else mine
	WorkspaceID domain.WorkspaceID
	PersonOnly  bool
	SaidAt      time.Time
	UntilAt     time.Time
	UntilEvent  *UntilEvent
	// ExpectedVersion is the version the writer read at this path; 0 means
	// the path must hold no entry in the write's state group.
	ExpectedVersion int
	// TouchedPrivate marks a write from a context that read a private
	// entry (M-05).
	TouchedPrivate bool
	// FromConversation is a write from the member's conversation: it is
	// stored touched_private while that conversation is marked.
	FromConversation bool
	Device           string
}

// Retire retires an entry at ExpectedVersion with Reason by By.
// FromConversation is a retire the member's conversation made: in a
// conversation that read a private note its reason marks the entry
// touched_private.
type Retire struct {
	By, Reason       string
	ExpectedVersion  int
	FromConversation bool
}

// Edit changes an entry's body, reason, until or scope; nil leaves one as
// it is.
type Edit struct {
	Body        *string
	Reason      *string
	ReasonBy    string
	UntilAt     *time.Time
	UntilEvent  *UntilEvent
	ClearUntil  bool
	WorkspaceID *domain.WorkspaceID
	ChangedBy   string
	Device      string
}

// Version is one stored version of an entry: its whole header and body.
type Version struct {
	EntryID        string
	Version        int
	Change         string
	Body           string
	Reason         string
	ReasonBy       string
	State          State
	Share          Share
	WrittenBy      string
	SourceKind     string
	SourceRef      string
	Trust          Level
	TouchedPrivate bool
	WorkspaceID    domain.WorkspaceID
	UntilAt        time.Time
	UntilEvent     *UntilEvent
	ChangedBy      string
	Device         string
	CreatedAt      time.Time
}

// The change kinds of a version row.
const (
	ChangeCreate    = "create"
	ChangeEdit      = "edit"
	ChangeRetire    = "retire"
	ChangeRestore   = "restore"
	ChangeKeep      = "keep"
	ChangeShare     = "share"
	ChangeUnshare   = "unshare"
	ChangeSupersede = "supersede"
	ChangeExpire    = "expire"
	ChangeOff       = "off"
	ChangeOn        = "on"
)

// List selects a page of a member's entries.
type List struct {
	Kind        Kind  // "" = every kind
	State       State // "" = every state
	WorkspaceID domain.WorkspaceID
	Audience    Audience
	Cursor      string
	Limit       int
}

// Page says where the next page of a list starts.
type Page struct {
	Next  string
	Total int
}

// FolderCount is a folder's entries by state.
type FolderCount struct {
	Kind                                     Kind
	Active, Quarantined, Retired, Superseded int
}

// Counts are a member's folder counts and use against the limits.
type Counts struct {
	Folders     []FolderCount
	Active      int
	ActiveBytes int
	Quarantined int
	All         int
	// Review counts active entries unused for 60 days, for Keep or remove.
	Review int
}

// Search is a search of the member's own entries.
type Search struct {
	Query    string
	Kind     Kind
	State    State
	Scope    domain.WorkspaceID
	Audience Audience
	// ReachOnly keeps entries for every workspace and those scoped to one
	// of Reached, the workspaces the member reaches now.
	ReachOnly bool
	Reached   []domain.WorkspaceID
	// Offset skips that many of the ranked results, for the next page.
	Offset int
	Limit  int
}

// SharedQuery selects a member's shareable entries for a teammate's
// lookup.
type SharedQuery struct {
	Query string
	Limit int
}

// Change is one change since a time, for MEMORY.md's delta block.
type Change struct {
	// Change is a version's change kind, or a purge's Why.
	Change string
	At     time.Time
	// Entry is the entry as that version left it, header and body; a purge
	// leaves only its ID and Kind.
	Entry Entry
}

// PurgedEntry is what a purge leaves: never the text or the slug.
type PurgedEntry struct {
	EntryID  string
	Member   domain.MemberID
	Kind     Kind
	RuleID   string
	Why      string // PurgeForget, PurgeDrop or PurgeReplay
	Versions int
	Device   string
	At       time.Time
}

const (
	PurgeForget = "forget"
	PurgeDrop   = "drop"
	PurgeReplay = "replay"
)

// ForgetPreview is what a Forget removes and what it keeps.
type ForgetPreview struct {
	Entries, Versions, SearchRows, EarlierWordings int
	Effect                                         string
	KeepsRestriction, Shareable                    bool
}
