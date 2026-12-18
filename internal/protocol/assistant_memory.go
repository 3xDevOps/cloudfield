package protocol

import (
	"time"

	"github.com/3xDevOps/cloudfield/internal/memstore"
)

// The member's own memory, for Settings → Memory. Every method acts on the
// caller's own entries; no connector and no Assistant tool may call them.
// read and history name an entry by path or id; every change names it by
// id and expected_version, except edit that adds, which takes a path and
// expected_version 0.
const (
	MethodAssistantMemoryList           = "assistant.memory.list"
	MethodAssistantMemoryRead           = "assistant.memory.read"
	MethodAssistantMemoryHistory        = "assistant.memory.history"
	MethodAssistantMemoryEdit           = "assistant.memory.edit"
	MethodAssistantMemoryForget         = "assistant.memory.forget"
	MethodAssistantMemoryShare          = "assistant.memory.share"
	MethodAssistantMemoryQuarantineKeep = "assistant.memory.quarantine_keep"
	MethodAssistantMemoryQuarantineDrop = "assistant.memory.quarantine_drop"
	MethodAssistantMemorySearch         = "assistant.memory.search"
	MethodAssistantMemoryUndo           = "assistant.memory.undo"
	MethodAssistantMemoryReview         = "assistant.memory.review"
)

// AssistantMemoryEntry is one entry with the header the server wrote.
type AssistantMemoryEntry struct {
	ID   string `json:"id"`
	Path string `json:"path"`
	// Kind is rule, decision, lesson, procedure, context, promise or
	// private.
	Kind string `json:"kind"`
	// Effect is enforced or judged, for a rule only.
	Effect string `json:"effect,omitempty"`
	RuleID string `json:"rule_id,omitempty"`
	// WorkspaceID is empty when the entry applies in every workspace.
	WorkspaceID string `json:"workspace_id,omitempty"`
	// Unreached is set when the entry is scoped to a workspace the member
	// no longer reaches: it is not loaded.
	Unreached bool `json:"unreached,omitempty"`
	// Share is private, mine or shareable.
	Share string `json:"share"`
	// State is active, superseded, retired or quarantined.
	State string `json:"state"`
	// WrittenBy is person, assistant or server.
	WrittenBy string `json:"written_by"`
	// Source is "<kind>:<ref>", such as message:<id>, or settings.
	Source string `json:"source"`
	// Trust is the level of the context that wrote it.
	Trust          ContextLevel `json:"trust"`
	Confirmed      bool         `json:"confirmed"`
	TouchedPrivate bool         `json:"touched_private,omitempty"`
	PersonOnly     bool         `json:"person_only,omitempty"`
	Reason         string       `json:"reason,omitempty"`
	// ReasonBy is person or assistant.
	ReasonBy string `json:"reason_by,omitempty"`
	// Until is a date (YYYY-MM-DD) or an event such as
	// session_ended:<run id>.
	Until        string     `json:"until,omitempty"`
	Supersedes   string     `json:"supersedes,omitempty"`
	SupersededBy string     `json:"superseded_by,omitempty"`
	Version      int        `json:"version"`
	Body         string     `json:"body"`
	UseCount     int        `json:"use_count,omitempty"`
	SaidAt       *time.Time `json:"said_at,omitempty"`
	KeptAt       *time.Time `json:"kept_at,omitempty"`
	LastUsedAt   *time.Time `json:"last_used_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// AssistantMemoryEntryFrom is e on the wire.
func AssistantMemoryEntryFrom(e memstore.Entry) AssistantMemoryEntry {
	out := AssistantMemoryEntry{
		ID: e.ID, Path: e.Path(), Kind: string(e.Kind), Effect: e.Effect, RuleID: e.RuleID,
		WorkspaceID: string(e.WorkspaceID), Share: string(e.Share), State: string(e.State),
		WrittenBy: e.WrittenBy, Source: e.Source(), Trust: e.Trust, Confirmed: e.Confirmed,
		TouchedPrivate: e.TouchedPrivate, PersonOnly: e.PersonOnly, Reason: e.Reason, ReasonBy: e.ReasonBy,
		Supersedes: e.Supersedes, SupersededBy: e.SupersededBy, Version: e.Version, Body: e.Body,
		UseCount: e.UseCount, SaidAt: timePtr(e.SaidAt), KeptAt: timePtr(e.KeptAt),
		LastUsedAt: timePtr(e.LastUsedAt), CreatedAt: e.CreatedAt, UpdatedAt: e.UpdatedAt,
	}
	switch {
	case e.UntilEvent != nil:
		out.Until = e.UntilEvent.String()
	case !e.UntilAt.IsZero():
		out.Until = e.UntilAt.UTC().Format(time.DateOnly)
	}
	return out
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// AssistantMemoryListParams with no Folder asks for the folder counts and
// limits; with a Folder, for that folder's entries.
type AssistantMemoryListParams struct {
	// Folder is a folder name such as lessons, without the slash.
	Folder      string `json:"folder,omitempty"`
	State       string `json:"state,omitempty"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	Page        string `json:"page,omitempty"`
}

