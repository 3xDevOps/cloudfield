package quota

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The dashboard matches the same names (web/src/routes/settings/usage.test.tsx).
func TestModelWindows(t *testing.T) {
	raw, err := os.ReadFile("testdata/model_windows.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Windows []string
		Model   string
		Counts  []string
	}
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, tc := range cases {
		var windows []Window
		for _, name := range tc.Windows {
			windows = append(windows, Window{Model: name})
		}
		got := []string{}
		for _, w := range ModelWindows(windows, tc.Model, now) {
			got = append(got, w.Model)
		}
		if !slices.Equal(got, tc.Counts) {
			t.Errorf("of windows %q, %q count for model %q; want %q", tc.Windows, got, tc.Model, tc.Counts)
		}
	}
	past, ahead := now.Add(-time.Minute), now.Add(time.Hour)
	if got := ModelWindows([]Window{{Model: "Fable 5.1", ResetsAt: &past}, {Model: "Fable 5.2", ResetsAt: &ahead}}, "fable", now); len(got) != 1 || got[0].Model != "Fable 5.2" {
		t.Errorf("with one window reset, %+v count for fable; want the other", got)
	}
}

// A model_scoped window's reset leaves the reading as it is for every other
// launch: neither stale nor read again. A window the answer names by field
// still ends it, a model's week included.
func TestAModelScopedResetDoesNotExpireTheReading(t *testing.T) {
	for _, tc := range []struct {
		name, expiring string
		status         string
	}{
		{"model_scoped", `"model_scoped":[{"display_name":"Fable 5","utilization":100,"resets_at":"2026-01-01T00:00:05Z"}]`, "ok"},
		{"seven_day_opus", `"seven_day_opus":{"utilization":100,"resets_at":"2026-01-01T00:00:05Z"}`, "stale"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			homes, member := fixtureHomes(t, `{"claudeAiOauth":{"accessToken":"test-access","expiresAt":4102444800000,"scopes":["user:inference"]}}`, ``)
			var fetches atomic.Int64
			old := usageHTTPClient.Transport
			usageHTTPClient.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
				fetches.Add(1)
				return fixtureResponse(`{"five_hour":{"utilization":97,"resets_at":"2026-01-01T04:00:00Z"},` + tc.expiring + `}`), nil
			})
			t.Cleanup(func() { usageHTTPClient.Transport = old })
			service := New(homes, nil)
			now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			service.now = func() time.Time { return now }
			for _, at := range []time.Duration{0, 8 * time.Second} {
				now = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(at)
				rows, err := service.Read(t.Context(), member, false)
				if err != nil {
					t.Fatal(err)
				}
				want := "ok"
				if at > 0 {
					want = tc.status
				}
				if rows[0].Status != want || fetches.Load() != 1 {
					t.Fatalf("after %s the reading is %s (%s) with %d fetches; want %s with one", at, rows[0].Status, rows[0].Error, fetches.Load(), want)
				}
			}
			now = now.Add(12 * time.Second)
			if _, err := service.Read(t.Context(), member, false); err != nil {
				t.Fatal(err)
			}
			if again := fetches.Load() > 1; again != (tc.status == "stale") {
				t.Fatalf("%d fetches within the cache's life; want another only for a window named by field", fetches.Load())
			}
		})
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
		{"entries with no name or figure", `{` + opus + `,"model_scoped":[{"utilization":100},{"display_name":"Fable 5"},{"display_name":"a\u001b[31m","utilization":1},{"display_name":7,"utilization":1},"Fable 5",{"display_name":"` + strings.Repeat("a", 65) + `","utilization":1},{"display_name":"Haiku","utilization":4}]}`,
			[]string{"five_hour|5 hours||12", "seven_day_opus|7 days (Opus)|Opus|97", "model_scoped_6|Haiku|Haiku|4"}},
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
