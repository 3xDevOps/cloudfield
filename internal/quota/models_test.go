package quota

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
)

// The dashboard matches the same names (web/src/routes/settings/usage.test.tsx).
func TestWindowFor(t *testing.T) {
	raw, err := os.ReadFile("testdata/model_windows.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Window, Model string
		For           bool
	}
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		if got := (Window{Model: tc.Window}).For(tc.Model); got != tc.For {
			t.Errorf("a %q window is for model %q = %v; want %v", tc.Window, tc.Model, got, tc.For)
		}
	}
}

func TestHasModelWindow(t *testing.T) {
	for _, tc := range []struct {
		agent, model string
		want         bool
	}{
		{"claude", "opus", true}, {"claude", "claude-sonnet-5-5", true},
		{"claude", "fable", false}, {"claude", "", false}, {"codex", "opus", false},
	} {
		if got := HasModelWindow(tc.agent, tc.model); got != tc.want {
			t.Errorf("HasModelWindow(%s, %q) = %v; want %v", tc.agent, tc.model, got, tc.want)
		}
	}
}

// model_scoped is a stand-in answer: its keys are those Claude Code's adapter
// reads, and no sample of the endpoint itself shows it sends them.
func TestFetchClaudeReadsEachModelsWindow(t *testing.T) {
	const opus = `"five_hour":{"utilization":12},"seven_day_opus":{"utilization":97,"resets_at":"2100-01-01T00:00:00Z"},"seven_day_sonnet":null`
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"its own fields", `{` + opus + `}`, []string{"five_hour|5 hours||12", "seven_day_opus|7 days (Opus)|Opus|97"}},
		{"a model_scoped list", `{` + opus + `,"model_scoped":[{"display_name":"Fable 5","utilization":100,"resets_at":"2100-01-01T00:00:00Z"},{"display_name":" Haiku ","utilization":3,"resets_at":null}]}`,
			[]string{"five_hour|5 hours||12", "seven_day_opus|7 days (Opus)|Opus|97", "model_scoped_0|Fable 5|Fable 5|100", "model_scoped_1|Haiku|Haiku|3"}},
		{"entries with no name or figure", `{` + opus + `,"model_scoped":[{"utilization":100},{"display_name":"Fable 5"},{"display_name":"a\u001b[31m","utilization":1},{"display_name":"` + strings.Repeat("a", 65) + `","utilization":1}]}`,
			[]string{"five_hour|5 hours||12", "seven_day_opus|7 days (Opus)|Opus|97"}},
		{"a list of another shape", `{` + opus + `,"model_scoped":{"fable":1}}`, []string{"five_hour|5 hours||12", "seven_day_opus|7 days (Opus)|Opus|97"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := usageHTTPClient.Transport
			usageHTTPClient.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return fixtureResponse(tc.body), nil })
			t.Cleanup(func() { usageHTTPClient.Transport = old })
			result, err := fetchClaude(t.Context(), "test-token")
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, w := range result.windows {
				used, _ := json.Marshal(w.UsedPercent)
				got = append(got, strings.Join([]string{w.ID, w.Label, w.Model, string(used)}, "|"))
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("windows = %q; want %q", got, tc.want)
			}
		})
	}
}