type AssistantMemoryFolder struct {
	Folder      string `json:"folder"`
	Active      int    `json:"active"`
	Quarantined int    `json:"quarantined"`
	Retired     int    `json:"retired"`
	Superseded  int    `json:"superseded"`
}

// AssistantMemoryLimits is the member's use against their limits.
type AssistantMemoryLimits struct {
	Active           int `json:"active"`
	ActiveLimit      int `json:"active_limit"`
	Bytes            int `json:"bytes"`
	BytesLimit       int `json:"bytes_limit"`
	Quarantined      int `json:"quarantined"`
	QuarantinedLimit int `json:"quarantined_limit"`
}

// AssistantMemoryListResult holds Folders, Limits and Review without a
// folder, and Entries (bodies cut to an excerpt of at most 2 KiB) and
// NextPage with one.
type AssistantMemoryListResult struct {
	Folders []AssistantMemoryFolder `json:"folders,omitempty"`
	Limits  *AssistantMemoryLimits  `json:"limits,omitempty"`
	// Review counts the active entries unused for 60 days.
	Review   int                    `json:"review,omitempty"`
	Entries  []AssistantMemoryEntry `json:"entries,omitempty"`
	NextPage string                 `json:"next_page,omitempty"`
}

// AssistantMemoryEntryParams names an entry by Path (the active one there)
// or ID (any entry).
type AssistantMemoryEntryParams struct {
	Path string `json:"path,omitempty"`
	ID   string `json:"id,omitempty"`
}

type AssistantMemoryReadResult struct {
	Entry AssistantMemoryEntry `json:"entry"`
	// Markdown is the entry rendered with its header.
	Markdown string `json:"markdown"`
}

type AssistantMemoryHistoryParams struct {
	Path string `json:"path,omitempty"`
	ID   string `json:"id,omitempty"`
	From int    `json:"from,omitempty"`
	To   int    `json:"to,omitempty"`
}

// AssistantMemoryVersion is one stored version with its whole header.
type AssistantMemoryVersion struct {
	Version        int          `json:"version"`
	Change         string       `json:"change"`
	Body           string       `json:"body"`
	Reason         string       `json:"reason,omitempty"`
	ReasonBy       string       `json:"reason_by,omitempty"`
	State          string       `json:"state"`
	Share          string       `json:"share"`
	WrittenBy      string       `json:"written_by"`
	Source         string       `json:"source"`
	Trust          ContextLevel `json:"trust"`
	TouchedPrivate bool         `json:"touched_private,omitempty"`
	WorkspaceID    string       `json:"workspace_id,omitempty"`
	Until          string       `json:"until,omitempty"`
	ChangedBy      string       `json:"changed_by"`
	CreatedAt      time.Time    `json:"created_at"`
}

