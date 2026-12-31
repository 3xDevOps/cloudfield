package fleetsession

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func TestSharedSessionSettings(t *testing.T) {
	h := newLot(t, true)
	a, b := accounted(t, h, teamA)
	base := b.basis.Settings
	h.service.BindSharedAccounts(a, base)
	ctx, _ := h.on(teamA, firstOfA)
	create := func() *hostpb.CallReply {
		return h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2))
	}
	refused := func(reply *hostpb.CallReply) {
		t.Helper()
		if reply.GetStatus() != hostcall.StatusRefused || reply.GetRefusedClass() != string(hostcall.ClassTeam) {
			t.Fatalf("start with other settings = %v", reply)
		}
	}
	refused(create())
	if err := h.settings(h.s, 1); err != nil {
		t.Fatal(err)
	}
	b.basis.SettingsSeq = 1
	refused(create())
	b.basis.Settings.SlotFloorMilliCores = 500
	b.basis.Settings.WakeAllowance = 100
	refused(create())
	b.basis.Settings.WakeAllowance = 0
	wantUse(t, a, 0, 0, 0, 0)
	if reply := create(); reply.GetStatus() != hostcall.StatusDone {
		t.Fatal(reply)
	}
	if err := h.settings(h.s, 2); err != nil {
		t.Fatal(err)
	}
	refused(h.boot(ctx, bootCall("op-boot", 3)))
	wantUse(t, a, 0, 1, 0, 0)
	b.basis.SettingsSeq = 2
	if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatal(reply)
	}
	b.basis.SettingsSeq = 3
	if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() || h.starts(teamA) != 1 {
		t.Fatalf("first boot sent again = %v, starts = %d", reply, h.starts(teamA))
	}
	wantUse(t, a, 1, 0, 0, 0)
	stop := &hostpb.CallRequest{OpId: "op-stop", RunId: "run-1", Generation: 1, Seq: 4, Op: "stop"}
	if reply, err := h.service.Call(ctx, stop); err != nil || reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("stop = %v, %v", reply, err)
	}
	h.stop()
	reply, err := h.service.Call(ctx, laterBoot("op-again", 5))
	if err != nil {
		t.Fatal(err)
	}
	refused(reply)
	wantUse(t, a, 0, 0, 0, 1)
	if err = h.settings(h.s, 3); err != nil {
		t.Fatal(err)
	}
	if reply, err = h.service.Call(ctx, laterBoot("op-again", 5)); err != nil || reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("wake = %v, %v", reply, err)
	}
}

func TestSharedFirstBootRetryDuringSettingsUpdate(t *testing.T) {
	h := newLot(t, true)
	a, b := accounted(t, h, teamA)
	h.service.BindSharedAccounts(a, b.basis.Settings)
	if err := h.settings(h.s, 1); err != nil {
		t.Fatal(err)
	}
	b.basis.SettingsSeq, b.basis.Settings.SlotFloorMilliCores = 1, 500
	ctx, _ := h.on(teamA, firstOfA)
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatal(reply)
	}

	// The runner has journaled the boot. It keeps running after the
	// original caller loses its connection.
	entered, resume := make(chan struct{}), make(chan struct{})
	h.entering = func(int) { close(entered); <-resume }
	original, disconnect := context.WithCancel(ctx)
	finished := make(chan *hostpb.CallReply, 1)
	go func() {
		reply, callErr := h.service.FirstBoot(original, bootCall("op-boot", 3))
		if callErr != nil {
			t.Errorf("original boot: %v", callErr)
		}
		finished <- reply
	}()
	<-entered
	disconnect()
	h.machine.settling = make(chan struct{})
	applied := make(chan error, 1)
	go func() { applied <- h.settings(h.s, 2) }()
	<-h.machine.settling
	retry, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	early, retryErr := h.service.FirstBoot(retry, bootCall("op-boot", 3))
	cancel()
	h.machine.settling <- struct{}{}
	applyErr := <-applied
	close(resume)
	first := <-finished
	if retryErr == nil || early != nil {
		t.Fatalf("retry while the boot is running = %v, %v", early, retryErr)
	}
	if applyErr != nil || first.GetStatus() != hostcall.StatusDone {
		t.Fatalf("settings update = %v, original boot = %v", applyErr, first)
	}
	if reply := h.boot(ctx, bootCall("op-boot", 3)); !reply.GetRepeat() || reply.GetStatus() != hostcall.StatusDone || h.starts(teamA) != 1 {
		t.Fatalf("retry after completion = %v, starts = %d", reply, h.starts(teamA))
	}
	wantUse(t, a, 1, 0, 0, 0)
}

type sliceUnits struct {
	properties []string
	fail       error
}

func (*sliceUnits) Start(context.Context, string) error { return nil }
func (*sliceUnits) Stop(context.Context, string) error  { return nil }
func (u *sliceUnits) SetProperties(_ context.Context, _ string, properties ...string) error {
	u.properties = properties
	return u.fail
}

