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

// modelScopedID marks windows whose reset should not expire other models' readings.
const modelScopedID = "model_scoped_"

func claudeUsageWindows(fields map[string]json.RawMessage, now time.Time) []Window {
	var windows []Window
	models := make(map[string]int)
	add := func(w Window, ok bool) {
		if !ok {
			return
		}
		if w.Model == "" {
			windows = append(windows, w)
			return
		}
		if len(w.Model) > maxModelName || strings.ContainsFunc(w.Model, unicode.IsControl) {
			return
		}
		words, version := modelName(w.Model)
		key := strings.Join(words, " ") + ":" + strings.Join(version, ".")
		if len(words) == 0 {
			key = strings.ToLower(w.Model)
		}
		if i, found := models[key]; found {
			// A lower or expired duplicate must not hide an exhausted model.
			old := windows[i]
			replace := w.UsedPercent > old.UsedPercent
			if w.UsedPercent == old.UsedPercent {
				replace = old.ResetsAt == nil && w.ResetsAt != nil
			}
			if w.expired(now) != old.expired(now) {
				replace = old.expired(now)
			}
			if replace {
				windows[i] = w
			}
			return
		}
		models[key] = len(windows)
		windows = append(windows, w)
	}
	field := func(key, id, label, model string) {
		var shape claudeWindowShape
		if raw := fields[key]; len(raw) != 0 && json.Unmarshal(raw, &shape) == nil {
			add(shape.window(id, label, model))
		}
	}
	for _, item := range claudeWindows {
		field(item.id, item.id, item.label, item.model)
	}
	for _, alias := range []string{"fable_weekly", "fable_seven_day", "seven_day_fable"} {
		field(alias, modelScopedID+"fable", "7 days (Fable)", "Fable")
	}
	entries := func(key string) []json.RawMessage {
		var list []json.RawMessage
		if json.Unmarshal(fields[key], &list) != nil {
			return nil
		}
		return list
	}
	for i, entry := range entries("limits") {
		var limit struct {
			Kind  string `json:"kind"`
			Scope struct {
				Model struct {
					DisplayName string `json:"display_name"`
				} `json:"model"`
			} `json:"scope"`
			Percent  json.RawMessage `json:"percent"`
			ResetsAt json.RawMessage `json:"resets_at"`
		}
		if json.Unmarshal(entry, &limit) != nil || limit.Kind != "weekly_scoped" {
			continue
		}
		name := strings.TrimSpace(limit.Scope.Model.DisplayName)
		if name != "" {
			shape := claudeWindowShape{Utilization: limit.Percent, ResetsAt: limit.ResetsAt}
			add(shape.window(modelScopedID+"weekly_"+strconv.Itoa(i), "7 days ("+name+")", name))
		}
	}
	for i, entry := range entries("model_scoped") {
		var scoped struct {
			DisplayName string `json:"display_name"`
			claudeWindowShape
		}
		if json.Unmarshal(entry, &scoped) != nil {
			continue
		}
		name := strings.TrimSpace(scoped.DisplayName)
		if name != "" {
			add(scoped.window(modelScopedID+strconv.Itoa(i), name, name))
		}
	}
	return windows
}

func (w Window) expired(now time.Time) bool {
	return w.ResetsAt != nil && !now.Before(*w.ResetsAt)
}

// ModelWindows are those of windows, not reset at now, that limit model
// alone. model is as a launch asks for it: an alias (opus) or an id
// (claude-opus-5-5[1m]). The words of both names must be the same, and a
// version in the window's must begin the one model names: "Fable 5" is for
// claude-fable-5-2, not claude-fable-4. A model that names no version is for
// the only version reported, plus any limit on the whole family.
func ModelWindows(windows []Window, model string, now time.Time) []Window {
	asked, askedVersion := modelName(model)
	if len(asked) == 0 {
		return nil
	}
	var own []Window
	var versions []string
	for _, window := range windows {
		words, version := modelName(window.Model)
		if !slices.Equal(words, asked) || window.expired(now) {
			continue
		}
		if len(askedVersion) > 0 && (len(version) > len(askedVersion) || !slices.Equal(version, askedVersion[:len(version)])) {
			continue
		}
		own = append(own, window)
		if len(version) != 0 {
			versions = append(versions, strings.Join(version, "."))
		}
	}
	if len(askedVersion) == 0 && len(slices.Compact(slices.Sorted(slices.Values(versions)))) > 1 {
		own = slices.DeleteFunc(own, func(w Window) bool {
			_, version := modelName(w.Model)
			return len(version) > 0
		})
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
