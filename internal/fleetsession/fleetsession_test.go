package fleetsession

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/operator"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	"github.com/3xDevOps/cloudfield/internal/workercheck/checktest"
	limitsv1 "github.com/3xDevOps/cloudfield/wire/limits/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

const (
	testOperator = "operator-1"
	testCell     = "cell-1"
	testWorker   = "worker-1"
	teamA        = "taaaaaaaaaaaa"
	teamB        = "tbbbbbbbbbbbb"
)

func testKey(seed byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(slices.Repeat([]byte{seed}, ed25519.SeedSize))
}

func keys(key ed25519.PrivateKey) func(time.Time) []ed25519.PublicKey {
	return func(time.Time) []ed25519.PublicKey { return []ed25519.PublicKey{key.Public().(ed25519.PublicKey)} }
}

// machine records what the checks put in force. fail, when set, is what
// every call returns, failOn the one act that fails, and failSettings
// what a call for the cell's settings returns. settling, when set, gets each such call as it begins
// and holds it until it is given back.
type machine struct {
	mu           sync.Mutex
	acts         []string
	fail         error
	failOn       string
	failSettings error
	settling     chan struct{}
}

func (m *machine) refuseSettings(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failSettings = err
}

func (m *machine) act(what string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return m.fail
	}
	if what == m.failOn {
		return errors.New(what + " cannot be done")
	}
	m.acts = append(m.acts, what)
	return nil
}

func (m *machine) TeamLimits(_ context.Context, team teamkey.Key, _ operator.Limits) error {
	return m.act("limits " + team.String())
}
func (m *machine) CellSettings(context.Context, workercheck.Settings) error {
	m.mu.Lock()
	settling, err := m.settling, m.failSettings
	m.mu.Unlock()
	if settling != nil {
		settling <- struct{}{}
		<-settling
	}
	if err != nil {
		return err
	}
	return m.act("settings")
}
func (m *machine) TeamRemoved(_ context.Context, team teamkey.Key) error {
	return m.act("removed " + team.String())
}

func (m *machine) done() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.acts)
}

type bench struct {
	t         *testing.T
	dir       string
	joined    *fleetlink.Joined
	identity  ed25519.PrivateKey
	placement ed25519.PrivateKey
	machine   *machine
	now       time.Time
	// statements lets a session path started after it is set take a
	// create under a statement.
	statements bool
}

func newBench(t *testing.T) *bench {
	t.Helper()
	b := &bench{t: t, dir: t.TempDir(), identity: testKey(1), placement: testKey(2), machine: &machine{}, now: time.Now().UTC().Truncate(time.Second)}
	if err := os.MkdirAll(filepath.Join(b.dir, "host"), 0o700); err != nil {
		t.Fatal(err)
	}
	b.joined = &fleetlink.Joined{WorkerID: testWorker}
	b.joined.Operator, b.joined.CellID = testOperator, testCell
	return b
}

func (b *bench) parts() Parts {
	return Parts{Identity: keys(b.identity), Placement: keys(b.placement), Enforcer: b.machine, StatementCreates: b.statements}
}

func (b *bench) start() *Sessions {
	b.t.Helper()
	s, err := Start(b.t.Context(), b.dir, b.joined, b.parts())
	if err != nil {
		b.t.Fatal(err)
	}
	s.LocalReady(true)
	s.DenyListPending(false)
	return s
}

// assign hands the fleet link's hook a serve order for team at epoch.
func (b *bench) assign(s *Sessions, team string, epoch, seq int64) error {
	return b.order(s, team, workercheck.ActionAssign, epoch, seq)
}

func (b *bench) order(s *Sessions, team, action string, epoch, seq int64) error {
	order := b.serveOrder(team, action, epoch, seq)
	return s.Options(fleetlink.Options{}).ApplyAssignment(b.t.Context(), testOperator, testCell, string(signed.ServeOrder), order, keys(b.identity)(b.now), b.now)
}

