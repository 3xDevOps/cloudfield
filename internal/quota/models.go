package quota

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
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

// modelScopedID begins the ID of a window from a model_scoped list.
const modelScopedID = "model_scoped_"

// modelScopedWindows reads a list of models' own limits as Claude Code's
// adapter names its fields. No sample shows the usage endpoint sends one, so
// an entry of another shape is ignored rather than fail the whole read.
func modelScopedWindows(raw json.RawMessage) []Window {
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	var windows []Window
	for i, entry := range entries {
		var scoped struct {
			DisplayName string `json:"display_name"`
			claudeWindowShape
		}
		if json.Unmarshal(entry, &scoped) != nil {
			continue
		}
		name := strings.TrimSpace(scoped.DisplayName)
		if name == "" || len(name) > maxModelName || strings.ContainsFunc(name, unicode.IsControl) {
			continue
		}
		if window, ok := scoped.window(modelScopedID+strconv.Itoa(i), name, name); ok {
			windows = append(windows, window)
		}
	}
	return windows
}

// ModelWindows are those of windows, not reset at now, that limit model
// alone. model is as a launch asks for it: an alias (opus) or an id
// (claude-opus-5-5[1m]). The words of both names must be the same, and a
// version in the window's must begin the one model names: "Fable 5" is for
// claude-fable-5-2, not claude-fable-4. A model that names no version is for
// the one the windows name, and for none where they name several, as nothing
// tells which of them it is.
func ModelWindows(windows []Window, model string, now time.Time) []Window {
	asked, askedVersion := modelName(model)
	if len(asked) == 0 {
		return nil
	}
	var own []Window
	var versions []string
	for _, window := range windows {
		words, version := modelName(window.Model)
		if !slices.Equal(words, asked) || window.ResetsAt != nil && !now.Before(*window.ResetsAt) {
			continue
		}
		if len(askedVersion) > 0 && (len(version) > len(askedVersion) || !slices.Equal(version, askedVersion[:len(version)])) {
			continue
		}
		own, versions = append(own, window), append(versions, strings.Join(version, "."))
	}
	if len(askedVersion) == 0 && len(slices.Compact(slices.Sorted(slices.Values(versions)))) > 1 {
		return nil
	}
	return own
}

// contextSuffix ends a model that asks for a longer context, as in opus[1m].
var contextSuffix = regexp.MustCompile(`\[[0-9]+m\]$`)

// modelName splits a model's name into its words, less "claude", and its
// version numbers. One with any other bracket has none.
func modelName(name string) (words, version []string) {
	name = contextSuffix.ReplaceAllString(strings.ToLower(name), "")
	if strings.ContainsAny(name, "[]") {
		return nil, nil
	}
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
