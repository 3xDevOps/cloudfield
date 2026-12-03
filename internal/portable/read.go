package portable

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
)

// Read parses a version 1 file, refusing it whole when it is over
// MaxBytes, is not one, names another version, or holds a key a known
// section does not have. It returns, sorted, the top-level keys it does
// not know: sections of a newer Cloudfield, left alone.
func Read(b []byte) (*File, []string, error) {
	if len(b) > MaxBytes {
		return nil, nil, fmt.Errorf("the file is %d bytes, over the %d-byte limit of an export file", len(b), MaxBytes)
	}
	var top map[string]json.RawMessage
	if err := strict(b, &top); err != nil {
		return nil, nil, fmt.Errorf("not a Cloudfield export file: %w", err)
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
	known := map[string]any{"format": nil, "version": nil, "exported_at": &f.ExportedAt, "server_version": &f.ServerVersion,
		"scan": &f.Scan, SectionPreferences: &f.Preferences, SectionNotes: &f.Notes, "left_out": &f.LeftOut, "never_included": &f.NeverIncluded}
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
		if err := strict(raw, dst); err != nil {
			return nil, nil, fmt.Errorf("the export file's %s: %w", key, err)
		}
	}
	slices.Sort(unknown)
	return &f, unknown, nil
}

func strict(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("data after the end of the JSON")
	}
	return nil
}