func (b *bench) serveOrder(team, action string, epoch, seq int64) string {
	o := workercheck.ServeOrder{
		Version: 1, Operator: testOperator, CellID: testCell, WorkerID: testWorker, TeamID: team, Epoch: epoch,
		Action: action, Seq: seq, IssuedAt: signed.At(b.now),
	}
	if action == workercheck.ActionAssign {
		o.Address = "controller.test:2222"
	}
	return checktest.Sign(b.identity, signed.ServeOrder, o)
}

// remove hands the fleet link's hook the machine order that removes team,
// withdrawn by the serve order numbered withdrawal at epoch.
func (b *bench) remove(s *Sessions, team string, epoch, withdrawal int64) error {
	order := checktest.Sign(b.placement, signed.MachineOrder, workercheck.RemoveTeamOrder{
		Version: 1, Operator: testOperator, CellID: testCell, WorkerID: testWorker, OrderID: "remove-" + team, Action: workercheck.ActionRemoveTeam,
		TeamID: team, Epoch: epoch, WithdrawalSeq: withdrawal, IssuedAt: signed.At(b.now), NotAfter: signed.At(b.now.Add(time.Hour)),
	})
	return s.Options(fleetlink.Options{}).RemoveTeam(b.t.Context(), testOperator, testCell, string(signed.MachineOrder), order, keys(b.placement)(b.now), b.now)
}

// settings hands the fleet link's hook a settings document for the cell.
func (b *bench) settings(s *Sessions, seq uint64) error {
	floor := int64(500)
	doc := checktest.Sign(limitsKey, signed.Settings, workercheck.SettingsDocument{
		Version: 1, MinReader: 1, Operator: testOperator, CellID: testCell, Seq: seq,
		IssuedAt: signed.At(b.now.Add(-time.Minute)), NotAfter: signed.At(b.now.Add(time.Hour)), Settings: workercheck.Settings{CPUFloorMillicores: &floor},
	})
	return s.Options(fleetlink.Options{}).ApplyPolicy(b.t.Context(), testOperator, testCell, string(signed.Settings), doc, keys(limitsKey)(b.now), b.now)
}

// limit hands the fleet link's hook a limits document for team.
func (b *bench) limit(s *Sessions, team string, seq uint64) error {
	return s.Options(fleetlink.Options{}).ApplyPolicy(b.t.Context(), testOperator, testCell, string(signed.Limits), b.limits(team, seq), keys(limitsKey)(b.now), b.now)
}

var limitsKey = testKey(3)

func (b *bench) limits(team string, seq uint64) string {
	return checktest.Sign(limitsKey, signed.Limits, limitsv1.Document{
		Version: 1, MinReader: 1, Operator: testOperator, TeamID: team, Seq: seq,
		IssuedAt: signed.At(b.now.Add(-time.Minute)), NotAfter: signed.At(b.now.Add(time.Hour)), Limits: operator.Limits{VCPUs: 8, MemoryBytes: 16 << 30},
	})
}

// open opens a link for the controller of team that holds host, at epoch.
func (b *bench) open(s *Sessions, team string, host ed25519.PrivateKey) (*workercheck.Link, error) {
	return b.openUnder(b.identity, s, team, host)
}

// openUnder is open with a team certificate that identity signed.
func (b *bench) openUnder(identity ed25519.PrivateKey, s *Sessions, team string, host ed25519.PrivateKey) (*workercheck.Link, error) {
	return dialed(s, team, host.Public().(ed25519.PublicKey), b.certificate(identity, team, 3, host), b.now, func() {})
}

// certificate is the team certificate, signed by identity, of the
// controller of team that holds host, at epoch.
func (b *bench) certificate(identity ed25519.PrivateKey, team string, epoch int64, host ed25519.PrivateKey) string {
	return checktest.Sign(identity, signed.TeamCertificate, workercheck.TeamCertificate{
		Version: 1, Operator: testOperator, CellID: testCell, TeamID: team, Epoch: epoch,
		PublicKey: encodeKey(host.Public().(ed25519.PublicKey)), IssuedAt: signed.At(b.now.Add(-time.Minute)), NotAfter: signed.At(b.now.Add(time.Hour)),
	})
}

