package quota

import (
	"slices"
	"testing"
	"time"
)

func TestClaudeCreditNotes(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
		want         []string
	}{
		{"spent and balance", `"spend":{"used":{"amount_minor":1234,"currency":"USD","exponent":2},"cap":{"money":{"amount_minor":5000}},"balance":{"amount_minor":500},"percent":100}`, []string{"Usage credits spent: USD 12.34 of USD 50.00", "Usage credits balance: USD 5.00"}},
		{"only spent", `"spend":{"used":{"amount_minor":5,"currency":"KWD","exponent":3},"limit":null}`, []string{"Usage credits spent: KWD 0.005"}},
		{"numeric balance", `"spend":{"balance":5}`, []string{"Usage credits balance: USD 5.00"}},
		{"older response", `"extra_usage":{"used_credits":0,"monthly_limit":1500,"currency":"JPY","decimal_places":0}`, []string{"Usage credits spent: JPY 0 of JPY 1500"}},
		{"different currencies", `"spend":{"used":{"amount_minor":1234,"currency":"USD"},"limit":{"amount_minor":50,"currency":"EUR"}}`, []string{"Usage credits spent: USD 12.34"}},
		{"malformed", `"spend":{"used":{"amount_minor":123,"currency":"USD\n"},"balance":{"amount_minor":1,"exponent":300},"disabled_reason":"private"}`, nil},
		{"bad amount", `"spend":{"used":{"amount_minor":true},"balance":{"amount_minor":-100},"percent":99}`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseClaudeUsage([]byte(`{"seven_day":{"utilization":58},`+tc.fields+`}`), time.Now())
			if err != nil || !slices.Equal(got.creditNotes, tc.want) || len(got.windows) != 1 || got.windows[0].UsedPercent != 58 {
				t.Fatalf("usage = %+v, %v, want 58%% and %v", got, err, tc.want)
			}
		})
	}
	got, err := parseClaudeUsage([]byte(`{"spend":{"used":{"amount_minor":100},"limit":{"amount_minor":100}}}`), time.Now())
	if err != nil || len(got.windows) != 0 || len(got.creditNotes) != 1 {
		t.Fatalf("spend alone = %+v, %v, want a note and no plan windows", got, err)
	}
}
