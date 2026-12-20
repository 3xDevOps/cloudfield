package memstore

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Header is an entry's front matter, in the order it is rendered.
type Header struct {
	ID             string `yaml:"id"`
	Path           string `yaml:"path"`
	Kind           string `yaml:"kind"`
	Effect         string `yaml:"effect,omitempty"`
	Scope          string `yaml:"scope"`
	Share          string `yaml:"share"`
	State          string `yaml:"state"`
	WrittenBy      string `yaml:"written_by"`
	Source         string `yaml:"source"`
	Trust          string `yaml:"trust"`
	Confirmed      bool   `yaml:"confirmed"`
	TouchedPrivate bool   `yaml:"touched_private,omitempty"`
	SaidAt         string `yaml:"said_at,omitempty"`
	Reason         string `yaml:"reason,omitempty"`
	Until          string `yaml:"until,omitempty"`
	Supersedes     string `yaml:"supersedes,omitempty"`
	Version        int    `yaml:"version"`
}

// HeaderOf is e's front matter. An Assistant's reason is marked as its
// summary.
func HeaderOf(e Entry) Header {
	h := Header{
		ID: e.ID, Path: e.Path(), Kind: string(e.Kind), Effect: e.Effect, Scope: "all", Share: string(e.Share),
		State: string(e.State), WrittenBy: e.WrittenBy, Source: e.Source(), Trust: string(e.Trust),
		Confirmed: e.Confirmed, TouchedPrivate: e.TouchedPrivate, Reason: e.Reason, Supersedes: e.Supersedes, Version: e.Version,
	}
	if e.WorkspaceID != "" {
		h.Scope = "workspace:" + string(e.WorkspaceID)
	}
	if !e.SaidAt.IsZero() {
		h.SaidAt = e.SaidAt.UTC().Format(time.DateOnly)
	}
	if e.ReasonBy == ByAssistant && e.Reason != "" {
		h.Reason = e.Reason + " (the Assistant's summary)"
	}
	switch {
	case e.UntilEvent != nil:
		h.Until = e.UntilEvent.String()
	case !e.UntilAt.IsZero():
		h.Until = e.UntilAt.UTC().Format(time.DateOnly)
	}
	return h
}

// Render is e as a Markdown document: its front matter between --- lines,
// then the body.
func Render(e Entry) []byte {
	var b bytes.Buffer
	b.WriteString("---\n")
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	// A struct of strings, ints and bools always encodes.
	_ = enc.Encode(HeaderOf(e))
	_ = enc.Close()
	b.WriteString("---\n")
	b.WriteString(e.Body)
	return b.Bytes()
}

var errNoFrontMatter = errors.New("memstore: an entry starts with a --- line, its header and a closing --- line")

// Parse reads a document Render wrote, or one with an empty header.
// Unknown header keys, a missing closing --- and a body over 8 KiB are
// errors.
func Parse(b []byte) (Header, string, error) {
	s := string(b)
	rest, ok := strings.CutPrefix(s, "---\n")
	if !ok {
		return Header{}, "", errNoFrontMatter
	}
	var head, body string
	if after, empty := strings.CutPrefix(rest, "---\n"); empty {
		body = after
	} else if head, body, ok = strings.Cut(rest, "\n---\n"); !ok {
		return Header{}, "", errNoFrontMatter
	}
	if len(body) > MaxBody {
		return Header{}, "", &LimitError{Limit: LimitBody, Count: len(body)}
	}
	var h Header
	if head == "" {
		return h, body, nil
	}
	dec := yaml.NewDecoder(strings.NewReader(head))
	dec.KnownFields(true)
	if err := dec.Decode(&h); err != nil {
		return Header{}, "", fmt.Errorf("memstore: entry header: %w", err)
	}
	return h, body, nil
}
