package fallback

import (
	"context"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/quota"
)

type usageRow quota.Provider

func (u usageRow) Read(context.Context, domain.MemberID, bool) ([]quota.Provider, error) {
	return []quota.Provider{quota.Provider(u)}, nil
}

// A login's credits state is what its sessions reported, dropped once a
// usage read made after the report shows the login below its limit.
func TestReadCredits(t *testing.T) {
	now := time.Now()
	at := now.Add(-10 * time.Minute)
	until := at.Add(runOutFor)
	read := func(checked time.Time, status string, windows ...quota.Window) QuotaReader {
		return usageRow{Provider: "claude", Status: status, CheckedAt: checked, Windows: windows}
	}
	window := func(id string, used float64) quota.Window { return quota.Window{ID: id, UsedPercent: used} }
	reset := now.Add(-time.Minute)
	refused := func(a domain.Account) { NoteRunOut(a, "claude", at) }
	using := func(a domain.Account) { NoteCredits(a, "claude", true, at) }
	for _, tc := range []struct {
		name    string
		reports []func(domain.Account)
		usage   QuotaReader
		off     bool
		want    Credits
	}{
		{"nothing reported", nil, read(now, "ok", window("five_hour", 100)), false, Credits{}},
		{"refused at the limit", []func(domain.Account){refused}, read(now, "ok", window("five_hour", 100)), false, Credits{RefusedUntil: until}},
		{"refused, switch off", []func(domain.Account){refused}, read(now, "ok", window("five_hour", 100)), true, Credits{}},
		{"refused, back below the limit", []func(domain.Account){refused}, read(now, "ok", window("five_hour", 10)), false, Credits{}},
		{"refused, usage unreadable", []func(domain.Account){refused}, read(now, "error"), false, Credits{RefusedUntil: until}},
		{"refused, expired", []func(domain.Account){func(a domain.Account) { NoteRunOut(a, "claude", now.Add(-runOutFor)) }}, read(now, "ok", window("five_hour", 100)), false, Credits{}},
		{"using, switch off", []func(domain.Account){using}, read(now, "ok", window("five_hour", 100)), true, Credits{UsingAt: at}},
		{"using, then on the plan", []func(domain.Account){using, func(a domain.Account) { NoteCredits(a, "claude", false, now) }}, read(now, "ok", window("five_hour", 100)), false, Credits{}},
		{"using, below the limit since", []func(domain.Account){using}, read(now, "ok", window("five_hour", 10)), false, Credits{}},
		{"using, window reset since", []func(domain.Account){using}, read(now, "ok", quota.Window{ID: "five_hour", UsedPercent: 100, ResetsAt: &reset}), false, Credits{}},
		{"using, usage read before the report", []func(domain.Account){using}, read(at.Add(-time.Minute), "ok", window("five_hour", 90)), false, Credits{UsingAt: at}},
		{"using past a model's weekly window", []func(domain.Account){using}, read(now, "ok", window("five_hour", 10), window("seven_day_opus", 100)), false, Credits{UsingAt: at}},
		{"using, usage unreadable", []func(domain.Account){using}, nil, false, Credits{UsingAt: at}},
		{"using, then refused", []func(domain.Account){using, refused}, read(now, "ok", window("five_hour", 100)), false, Credits{RefusedUntil: until}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := domain.Account{Member: "mem_credits"}
			t.Cleanup(func() {
				ForgetRunOuts(account.Member, "claude")
				NoteCredits(account, "claude", false, now)
			})
			for _, report := range tc.reports {
				report(account)
			}
			if got := ReadCredits(t.Context(), tc.usage, account, "claude", !tc.off); got != tc.want {
				t.Fatalf("credits = %+v; want %+v", got, tc.want)
			}
		})
	}
}
