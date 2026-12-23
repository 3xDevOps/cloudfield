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

// A scoped window's reset leaves the reading fresh for other launches.
// The original seven_day_opus field still expires the reading.
func TestAModelScopedResetDoesNotExpireTheReading(t *testing.T) {
	for _, tc := range []struct {
		name, expiring string
		status         string
	}{
		{"model_scoped", `"model_scoped":[{"display_name":"Fable 5","utilization":100,"resets_at":"2026-01-01T00:00:05Z"}]`, "ok"},
		{"weekly_scoped", `"limits":[{"kind":"weekly_scoped","scope":{"model":{"display_name":"Fable"}},"percent":100,"resets_at":"1767225605000"}]`, "ok"},
		{"fable_weekly", `"fable_weekly":{"utilization":100,"resets_at":1767225605}`, "ok"},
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
				if tc.status == "ok" {
					own := ModelWindows(rows[0].Windows, "fable", now)
					if (len(own) == 1) != (at == 0) {
						t.Fatalf("after %s, Fable windows = %+v", at, own)
					}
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
				t.Fatalf("%d fetches within the cache's life; want another only for seven_day_opus", fetches.Load())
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
		{"five hour with unknown reset", `{"five_hour":{"used_percentage":100,"resets_at":"unknown"},"seven_day":{"utilization":58}}`, []string{"five_hour|5 hours||100", "seven_day|7 days||58"}},
		{"five hour quoted", `{"five_hour":{"used_percentage":"100","resets_at":"2100000000000"},"seven_day":{"utilization":58}}`, []string{"five_hour|5 hours||100", "seven_day|7 days||58"}},
		{"weekly limits", `{"five_hour":false,"seven_day":{"used_percentage":42},"limits":[
			null, 1, {"kind":"weekly","percent":100,"scope":{"model":{"display_name":"Other"}}},
			{"kind":"weekly_scoped","scope":{"model":{"display_name":4}},"percent":100},
			{"kind":"weekly_scoped","scope":{"model":{"display_name":"bad\u0000name"}},"percent":100},
			{"kind":"weekly_scoped","scope":{"model":{"display_name":"  "}},"percent":100},
			{"kind":"weekly_scoped","scope":{"model":{"display_name":" Haiku "}},"percent":" 0.5 "},
			{"kind":"weekly_scoped","scope":{"model":{"display_name":"Fable"}},"percent":100,"is_active":false}
		]}`, []string{"seven_day|7 days||42", "model_scoped_weekly_6|7 days (Haiku)|Haiku|0.5", "model_scoped_weekly_7|7 days (Fable)|Fable|100"}},
		{"bad lists", `{"limits":"bad","model_scoped":true,"fable_weekly":{"used_percentage":0}}`, []string{"model_scoped_fable|7 days (Fable)|Fable|0"}},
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

func TestClaudeDuplicateWindows(t *testing.T) {
	now := time.Unix(2_000_000_000, 0)
	for _, tc := range []struct{ name, fields string }{
		{"first alias", `"fable_weekly":{"utilization":"100","used_percentage":3},"seven_day_fable":{"utilization":101}`},
		{"second alias", `"fable_weekly":{"utilization":9},"fable_seven_day":{"used_percentage":100}`},
		{"third alias", `"fable_weekly":[],"fable_seven_day":{"utilization":null},"seven_day_fable":{"utilization":0,"used_percentage":100}`},
		{"scoped and legacy", `"fable_weekly":{"utilization":4},"limits":[
			{"kind":"weekly_scoped","scope":{"model":{"display_name":"Fable"}},"percent":101},
			{"kind":"weekly_scoped","scope":{"model":{"display_name":"Fable"}},"percent":100,"resets_at":"not a date"},
			{"kind":"weekly_scoped","scope":{"model":{"display_name":"fable"}},"percent":18}],
			"model_scoped":[{"display_name":"Claude Fable","utilization":5}]`},
		{"expired duplicate", `"fable_weekly":{"utilization":100,"resets_at":1999999999},"seven_day_fable":{"utilization":100,"resets_at":2100000000000}`},
		{"legacy highest", `"model_scoped":[{"display_name":"Fable","utilization":100}],"limits":[
			{"kind":"weekly_scoped","scope":{"model":{"display_name":"Fable"}},"percent":"1"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseClaudeUsage([]byte("{"+tc.fields+"}"), now)
			if err != nil {
				t.Fatal(err)
			}
			own := ModelWindows(got.windows, "claude-fable-5", now)
			if len(got.windows) != 1 || len(own) != 1 || own[0].UsedPercent != 100 {
				t.Fatalf("want one exhausted Fable window, got %+v", got.windows)
			}
		})
	}
}

func TestClaudeVersionedLimits(t *testing.T) {
	now := time.Unix(2_000_000_000, 0)
	result, err := parseClaudeUsage([]byte(`{
		"limits":[
			{"kind":"weekly_scoped","scope":{"model":{"display_name":"Fable 5.1"}},"percent":100,"resets_at":1999999999},
			{"kind":"weekly_scoped","scope":{"model":{"display_name":"Claude Fable 5.1"}},"percent":10},
			{"kind":"weekly_scoped","scope":{"model":{"display_name":"Fable 5.2"}},"percent":"99.5"},
			{"kind":"weekly_scoped","scope":{"model":{"display_name":"Fable 5.3"}},"percent":"NaN"}
		]
	}`), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.windows) != 2 || result.windows[0].UsedPercent != 10 || result.windows[1].UsedPercent != 99.5 {
		t.Fatalf("want the two live versions, got %+v", result.windows)
	}
	if own := ModelWindows(result.windows, "claude-fable-5-2", now); len(own) != 1 || own[0].UsedPercent != 99.5 {
		t.Fatalf("want only the exhausted version, got %+v", own)
	}
}

func TestClaudeResets(t *testing.T) {
	result, err := parseClaudeUsage([]byte(`{"seven_day":{"used_percentage":"98.5","resets_at":"2100000000125"}}`), time.Unix(2_000_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.windows) != 1 || result.windows[0].ID != "seven_day" || result.windows[0].UsedPercent != 98.5 ||
		result.windows[0].ResetsAt == nil || result.windows[0].ResetsAt.UnixMilli() != 2_100_000_000_125 {
		t.Fatalf("weekly reading without five_hour = %+v", result.windows)
	}
	for _, raw := range []string{`2100000000.125`, `"2100000000.125"`, `2100000000125`, `" 2100000000125 "`, `"2036-07-18T13:20:00.125Z"`} {
		got := claudeReset(json.RawMessage(raw))
		if got == nil || got.UnixMilli() != 2_100_000_000_125 {
			t.Errorf("reset %s = %v", raw, got)
		}
	}
	for _, raw := range []string{`null`, `false`, `0`, `-1`, `"NaN"`, `"Inf"`, `"1e999"`, `253402300800000`, `1e60`, `"9999-12-31T23:59:59-05:00"`} {
		if got := claudeReset(json.RawMessage(raw)); got != nil {
			t.Errorf("reset %s = %v, want nil", raw, got)
		}
	}
}
