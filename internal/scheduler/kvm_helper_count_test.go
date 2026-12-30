//go:build kvm

package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// helperStartsEnv gates the timing of twenty starts, which takes several
// minutes.
const helperStartsEnv = "CLOUDFIELD_HELPER_STARTS_FULL"

// TestKVMHelperOtherLogin asks, of a real session with a subsession in its
// VM, where a subsession under another login of the same member runs: the
// placement answers a VM of its own because the login is not the
// session's. A session launched on that login, with no session to run
// beside as the answer has it, runs on it in a real VM of its own with no
// place in the session's, and each of the three counts as one awake
// session. That a subsession's launch follows the answer is the test of
// internal/children.
func TestKVMHelperOtherLogin(t *testing.T) {
	logins, err := memberhome.NewLogins(filepath.Join(t.TempDir(), "logins"))
	if err != nil {
		t.Fatal(err)
	}
	e, vms, parent, child, cid, _ := kvmHelperPair(t, func(cfg *Config) { cfg.Logins = logins })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	const work = domain.LoginID("lgn-work000000")
	dir, err := logins.Add(e.member.ID, "claude", work)
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, dir, memberhome.LoginCredentials, workLogin)
	if err = logins.Settle(e.member.ID, "claude", work, memberhome.LoginIdentity{Kind: memberhome.LoginSubscription, Plan: "max"}); err != nil {
		t.Fatal(err)
	}
	if _, err = e.db.AddAgentLogin(ctx, domain.AgentLogin{MemberID: e.member.ID, Agent: "claude", ID: work, Name: "work", CreatedAt: time.Now()}, ""); err != nil {
		t.Fatal(err)
	}
	reason := e.sched.HelperPlacement(ctx, parent, e.member.ID, domain.Account{Member: e.member.ID, Login: work}, "claude", domain.LaunchACP, domain.PermissionIsolated, 4)
	if !strings.Contains(reason, "another login") {
		t.Fatalf("placement of a subsession under another login = %q, want a VM of its own for the login", reason)
	}
	other, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP,
		domain.LaunchOptions{Permission: domain.PermissionIsolated, AccountLogin: work})
	if err != nil {
		t.Fatalf("launch the subsession under another login: %v", err)
	}
	kvmDestroyOwn(t, vms, other.ID)
	own, err := vms.FindByCreationKey(ctx, string(other.ID))
	if err != nil || own == cid {
		t.Fatalf("the subsession under another login runs in %q, %v; want a VM of its own, not the session's %s", own, err, cid)
	}
	if stored, getErr := e.db.GetRun(ctx, other.ID); getErr != nil || stored.AccountLogin != work {
		t.Fatalf("the subsession under another login = %+v, %v; want it on login %s", stored, getErr, work)
	}
	waitItems(t, e.sched, other.ID, "the turn of the subsession under another login", turnEnded("end_turn", 1))
	if _, slotErr := e.cfg.HelperSlots.GetHelperSlot(ctx, other.ID); !errors.Is(slotErr, store.ErrNotFound) {
		t.Errorf("the subsession under another login has a place in the session's VM: %v", slotErr)
	}
	slot := kvmSlot(t, e, child.ID)
	if slot.State != store.HelperPlaced || slot.Host != parent.ID {
		t.Errorf("the subsession under the session's login has slot %+v, want it still placed beside %s", slot, parent.ID)
	}
	awake, want := e.awakeRuns(), []domain.RunID{parent.ID, child.ID, other.ID}
	slices.Sort(awake)
	slices.Sort(want)
	if !slices.Equal(awake, want) {
		t.Errorf("awake sessions = %v, want the session and both subsessions, once each: %v", awake, want)
	}
	t.Logf("observed placement: session %s in VM %s; subsession %s under its login in place %d of that VM; subsession %s under login %s in VM %s",
		parent.ID, cid, child.ID, slot.Place, other.ID, work, own)
}

// kvmDestroyOwn removes, when the test ends, the VM run has of its own, if
// it has one.
func kvmDestroyOwn(t *testing.T, vms *vm.Runtime, run domain.RunID) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if own, err := vms.FindByCreationKey(ctx, string(run)); err == nil {
			_ = vms.Destroy(ctx, own)
		}
	})
}

// agentStarts keeps total_ms of the scheduler's log line for each agent
// start.
type agentStarts struct {
	slog.Handler
	mu    sync.Mutex
	total map[string]string
}

func (a *agentStarts) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == "scheduler: agent start" {
		var run, total string
		r.Attrs(func(attr slog.Attr) bool {
			switch attr.Key {
			case "run":
				run = attr.Value.String()
			case "total_ms":
				total = attr.Value.String()
			}
			return true
		})
		a.mu.Lock()
		a.total[run] = total
		a.mu.Unlock()
	}
	return a.Handler.Handle(ctx, r)
}

func (a *agentStarts) of(run domain.RunID) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	total, ok := a.total[string(run)]
	return total, ok
}

// TestKVMHelperTwentyStarts times twenty starts of a subsession beside one
// session in a real VM, from the launch call to the start of the
// subsession's first turn, four live at once, and then twenty starts in a
// VM of their own, one at a time, for comparison. It logs each time, the
// agent start's total_ms, the placement it observed and both medians, and
// fails when the median beside the session is over 5 s. The agent is the
// stand-in and the member a test's. It skips unless
// CLOUDFIELD_HELPER_STARTS_FULL=1.
func TestKVMHelperTwentyStarts(t *testing.T) {
	kvmHelperTwentyStarts(t, 1<<30)
}

