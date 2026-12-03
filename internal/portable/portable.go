// Package portable is the file `cloudfield export` writes: a member's
// preferences and the team-memory notes they typed, as one JSON document
// that holds no ids. docs/plans/2026-12-03-export.md holds the design.
package portable

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/secretscan"
)

const (
	Format  = "cloudfield-export"
	Version = 1
	// MaxBytes bounds a file: an export past it fails rather than cut
	// anything.
	MaxBytes = 4 << 20
)

const (
	SectionPreferences = "preferences"
	SectionNotes       = "notes"
)

// Sections is every section a file may hold, in file order.
var Sections = []string{SectionPreferences, SectionNotes}

// NeverIncluded is what no file holds, whatever was asked for.
var NeverIncluded = []string{"agent logins", "tokens", "signing keys", "workspace secrets", "notes other members wrote"}

// NeverIncludedWithAgentMemory is NeverIncluded for a file holding agent
// memory, which can quote teammates and their notes.
var NeverIncludedWithAgentMemory = []string{"agent logins", "tokens", "signing keys", "workspace secrets"}

// File is version 1, its fields in the order the file writes them. A
// section that was not asked for is absent; one asked for with nothing in
// it is an empty list.
type File struct {
	Format        string       `json:"format"`
	Version       int          `json:"version"`
	ExportedAt    time.Time    `json:"exported_at"`
	ServerVersion string       `json:"server_version"`
	Scan          Scan         `json:"scan"`
	Preferences   []Preference `json:"preferences,omitzero"`
	Notes         []Note       `json:"notes,omitzero"`
	Files         []AgentFile  `json:"files,omitzero"`
	LeftOut       []LeftOut    `json:"left_out"`
	NeverIncluded []string     `json:"never_included"`
}

type Scan struct {
	Scanner string `json:"scanner"`
	Version string `json:"version"`
}

// Preference is an assistant preference. Workspace is the name of the
// workspace it applies in, empty for all of them.
type Preference struct {
	Text      string `json:"text"`
	Enabled   bool   `json:"enabled"`
	Workspace string `json:"workspace"`
}

// Note is a team-memory note the member typed. PinnedForMe is set when the
// member pinned it into their own briefs.
type Note struct {
	Workspace   string   `json:"workspace"`
	Kind        string   `json:"kind"`
	Text        string   `json:"text"`
	Files       []string `json:"files"`
	Scope       string   `json:"scope"`
	PinnedForMe bool     `json:"pinned_for_me"`
}

// LeftOut names an item the file does not hold and why, never its text.
type LeftOut struct {
	Item   string `json:"item"`
	Reason string `json:"reason"`
}

// Select is the sections only names, every section when it names none.
func Select(only []string) (map[string]bool, error) {
	if len(only) == 0 {
		only = Sections
	}
	out := map[string]bool{}
	for _, s := range only {
		if !slices.Contains(Sections, s) {
			return nil, fmt.Errorf("unknown section %q; the sections are %s", s, strings.Join(Sections, ", "))
		}
		out[s] = true
	}
	return out, nil
}

// New is an empty file holding the sections in include.
func New(at time.Time, serverVersion string, include map[string]bool) *File {
	f := &File{Format: Format, Version: Version, ExportedAt: at.UTC().Truncate(time.Second), ServerVersion: serverVersion,
		Scan: Scan{Scanner: "gitleaks", Version: secretscan.Version()}, LeftOut: []LeftOut{}, NeverIncluded: NeverIncluded}
	if include[SectionPreferences] {
		f.Preferences = []Preference{}
	}
	if include[SectionNotes] {
		f.Notes = []Note{}
	}
	if include[SectionFiles] {
		f.Files = []AgentFile{}
	}
	return f
}

// AddPreference adds p unless the secret scanner finds something in it,
// which leaves it out as item.
func (f *File) AddPreference(item string, p Preference) {
	if f.clean(item, p.Secret()) {
		f.Preferences = append(f.Preferences, p)
	}
}

// AddNote adds n unless the secret scanner finds something in its text or
// files.
func (f *File) AddNote(item string, n Note) {
	if n.Files == nil {
		n.Files = []string{}
	}
	if f.clean(item, n.Secret()) {
		f.Notes = append(f.Notes, n)
	}
}

// Secret is why the scanner leaves p out, empty when it finds nothing.
func (p Preference) Secret() string { return Secret(p.Text) }

// Secret is why the scanner leaves n out, its text and files scanned
// together as memory.add scans them; empty when it finds nothing.
func (n Note) Secret() string {
	return Secret(strings.Join(append([]string{n.Text}, n.Files...), "\n"))
}

// Leave records item as left out for reason.
func (f *File) Leave(item, reason string) {
	f.LeftOut = append(f.LeftOut, LeftOut{Item: item, Reason: reason})
}

const (
	secretReason = "secret detected at "
	allowMarker  = "gitleaks:allow"
)

// Secret reports whether the scanner left l out.
func (l LeftOut) Secret() bool { return strings.HasPrefix(l.Reason, secretReason) }

// clean leaves item out when the scanner gave a reason.
func (f *File) clean(item, reason string) bool {
	if reason == "" {
		return true
	}
	f.Leave(item, reason)
	return false
}

// Secret is why the scanner leaves text out, empty when it finds nothing.
// It scans without a path, since gitleaks skips whole paths when given one,
// and without the text's own gitleaks:allow markers, which would make
// gitleaks skip the line they are on.
func Secret(text string) string {
	for strings.Contains(text, allowMarker) {
		text = strings.ReplaceAll(text, allowMarker, "")
	}
	hits := secretscan.Scan("", []byte(text))
	if len(hits) == 0 {
		return ""
	}
	return fmt.Sprintf("%s%s (%s)", secretReason, hits[0].Location, hits[0].Kind)
}

// TooLargeError refuses a file over MaxBytes and names its largest
// section.
type TooLargeError struct {
	Size, SectionSize int
	Section           string
	Others            []string
}

func (e *TooLargeError) Error() string {
	msg := fmt.Sprintf("the export is %d bytes, over the %d-byte limit; its largest section is %s, %d bytes", e.Size, MaxBytes, e.Section, e.SectionSize)
	if e.Section == SectionFiles {
		msg += "; leave it out by exporting without --agent-files and --agent-memory"
	} else if len(e.Others) > 0 {
		msg += "; leave it out with --only " + strings.Join(e.Others, ",")
	}
	return msg
}

// Encode writes f with two-space indent, or fails with a TooLargeError.
func (f *File) Encode() ([]byte, error) {
	b, err := encode(f)
	if err != nil {
		return nil, err
	}
	if len(b) <= MaxBytes {
		return b, nil
	}
	tooLarge := &TooLargeError{Size: len(b)}
	sections := map[string]any{SectionPreferences: f.Preferences, SectionNotes: f.Notes, SectionFiles: f.Files}
	var included []string
	for _, name := range append(slices.Clip(Sections), SectionFiles) {
		section, err := encode(sections[name])
		if err != nil {
			return nil, err
		}
		if string(section) == "null\n" {
			continue
		}
		included = append(included, name)
		if len(section) > tooLarge.SectionSize {
			tooLarge.Section, tooLarge.SectionSize = name, len(section)
		}
	}
	for _, name := range included {
		if name != tooLarge.Section && name != SectionFiles {
			tooLarge.Others = append(tooLarge.Others, name)
		}
	}
	return nil, tooLarge
}

func encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, fmt.Errorf("encode the export: %w", err)
	}
	return buf.Bytes(), nil
}
