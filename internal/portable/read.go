package portable

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The most items a section of a real export can hold: MaxBytes over the
// fewest bytes Encode spends on one (a one-character text, the shortest
// kind and scope, an empty agent file), 78 for a preference, 153 for a
// note and 184 for a file.
const (
	MaxPreferenceItems = MaxBytes / 78
	MaxNoteItems       = MaxBytes / 153
	MaxFileItems       = MaxBytes / 184
)

// Read parses a version 1 file, refusing it whole when it is over
// MaxBytes, is not valid UTF-8, escapes half a UTF-16 surrogate pair, is
// not one, names another version, holds more items than an export can, or
// holds, in a section it reads, a key that section does not have, a key
// twice, or a key not spelled exactly as Encode writes it. It returns,
// sorted, the top-level keys it does not know: sections of a newer
// Cloudfield, left alone, and the recipe unless recipe is set, which a
// client that shows no recipe leaves unset. An error never quotes the file.
func Read(b []byte, recipe bool) (*File, []string, error) {
	if len(b) > MaxBytes {
		return nil, nil, fmt.Errorf("the file is %d bytes, over the %d-byte limit of an export file", len(b), MaxBytes)
	}
	if !utf8.Valid(b) {
		return nil, nil, errors.New("not a Cloudfield export file: it is not valid UTF-8")
	}
	if at := loneSurrogate(b); at >= 0 {
		return nil, nil, fmt.Errorf("not a Cloudfield export file: an escaped UTF-16 surrogate without its pair at byte %d", at)
	}
	var top map[string]json.RawMessage
	if err := strict(b, &top); err != nil {
		return nil, nil, fmt.Errorf("not a Cloudfield export file: %w", err)
	}
	if key, at := repeatedKey(b); at >= 0 {
		if !slices.Contains(topKeys, key) {
			return nil, nil, fmt.Errorf("the export file holds a key twice, before byte %d", at)
		}
		return nil, nil, fmt.Errorf("the export file holds its %s twice, before byte %d", key, at)
	}
	var f File
	if err := json.Unmarshal(top["format"], &f.Format); err != nil || f.Format != Format {
		return nil, nil, fmt.Errorf("not a Cloudfield export file: its format is not %q", Format)
	}
	if _, ok := top["version"]; !ok {
		return nil, nil, errors.New("the export file names no version")
	}
	if err := json.Unmarshal(top["version"], &f.Version); err != nil {
		return nil, nil, errors.New("the export file's version is not a whole number")
	}
	if f.Version != Version {
		return nil, nil, fmt.Errorf("the export file is version %d; this Cloudfield reads version %d, and a newer one may read it", f.Version, Version)
	}
	for key, most := range map[string]int{SectionPreferences: MaxPreferenceItems, SectionNotes: MaxNoteItems, SectionFiles: MaxFileItems} {
		if n := items(top[key], most); n > most {
			return nil, nil, fmt.Errorf("the export file's %s hold more than %d items, more than an export file can", key, most)
		}
	}
	known := map[string]any{"format": nil, "version": nil, "exported_at": &f.ExportedAt, "server_version": &f.ServerVersion,
		"scan": &f.Scan, SectionPreferences: &f.Preferences, SectionNotes: &f.Notes, SectionFiles: &f.Files, SectionRecipe: &f.Recipe, "left_out": &f.LeftOut, "never_included": &f.NeverIncluded}
	if !recipe {
		delete(known, SectionRecipe)
	}
	var unknown []string
	for key, raw := range top {
		dst, ok := known[key]
		if !ok {
			unknown = append(unknown, key)
			continue
		}
		if dst == nil {
			continue
		}
		if err := plainKeys(raw); err != nil {
			return nil, nil, fmt.Errorf("the export file's %s: %w", key, err)
		}
		if err := strict(raw, dst); err != nil {
			return nil, nil, fmt.Errorf("the export file's %s: %w", key, err)
		}
	}
	if err := errors.Join(checkFiles(f.Files), checkRecipe(f.Recipe)); err != nil {
		return nil, nil, err
	}
	slices.Sort(unknown)
	return &f, unknown, nil
}

