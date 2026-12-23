package quota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type claudeWindowShape struct {
	Utilization    json.RawMessage `json:"utilization"`
	UsedPercentage json.RawMessage `json:"used_percentage"`
	ResetsAt       json.RawMessage `json:"resets_at"`
}

// window is s as a Window, or false when s holds no valid percentage.
func (s claudeWindowShape) window(id, label, model string) (Window, bool) {
	used, ok := parsePercentage(unquoteClaudeValue(s.Utilization))
	if other, valid := parsePercentage(unquoteClaudeValue(s.UsedPercentage)); valid && (!ok || other > used) {
		used, ok = other, true
	}
	if !ok {
		return Window{}, false
	}
	return Window{ID: id, Label: label, Model: model, UsedPercent: used, ResetsAt: claudeReset(s.ResetsAt)}, true
}

func unquoteClaudeValue(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || raw[0] != '"' {
		return raw
	}
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return nil
	}
	return json.RawMessage(strings.TrimSpace(text))
}

func claudeReset(raw json.RawMessage) *time.Time {
	value := unquoteClaudeValue(raw)
	if len(value) == 0 {
		return nil
	}
	var epoch float64
	if json.Unmarshal(value, &epoch) != nil {
		reset, err := time.Parse(time.RFC3339Nano, string(value))
		if err != nil || reset.UTC().Year() < 1 || reset.UTC().Year() > 9999 {
			return nil
		}
		return pointerTime(reset)
	}
	// Ten-digit epochs are seconds. Bound milliseconds before converting
	// to int64 so the UTC year can always be marshaled back to JSON.
	if epoch < 1e10 {
		epoch *= 1000
	}
	if epoch < 1 || epoch >= 253_402_300_800_000 {
		return nil
	}
	return pointerTime(time.UnixMilli(int64(epoch)).UTC())
}

type codexUsageShape struct {
	PlanType  string `json:"plan_type"`
	RateLimit *struct {
		PrimaryWindow   *codexWindowShape `json:"primary_window"`
		SecondaryWindow *codexWindowShape `json:"secondary_window"`
	} `json:"rate_limit"`
}

type codexWindowShape struct {
	UsedPercent        json.RawMessage `json:"used_percent"`
	LimitWindowSeconds json.RawMessage `json:"limit_window_seconds"`
	ResetAt            json.RawMessage `json:"reset_at"`
}

func fetchClaude(ctx context.Context, token string) (usageResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, claudeUsageEndpoint, nil)
	if err != nil {
		return usageResult{}, errors.New("could not create Claude usage request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("User-Agent", "claude-code/2.1.0")
	resp, err := usageHTTPClient.Do(req)
	if err != nil {
		return usageResult{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_, _ = readResponse(resp)
		return usageResult{}, safeHTTPError(resp.StatusCode, resp.Header, time.Now().UTC())
	}
	body, err := readResponse(resp)
	if err != nil {
		return usageResult{}, &responseError{reason: "Claude usage response could not be read"}
	}
	return parseClaudeUsage(body, time.Now())
}

func parseClaudeUsage(body []byte, now time.Time) (usageResult, error) {
	var fields map[string]json.RawMessage
	if err := parseJSON(body, &fields); err != nil {
		return usageResult{}, &responseError{reason: "Claude usage response is malformed"}
	}
	windows := claudeUsageWindows(fields, now)
	notes, balance := claudeCreditNotes(fields)
	if len(windows) == 0 && len(notes) == 0 {
		return usageResult{}, &responseError{reason: "Claude usage response contained no valid windows"}
	}
	return usageResult{windows: windows, creditNotes: notes, balance: balance}, nil
}

func fetchCodex(ctx context.Context, token, accountID string) (usageResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, codexUsageEndpoint, nil)
	if err != nil {
		return usageResult{}, errors.New("could not create Codex usage request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("ChatGPT-Account-Id", accountID)
	req.Header.Set("User-Agent", "codex-cli")
	req.Header.Set("OpenAI-Beta", "codex-1")
	req.Header.Set("originator", "Codex Desktop")
	resp, err := usageHTTPClient.Do(req)
	if err != nil {
		return usageResult{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_, _ = readResponse(resp)
		return usageResult{}, safeHTTPError(resp.StatusCode, resp.Header, time.Now().UTC())
	}
	body, err := readResponse(resp)
	if err != nil {
		return usageResult{}, &responseError{reason: "Codex usage response could not be read"}
	}
	var shape codexUsageShape
	if err := parseJSON(body, &shape); err != nil {
		return usageResult{}, &responseError{reason: "Codex usage response is malformed"}
	}
	if shape.RateLimit == nil {
		return usageResult{}, &responseError{reason: "Codex usage response contained no rate limits"}
	}
	windows := make([]Window, 0, 2)
	for _, item := range []struct {
		id     string
		label  string
		window *codexWindowShape
	}{
		{"primary", "Primary", shape.RateLimit.PrimaryWindow},
		{"secondary", "Secondary", shape.RateLimit.SecondaryWindow},
	} {
		id, label, window := item.id, item.label, item.window
		if window == nil {
			continue
		}
		used, ok := parsePercentage(window.UsedPercent)
		if !ok {
			continue
		}
		var seconds int64
		if err := json.Unmarshal(window.LimitWindowSeconds, &seconds); err == nil && seconds > 0 {
			label = windowDurationLabel(seconds)
		}
		reset, hasReset := parseTime(window.ResetAt)
		var resetPtr *time.Time
		if hasReset {
			resetPtr = &reset
		}
		windows = append(windows, Window{ID: id, Label: label, UsedPercent: used, ResetsAt: resetPtr})
	}
	if len(windows) == 0 {
		return usageResult{}, &responseError{reason: "Codex usage response contained no valid windows"}
	}
	return usageResult{windows: windows, plan: shape.PlanType}, nil
}

func windowDurationLabel(seconds int64) string {
	for _, unit := range []struct {
		seconds int64
		name    string
	}{
		{86400, "day"},
		{3600, "hour"},
		{60, "minute"},
	} {
		if seconds%unit.seconds == 0 {
			count := seconds / unit.seconds
			if count == 1 {
				return "1 " + unit.name
			}
			return fmt.Sprintf("%d %ss", count, unit.name)
		}
	}
	if seconds == 1 {
		return "1 second"
	}
	return fmt.Sprintf("%d seconds", seconds)
}

func parsePercentage(raw json.RawMessage) (float64, bool) {
	if len(raw) == 0 || rawIsNull(raw) {
		return 0, false
	}
	var number float64
	if err := json.Unmarshal(raw, &number); err != nil || number < 0 || number > 100 {
		return 0, false
	}
	return number, true
}

func parseTime(raw json.RawMessage) (time.Time, bool) {
	if len(raw) == 0 || rawIsNull(raw) {
		return time.Time{}, false
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil && strings.TrimSpace(text) != "" {
		parsed, err := time.Parse(time.RFC3339Nano, text)
		if err == nil {
			return parsed.UTC(), true
		}
	}
	var number float64
	if err := json.Unmarshal(raw, &number); err == nil && number > 0 {
		return time.Unix(int64(number), 0).UTC(), true
	}
	return time.Time{}, false
}
