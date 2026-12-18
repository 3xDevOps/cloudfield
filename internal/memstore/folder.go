package memstore

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pmezard/go-difflib/difflib"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/secretscan"
)

// File is one Markdown file of a member's memory folder.
type File struct{ Path, Content string }

// The outcome of one pushed file.
const (
	PushUnchanged = "unchanged"
	PushEdit      = "edit"
	PushNew       = "new"
	PushRefused   = "refused"
)

// PushItem is one file's outcome, as the preview shows it.
type PushItem struct {
	Path, Outcome, ID string
	From              int
	Patch, Reason     string
}

// PushPlan is a push's items in path order and the plan they hash to.
// Written is false when any item is refused.
type PushPlan struct {
	Items   []PushItem
	Hash    string
	Written bool
}

// Push previews with DryRun; a write carries the preview's Plan.
type Push struct {
	DryRun       bool
	Plan, Device string
}

// ErrStalePlan refuses a write whose plan is not the one computed when it
// runs.
var ErrStalePlan = errors.New("your memory or the folder changed since the preview; preview again")

// PushStep is one planned file: for an edit, Base and its Next version;
// for a new file, New.
type PushStep struct {
	PushItem
	Base, Next Entry
	New        Write
}

// PushState is what a plan reads of the member's memory: only the member's
// own rows, so another member's id reads as unknown.
type PushState struct {
	// Member is the caller: a plan holds only for the member it was made for.
	Member domain.MemberID
	// Team makes sharing apply only to the version the member shared.
	Team bool
	// Entries are the member's entries a file's id names.
	Entries map[string]Entry
	// Versions are their stored versions.
	Versions map[string][]Version
	// Purged holds the purge of each purged id a file names.
	Purged map[string]PurgedEntry
	// Apart holds the paths of the member's quarantined entries.
	Apart  map[string]bool
	Counts Counts
	// Now is when the plan is made; Happened holds each until event, of
	// the files or the entries, that has already happened.
	Now      time.Time
	Happened map[string]bool
}

