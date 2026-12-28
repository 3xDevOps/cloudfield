// Package memstore holds the types and checks of a member's Assistant
// memory: entries, their paths, share classes, states and limits. The
// store package keeps the rows; this package imports neither the store nor
// the protocol, so both can use it.
package memstore

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Kind is an entry's folder.
type Kind string

const (
	KindRule      Kind = "rule"
	KindDecision  Kind = "decision"
	KindLesson    Kind = "lesson"
	KindProcedure Kind = "procedure"
	KindContext   Kind = "context"
	KindPromise   Kind = "promise"
	KindPrivate   Kind = "private"
)

// Kinds lists every kind in folder order.
var Kinds = []Kind{KindRule, KindDecision, KindLesson, KindProcedure, KindContext, KindPromise, KindPrivate}

var folders = map[Kind]string{
	KindRule:      "rules",
	KindDecision:  "decisions",
	KindLesson:    "lessons",
	KindProcedure: "procedures",
	KindContext:   "context",
	KindPromise:   "promises",
	KindPrivate:   "private",
}

// Folder is the kind's folder name, without the slash.
func (k Kind) Folder() string { return folders[k] }

// KindOfFolder returns the kind stored in folder, or false.
func KindOfFolder(folder string) (Kind, bool) {
	for k, f := range folders {
		if f == folder {
			return k, true
		}
	}
	return "", false
}

// Share is who may read an entry.
type Share string

const (
	SharePrivate   Share = "private"
	ShareMine      Share = "mine"
	ShareShareable Share = "shareable"
)

// State is where an entry is in its life.
type State string

const (
	StateActive      State = "active"
	StateSuperseded  State = "superseded"
	StateRetired     State = "retired"
	StateQuarantined State = "quarantined"
)

// Level is the trust of the context that wrote an entry, the context
// levels person, server, own, team and outside.
type Level string

const (
	LevelPerson  Level = "person"
	LevelServer  Level = "server"
	LevelOwn     Level = "own"
	LevelTeam    Level = "team"
	LevelOutside Level = "outside"
)

// Who wrote an entry's text, or made a change.
const (
	ByPerson    = "person"
	ByAssistant = "assistant"
	ByServer    = "server"
)

// Where an entry came from: the first half of its source.
const (
	SourceMessage  = "message"
	SourceQuestion = "question"
	SourceCard     = "card"
	SourceGrant    = "grant"
	SourceSession  = "session"
	SourceLookup   = "lookup"
	SourceSetup    = "setup"
	SourceImport   = "import"
	SourceSettings = "settings"
	SourceWake     = "wake"
)

// UntilEvent ends an entry when a session ends or merges.
type UntilEvent struct {
	Kind  string // UntilSessionEnded or UntilSessionMerged
	RunID domain.RunID
}

const (
	UntilSessionEnded  = "session_ended"
	UntilSessionMerged = "session_merged"
)

func (u UntilEvent) String() string { return u.Kind + ":" + string(u.RunID) }

// ParseUntilEvent reads "<kind>:<run id>".
func ParseUntilEvent(s string) (UntilEvent, error) {
	kind, run, ok := strings.Cut(s, ":")
	if !ok || run == "" || (kind != UntilSessionEnded && kind != UntilSessionMerged) {
		return UntilEvent{}, ErrUntilEvent
	}
	return UntilEvent{Kind: kind, RunID: domain.RunID(run)}, nil
}

// Entry is one memory document with the header the server writes.
type Entry struct {
	ID, Slug, SourceRef, Reason, Supersedes, SupersededBy, RuleID, PrefOrigin string
	Member                                                                    domain.MemberID
	Kind                                                                      Kind
	Effect                                                                    string // rule only: enforced or judged
	WorkspaceID                                                               domain.WorkspaceID
	Share                                                                     Share
	State                                                                     State
	WrittenBy, SourceKind, ReasonBy                                           string
	Trust                                                                     Level
	Confirmed, TouchedPrivate, PersonOnly, EraseOnEdit                        bool
	SaidAt, UntilAt, KeptAt, LastUsedAt, CreatedAt, UpdatedAt                 time.Time
	UntilEvent                                                                *UntilEvent
	Version, UseCount                                                         int
	Body                                                                      string
}

// Path is "<folder>/<slug>.md".
func (e Entry) Path() string { return Path(e.Kind, e.Slug) }

// Source is "<kind>:<ref>", or the kind alone when it has no ref.
func (e Entry) Source() string {
	if e.SourceRef == "" {
		return e.SourceKind
	}
	return e.SourceKind + ":" + e.SourceRef
}

// Path joins a kind's folder and a slug.
func Path(k Kind, slug string) string { return k.Folder() + "/" + slug + ".md" }

var pathRE = regexp.MustCompile(`^(rules|decisions|lessons|procedures|context|promises|private)/([a-z0-9]+(?:-[a-z0-9]+)*)\.md$`)

// MaxSlug is the longest slug in bytes.
const MaxSlug = 48

// ErrUntilEvent refuses an until that is neither a date nor a known event.
var ErrUntilEvent = errors.New("until must be a date or one of: session_ended, session_merged")

// ErrReadOnlyFolder refuses a write to a folder that is rendered, not
// stored.
var ErrReadOnlyFolder = errors.New("log/ and team/ are shown, not stored; nothing can be written there")

// PathError refuses a path outside the seven folders.
type PathError struct{ Path string }

func (e *PathError) Error() string {
	return fmt.Sprintf("%s is not a memory path: use rules/, decisions/, lessons/, procedures/, context/, promises/ or private/, then a name of a-z, 0-9 and -, at most 48 characters, ending .md", e.Path)
}

// ParsePath splits a memory path into its kind and slug.
func ParsePath(path string) (Kind, string, error) {
	if strings.HasPrefix(path, "log/") || strings.HasPrefix(path, "team/") {
		return "", "", ErrReadOnlyFolder
	}
	m := pathRE.FindStringSubmatch(path)
	if m == nil || len(m[2]) > MaxSlug {
		return "", "", &PathError{Path: path}
	}
	k, _ := KindOfFolder(m[1])
	return k, m[2], nil
}
