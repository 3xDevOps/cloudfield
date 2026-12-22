package fallback

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/quota"
)

// cachedRow keeps one usage read, and fails every read of the vendor.
type cachedRow quota.Provider

func (c cachedRow) Read(context.Context, domain.MemberID, bool) ([]quota.Provider, error) {
	return nil, errors.New("read the vendor")
}

func (c cachedRow) Cached(domain.Account) []quota.Provider {
	return []quota.Provider{quota.Provider(c)}
}

// A login's credits state is what its sessions reported, dropped once a
// usage read made after the report shows the login below its limit.
func TestReadCredits(t *testing.T) {
	now := time.Now()
	at := now.Add(-10 * time.Minute)
	until := at.Add(runOutFor)
	read := func(checked time.Time, windows ...quota.Window) QuotaReader {
		return cachedRow{Provider: "claude", Status: "ok", CheckedAt: checked, Windows: windows}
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
		{"nothing reported", nil, read(now, window("five_hour", 100)), false, Credits{}},
		{"refused at the limit", []func(domain.Account){refused}, read(now, window("five_hour", 100)), false, Credits{RefusedUntil: until}},
		{"refused, switch off", []func(domain.Account){refused}, read(now, window("five_hour", 100)), true, Credits{}},
		{"refused, back below the limit", []func(domain.Account){refused}, read(now, window("five_hour", 10)), false, Credits{}},
		{"refused, a model's window at its limit", []func(domain.Account){refused}, read(now, window("five_hour", 10), window("seven_day_opus", 100)), false, Credits{RefusedUntil: until}},
		{"refused, a model's window reset since", []func(domain.Account){refused}, read(now, window("five_hour", 10), quota.Window{ID: "seven_day_opus", UsedPercent: 100, ResetsAt: &reset}), false, Credits{}},
		{"refused, back below the limit until a read failed", []func(domain.Account){refused}, cachedRow{Provider: "claude", Status: "stale", CheckedAt: now, Windows: []quota.Window{window("five_hour", 10)}}, false, Credits{RefusedUntil: until}},
		{"refused, usage read before", []func(domain.Account){refused}, read(at.Add(-time.Minute), window("five_hour", 90)), false, Credits{RefusedUntil: until}},
		{"refused, no usage read", []func(domain.Account){refused}, usageByLogin{}, false, Credits{RefusedUntil: until}},
		{"refused, expired", []func(domain.Account){func(a domain.Account) { NoteRunOut(a, "claude", now.Add(-runOutFor)) }}, read(now, window("five_hour", 100)), false, Credits{}},
		{"using, switch off", []func(domain.Account){using}, read(now, window("five_hour", 100)), true, Credits{UsingAt: at}},
		{"using, then on the plan", []func(domain.Account){using, func(a domain.Account) { NoteCredits(a, "claude", false, now) }}, read(now, window("five_hour", 100)), false, Credits{}},
		{"using, below the limit since", []func(domain.Account){using}, read(now, window("five_hour", 10)), false, Credits{}},
		{"using, window reset since", []func(domain.Account){using}, read(now, quota.Window{ID: "five_hour", UsedPercent: 100, ResetsAt: &reset}), false, Credits{}},
		{"using, usage read before", []func(domain.Account){using}, read(at.Add(-time.Minute), window("five_hour", 90)), false, Credits{UsingAt: at}},
		{"using past a model's weekly window", []func(domain.Account){using}, read(now, window("five_hour", 10), window("seven_day_opus", 100)), false, Credits{UsingAt: at}},
		{"using, no usage read", []func(domain.Account){using}, usageByLogin{}, false, Credits{UsingAt: at}},
		{"using, then refused", []func(domain.Account){using, refused}, read(now, window("five_hour", 100)), false, Credits{RefusedUntil: until}},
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
			if got := ReadCredits(tc.usage, account, "claude", !tc.off); got != tc.want {
				t.Fatalf("credits = %+v; want %+v", got, tc.want)
			}
		})
	}
}

// A usage read below the limit ends a report for good: neither an
// unreadable login nor one back at its limit shows it again. A report newer
// than the read stands.
func TestAReadBelowTheLimitEndsACreditsReport(t *testing.T) {
	account := domain.Account{Member: "mem_retired"}
	at := time.Now().Add(-10 * time.Minute)
	row := func(used float64, checked time.Time) quota.Provider {
		return quota.Provider{Provider: "claude", Status: "ok", CheckedAt: checked, Windows: []quota.Window{{ID: "five_hour", UsedPercent: used}}}
	}
	t.Cleanup(func() { NoteCredits(account, "claude", false, at) })
	NoteCredits(account, "claude", true, at)
	NoteUsage(account, []quota.Provider{row(10, at.Add(-time.Minute))})
	if got := ReadCredits(usageByLogin{}, account, "claude", false); !got.UsingAt.Equal(at) {
		t.Fatalf("credits after a read older than the report = %+v; want them in use at %s", got, at)
	}
	NoteUsage(account, []quota.Provider{row(10, at.Add(time.Minute))})
	if got := ReadCredits(usageByLogin{}, account, "claude", false); got != (Credits{}) {
		t.Fatalf("credits once usage cannot be read = %+v; want none", got)
	}
	if got := ReadCredits(cachedRow(row(100, time.Now())), account, "claude", false); got != (Credits{}) {
		t.Fatalf("credits back at the limit = %+v; want none until a session reports them", got)
	}
}