// AssistantMemoryHistoryResult holds every version, newest first; with
// From and To, Patch is the server's unified diff between them.
type AssistantMemoryHistoryResult struct {
	ID       string                   `json:"id"`
	Path     string                   `json:"path"`
	Versions []AssistantMemoryVersion `json:"versions"`
	Patch    string                   `json:"patch,omitempty"`
}

// AssistantMemoryEditParams changes entry ID at ExpectedVersion, or adds
// an entry at Path with ExpectedVersion 0. Until is a date, an event, or
// empty; ClearUntil removes it.
type AssistantMemoryEditParams struct {
	ID               string  `json:"id,omitempty"`
	Path             string  `json:"path,omitempty"`
	Body             string  `json:"body"`
	Reason           *string `json:"reason,omitempty"`
	Until            string  `json:"until,omitempty"`
	ClearUntil       bool    `json:"clear_until,omitempty"`
	WorkspaceID      string  `json:"workspace_id,omitempty"`
	ExpectedVersion  int     `json:"expected_version"`
	ExpectedMemberID string  `json:"expected_member_id,omitempty"`
}

type AssistantMemoryEntryResult struct {
	Entry AssistantMemoryEntry `json:"entry"`
	// Refresh marks a committed share receipt with only id, version and share.
	Refresh bool `json:"refresh,omitempty"`
}

// AssistantMemoryChangeParams names one entry by id and the version shown.
type AssistantMemoryChangeParams struct {
	ID               string `json:"id"`
	ExpectedVersion  int    `json:"expected_version"`
	ExpectedMemberID string `json:"expected_member_id,omitempty"`
}

// AssistantMemoryForgetParams with Confirm false asks what would go and
// changes nothing; with Confirm true it purges.
type AssistantMemoryForgetParams struct {
	ID               string `json:"id"`
	ExpectedVersion  int    `json:"expected_version"`
	Confirm          bool   `json:"confirm"`
	ExpectedMemberID string `json:"expected_member_id,omitempty"`
}

// AssistantMemoryForgetPreview is what a Forget removes and keeps.
type AssistantMemoryForgetPreview struct {
	// Entries counts every entry of the lineage: the entry and those it
	// superseded or was superseded by.
	Entries    int `json:"entries"`
	Versions   int `json:"versions"`
	SearchRows int `json:"search_rows"`
	// EarlierWordings counts a rule's wordings from before each Edit.
	EarlierWordings int `json:"earlier_wordings,omitempty"`
	// Effect is the rule's enforced or judged.
	Effect string `json:"effect,omitempty"`
	// KeepsRestriction is set when an enforced narrowing keeps its
	// restriction as a hold.
	KeepsRestriction bool `json:"keeps_restriction,omitempty"`
	Shareable        bool `json:"shareable,omitempty"`
}

type AssistantMemoryForgetResult struct {
	Preview *AssistantMemoryForgetPreview `json:"preview,omitempty"`
	// Forgotten lists the ids purged.
	Forgotten []string `json:"forgotten,omitempty"`
}

type AssistantMemoryShareParams struct {
	ID string `json:"id"`
	// Share is mine or shareable.
	Share            string `json:"share"`
	ExpectedVersion  int    `json:"expected_version"`
	ExpectedMemberID string `json:"expected_member_id,omitempty"`
}

type AssistantMemorySearchParams struct {
	Query  string `json:"query"`
	Folder string `json:"folder,omitempty"`
	State  string `json:"state,omitempty"`
	// Limit is at most 20.
	Limit  int    `json:"limit,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

type AssistantMemorySearchResult struct {
	Entries []AssistantMemoryEntry `json:"entries"`
	Cursor  string                 `json:"cursor,omitempty"`
}

// AssistantMemoryUndoParams undoes the write shown in a memory chip: the
// entry id, never a path, and the version the chip showed.
type AssistantMemoryUndoParams struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
}

type AssistantMemoryReviewParams struct {
	ID string `json:"id"`
	// Action is keep or retire.
	Action           string `json:"action"`
	ExpectedVersion  int    `json:"expected_version"`
	ExpectedMemberID string `json:"expected_member_id,omitempty"`
}