// dialed opens a link on a connection this machine dialed under the order
// it holds for team now, on which the controller proved it holds host and
// presents certificate.
func dialed(s *Sessions, team string, host ed25519.PublicKey, certificate string, now time.Time, shut func()) (*workercheck.Link, error) {
	target := workercheck.DialTarget{Team: teamkey.Key(team)}
	for _, held := range s.worker.DialTargets() {
		if held.Team == target.Team {
			target = held
		}
	}
	return open(s.Dial(target), host, certificate, now, shut)
}

// open opens the link of the connection d, on which the controller proved
// it holds host and presents certificate.
func open(d *Dialed, host ed25519.PublicKey, certificate string, now time.Time, shut func()) (*workercheck.Link, error) {
	key, err := ssh.NewPublicKey(host)
	if err != nil {
		return nil, err
	}
	if err = d.HostKey("", nil, key); err != nil {
		return nil, err
	}
	return d.Open(certificate, now, shut)
}

func encodeKey(key ed25519.PublicKey) string { return base64.RawURLEncoding.EncodeToString(key) }

func TestAMachineThatLacksAPartHasNoSessionPath(t *testing.T) {
	b := newBench(t)
	for name, strip := range map[string]func(*Parts){
		"the identity keys in force":      func(p *Parts) { p.Identity = nil },
		"the placement keys in force":     func(p *Parts) { p.Placement = nil },
		"what holds a team to its limits": func(p *Parts) { p.Enforcer = nil },
	} {
		parts := b.parts()
		strip(&parts)
		if _, err := Start(t.Context(), b.dir, b.joined, parts); err == nil || !strings.Contains(err.Error(), "lacks "+name) {
			t.Errorf("start without %s = %v", name, err)
		}
	}
	if _, err := Start(t.Context(), b.dir, b.joined, Parts{}); err == nil || strings.Count(err.Error(), ",") != 2 {
		t.Errorf("start with no part = %v", err)
	}
	unnamed := &fleetlink.Joined{WorkerID: testWorker}
	if _, err := Start(t.Context(), b.dir, unnamed, b.parts()); err == nil || !strings.Contains(err.Error(), "no machine certificate") {
		t.Errorf("start of a worker no certificate named = %v", err)
	}
	if _, err := os.Stat(filepath.Join(b.dir, "host", "checks.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused start left state: %v", err)
	}
}

// A call acts for the team of the link it came on, while the worker's
// checks hold that link open, whatever else is on the machine.
func TestACallActsForTheTeamOfItsLink(t *testing.T) {
	b := newBench(t)
	s := b.start()
	for _, team := range []string{teamA, teamB} {
		if err := b.assign(s, team, 3, 1); err != nil {
			t.Fatalf("assign %s: %v", team, err)
		}
		if err := b.limit(s, team, 1); err != nil {
			t.Fatalf("limits of %s: %v", team, err)
		}
	}
	if got := b.machine.done(); !slices.Equal(got, []string{"limits " + teamA, "limits " + teamB}) {
		t.Errorf("the assignments put in force %v", got)
	}
	a, err := b.open(s, teamA, testKey(11))
	if err != nil {
		t.Fatal(err)
	}
	other, err := b.open(s, teamB, testKey(12))
	if err != nil {
		t.Fatal(err)
	}
	var team teamkey.Key
	if team, err = s.Team(WithLink(t.Context(), a)); err != nil || team != teamA {
		t.Errorf("a call on team A's link acts for %q, %v", team, err)
	}
	if team, err = s.Team(WithLink(t.Context(), other)); err != nil || team != teamB {
		t.Errorf("a call on team B's link acts for %q, %v", team, err)
	}
	if team, err = s.Team(t.Context()); err == nil {
		t.Errorf("a call on no link acts for %q", team)
	}
	if team, err = s.Team(WithLink(t.Context(), nil)); err == nil {
		t.Errorf("a call on a nil link acts for %q", team)
	}
	// A link the checks did not open names no team, whatever it says.
	forged := &workercheck.Link{Team: teamA, Controller: a.Controller, Epoch: a.Epoch}
	if team, err = s.Team(WithLink(t.Context(), forged)); !errors.Is(err, workercheck.ErrLinkClosed) {
		t.Errorf("a call on a link the checks did not open acts for %q, %v", team, err)
	}

	// A controller at a higher epoch closes the team's earlier link, and
	// only that team's.
	if err = b.assign(s, teamA, 4, 2); err != nil {
		t.Fatal(err)
	}
	if team, err = s.Team(WithLink(t.Context(), a)); !errors.Is(err, workercheck.ErrLinkClosed) {
		t.Errorf("a call on a link of an earlier epoch acts for %q, %v", team, err)
	}
	if team, err = s.Team(WithLink(t.Context(), other)); err != nil || team != teamB {
		t.Errorf("team B's link after team A's epoch rose: %q, %v", team, err)
	}
	s.CloseLink(other)
	if team, err = s.Team(WithLink(t.Context(), other)); !errors.Is(err, workercheck.ErrLinkClosed) {
		t.Errorf("a call on a closed link acts for %q, %v", team, err)
	}
}