// Export is each entry Rendered at its path, in path order.
func Export(entries []Entry) []File {
	out := make([]File, 0, len(entries))
	for _, e := range entries {
		out = append(out, File{Path: e.Path(), Content: string(Render(e))})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// lf reads a file's CRLF line endings as LF.
func lf(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

// PushIDs are the ids the files' headers name.
func PushIDs(files []File) []string {
	var ids []string
	for _, f := range files {
		if h, _, err := Parse([]byte(lf(f.Content))); err == nil && h.ID != "" {
			ids = append(ids, h.ID)
		}
	}
	return ids
}

// PushEvents are the until events the files' headers name.
func PushEvents(files []File) []string {
	var out []string
	for _, f := range files {
		if h, _, err := Parse([]byte(lf(f.Content))); err == nil {
			if _, ev, uerr := ParseUntil(h.Until); uerr == nil && ev != nil {
				out = append(out, ev.String())
			}
		}
	}
	return out
}

// ParseUntil reads an until: a date (YYYY-MM-DD), an event on a session
// id, or empty.
func ParseUntil(s string) (time.Time, *UntilEvent, error) {
	if s == "" {
		return time.Time{}, nil, nil
	}
	if t, err := time.Parse(time.DateOnly, s); err == nil {
		return t, nil, nil
	}
	ev, err := ParseUntilEvent(s)
	if err != nil {
		return time.Time{}, nil, err
	}
	if !sessionID(string(ev.RunID)) {
		return time.Time{}, nil, untilIDError(s)
	}
	return time.Time{}, &ev, nil
}

// untilIDError refuses an until event that names no session id; it is an
// ErrUntilEvent, so callers answer it as invalid params.
type untilIDError string

func (e untilIDError) Error() string { return "until " + string(e) + " does not name a session id" }
func (untilIDError) Unwrap() error   { return ErrUntilEvent }

// sessionID is whether s has a session id's shape: letters, digits and
// dashes, at most 40.
func sessionID(s string) bool {
	if len(s) > 40 {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

// SecretError refuses text shaped like a credential.
type SecretError struct{ Rule string }

func (e *SecretError) Error() string {
	return fmt.Sprintf("entry refused: it looks like a secret (gitleaks rule %s); memory never holds credentials", e.Rule)
}

func secretIn(texts ...string) error {
	for _, text := range texts {
		if hits := secretscan.Scan("", []byte(text)); len(hits) > 0 {
			return &SecretError{Rule: hits[0].Kind}
		}
	}
	return nil
}

// PlanPush decides each file's outcome; the first rule that applies
// decides. It writes nothing.
func PlanPush(files []File, st PushState) ([]PushStep, string) {
	files = append([]File(nil), files...)
	for i := range files {
		files[i].Content = lf(files[i].Content)
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	steps := make([]PushStep, 0, len(files))
	seenPath := map[string]int{}
	for _, f := range files {
		seenPath[f.Path]++
	}
	seenID := map[string]string{}
	for _, f := range files {
		s := planFile(f, st, seenPath, seenID)
		s.Path = f.Path
		if s.Reason != "" {
			s.Outcome = PushRefused
			s.Reason = "assistant.memory.push: " + f.Path + ": " + s.Reason
		}
		steps = append(steps, s)
	}
	pushLimits(steps, st.Counts)
	h := sha256.New()
	for i, s := range steps {
		cur := st.Entries[s.ID]
		sum := sha256.Sum256([]byte(files[i].Content))
		_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%d\x00%d\x00%s\x00%x\x00%s\n", st.Member, s.Path, s.Outcome, s.ID, s.From, cur.Version, cur.State, sum, s.Reason)
		if s.Outcome == PushEdit && s.Next.Share != cur.Share {
			_, _ = fmt.Fprintf(h, "share\x00%s\n", s.Next.Share)
		}
	}
	return steps, hex.EncodeToString(h.Sum(nil))
}

func refused(why string) PushStep { return PushStep{PushItem: PushItem{Reason: why}} }

func planFile(f File, st PushState, seenPath map[string]int, seenID map[string]string) PushStep {
	kind, slug, err := ParsePath(f.Path)
	if err != nil {
		return refused(err.Error())
	}
	h, body, err := Parse([]byte(f.Content))
	if err != nil {
		return refused(err.Error())
	}
	if seenPath[f.Path] > 1 {
		return refused("the folder holds " + f.Path + " twice")
	}
	if p, ok := st.Purged[h.ID]; ok && h.ID != "" {
		how := "forgotten"
		if p.Why == PurgeDrop {
			how = "dropped"
		}
		return refused("this entry was " + how + " on " + p.At.UTC().Format(time.DateOnly) +
			"; push does not bring it back. Remove its id line to add it as a new entry")
	}
	cur, mine := st.Entries[h.ID]
	if !mine || h.ID == "" {
		if kind == KindRule || kind == KindDecision {
			return refused(folderRefusal(kind))
		}
		return planNew(f.Path, kind, slug, h, body, st)
	}
	if other, dup := seenID[h.ID]; dup {
		return refused("id " + h.ID + " is also in " + other + "; remove the id line from one")
	}
	seenID[h.ID] = f.Path
	stale := refused("changed since the export: version " + strconv.Itoa(cur.Version) + " is current; pull again")
	at, known := entryAt(cur, st.Versions[cur.ID], h.Version)
	row, stored := versionRow(cur, st.Versions[cur.ID], h.Version)
	if known && f.Path == at.Path() && lf(at.Body) == body && (HeaderOf(at) == h || stored && HeaderOf(row) == h) {
		return PushStep{PushItem: PushItem{Outcome: PushUnchanged, ID: cur.ID}}
	}
	if !known {
		return stale
	}
	if kind == KindRule || kind == KindDecision {
		return refused(folderRefusal(kind))
	}
	if h.Version < cur.Version {
		return stale
	}
	if field := serverField(f.Path, HeaderOf(at), h); field != "" {
		if stored && serverField(f.Path, HeaderOf(row), h) == "" {
			return stale
		}
		switch field {
		case "share":
			return refused("sharing is set on the Memory page")
		case "path":
			return refused("path is set by Cloudfield; to add this file as a new entry, remove its id line")
		}
		return refused(field + " is set by Cloudfield; change it on the Memory page")
	}
	if cur.State != StateActive && cur.State != StateQuarantined {
		return stale
	}
	return planEdit(f, cur, h, body, st)
}

func folderRefusal(k Kind) string {
	if k == KindRule {
		return "rules are changed on the Rules page; a push changes no rule"
	}
	return "decisions are written by Cloudfield; a push changes none"
}

// entryAt is cur as it stood at version v: the entry itself at its
// current version, with the stored state, which a passed until does not
// change; an older version from its stored row.
func entryAt(cur Entry, versions []Version, v int) (Entry, bool) {
	row, stored := versionRow(cur, versions, v)
	switch {
	case stored && v == cur.Version:
		e := cur
		e.State = row.State
		return e, true
	case stored:
		return row, true
	case v == cur.Version:
		return cur, true
	}
	return Entry{}, false
}

// versionRow is cur as its stored row of version v holds it; at the
// current version that row keeps a share the page changed since.
func versionRow(cur Entry, versions []Version, v int) (Entry, bool) {
	for _, s := range versions {
		if s.Version != v {
			continue
		}
		e := cur
		e.Version, e.Body, e.Reason, e.ReasonBy = s.Version, s.Body, s.Reason, s.ReasonBy
		e.State, e.Share, e.WrittenBy, e.SourceKind, e.SourceRef = s.State, s.Share, s.WrittenBy, s.SourceKind, s.SourceRef
		e.Trust, e.TouchedPrivate, e.WorkspaceID, e.UntilAt, e.UntilEvent = s.Trust, s.TouchedPrivate, s.WorkspaceID, s.UntilAt, s.UntilEvent
		e.Confirmed = Confirmed(s.WrittenBy)
		return e, true
	}
	return Entry{}, false
}

// serverField is the first header field the server sets that differs.
func serverField(path string, want, got Header) string {
	switch {
	case got.Path != want.Path || path != want.Path:
		return "path"
	case got.Kind != want.Kind:
		return "kind"
	case got.Effect != want.Effect:
		return "effect"
	case got.Scope != want.Scope:
		return "scope"
	case got.Share != want.Share:
		return "share"
	case got.State != want.State:
		return "state"
	case got.WrittenBy != want.WrittenBy:
		return "written_by"
	case got.Source != want.Source:
		return "source"
	case got.Trust != want.Trust:
		return "trust"
	case got.Confirmed != want.Confirmed:
		return "confirmed"
	case got.TouchedPrivate != want.TouchedPrivate:
		return "touched_private"
	case got.SaidAt != want.SaidAt:
		return "said_at"
	case got.Supersedes != want.Supersedes:
		return "supersedes"
	}
	return ""
}

// textChecks refuses an empty body, a body or reason over its limit, and
// a body, reason or until shaped like a secret.
func textChecks(body, reason, until string) error {
	if n := len(body); n == 0 || n > MaxBody {
		return &LimitError{Limit: LimitBody, Count: n}
	}
	if n := len(reason); n > MaxReason {
		return fmt.Errorf("the reason is %d bytes; the limit is %d", n, MaxReason)
	}
	return secretIn(body, reason, until)
}

func planEdit(f File, cur Entry, h Header, body string, st PushState) PushStep {
	if cur.State == StateQuarantined {
		return refused(ErrEditQuarantined.Error())
	}
	if lf(cur.Body) == body {
		body = cur.Body
	}
	shown := HeaderOf(cur)
	next := cur
	next.Body = body
	if h.Reason != shown.Reason {
		next.Reason, next.ReasonBy = h.Reason, ByPerson
		if h.Reason == "" {
			next.ReasonBy = ""
		}
	} else if body != cur.Body && cur.ReasonBy != ByPerson {
		next.Reason, next.ReasonBy = "", ""
	}
	if err := textChecks(next.Body, next.Reason, h.Until); err != nil {
		return refused(err.Error())
	}
	if h.Until != shown.Until {
		untilAt, untilEvent, err := ParseUntil(h.Until)
		if err != nil {
			return refused(err.Error())
		}
		if untilPassed(h.Until, untilAt, untilEvent, st) {
			return untilRefused(h.Until)
		}
		next.UntilAt, next.UntilEvent = untilAt, untilEvent
	}
	next.WrittenBy, next.Trust, next.Confirmed = ByPerson, LevelPerson, true
	next.SourceKind, next.SourceRef = SourceImport, ""
	next.Version = cur.Version + 1
	if st.Team && cur.Share == ShareShareable {
		next.Share = ShareMine
	}
	patch, err := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{A: difflib.SplitLines(string(Render(cur))),
		B: difflib.SplitLines(string(Render(next))), FromFile: "a/" + f.Path, ToFile: "b/" + f.Path, Context: 3})
	if err != nil {
		return refused(err.Error())
	}
	return PushStep{PushItem: PushItem{Outcome: PushEdit, ID: cur.ID, From: cur.Version,
		Patch: "diff --git a/" + f.Path + " b/" + f.Path + "\n" + patch}, Base: cur, Next: next}
}

func planNew(path string, kind Kind, slug string, h Header, body string, st PushState) PushStep {
	if st.Apart[path] {
		return refused(path + " already has an entry kept apart for your review; keep or drop it first")
	}
	if err := textChecks(body, h.Reason, h.Until); err != nil {
		return refused(err.Error())
	}
	untilAt, untilEvent, err := ParseUntil(h.Until)
	if err != nil {
		return refused(err.Error())
	}
	if untilPassed(h.Until, untilAt, untilEvent, st) {
		return untilRefused(h.Until)
	}
	w := Write{Kind: kind, Slug: slug, Body: body, Reason: h.Reason, WrittenBy: ByPerson, SourceKind: SourceImport,
		Trust: LevelOutside, State: StateQuarantined, UntilAt: untilAt, UntilEvent: untilEvent}
	if h.Reason != "" {
		w.ReasonBy = ByPerson
	}
	return PushStep{PushItem: PushItem{Outcome: PushNew}, New: w}
}

// untilPassed is whether a pushed until names a date not after now or an
// event that already happened.
func untilPassed(until string, at time.Time, ev *UntilEvent, st PushState) bool {
	return until != "" && (ev == nil && !at.After(st.Now) || ev != nil && st.Happened[ev.String()])
}

func untilRefused(until string) PushStep {
	return refused("until " + until + " has already passed; a push does not retire an entry")
}

// pushLimits refuses, in path order, each edit or new file past the
// member's limits once the files before it are written.
func pushLimits(steps []PushStep, c Counts) {
	news := 0
	for _, s := range steps {
		if s.Outcome == PushNew {
			news++
		}
	}
	apart, all, bytes := c.Quarantined, c.All, c.ActiveBytes
	for i := range steps {
		s := &steps[i]
		var why string
		switch s.Outcome {
		case PushNew:
			switch {
			case apart+1 > MaxQuarantined:
				why = fmt.Sprintf("the push would keep %d entries apart for review; at most %d can wait", c.Quarantined+news, MaxQuarantined)
			case all+1 > MaxEntries:
				why = (&LimitError{Limit: LimitEntries, Count: all}).Error()
			default:
				apart, all = apart+1, all+1
			}
		case PushEdit:
			if s.Base.State != StateActive {
				continue
			}
			if grown := bytes + len(s.Next.Body) - len(s.Base.Body); len(s.Next.Body) > len(s.Base.Body) && grown > MaxActiveBytes {
				why = (&LimitError{Limit: LimitBytes, Count: grown}).Error()
			} else {
				bytes = grown
			}
		}
		if why != "" {
			s.Outcome, s.Reason = PushRefused, "assistant.memory.push: "+s.Path+": "+why
		}
	}
}
