package fleetlink

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	limitsv1 "github.com/cloudfield-ai/cloudfield/wire/limits/v1"
	placement "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// checkedMachine records what a worker's checks put in force, in order.
// fail, when set, is what every call for a team's limits returns.
type checkedMachine struct {
	mu   sync.Mutex
	acts []string
	fail error
}

func (m *checkedMachine) act(what string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil && strings.HasPrefix(what, "limits ") {
		return m.fail
	}
	m.acts = append(m.acts, what)
	return nil
}

func (m *checkedMachine) TeamLimits(_ context.Context, team teamkey.Key, _ operator.Limits) error {
	return m.act("limits " + team.String())
}

func (m *checkedMachine) CellSettings(context.Context, workercheck.Settings) error {
	return m.act("settings")
}

func (m *checkedMachine) TeamRemoved(_ context.Context, team teamkey.Key) error {
	return m.act("removed " + team.String())
}

func (m *checkedMachine) done() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.acts)
}

func (m *checkedMachine) failing(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.fail, m.acts = err, nil
}

// The worker's own checks stand behind every hook of Serve: what a reply
// carries reaches them in order, is acknowledged only once they took all
// of it, and what they hold shows in the next report.
func TestAWorkersChecksTakeWhatTheFleetLinkHandsThem(t *testing.T) {
	shortIntervals(t)
	f := newFakeFleet(t)
	limitsKey, controllerKey := testKey(12), testKey(21)
	now := time.Now().UTC().Truncate(time.Second)
	const teamA, teamB, teamC = "taaaaaaaaaaaa", "tbbbbbbbbbbbb", "tcccccccccccc"

	doc := func(key ed25519.PrivateKey, kind signed.Kind, v any) fleet.Document {
		return fleet.Document{Kind: kind, Envelope: mustSign(t, key, kind, v)}
	}
	certificate := doc(f.root, signed.KeyCertificate, fleet.KeyCertificate{Version: 1, Operator: testOperator, Purpose: fleet.PurposeLimits,
		Seq: 1, PublicKey: pub(limitsKey), IssuedAt: signed.At(now.Add(-time.Hour)), NotAfter: signed.At(now.Add(time.Hour))})
	serveOrder := func(team, action string, seq int64) fleet.Document {
		o := workercheck.ServeOrder{Version: 1, Operator: testOperator, CellID: testCell, WorkerID: testWorker, TeamID: team, Epoch: 3,
			Action: action, Seq: seq, IssuedAt: signed.At(now)}
		if action == workercheck.ActionAssign {
			o.Address = "controller.test:2222"
		}
		return doc(f.identity, signed.ServeOrder, o)
	}
	limits := func(team string, seq uint64, notAfter time.Time) fleet.Document {
		return doc(limitsKey, signed.Limits, limitsv1.Document{Version: 1, MinReader: 1, Operator: testOperator, TeamID: team, Seq: seq,
			IssuedAt: signed.At(now.Add(-time.Hour)), NotAfter: signed.At(notAfter), Limits: operator.Limits{VCPUs: 8, MemoryBytes: 16 << 30}})
	}
	floor := int64(500)
	settings := doc(limitsKey, signed.Settings, workercheck.SettingsDocument{Version: 1, MinReader: 1, Operator: testOperator, CellID: testCell, Seq: 1,
		IssuedAt: signed.At(now), NotAfter: signed.At(now.Add(time.Hour)), Settings: workercheck.Settings{CPUFloorMillicores: &floor}})
	denyList := func(seq uint64, teams ...string) fleet.Document {
		return doc(f.identity, signed.DenyList, fleet.DenyList{Version: 1, Operator: testOperator, CellID: testCell, Seq: seq, IssuedAt: signed.At(now),
			Controllers: []string{}, Workers: []string{}, Teams: teams})
	}
	answer := func(orders []string, documents ...fleet.Document) {
		f.answerWith(func(fleet.Report) (int, any) {
			return http.StatusOK, fleet.ReportReply{Orders: orders, Documents: documents}
		})
	}

	dir := joinTest(t, f)
	machine := &checkedMachine{}
	keys := func(key ed25519.PrivateKey) func(time.Time) []ed25519.PublicKey {
		return func(time.Time) []ed25519.PublicKey { return []ed25519.PublicKey{key.Public().(ed25519.PublicKey)} }
	}
	var (
		mu       sync.Mutex
		closed   []*workercheck.Link
		replayed []string
	)
	// start is the worker's checks starting on what store holds.
	start := func(store workercheck.Store) *workercheck.Worker {
		t.Helper()
		w, err := workercheck.New(workercheck.Config{
			Operator: testOperator, Cell: testCell, Worker: testWorker,
			Identity: keys(f.identity), Placement: keys(f.placement), Store: store, Enforcer: machine,
			Closed: func(l *workercheck.Link) {
				mu.Lock()
				defer mu.Unlock()
				closed = append(closed, l)
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err = w.Reconcile(context.Background()); err != nil && machine.fail == nil {
			t.Fatal(err)
		}
		return w
	}
	// later is how far past the clock a report reads which limits ended.
	var later atomic.Int64
	// serve runs Serve on w's checks until until holds.
	serve := func(w *workercheck.Worker, what string, until func() bool) {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- Serve(ctx, dir, Options{
				Machine: testMachine(t, dir, time.Millisecond), Released: func() error { return nil },
				VMs:         func(context.Context) (int, error) { return 0, nil },
				Capacity:    func() (int, uint64, uint64) { return 1, 1, 1 },
				ApplyPolicy: w.ApplyPolicy, ApplyAssignment: w.ApplyAssignment, RemoveTeam: w.RemoveTeam,
				StaleLimits: func(at time.Time) []string { return w.StaleLimits(at.Add(time.Duration(later.Load()))) },
				ApplyDenyList: func(ctx context.Context, operator, cellID, kind, envelope string, keys []ed25519.PublicKey, now time.Time) error {
					err := w.ApplyDenyList(ctx, operator, cellID, kind, envelope, keys, now)
					if err == nil {
						mu.Lock()
						replayed = append(replayed, envelope)
						mu.Unlock()
					}
					return err
				},
			})
		}()
		// Serve is stopped and waited for also when the wait gives up.
		defer func() {
			cancel()
			if err := <-done; err != nil {
				t.Errorf("Serve: %v", err)
			}
		}()
		waitFor(t, what, until)
	}
	ackSeq := func() uint64 {
		t.Helper()
		j, err := ReadJoined(dir)
		if err != nil {
			t.Fatal(err)
		}
		return j.AckSeq
	}
	ackedPast := func(seq uint64) func() bool {
		return func() bool {
			j, err := ReadJoined(dir)
			return err == nil && j.AckSeq > seq
		}
	}
	controller := base64.RawURLEncoding.EncodeToString(controllerKey.Public().(ed25519.PublicKey))
	link := func(w *workercheck.Worker, team string) (*workercheck.Link, error) {
		cert := mustSign(t, f.identity, signed.TeamCertificate, workercheck.TeamCertificate{Version: 1, Operator: testOperator, CellID: testCell,
			TeamID: team, Epoch: 3, PublicKey: controller, IssuedAt: signed.At(now), NotAfter: signed.At(now.Add(time.Hour))})
		l, _, err := w.OpenLink(cert, controllerKey.Public().(ed25519.PublicKey), time.Now())
		return l, err
	}
	create := func(w *workercheck.Worker, l *workercheck.Link, session, grantID string) error {
		shape, at := workercheck.Shape{CPUMillis: 2000, MemoryBytes: 4 << 30}, time.Now()
		grant := mustSign(t, f.placement, signed.PlacementGrant, placement.Grant{
			Version: 1, KeyID: placement.KeyID(f.placement.Public().(ed25519.PublicKey)),
			Cell: testCell, Worker: testWorker, Team: l.Team.String(), Controller: controller, Epoch: 3,
			Session: session, Kind: "session", Class: "std", Generation: 1, Shape: shape, EndBy: signed.At(now.Add(2 * time.Hour)),
			LimitsSeq: 1, GrantID: grantID, IssuedAt: signed.At(at), CreateBy: signed.At(at.Add(time.Minute)),
		})
		_, err := w.Create(l, grant, workercheck.Request{Session: session, Kind: "session", Class: "std", Shape: shape, EndsAt: now.Add(time.Hour)}, at)
		return err
	}

	// One reply, listed in another order than it is applied in, while the
	// machine takes no team's limits: nothing is acknowledged and neither
	// team starts anything.
	store := workercheck.FileStore{Path: filepath.Join(t.TempDir(), "checks.json")}
	first := []fleet.Document{
		limits(teamA, 1, now.Add(time.Hour)), limits(teamB, 1, now.Add(time.Hour)),
		serveOrder(teamB, workercheck.ActionAssign, 16), serveOrder(teamA, workercheck.ActionAssign, 16),
		settings, denyList(1, teamC), certificate,
	}
	answer(nil, first...)
	machine.failing(errors.New("the slice did not take it"))
	w := start(store)
	serve(w, "the reply to be refused", func() bool {
		s, err := ReadStatus(dir)
		return err == nil && strings.Contains(s.Unapplied, "the slice did not take it")
	})
	if ackSeq() != 0 {
		t.Fatal("a reply the machine did not take was acknowledged")
	}
	la, err := link(w, teamA)
	if err != nil {
		t.Fatalf("the serve order of a refused reply was not kept: %v", err)
	}
	if err = create(w, la, "s1", "grant00000000001"); !errors.Is(err, workercheck.ErrLimitsPending) {
		t.Fatalf("a create under limits the machine did not take: %v, want %v", err, workercheck.ErrLimitsPending)
	}

	// The link hands over all of a reply it can, so the checks stored each
	// document of the refused one: the limits too, before the machine was
	// asked to take them.
	state, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if state.Settings == nil || state.Settings.Seq != 1 || len(state.Limits) != 2 || state.Limits[teamA].Seq != 1 || state.Limits[teamB].Seq != 1 ||
		len(state.Serve) != 2 || state.Serve[teamA].Seq != 16 || state.Serve[teamB].Seq != 16 {
		t.Fatalf("the refused reply left stored settings %+v, limits %+v and serve orders %+v, want all of it", state.Settings, state.Limits, state.Serve)
	}

	// The agent restarts: before any reply comes, the machine is given what
	// was stored, the settings and then each team's limits.
	machine.failing(nil)
	w = start(store)
	restarted := machine.done()
	if want := []string{"settings", "limits " + teamA, "limits " + teamB}; !slices.Equal(restarted, want) {
		t.Fatalf("at the restart the machine was given %q, want %q", restarted, want)
	}

	// The same reply comes again: applied whole, in the link's order, and
	// acknowledged.
	serve(w, "the reply to be acknowledged", ackedPast(0))
	redelivered := machine.done()[len(restarted):]
	if len(redelivered) == 0 || redelivered[0] != "settings" || !slices.Contains(redelivered, "limits "+teamA) || !slices.Contains(redelivered, "limits "+teamB) {
		t.Fatalf("with the reply again the machine was given %q, want the settings and then both teams' limits", redelivered)
	}
	if la, err = link(w, teamA); err != nil {
		t.Fatal(err)
	}
	if err = create(w, la, "s1", "grant00000000001"); err != nil {
		t.Fatalf("control: a create once the reply was taken: %v", err)
	}
	if err = w.Destroy(la, "s1", 1); err != nil {
		t.Fatal(err)
	}
	if _, err = link(w, teamC); !errors.Is(err, workercheck.ErrDenied) {
		t.Fatalf("a link of the team the deny list names: %v, want %v", err, workercheck.ErrDenied)
	}
	lb, err := link(w, teamB)
	if err != nil {
		t.Fatal(err)
	}

	// The next reply denies team A, whose link is live, gives it limits
	// again, and withdraws and removes team B. Once it is acknowledged the
	// reports read two hours on, when every team's limits have ended.
	acked := ackSeq()
	second := denyList(2, teamA)
	removal := f.removeTeamOrder(func(o *fleet.RemoveTeamOrder) { o.TeamID, o.WithdrawalSeq = teamB, 17 })
	answer([]string{removal}, limits(teamA, 2, now.Add(time.Hour)), serveOrder(teamB, workercheck.ActionWithdraw, 17), second)
	var stale []string
	var early bool
	serve(w, "the second reply to be acknowledged and the stale limits reported", func() bool {
		if !ackedPast(acked)() {
			return false
		}
		seen := f.seen()
		if later.CompareAndSwap(0, int64(2*time.Hour)) {
			early = slices.ContainsFunc(seen, func(r fleet.Report) bool { return len(r.StaleLimits) > 0 })
			return false
		}
		for _, r := range seen {
			if len(r.StaleLimits) > 0 {
				stale = r.StaleLimits
				return true
			}
		}
		return false
	})
	mu.Lock()
	if !slices.Contains(closed, la) || !slices.Contains(closed, lb) {
		t.Errorf("the links the deny list and the removal closed: %d told, want team A's and team B's", len(closed))
	}
	mu.Unlock()
	if w.Current(la) || w.Current(lb) {
		t.Error("a denied or removed team's link is still live")
	}
	if acts := machine.done(); !slices.Contains(acts, "removed "+teamB) || slices.Contains(acts, "removed "+teamA) {
		t.Errorf("the machine was given %q, want team B removed and team A left", acts)
	}
	if _, err = link(w, teamB); !errors.Is(err, workercheck.ErrNotServed) {
		t.Errorf("a link of the removed team: %v, want %v", err, workercheck.ErrNotServed)
	}
	if early || !slices.Equal(stale, []string{teamA}) {
		t.Errorf("stale limits in the reports: named before they ended %v, then %q; want team A only, and not the removed team", early, stale)
	}
	later.Store(0)

	// A start hands the deny list the link holds to the checks again,
	// here to checks that lost what they stored: the list holds though no
	// reply carries it.
	answer(nil)
	mu.Lock()
	replayed = nil
	mu.Unlock()
	w = start(workercheck.FileStore{Path: filepath.Join(t.TempDir(), "checks.json")})
	serve(w, "the deny list to be handed over at the start", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(replayed) > 0
	})
	mu.Lock()
	if replayed[0] != second.Envelope {
		t.Error("the list handed over at the start is not the newest the link holds")
	}
	mu.Unlock()
	if _, err = link(w, teamA); !errors.Is(err, workercheck.ErrDenied) {
		t.Errorf("a link of the denied team after the start: %v, want %v", err, workercheck.ErrDenied)
	}
}