// topKeys are the top-level keys a version 1 file may hold; an error names
// only these, never a key from the file.
var topKeys = []string{"format", "version", "exported_at", "server_version", "scan", SectionPreferences, SectionNotes, SectionFiles, SectionRecipe, "left_out", "never_included"}

// repeatedKey is a top-level key b holds twice and the offset just past
// its second copy, or -1. Decoding into a map keeps the last copy, while a
// person reading the file sees the first.
func repeatedKey(b []byte) (string, int64) {
	dec := json.NewDecoder(bytes.NewReader(b))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return "", -1
	}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok {
			return "", -1
		}
		if seen[key] {
			return key, dec.InputOffset()
		}
		seen[key] = true
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			return "", -1
		}
	}
	return "", -1
}

// loneSurrogate is the offset of a \u escape of a UTF-16 surrogate that is
// not half of a pair, or -1. Go reads one as U+FFFD and JavaScript keeps
// it, so two workspace names a browser tells apart would be one here.
func loneSurrogate(b []byte) int {
	escaped := func(at int) rune {
		if at+6 > len(b) || b[at] != '\\' || b[at+1] != 'u' {
			return -1
		}
		r, err := strconv.ParseUint(string(b[at+2:at+6]), 16, 16)
		if err != nil {
			return -1
		}
		return rune(r)
	}
	for i := 0; i < len(b); i++ {
		if b[i] != '\\' {
			continue
		}
		r := escaped(i)
		switch {
		case r >= 0xd800 && r < 0xdc00:
			if low := escaped(i + 6); low < 0xdc00 || low >= 0xe000 {
				return i
			}
			i += 11
		case r >= 0xdc00 && r < 0xe000:
			return i
		case r >= 0:
			i += 5
		default:
			i++
		}
	}
	return -1
}

// items counts the elements of a JSON array, stopping past most; anything
// else counts as none and is left to the strict decode.
func items(raw json.RawMessage, most int) int {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
		return 0
	}
	n := 0
	for ; dec.More() && n <= most; n++ {
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			return 0
		}
	}
	return n
}

// plainKeys refuses an object in raw with a key twice or a key that is not
// lowercase ASCII, as every key Encode writes is. encoding/json matches a
// struct field's key ignoring case, so {"workspace":"q","WORKSPACE":"b"}
// reads as b here and as q to a JavaScript reader; this refuses both.
func plainKeys(raw json.RawMessage) error {
	type frame struct {
		object, wantKey bool
		seen            map[string]bool
	}
	var stack []*frame
	dec := json.NewDecoder(bytes.NewReader(raw))
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return nil // strict reports it with its offset
		}
		var top *frame
		if len(stack) > 0 {
			top = stack[len(stack)-1]
		}
		if key, ok := tok.(string); ok && top != nil && top.object && top.wantKey {
			if top.seen[key] || strings.IndexFunc(key, func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' }) >= 0 {
				return fmt.Errorf("a key twice, or a key not written as cloudfield export writes it, before byte %d", dec.InputOffset())
			}
			top.seen[key], top.wantKey = true, false
			continue
		}
		switch tok {
		case json.Delim('{'):
			stack = append(stack, &frame{object: true, wantKey: true, seen: map[string]bool{}})
			continue
		case json.Delim('['):
			stack = append(stack, &frame{})
			continue
		case json.Delim('}'), json.Delim(']'):
			stack = stack[:len(stack)-1]
		}
		if len(stack) > 0 && stack[len(stack)-1].object {
			stack[len(stack)-1].wantKey = true
		}
	}
}

// strict decodes b into v, refusing unknown keys and trailing data. Its
// errors name a field or a byte offset within b, never a value or key from
// it.
func strict(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var syntax *json.SyntaxError
		var typ *json.UnmarshalTypeError
		switch {
		case errors.As(err, &syntax):
			return fmt.Errorf("not valid JSON at byte %d", syntax.Offset)
		case errors.As(err, &typ):
			return fmt.Errorf("%s has the wrong type at byte %d", typ.Field[strings.LastIndex(typ.Field, ".")+1:], typ.Offset)
		case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
			return errors.New("the JSON ends early")
		}
		return fmt.Errorf("a key it does not have, or a value it cannot read, before byte %d", dec.InputOffset())
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("data after the end of the JSON")
	}
	return nil
}
