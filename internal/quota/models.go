package quota

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// claudeWindows are the windows Claude's usage answer names, by field. One
// with a model is that model's own limit.
var claudeWindows = []struct{ id, label, model string }{
	{"five_hour", "5 hours", ""},
	{"seven_day", "7 days", ""},
	{"seven_day_sonnet", "7 days (Sonnet)", "Sonnet"},
	{"seven_day_opus", "7 days (Opus)", "Opus"},
}

// maxModelName bounds a display name taken from a usage answer.
const maxModelName = 64

// modelScopedWindows reads a list of models' own limits as Claude Code's
// adapter names its fields. No sample shows the usage endpoint sends one, so
// a list of another shape is ignored rather than fail the whole read.
func modelScopedWindows(raw json.RawMessage) []Window {
	var scoped []struct {
		DisplayName string `json:"display_name"`
		claudeWindowShape
	}
	if json.Unmarshal(raw, &scoped) != nil {
		return nil
	}
	var windows []Window
	for i, entry := range scoped {
		name := strings.TrimSpace(entry.DisplayName)
		if name == "" || len(name) > maxModelName || strings.ContainsFunc(name, unicode.IsControl) {
			continue
		}
		if window, ok := entry.window(fmt.Sprintf("model_scoped_%d", i), name, name); ok {
			windows = append(windows, window)
		}
	}
	return windows
}

// For reports whether w is the usage limit of model alone. model is as a
// launch asks for it: an alias (opus) or an id (claude-opus-5-5[1m]). The
// words of both names must be the same, and a version in w's must begin the
// one model names, if it names one: "Fable 5" is for fable and
// claude-fable-5-2, not claude-fable-4.
func (w Window) For(model string) bool {
	words, version := modelName(w.Model)
	asked, askedVersion := modelName(model)
	return len(words) > 0 && slices.Equal(words, asked) &&
		(len(askedVersion) == 0 || len(version) <= len(askedVersion) && slices.Equal(version, askedVersion[:len(version)]))
}

// modelName splits a model's name into its words, less "claude", and its
// version numbers.
func modelName(name string) (words, version []string) {
	name, _, _ = strings.Cut(strings.ToLower(name), "[")
	for _, part := range strings.FieldsFunc(name, func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') }) {
		switch {
		case part == "claude":
		case strings.Trim(part, "0123456789") == "":
			version = append(version, part)
		default:
			words = append(words, part)
		}
	}
	return words, version
}

// HasModelWindow reports whether agent's usage answer has a field for the
// limit of model alone.
func HasModelWindow(agent, model string) bool {
	return agent == "claude" && slices.ContainsFunc(claudeWindows, func(w struct{ id, label, model string }) bool {
		return Window{Model: w.model}.For(model)
	})
}