// The session and four helpers each hold 200 MiB before the cost of
// starting their agents. Repeat the same launches with room for that cost.
func TestKVMHelperTwentyStarts2GiB(t *testing.T) {
	kvmHelperTwentyStarts(t, 2<<30)
}

func kvmHelperTwentyStarts(t *testing.T, memory int64) {
	t.Helper()
	if os.Getenv(helperStartsEnv) != "1" {
		t.Skipf("twenty starts beside a session and twenty in VMs of their own take several minutes; set %s=1", helperStartsEnv)
	}
	logged := &agentStarts{Handler: slog.NewTextHandler(os.Stderr, nil), total: map[string]string{}}
	previous := slog.Default()
	slog.SetDefault(slog.New(logged))
	t.Cleanup(func() { slog.SetDefault(previous) })
	e, vms, parent, first, cid, _ := kvmHelperPair(t, func(cfg *Config) { cfg.RunMemoryBytes = memory })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Minute)
	defer cancel()
	// end returns once run reads ended and, beside the session, its place
	// is free for the next start.
	end := func(run domain.RunID) {
		t.Helper()
		if err := e.sched.Kill(ctx, run, e.member.ID); err != nil {
			t.Fatalf("end %s: %v", run, err)
		}
		waitFor(t, "the end of "+string(run), func() bool {
			got, err := e.db.GetRun(ctx, run)
			if err != nil || !got.Status.Terminal() {
				return false
			}
			slot, err := e.cfg.HelperSlots.GetHelperSlot(ctx, run)
			return errors.Is(err, store.ErrNotFound) || err == nil && slot.State == store.HelperRemoved
		})
	}
	end(first.ID)
	guestKills := func(n int) uint64 {
		t.Helper()
		probe, stop := context.WithTimeout(t.Context(), 5*time.Second)
		defer stop()
		events, guest, err := vms.MemoryEvents(probe, cid)
		if err != nil || !guest || events.LimitBytes != uint64(memory) {
			t.Fatalf("shared start %d: memory events %+v, guest %t, %v, want a guest limit of %d bytes", n, events, guest, err, memory)
		}
		return events.OOMKills
	}
	turnStart := func(it acphost.Item) bool { return it.Kind == acphost.KindTurnStart }
	start := func(n int, opts domain.LaunchOptions) (*domain.Run, time.Duration) {
		t.Helper()
		if opts.HelperHost != "" {
			before := guestKills(n)
			// A kill during initialization can leave no first turn to time.
			defer func() {
				if after := guestKills(n); after != before {
					t.Errorf("shared start %d at %d GiB: guest OOM kills went from %d to %d", n, memory>>30, before, after)
				}
			}()
		}
		began := time.Now()
		run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP, opts)
		if err != nil {
			t.Fatalf("start %d: %v", n, err)
		}
		kvmDestroyOwn(t, vms, run.ID)
		items := waitItems(t, e.sched, run.ID, "the first turn to start", func(items []acphost.Item) bool { return slices.ContainsFunc(items, turnStart) })
		took := items[slices.IndexFunc(items, turnStart)].Time.Sub(began)
		// The open that runs behind the launch writes the agent start's
		// line as it ends, which can be after the turn began.
		e.opened(t, run.ID)
		return run, took
	}
	settle := func(run domain.RunID) {
		t.Helper()
		waitItems(t, e.sched, run, "the first turn to end", turnEnded("end_turn", 1))
		total, ok := logged.of(run)
		if !ok || total == "" {
			t.Errorf("%s: no agent start total_ms was logged", run)
		}
		t.Logf("%s: agent start total_ms=%s", run, total)
		end(run)
	}
	median := func(took []time.Duration) time.Duration {
		sorted := slices.Clone(took)
		slices.Sort(sorted)
		return (sorted[len(sorted)/2-1] + sorted[len(sorted)/2]) / 2
	}

	var beside []time.Duration
	for round := range 5 {
		var live []domain.RunID
		for i := range 4 {
			n := round*4 + i + 1
			run, took := start(n, domain.LaunchOptions{Permission: domain.PermissionIsolated, HelperHost: parent.ID})
			slot := kvmSlot(t, e, run.ID)
			if _, err := vms.FindByCreationKey(ctx, string(run.ID)); slot.Host != parent.ID || !errors.Is(err, runtime.ErrNotFound) {
				t.Fatalf("start %d has slot %+v and a VM of its own: %v; want it beside %s with no VM", n, slot, err, parent.ID)
			}
			t.Logf("beside its session, start %d of 20: %s from the launch to its first turn; %s in place %d of VM %s, %d live beside the session",
				n, took.Round(time.Millisecond), run.ID, slot.Place, cid, i+1)
			beside, live = append(beside, took), append(live, run.ID)
		}
		for _, run := range live {
			settle(run)
		}
	}

	var alone []time.Duration
	for n := 1; n <= 20; n++ {
		run, took := start(n, domain.LaunchOptions{Permission: domain.PermissionIsolated})
		own, err := vms.FindByCreationKey(ctx, string(run.ID))
		if err != nil || own == cid {
			t.Fatalf("start %d runs in %q, %v; want a VM of its own", n, own, err)
		}
		t.Logf("in a VM of its own, start %d of 20: %s from the launch to its first turn; %s in VM %s", n, took.Round(time.Millisecond), run.ID, own)
		alone = append(alone, took)
		settle(run.ID)
	}

	t.Logf("median from the launch to the first turn over 20 starts: %s beside the session, %s in a VM of its own",
		median(beside).Round(time.Millisecond), median(alone).Round(time.Millisecond))
	if got := median(beside); got > 5*time.Second {
		t.Errorf("the median start beside the session took %s, want 5 s at most", got.Round(time.Millisecond))
	}
}
