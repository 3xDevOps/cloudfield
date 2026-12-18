package twoteam

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/operator"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	limitsv1 "github.com/3xDevOps/cloudfield/wire/limits/v1"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// The documents below are the signer's own bytes for a team and a cell of
// these names.
const (
	signerTeam teamkey.Key = "tabcdefghijkl"

	signedLimits   = `{"version":1,"min_reader":1,"operator":"example","team_id":"tabcdefghijkl","seq":1,"issued_at":"2026-12-18T06:00:00Z","not_after":"2026-12-19T06:00:00Z","limits":{"awake_sessions":5,"vcpus":5,"memory_bytes":17716740096,"disk_bytes":134217728000}}`
	signedSettings = `{"version":1,"min_reader":1,"operator":"example","cell_id":"cell-a","seq":1,"issued_at":"2026-12-18T06:00:00Z","not_after":"2026-12-19T06:00:00Z","settings":{"cpu_floor_millicores":500,"vm_unload_seconds":0,"controller_sleep":false}}`
)

// seal signs payload as it stands.
func seal(t *testing.T, b *bench, kind signed.Kind, payload string) string {
	t.Helper()
	doc, err := signed.Seal(b.limits, kind, []byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// settingsOf is the cell's settings document numbered seq with the
// members given as JSON, issued at start for 24 hours.
func settingsOf(t *testing.T, b *bench, seq, minReader string, members string) string {
	t.Helper()
	return seal(t, b, signed.Settings, `{"version":1,"min_reader":`+minReader+`,"operator":"example","cell_id":"cell-a","seq":`+seq+
		`,"issued_at":"2026-12-18T12:00:00Z","not_after":"2026-12-19T12:00:00Z","settings":{`+members+`}}`)
}

func (b *bench) withShape(c controller, session string, cpuMillis, memory int64) error {
	shape := workercheck.Shape{CPUMillis: cpuMillis, MemoryBytes: memory}
	ask := req(session)
	ask.Shape = shape
	_, err := b.w.Create(b.link(c), b.grant(c, session, func(g *placementv1.Grant) { g.Shape = shape }), ask, start)
	return err
}

var policyCases = []ruleCase{
	{name: "limits-document-as-signed", run: func(t *testing.T) {
		b := newBench(t)
		c := newController(t, signerTeam, 1)
		envelope := seal(t, b, signed.Limits, signedLimits)
		refused(t, "limits of a team this machine was never assigned", b.policy(signed.Limits, envelope), workercheck.ErrNotServed)
		if err := b.assign(b.serve(signerTeam, 1, 1)); err != nil {
			t.Fatal(err)
		}
		if err := b.policy(signed.Limits, envelope); err != nil {
			t.Fatalf("control: the signer's limits for an assigned team: %v", err)
		}
		want := operator.Limits{AwakeSessions: 5, VCPUs: 5, MemoryBytes: 17716740096, DiskBytes: 134217728000}
		if got := b.e.limits[signerTeam]; got != want || !slices.Equal(b.e.done(), []string{"limits " + signerTeam.String()}) {
			t.Errorf("the machine holds the team to %+v, want %+v, in one call", got, want)
		}
		refused(t, "a create over 5 vCPUs", b.withShape(c, "s1", 5001, gib), workercheck.ErrOverLimits)
		refused(t, "a create over the memory limit", b.withShape(c, "s1", 1000, 17716740097), workercheck.ErrOverLimits)
		if err := b.withShape(c, "s1", 5000, 17716740096); err != nil {
			t.Errorf("control: a create at the limits: %v", err)
		}

		apply := func(operatorName, cellID string, kind signed.Kind, doc string) error {
			return b.w.ApplyPolicy(context.Background(), operatorName, cellID, string(kind), doc, public(b.limits)(start), start)
		}
		refused(t, "the limits handed over for another cell", apply(operatorName, "cell-b", signed.Limits, envelope), workercheck.ErrScope)
		refused(t, "the limits handed over for another operator", apply("another", cell, signed.Limits, envelope), workercheck.ErrScope)
		refused(t, "the limits handed over as settings", apply(operatorName, cell, signed.Settings, envelope), workercheck.ErrDocument)
		refused(t, "the limits handed over as a deny list", apply(operatorName, cell, signed.DenyList, envelope), workercheck.ErrDocument)
		refused(t, "the limits bytes signed as settings", b.policy(signed.Limits, seal(t, b, signed.Settings, signedLimits)), workercheck.ErrDocument)
		wrongKeys := b.w.ApplyPolicy(context.Background(), operatorName, cell, string(signed.Limits), envelope, public(b.identity, b.placement)(start), start)
		refused(t, "the limits checked under the identity and placement keys", wrongKeys, workercheck.ErrDocument)
		noKeys := b.w.ApplyPolicy(context.Background(), operatorName, cell, string(signed.Limits), envelope, nil, start)
		refused(t, "the limits with no key in force", noKeys, workercheck.ErrDocument)

		edit := func(what string, want error, change func(*limitsv1.Document)) {
			t.Helper()
			refused(t, what, b.policy(signed.Limits, b.limitsOf(signerTeam, 2, change)), want)
		}
		edit("limits of another operator", workercheck.ErrDocument, func(d *limitsv1.Document) { d.Operator = "another" })
		edit("limits that live 25 hours", workercheck.ErrDocument, func(d *limitsv1.Document) { d.NotAfter = signed.At(start.Add(25 * time.Hour)) })
		edit("limits issued a minute from now", workercheck.ErrDocument, func(d *limitsv1.Document) {
			d.IssuedAt, d.NotAfter = signed.At(start.Add(time.Minute)), signed.At(start.Add(time.Hour))
		})
		edit("limits of another version", workercheck.ErrDocument, func(d *limitsv1.Document) { d.Version = 2 })
		edit("limits with a negative quantity", workercheck.ErrDocument, func(d *limitsv1.Document) { d.Limits.VCPUs = -1 })
		edit("new limits that have expired", workercheck.ErrExpired, func(d *limitsv1.Document) {
			d.IssuedAt, d.NotAfter = signed.At(start.Add(-2*time.Hour)), signed.At(start.Add(-time.Hour))
		})
		moved := `{"version":1,"min_reader":1,"operator":"example","team_id":"tabcdefghijkl","seq":2,"not_after":"2026-12-19T06:00:00Z","issued_at":"2026-12-18T06:00:00Z","limits":{"vcpus":64}}`
		refused(t, "limits with members in another order", b.policy(signed.Limits, seal(t, b, signed.Limits, moved)), workercheck.ErrDocument)
		extra := signedLimits[:len(signedLimits)-1] + `,"plan":"large"}`
		refused(t, "limits with a member this reader does not know", b.policy(signed.Limits, seal(t, b, signed.Limits, extra)), workercheck.ErrDocument)

		// Numbers: the highest wins, the same one again changes nothing, and
		// one number never means two documents.
		raise := func(d *limitsv1.Document) { d.Limits.VCPUs = 6 }
		third := b.limitsOf(signerTeam, 3, raise)
		if err := b.policy(signed.Limits, third); err != nil {
			t.Fatalf("control: limits 3: %v", err)
		}
		refused(t, "limits 2 after limits 3", b.policy(signed.Limits, b.limitsOf(signerTeam, 2, nil)), workercheck.ErrStale)
		refused(t, "limits 1 after limits 3", b.policy(signed.Limits, envelope), workercheck.ErrStale)
		refused(t, "other limits numbered 3", b.policy(signed.Limits, b.limitsOf(signerTeam, 3, nil)), workercheck.ErrConflict)
		b.e.done()
		if err := b.policy(signed.Limits, third); err != nil || !slices.Equal(b.e.done(), []string{"limits " + signerTeam.String()}) {
			t.Errorf("limits 3 again: %v; want them put in force again and nothing else", err)
		}
		if got := b.e.limits[signerTeam].VCPUs; got != 6 {
			t.Errorf("after the refusals the team is held to %d vCPUs, want the 6 of limits 3", got)
		}
	}},
	{name: "limits-reach-only-their-team", run: func(t *testing.T) {
		b := newBench(t)
		lower := func(d *limitsv1.Document) { d.Limits.VCPUs = 2 }
		if err := b.policy(signed.Limits, b.limitsOf(b.b.team, 2, lower)); err != nil {
			t.Fatal(err)
		}
		if acts := b.e.done(); !slices.Equal(acts, []string{"limits " + b.b.team.String()}) || b.e.limits[b.a.team].VCPUs != 8 {
			t.Errorf("team B's limits reached %v and left team A at %d vCPUs", acts, b.e.limits[b.a.team].VCPUs)
		}
		refused(t, "team B's create over its own lower limit", b.withShape(b.b, "b1", 4000, gib), workercheck.ErrOverLimits)
		if err := b.withShape(b.a, "a1", 4000, gib); err != nil {
			t.Errorf("control: team A's create of the same shape: %v", err)
		}
		// A team withdrawn from this machine still has sandboxes here: its
		// limits keep arriving and keep holding.
		b.create(b.link(b.a), b.a, "a2")
		if err := b.assign(b.order(b.a.team, workercheck.ActionWithdraw, 7, 2)); err != nil {
			t.Fatal(err)
		}
		if err := b.policy(signed.Limits, b.limitsOf(b.a.team, 2, lower)); err != nil || b.e.limits[b.a.team].VCPUs != 2 {
			t.Errorf("limits of a withdrawn team with a sandbox here: %v, held to %d vCPUs", err, b.e.limits[b.a.team].VCPUs)
		}
		refused(t, "limits of a team never assigned here", b.policy(signed.Limits, b.limitsOf("tcccccccccccc", 1, nil)), workercheck.ErrNotServed)
	}},
	{name: "lost-reply-across-restart", run: func(t *testing.T) {
		b := newBench(t)
		lower := func(d *limitsv1.Document) { d.Limits.VCPUs = 2 }
		second := b.limitsOf(b.a.team, 2, lower)
		settings := seal(t, b, signed.Settings, signedSettings)

		// The store fails: nothing is taken, so nothing is acknowledged.
		b.store.fail = true
		if err := b.policy(signed.Limits, second); err == nil {
			t.Fatal("limits were taken with nowhere to store them")
		}
		if err := b.policy(signed.Settings, settings); err == nil {
			t.Fatal("settings were taken with nowhere to store them")
		}
		b.store.fail = false
		if acts := b.e.done(); len(acts) != 0 || b.withShape(b.a, "s1", 4000, gib) != nil {
			t.Errorf("unstored documents reached the machine (%v) or the create check", acts)
		}

		// The machine fails to take them: stored, refused, and in force on
		// the worker's own check at once.
		b.e.fail = errors.New("the slice did not take the limit")
		if err := b.policy(signed.Limits, second); err == nil {
			t.Fatal("limits the machine did not take were reported as in force")
		}
		if err := b.policy(signed.Settings, settings); err == nil {
			t.Fatal("settings the machine did not take were reported as in force")
		}
		// Until the machine has them, the team starts nothing: not under
		// the old limits and not under the new.
		refused(t, "a create over limits the machine has not taken yet", b.withShape(b.a, "s2", 4000, gib), workercheck.ErrLimitsPending)
		refused(t, "a create inside limits the machine has not taken yet", b.withShape(b.a, "s2", 1000, gib), workercheck.ErrLimitsPending)
		if err := b.withShape(b.b, "b1", 4000, gib); err != nil {
			t.Errorf("control: team B's create meanwhile: %v", err)
		}
		b.e.fail = nil

		// The reply was lost and the agent restarts: what it stored is put
		// in force before anything else, and the same documents again are
		// taken with no change.
		b.boot()
		refused(t, "a create before the restarted agent has put its limits in force", b.withShape(b.a, "s2", 1000, gib), workercheck.ErrLimitsPending)
		if err := b.w.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
		want := []string{"settings", "limits " + b.a.team.String(), "limits " + b.b.team.String()}
		if acts := b.e.done(); !slices.Equal(acts, want) || b.e.limits[b.a.team].VCPUs != 2 || b.e.limits[b.b.team].VCPUs != 8 {
			t.Errorf("after the restart the machine was given %v (A %d, B %d vCPUs), want %v", acts, b.e.limits[b.a.team].VCPUs, b.e.limits[b.b.team].VCPUs, want)
		}
		before := b.store.state
		if err := b.policy(signed.Limits, second); err != nil {
			t.Errorf("the same limits after the restart: %v", err)
		}
		if err := b.policy(signed.Settings, settings); err != nil {
			t.Errorf("the same settings after the restart: %v", err)
		}
		if after := b.store.state; after.Limits[b.a.team.String()].Seq != 2 || after.Settings != before.Settings {
			t.Errorf("the repeats changed what is stored")
		}
		refused(t, "the older limits after the restart", b.policy(signed.Limits, b.limitsOf(b.a.team, 1, nil)), workercheck.ErrStale)
		refused(t, "a create over the limits after the restart", b.withShape(b.a, "s3", 4000, gib), workercheck.ErrOverLimits)
		if err := b.withShape(b.a, "s3", 2000, gib); err != nil {
			t.Errorf("control: a create at the limits after the restart: %v", err)
		}
	}},
	{name: "hold-and-newer-reader", run: func(t *testing.T) {
		b := newBench(t)
		la := b.link(b.a)
		grant := b.grant(b.a, "s0", nil)
		if _, err := b.w.Create(la, grant, req("s0"), start); err != nil {
			t.Fatal(err)
		}
		next := uint64(1)
		set := func(change func(*limitsv1.Document)) {
			t.Helper()
			next++
			if err := b.policy(signed.Limits, b.limitsOf(b.a.team, next, change)); err != nil {
				t.Fatalf("limits %d: %v", next, err)
			}
		}
		open := func(what string) {
			t.Helper()
			if err := b.withShape(b.a, what, 1000, gib); err != nil {
				t.Errorf("control: a create %s: %v", what, err)
			}
		}
		stays := func(what string) {
			t.Helper()
			if _, err := b.w.VM(la, "s0"); err != nil {
				t.Errorf("%s: the sandbox that ran before: %v", what, err)
			}
			if made, err := b.w.Create(la, grant, req("s0"), start); err != nil || !made.Repeat {
				t.Errorf("%s: its create sent again: repeat %v, %v", what, made.Repeat, err)
			}
			if err := b.withShape(b.b, "b-"+what, 1000, gib); err != nil {
				t.Errorf("%s: team B's create: %v", what, err)
			}
		}

		set(func(d *limitsv1.Document) { d.Hold = &limitsv1.Hold{ReasonCode: "review"} })
		refused(t, "a create for a team the operator holds", b.withShape(b.a, "s1", 1000, gib), workercheck.ErrHeld)
		stays("held")
		set(nil)
		open("after-the-hold")

		b.e.done()
		set(func(d *limitsv1.Document) { d.MinReader, d.Limits.VCPUs = 2, 64 })
		refused(t, "a create under limits this reader is too old for", b.withShape(b.a, "s2", 1000, gib), workercheck.ErrReader)
		if acts := b.e.done(); slices.Contains(acts, "limits "+b.a.team.String()) || b.e.limits[b.a.team].VCPUs != 8 {
			t.Errorf("limits this reader cannot read were put on the machine: %v", acts)
		}
		stays("unread")
		set(nil)
		open("after-a-readable-document")

		// Past its end with nothing newer, the last document's numbers
		// still hold.
		late := start.Add(48 * time.Hour)
		ask := req("late")
		ask.EndsAt = late.Add(time.Hour)
		grantAt := func(cpu int64) string {
			return b.grant(b.a, "late", func(g *placementv1.Grant) {
				g.Shape.CPUMillis = cpu
				g.IssuedAt, g.CreateBy, g.EndBy = signed.At(late), signed.At(late.Add(time.Minute)), signed.At(late.Add(2*time.Hour))
			})
		}
		_, err := b.w.Create(la, grantAt(8001), ask, late)
		refused(t, "a create over limits that are a day past their end", err, workercheck.ErrOverLimits)
		if _, err = b.w.Create(la, grantAt(8000), ask, late); err != nil {
			t.Errorf("control: a create at limits that are a day past their end: %v", err)
		}
	}},
	{name: "settings-document-as-signed", run: func(t *testing.T) {
		b := newBench(t)
		first := seal(t, b, signed.Settings, signedSettings)
		refused(t, "the settings handed over as limits", b.policy(signed.Limits, first), workercheck.ErrDocument)
		refused(t, "the settings bytes signed as limits", b.policy(signed.Settings, seal(t, b, signed.Limits, signedSettings)), workercheck.ErrDocument)
		byOthers := b.w.ApplyPolicy(context.Background(), operatorName, cell, string(signed.Settings), first, public(b.identity, b.placement)(start), start)
		refused(t, "the settings checked under the identity and placement keys", byOthers, workercheck.ErrDocument)
		otherCell := b.w.ApplyPolicy(context.Background(), operatorName, "cell-b", string(signed.Settings), first, public(b.limits)(start), start)
		refused(t, "the settings handed over for another cell", otherCell, workercheck.ErrScope)
		if len(b.e.done()) != 0 {
			t.Fatal("a refused document reached the machine")
		}
		if err := b.policy(signed.Settings, first); err != nil {
			t.Fatalf("control: the signer's settings: %v", err)
		}
		got := b.e.settings
		if got.CPUFloorMillicores == nil || *got.CPUFloorMillicores != 500 ||
			got.VMUnloadSeconds == nil || *got.VMUnloadSeconds != 0 ||
			got.ControllerSleep == nil || *got.ControllerSleep ||
			got.WakeAllowanceMilli != nil {
			t.Errorf("the machine was given %+v; want a floor of 500, an unload of 0 that was sent, a sleep of false that was sent and no allowance", got)
		}

		refused(t, "settings of another cell", b.policy(signed.Settings, seal(t, b, signed.Settings,
			`{"version":1,"min_reader":1,"operator":"example","cell_id":"cell-b","seq":2,"issued_at":"2026-12-18T12:00:00Z","not_after":"2026-12-19T12:00:00Z","settings":{}}`)), workercheck.ErrScope)
		refused(t, "settings of another operator", b.policy(signed.Settings, seal(t, b, signed.Settings,
			`{"version":1,"min_reader":1,"operator":"another","cell_id":"cell-a","seq":2,"issued_at":"2026-12-18T12:00:00Z","not_after":"2026-12-19T12:00:00Z","settings":{}}`)), workercheck.ErrScope)
		for what, members := range map[string]string{
			"an allowance over 1000":       `"wake_allowance_milli":1001`,
			"a negative allowance":         `"wake_allowance_milli":-1`,
			"a negative floor":             `"cpu_floor_millicores":-1`,
			"a member it does not know":    `"cpu_floor_millicores":500,"plan":"large"`,
			"members in another order":     `"controller_sleep":true,"cpu_floor_millicores":500`,
			"a member written as its zero": `"wake_allowance_milli":null`,
		} {
			refused(t, "settings with "+what, b.policy(signed.Settings, settingsOf(t, b, "2", "1", members)), workercheck.ErrDocument)
		}
		refused(t, "settings numbered 0", b.policy(signed.Settings, settingsOf(t, b, "0", "1", "")), workercheck.ErrDocument)

		// An allowance that is sent is kept, also when it is 0; one that is
		// not sent stays unsent.
		steps := []struct {
			seq, members string
			want         *int64
		}{
			{"2", `"vm_unload_seconds":0,"wake_allowance_milli":1000,"controller_sleep":false`, ptr(1000)},
			{"3", `"wake_allowance_milli":0`, ptr(0)},
			{"4", ``, nil},
		}
		for _, c := range steps {
			if err := b.policy(signed.Settings, settingsOf(t, b, c.seq, "1", c.members)); err != nil {
				t.Fatalf("control: settings %s: %v", c.seq, err)
			}
			got := b.e.settings.WakeAllowanceMilli
			if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
				t.Errorf("settings %s: the machine was given the allowance %v, want %v", c.seq, got, c.want)
			}
		}
		if s := b.e.settings; s.CPUFloorMillicores != nil || s.VMUnloadSeconds != nil || s.ControllerSleep != nil {
			t.Errorf("settings with no member gave the machine %+v", s)
		}

		b.e.done()
		fourth := settingsOf(t, b, "4", "1", ``)
		if err := b.policy(signed.Settings, fourth); err != nil || !slices.Equal(b.e.done(), []string{"settings"}) {
			t.Errorf("settings 4 again: %v; want them put in force again", err)
		}
		refused(t, "other settings numbered 4", b.policy(signed.Settings, settingsOf(t, b, "4", "1", `"vm_unload_seconds":9`)), workercheck.ErrConflict)
		refused(t, "settings 3 after settings 4", b.policy(signed.Settings, settingsOf(t, b, "3", "1", `"wake_allowance_milli":0`)), workercheck.ErrStale)
		refused(t, "settings 1 after settings 4", b.policy(signed.Settings, first), workercheck.ErrStale)

		// Settings this reader is too old for: nothing new starts in the
		// cell, and nothing that runs is touched.
		la := b.link(b.a)
		b.create(la, b.a, "s0")
		if err := b.policy(signed.Settings, settingsOf(t, b, "5", "2", `"vm_unload_seconds":9`)); err != nil {
			t.Fatal(err)
		}
		if acts := b.e.done(); len(acts) != 0 {
			t.Errorf("settings this reader cannot read were put on the machine: %v", acts)
		}
		for _, c := range []controller{b.a, b.b} {
			refused(t, "a create under settings this reader is too old for", b.withShape(c, "s1", 1000, gib), workercheck.ErrReader)
		}
		if _, err := b.w.VM(la, "s0"); err != nil {
			t.Errorf("the sandbox that ran before: %v", err)
		}
		if err := b.policy(signed.Settings, settingsOf(t, b, "6", "1", ``)); err != nil {
			t.Fatal(err)
		}
		if err := b.withShape(b.a, "s1", 1000, gib); err != nil {
			t.Errorf("control: a create after settings this reader reads: %v", err)
		}
	}},
}

func ptr(v int64) *int64 { return &v }