// What the checks hold outlasts a restart, and a machine that cannot put
// it back in force has no session path.
func TestARestartPutsBackWhatTheChecksHold(t *testing.T) {
	b := newBench(t)
	s := b.start()
	if err := b.assign(s, teamA, 3, 1); err != nil {
		t.Fatal(err)
	}
	if err := b.limit(s, teamA, 1); err != nil {
		t.Fatal(err)
	}
	b.machine = &machine{}
	again := b.start()
	if got := b.machine.done(); !slices.Equal(got, []string{"limits " + teamA}) {
		t.Errorf("a restart put in force %v", got)
	}
	if _, err := b.open(again, teamA, testKey(11)); err != nil {
		t.Errorf("a link for the team held before the restart: %v", err)
	}
	if _, err := b.open(again, teamB, testKey(12)); !errors.Is(err, workercheck.ErrTarget) {
		t.Errorf("a link for a team this machine does not serve: %v", err)
	}
	b.machine = &machine{fail: errors.New("the slice cannot be set")}
	if _, err := Start(t.Context(), b.dir, b.joined, b.parts()); err == nil || !strings.Contains(err.Error(), "the slice cannot be set") {
		t.Errorf("a start that cannot hold a team to its limits = %v", err)
	}
}

// An assignment holds a team to nothing by itself: no VM starts for a
// team until this machine has taken its limits, since this start.
func TestNoVMStartsForATeamHeldToNoLimits(t *testing.T) {
	b := newBench(t)
	s := b.start()
	if err := s.MayStart(teamA); err == nil {
		t.Fatal("a VM may start for a team this machine does not serve")
	}
	if err := b.assign(s, teamA, 3, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := b.open(s, teamA, testKey(11)); err != nil {
		t.Fatalf("the assigned team's link: %v", err)
	}
	if got := b.machine.done(); len(got) != 0 {
		t.Fatalf("an assignment with no limits document put in force %v", got)
	}
	if err := s.MayStart(teamA); err == nil || !strings.Contains(err.Error(), "holds team "+teamA+" to no limits") {
		t.Fatalf("a VM for a team assigned and held to no limits: %v", err)
	}
	if err := b.limit(s, teamA, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.MayStart(teamA); err != nil {
		t.Errorf("a VM for a team held to its limits: %v", err)
	}
	if err := s.MayStart(teamB); err == nil {
		t.Error("team A's limits let team B start")
	}
	// The limits stand and the machine's self-test does not.
	s.LocalReady(false)
	if err := s.MayStart(teamA); err == nil || !strings.Contains(err.Error(), "self-test") {
		t.Errorf("a VM on a machine whose self-test refused it: %v", err)
	}
	s.LocalReady(true)

	// Limits the machine did not take hold the team to nothing.
	b.machine.mu.Lock()
	b.machine.fail = errors.New("the slice cannot be set")
	b.machine.mu.Unlock()
	if err := b.limit(s, teamA, 2); err == nil {
		t.Fatal("limits the machine refused were taken")
	}
	if err := s.MayStart(teamA); err == nil {
		t.Error("a VM may start after limits the machine did not take")
	}

	// A restart knows only what it put back in force itself, and nothing
	// of a self-test before it.
	b.machine = &machine{}
	again, err := Start(t.Context(), b.dir, b.joined, b.parts())
	if err != nil {
		t.Fatal(err)
	}
	if err = again.MayStart(teamA); err == nil || !strings.Contains(err.Error(), "self-test") {
		t.Errorf("a VM after a restart, before any self-test: %v", err)
	}
	again.LocalReady(true)
	again.DenyListPending(false)
	if err := again.MayStart(teamA); err != nil {
		t.Errorf("after a restart that put the limits back: %v", err)
	}
	if err := again.MayStart(teamB); err == nil {
		t.Error("after a restart a VM may start for a team held to no limits")
	}
}

// A team this machine was told to remove is held to nothing, then and
// after a restart, until an assignment puts its limits in force anew.
func TestNoVMStartsForARemovedTeam(t *testing.T) {
	b := newBench(t)
	s := b.start()
	for _, team := range []string{teamA, teamB} {
		if err := b.assign(s, team, 3, 1); err != nil {
			t.Fatal(err)
		}
		if err := b.limit(s, team, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.order(s, teamB, workercheck.ActionWithdraw, 3, 2); err != nil {
		t.Fatal(err)
	}
	if err := b.remove(s, teamB, 3, 2); err != nil {
		t.Fatal(err)
	}
	if got := b.machine.done(); !slices.Contains(got, "removed "+teamB) {
		t.Fatalf("the removal put in force %v", got)
	}
	check := func(s *Sessions, when string) {
		t.Helper()
		if err := s.MayStart(teamB); err == nil {
			t.Errorf("%s: a VM may start for the removed team", when)
		}
		if err := s.MayStart(teamA); err != nil {
			t.Errorf("%s: the team that stayed: %v", when, err)
		}
	}
	check(s, "after the removal")
	b.machine = &machine{}
	again := b.start()
	check(again, "after a restart")
	if err := b.assign(again, teamB, 3, 3); err != nil {
		t.Fatal(err)
	}
	if got := b.machine.done(); !slices.Contains(got, "limits "+teamB) {
		t.Errorf("the assignment anew put in force %v, not the team's limits", got)
	}
	if err := again.MayStart(teamB); err != nil {
		t.Errorf("the team assigned anew, its limits in force: %v", err)
	}
}

// The cell's settings set every team's slice again, and may fail part
// way: no VM starts while they are being put in force, nor after they
// failed, until they were put in force whole.
func TestNoVMStartsWhileTheCellsSettingsAreNotInForce(t *testing.T) {
	b := newBench(t)
	s := b.start()
	if err := b.assign(s, teamA, 3, 1); err != nil {
		t.Fatal(err)
	}
	if err := b.limit(s, teamA, 1); err != nil {
		t.Fatal(err)
	}
	if err := b.assign(s, teamB, 3, 1); err != nil {
		t.Fatal(err)
	}
	starts := func(when string, a bool) {
		t.Helper()
		if err := s.MayStart(teamA); (err == nil) != a {
			t.Errorf("%s: a VM for the limited team: %v", when, err)
		}
		if err := s.MayStart(teamB); err == nil {
			t.Errorf("%s: a VM may start for the team held to no limits", when)
		}
	}
	starts("before any settings", true)

	b.machine.refuseSettings(errors.New("one slice was not set"))
	if err := b.settings(s, 1); err == nil {
		t.Fatal("settings the machine refused were taken")
	}
	starts("after settings that failed", false)
	// Limits taken meanwhile do not stand in for the settings.
	if err := b.limit(s, teamA, 2); err != nil {
		t.Fatal(err)
	}
	starts("after limits taken under failed settings", false)

	b.machine.refuseSettings(nil)
	settling := make(chan struct{})
	b.machine.mu.Lock()
	b.machine.settling = settling
	b.machine.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- b.settings(s, 1) }()
	<-settling
	starts("while the settings are put in force", false)
	settling <- struct{}{}
	if err := <-done; err != nil {
		t.Fatalf("the settings again: %v", err)
	}
	starts("after the settings were put in force whole", true)
}

// A restart that puts one team's limits back and not another's has no
// session path: no team's VM starts on a machine put back in part.
func TestARestartThatFailsForOneTeamHasNoSessionPath(t *testing.T) {
	b := newBench(t)
	s := b.start()
	for _, team := range []string{teamA, teamB} {
		if err := b.assign(s, team, 3, 1); err != nil {
			t.Fatal(err)
		}
		if err := b.limit(s, team, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.settings(s, 1); err != nil {
		t.Fatal(err)
	}
	last := max(teamA, teamB)
	b.machine = &machine{failOn: "limits " + last}
	again, err := Start(t.Context(), b.dir, b.joined, b.parts())
	if err == nil || again != nil {
		t.Fatalf("a start that put back one team of two = %v, %v", again, err)
	}
	if got := b.machine.done(); !slices.Equal(got, []string{"settings", "limits " + min(teamA, teamB)}) {
		t.Errorf("the start put in force %v before it failed", got)
	}
}

// Until the fleet link says its deny list is in force, and whenever it
// says it may not be, no link opens, whatever the checks hold. A link
// that is open goes on.
func TestNoLinkOpensWhileADenyListIsPending(t *testing.T) {
	b := newBench(t)
	s, err := Start(t.Context(), b.dir, b.joined, b.parts())
	if err != nil {
		t.Fatal(err)
	}
	if err = b.assign(s, teamA, 3, 1); err != nil {
		t.Fatal(err)
	}
	if _, err = b.open(s, teamA, testKey(11)); err == nil || !strings.Contains(err.Error(), "deny list") {
		t.Errorf("a link before the fleet link said anything of its deny list: %v", err)
	}
	s.DenyListPending(false)
	l, err := b.open(s, teamA, testKey(11))
	if err != nil {
		t.Fatalf("a link once no deny list is pending: %v", err)
	}
	s.DenyListPending(true)
	if _, err = b.open(s, teamA, testKey(12)); err == nil || !strings.Contains(err.Error(), "deny list") {
		t.Errorf("a link while a deny list is pending: %v", err)
	}
	if team, teamErr := s.Team(WithLink(t.Context(), l)); teamErr != nil || team != teamA {
		t.Errorf("while a deny list is pending a call on an open link acts for %q, %v", team, teamErr)
	}
	s.LocalReady(true)
	if err = b.limit(s, teamA, 1); err != nil {
		t.Fatal(err)
	}
	if err = s.MayStart(teamA); err != nil {
		t.Errorf("while a deny list is pending a VM for a team with an open link: %v", err)
	}
}

// heldStore keeps the checks' state in memory. Once held is set, a Save
// says on saving that it began and returns when release is closed. While
// err is set, a Save fails with it.
type heldStore struct {
	mu      sync.Mutex
	state   workercheck.State
	err     error
	held    bool
	saving  chan struct{}
	release chan struct{}
}

func (h *heldStore) Load() (workercheck.State, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state, nil
}

func (h *heldStore) Save(s workercheck.State) error {
	h.mu.Lock()
	held := h.held
	h.mu.Unlock()
	if held {
		h.saving <- struct{}{}
		<-h.release
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return h.err
	}
	h.state = s
	return nil
}

func (h *heldStore) fail(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.err = err
}

// within fails the test unless do returns before a deadline.
func within(t *testing.T, what string, do func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		do()
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not return", what)
	}
}

// While the checks are storing a deny list they were handed, it is not in
// force and not refused either. No link opens, before a key is asked for
// or an epoch written, no call goes on and no VM starts, and none of them
// waits for the store.
func TestADenyListBeingStoredHoldsTheSessionPath(t *testing.T) {
	b := newBench(t)
	store := &heldStore{saving: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(sync.OnceFunc(func() { close(store.release) }))
	var asked atomic.Int32
	limits := &applied{Enforcer: b.machine, teams: map[teamkey.Key]bool{}}
	w, err := workercheck.New(workercheck.Config{
		Operator: testOperator, Cell: testCell, Worker: testWorker, Store: store, Enforcer: limits, Placement: keys(b.placement),
		Identity: func(now time.Time) []ed25519.PublicKey {
			asked.Add(1)
			return keys(b.identity)(now)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &Sessions{worker: w, limits: limits, localReady: true, links: map[*workercheck.Link]*conn{}}
	if err = b.assign(s, teamA, 3, 1); err != nil {
		t.Fatal(err)
	}
	if err = b.limit(s, teamA, 1); err != nil {
		t.Fatal(err)
	}
	l, err := b.open(s, teamA, testKey(12))
	if err != nil {
		t.Fatal(err)
	}

	denied := testKey(11)
	list := checktest.Sign(b.identity, signed.DenyList, workercheck.DenyList{
		Version: 1, Operator: testOperator, CellID: testCell, Seq: 1, IssuedAt: signed.At(b.now),
		Controllers: []string{encodeKey(denied.Public().(ed25519.PublicKey))}, Workers: []string{}, Teams: []string{},
	})
	// A connection dialed before the list came: the checks answer nothing
	// while they store it.
	dialing := s.Dial(s.Targets()[0])
	store.mu.Lock()
	store.held = true
	store.mu.Unlock()
	taken := make(chan error, 1)
	go func() {
		taken <- s.Options(fleetlink.Options{}).ApplyDenyList(context.Background(), testOperator, testCell, string(signed.DenyList), list, keys(b.identity)(b.now), b.now)
	}()
	select {
	case <-store.saving:
	case <-time.After(10 * time.Second):
		t.Fatal("the checks did not begin to store the deny list")
	}

	before := asked.Load()
	within(t, "a link while the deny list is being stored", func() {
		if _, openErr := open(dialing, denied.Public().(ed25519.PublicKey), b.certificate(b.identity, teamA, 3, denied), b.now, func() {}); openErr == nil || !strings.Contains(openErr.Error(), "deny list") {
			t.Errorf("the denied controller's link while the deny list is being stored: %v", openErr)
		}
	})
	if asked.Load() != before {
		t.Error("a link refused for a deny list being stored asked for the identity keys")
	}
	within(t, "a call while the deny list is being stored", func() {
		if team, teamErr := s.Team(WithLink(t.Context(), l)); teamErr == nil || !strings.Contains(teamErr.Error(), "deny list") {
			t.Errorf("while the deny list is being stored a call acts for %q, %v", team, teamErr)
		}
	})
	within(t, "a start while the deny list is being stored", func() {
		if startErr := s.MayStart(teamA); startErr == nil || !strings.Contains(startErr.Error(), "deny list") {
			t.Errorf("a VM while the deny list is being stored: %v", startErr)
		}
	})

	store.mu.Lock()
	store.held = false
	store.mu.Unlock()
	store.release <- struct{}{}
	select {
	case err = <-taken:
	case <-time.After(10 * time.Second):
		t.Fatal("the checks did not finish storing the deny list")
	}
	if err != nil {
		t.Fatalf("the deny list: %v", err)
	}
	stored, _ := store.Load()
	if epoch := stored.Epochs[teamA]; epoch != 3 {
		t.Errorf("the team is at epoch %d: the denied controller raised it", epoch)
	}
	if team, teamErr := s.Team(WithLink(t.Context(), l)); teamErr != nil || team != teamA {
		t.Errorf("once the deny list is in force a call on the link it does not name acts for %q, %v", team, teamErr)
	}
	if _, err = dialed(s, teamA, denied.Public().(ed25519.PublicKey), b.certificate(b.identity, teamA, 3, denied), b.now, func() {}); !errors.Is(err, workercheck.ErrDenied) {
		t.Errorf("the denied controller's link once the list is in force: %v", err)
	}
}