func TestSliceAndFloorUseAppliedSettings(t *testing.T) {
	h := newBench(t)
	b := newAccountBench(t, 1, 250)
	b.has(accountVM(accountTeamA, "first", VMAwake))
	b.shares[accountTeamA] = Share{PartMilli: 2000, Revision: b.basis.Revision}
	base := b.basis.Settings
	ask := accountAsk(accountTeamA, "second", "start", wakepool.Start)
	units := &sliceUnits{}
	var a *Accounts
	var s *Sessions
	start := func() {
		t.Helper()
		a = b.open()
		parts := h.parts()
		parts.Enforcer = &workercheck.SliceEnforcer{
			Base: base, Manager: teamslice.NewAt(units, t.TempDir()), Lifecycle: h.machine.CellSettings,
			Team: func(key teamkey.Key) teamslice.Team {
				team, err := a.Team(key)
				if err != nil {
					t.Fatal(err)
				}
				return team
			},
		}
		var err error
		if s, err = Start(t.Context(), h.dir, h.joined, parts); err != nil {
			t.Fatal(err)
		}
		r := s.Residents(nil)
		r.now = func() time.Time { return h.now }
		r.BindSharedAccounts(a, base)
	}
	start()
	if err := h.assign(s, teamA, 3, 1); err != nil {
		t.Fatal(err)
	}
	if err := h.limit(s, teamA, 1); err != nil {
		t.Fatal(err)
	}
	apply := func(seq uint64, set workercheck.Settings) error {
		doc := checktest.Sign(limitsKey, signed.Settings, workercheck.SettingsDocument{
			Version: 1, MinReader: 1, Operator: testOperator, CellID: testCell, Seq: seq,
			IssuedAt: signed.At(h.now), NotAfter: signed.At(h.now.Add(time.Hour)), Settings: set,
		})
		return s.Options(fleetlink.Options{}).ApplyPolicy(t.Context(), testOperator, testCell, string(signed.Settings), doc, keys(limitsKey)(h.now), h.now)
	}
	held := func() {
		t.Helper()
		if _, err := a.Begin(ask); !errors.Is(err, errSettings) {
			t.Fatalf("start while settings differ = %v", err)
		}
		wantUse(t, a, 1, 0, 0, 0)
	}
	room := func() {
		t.Helper()
		got, err := a.Begin(ask)
		if err != nil || !got.Admitted || !slices.Contains(units.properties, "CPUWeight=50") {
			t.Fatalf("second floor at 500 = %+v, %v, properties %v", got, err, units.properties)
		}
		if err = a.Failed(got.Hold); err != nil {
			t.Fatal(err)
		}
		ask.Key += "-next"
	}
	if err := apply(1, workercheck.Settings{}); err != nil {
		t.Fatal(err)
	}
	b.basis.SettingsSeq = 1
	room()
	units.fail = errors.New("slice unavailable")
	if err := apply(1, workercheck.Settings{}); !errors.Is(err, units.fail) {
		t.Fatalf("applying the same settings again = %v", err)
	}
	held()
	units.fail = nil
	if err := apply(1, workercheck.Settings{}); err != nil {
		t.Fatal(err)
	}
	room()
	floor, zero := int64(750), int64(0)
	higher := workercheck.Settings{CPUFloorMillicores: &floor, WakeAllowanceMilli: &zero}
	units.fail = errors.New("slice unavailable")
	if err := apply(2, higher); !errors.Is(err, units.fail) {
		t.Fatalf("putting settings in force = %v", err)
	}
	held()
	b.basis.SettingsSeq = 2
	b.basis.Settings.SlotFloorMilliCores = floor
	b.basis.Settings.WakeAllowance = zero
	held()
	s.Close()
	units.fail = nil
	start()
	var full *teamslice.Refused
	if _, err := a.Begin(ask); !errors.As(err, &full) || full.Class != teamslice.ClassCPU || !slices.Contains(units.properties, "CPUWeight=75") {
		t.Fatalf("second floor at 750 = %v, properties %v", err, units.properties)
	}
	if err := apply(2, workercheck.Settings{}); !errors.Is(err, workercheck.ErrConflict) {
		t.Fatalf("changing the same settings document = %v", err)
	}
	if err := apply(1, workercheck.Settings{}); !errors.Is(err, workercheck.ErrStale) {
		t.Fatalf("earlier settings = %v", err)
	}
	if err := apply(3, workercheck.Settings{}); err != nil {
		t.Fatal(err)
	}
	held()
	b.basis.SettingsSeq, b.basis.Settings = 3, base
	room()
	h.now = h.now.Add(time.Hour)
	held()
}

func TestSharedFloorDuringSettingsUpdate(t *testing.T) {
	h := newBench(t)
	s := h.start()
	if err := h.assign(s, teamA, 3, 1); err != nil {
		t.Fatal(err)
	}
	if err := h.limit(s, teamA, 1); err != nil {
		t.Fatal(err)
	}
	if err := h.settings(s, 1); err != nil {
		t.Fatal(err)
	}
	b := newAccountBench(t, 1, 0)
	b.basis.SettingsSeq = 1
	b.shares[accountTeamA] = Share{PartMilli: 1000, Revision: b.basis.Revision}
	a := b.open()
	s.Residents(nil).BindSharedAccounts(a, b.basis.Settings)
	h.machine.settling = make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- h.settings(s, 1) }()
	<-h.machine.settling
	ask := accountAsk(accountTeamA, "first", "start", wakepool.Start)
	_, err := a.Begin(ask)
	h.machine.settling <- struct{}{}
	if applyErr := <-done; applyErr != nil {
		t.Fatal(applyErr)
	}
	if !errors.Is(err, errSettings) {
		t.Fatalf("start during application = %v", err)
	}
	if got, err := a.Begin(ask); err != nil || !got.Admitted {
		t.Fatalf("start after application = %+v, %v", got, err)
	}
}
