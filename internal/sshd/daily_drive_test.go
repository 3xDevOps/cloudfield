package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	grants "github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/push"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// Incarnations as the scheduler writes them: 48 hex digits.
const (
	shellOne = "8f3a51c2d9e04b7a6c1d2e3f405162738495a6b7c8d9e0f1"
	shellTwo = "1c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6f708192a3b4c5d6e7"
)

// driveDev is a development broker with in-memory terminals whose surface
// leases are the real control service's. It records each call it admits
// and the principal of each, and runs afterStep after each step it sends.
type driveDev struct {
	ctl       *control.Service
	mu        sync.Mutex
	terminals map[string]*protocol.DevTerminal
	calls     []string
	callers   []control.Principal
	afterStep func(step int)
	steps     int
	browser   driveBrowser
	captures  []protocol.DevArtifact
	clock     *driveClock
	// stopLate makes a terminal stop time out before its process is seen
	// to end.
	stopLate bool
	// before, when set, runs at the start of every call with its method.
	before func(method string)
	// forCard and forRun are the methods called marked as reads for a card
	// and the methods called unmarked.
	forCard, forRun []string
	// ranThen, when set, fails each resize after it took effect, as a
	// readback or a check after the call does.
	ranThen error
	// asleep, when set, fails a card's terminal or browser read as the
	// scheduler fails one of a session not awake.
	asleep error
	// holderChanged, when set, runs each time a surface lease is taken or
	// given up, as the control service reports it.
	holderChanged func()
}

// driveClock is the control service's clock, which a test moves on.
type driveClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *driveClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *driveClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newDriveDev(ctl *control.Service, clock *driveClock) *driveDev {
	return &driveDev{ctl: ctl, clock: clock, terminals: map[string]*protocol.DevTerminal{
		"shell": {TerminalID: "shell", Incarnation: shellOne, Name: "shell", StartedBy: "member", Cols: 80, Rows: 24, Process: protocol.DevProcessState{State: "running"}},
	}, browser: newDriveBrowser(), captures: driveCaptures()}
}

func (d *driveDev) record(p control.Principal, call string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls, d.callers = append(d.calls, call), append(d.callers, p)
}

func (d *driveDev) sent(prefix string) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(d.calls), func(c string) bool { return !strings.HasPrefix(c, prefix) })
}

func (d *driveDev) terminal(id string) *protocol.DevTerminal {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.terminals[id]
}

func (d *driveDev) stepped() {
	d.mu.Lock()
	d.steps++
	n, hook := d.steps, d.afterStep
	d.mu.Unlock()
	if hook != nil {
		hook(n)
	}
}

func (d *driveDev) Call(ctx context.Context, run domain.Run, p control.Principal, method string, raw json.RawMessage, authorize func(context.Context) error) (any, error) {
	if err := authorize(ctx); err != nil {
		return nil, err
	}
	d.mu.Lock()
	before := d.before
	d.mu.Unlock()
	if before != nil {
		before(method)
	}
	surfaceOf := func(s protocol.DevSurface) control.Surface {
		return control.Surface{Kind: control.SurfaceKind(s.Kind), ID: s.ID, Incarnation: s.Incarnation}
	}
	admit := func() error { return authorize(ctx) }
	d.mu.Lock()
	if scheduler.ReadsForACard(ctx) {
		d.forCard = append(d.forCard, method)
		if d.asleep != nil && (strings.HasPrefix(method, "dev.browser.") || method == protocol.MethodDevTerminalList) {
			d.mu.Unlock()
			return nil, d.asleep
		}
	} else {
		d.forRun = append(d.forRun, method)
	}
	d.mu.Unlock()
	if out, err, ok := d.browserCall(run, p, method, raw, admit); ok {
		return out, err
	}
	switch method {
	case protocol.MethodDevTerminalList:
		d.mu.Lock()
		defer d.mu.Unlock()
		out := protocol.DevTerminalListResult{}
		for _, t := range d.terminals {
			out.Terminals = append(out.Terminals, *t)
		}
		return out, nil
	case protocol.MethodDevTerminalStart:
		var req protocol.DevTerminalStartParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		d.record(p, fmt.Sprintf("start:%q:%dx%d", req.Command, req.Cols, req.Rows))
		d.mu.Lock()
		defer d.mu.Unlock()
		t := &protocol.DevTerminal{TerminalID: "tab-1", Incarnation: shellTwo, Name: "tab-1", StartedBy: string(p.Kind), Cols: req.Cols, Rows: req.Rows, Process: protocol.DevProcessState{State: "running"}}
		d.terminals[t.TerminalID] = t
		return protocol.DevTerminalStartResult{Terminal: *t}, nil
	case protocol.MethodDevControlStatus:
		var req protocol.DevControlStatusParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		out := protocol.DevControlStatusResult{Surface: req.Surface}
		if snap, ok := d.ctl.SurfaceStatus(string(run.ID), surfaceOf(req.Surface)); ok {
			out.Controller = &protocol.DevController{Kind: string(snap.Principal.Kind), MemberID: string(snap.Principal.MemberID), RunID: string(snap.Principal.RunID)}
		}
		return out, nil
	case protocol.MethodDevControlAcquire:
		var req protocol.DevControlAcquireParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		d.record(p, "acquire")
		d.mu.Lock()
		fails := d.browser.fails
		d.mu.Unlock()
		if fails != nil && req.Surface.Kind == string(control.SurfaceBrowser) {
			return nil, fmt.Errorf("browser acquire: %w", fails)
		}
		snap, _, err := d.ctl.AcquireSurface(string(run.ID), surfaceOf(req.Surface), p, req.ControlSessionID, req.Takeover, req.ExpectedGeneration, admit)
		if err != nil {
			return nil, err
		}
		return protocol.DevControlAcquireResult{DevControlStatusResult: protocol.DevControlStatusResult{Surface: req.Surface, Controller: &protocol.DevController{
			Kind: string(p.Kind), MemberID: string(p.MemberID), DevControlFence: protocol.DevControlFence{ControlSessionID: snap.SessionID, ControlGeneration: snap.Generation}}}}, nil
	case protocol.MethodDevTerminalResize:
		var req protocol.DevTerminalResizeParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		surface := control.Surface{Kind: control.SurfaceTerminal, ID: req.TerminalID, Incarnation: req.Incarnation}
		err := d.ctl.AdmitSurface(string(run.ID), surface, p, req.ControlSessionID, req.ControlGeneration, func() error {
			if err := admit(); err != nil {
				return err
			}
			if state := d.terminal(req.TerminalID).Process.State; state == "exited" || state == "stopped" {
				return ptyhost.ErrSessionEnded
			}
			d.record(p, fmt.Sprintf("resize:%s:%dx%d", req.TerminalID, req.Cols, req.Rows))
			d.mu.Lock()
			defer d.mu.Unlock()
			d.terminals[req.TerminalID].Cols, d.terminals[req.TerminalID].Rows = req.Cols, req.Rows
			return nil
		})
		if err != nil {
			return nil, err
		}
		d.stepped()
		d.mu.Lock()
		ran := d.ranThen
		d.mu.Unlock()
		if ran != nil {
			return nil, &scheduler.CallRanError{Err: ran}
		}
		return protocol.DevTerminalResizeResult{Terminal: *d.terminal(req.TerminalID)}, nil
	case protocol.MethodDevTerminalStop:
		var req protocol.DevTerminalStopParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		surface := control.Surface{Kind: control.SurfaceTerminal, ID: req.TerminalID, Incarnation: req.Incarnation}
		err := d.ctl.AdmitSurface(string(run.ID), surface, p, req.ControlSessionID, req.ControlGeneration, func() error {
			if err := admit(); err != nil {
				return err
			}
			d.record(p, "stop:"+req.TerminalID)
			d.mu.Lock()
			defer d.mu.Unlock()
			d.terminals[req.TerminalID].Process.State = "stopped"
			return nil
		})
		if err != nil {
			return nil, err
		}
		d.stepped()
		if d.stopLate {
			return protocol.DevTerminalStopResult{Terminal: *d.terminal(req.TerminalID), TimedOut: true}, nil
		}
		return protocol.DevTerminalStopResult{Terminal: *d.terminal(req.TerminalID), Stopped: true}, nil
	}
	return nil, fmt.Errorf("driveDev: unused method %s", method)
}

func (d *driveDev) AttachTerminal(context.Context, domain.Run, control.Principal, protocol.DevTerminalTarget, protocol.DevControlFence, ptyhost.AttachClient, io.ReadWriter, <-chan [2]uint, func(context.Context) error) error {
	return errors.New("driveDev: no attach")
}

func (d *driveDev) BrowserFrames(context.Context, domain.Run, control.Principal, protocol.DevBrowserPageTarget, func(context.Context) error) (<-chan protocol.DevBrowserFrame, func(), error) {
	return nil, nil, errors.New("driveDev: no browser")
}

func (d *driveDev) OpenArtifact(context.Context, domain.Run, control.Principal, string, func(context.Context) error) (protocol.DevArtifact, io.ReadCloser, error) {
	return protocol.DevArtifact{}, nil, errors.New("driveDev: no artifacts")
}

func newDriveEnv(t *testing.T) (*testEnv, *driveDev) {
	t.Helper()
	var dev *driveDev
	clock := &driveClock{t: time.Now().UTC()}
	e := newTestEnv(t, func(c *Config) {
		c.AssistantActions = true
		if c.Control == nil {
			c.Control = control.New(control.Config{Now: clock.now, PersistSurface: func(domain.RunID, control.Surface, control.SurfaceLease) error {
				dev.mu.Lock()
				hook := dev.holderChanged
				dev.mu.Unlock()
				if hook != nil {
					hook()
				}
				return nil
			}})
		}
		dev = newDriveDev(c.Control, clock)
		c.Services.Development = dev
	})
	return e, dev
}

func driveCard(t *testing.T, e *testEnv, member domain.MemberID, p any) (protocol.DailyDriveCardResult, *protocol.Error) {
	t.Helper()
	var card protocol.DailyDriveCardResult
	raw, perr := e.srv.AssistantLocal(member).Call(t.Context(), protocol.MethodDailyDriveCard, repoParams(t, p))
	if perr == nil {
		if err := json.Unmarshal(raw, &card); err != nil {
			t.Fatal(err)
		}
	}
	return card, perr
}

func mustDriveCard(t *testing.T, e *testEnv, p any) protocol.DailyDriveCardResult {
	t.Helper()
	card, perr := driveCard(t, e, e.member.ID, p)
	if perr != nil {
		t.Fatalf("card for %+v: %+v", p, perr)
	}
	return card
}

// runDrive runs params as member's Assistant under running card id, made
// of card.
func runDrive(t *testing.T, e *testEnv, member domain.MemberID, id string, card protocol.DailyDriveCardResult, params json.RawMessage) (protocol.DailyDriveResult, *protocol.Error) {
	t.Helper()
	return runDriveIn(t.Context(), t, e, member, id, card, params)
}

// runDriveIn is runDrive whose call is made in ctx.
func runDriveIn(ctx context.Context, t *testing.T, e *testEnv, member domain.MemberID, id string, card protocol.DailyDriveCardResult, params json.RawMessage) (protocol.DailyDriveResult, *protocol.Error) {
	t.Helper()
	runningDriveCard(t, e, member, id, card, params)
	var out protocol.DailyDriveResult
	raw, perr := e.srv.AssistantLocal(member).Call(grants.WithVoucher(ctx, grants.Voucher{Card: id}), protocol.MethodDailyDrive, params)
	if perr == nil {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
	}
	return out, perr
}

// runningDriveCard stores card id of member's as approved and running params.
func runningDriveCard(t *testing.T, e *testEnv, member domain.MemberID, id string, card protocol.DailyDriveCardResult, params json.RawMessage) {
	t.Helper()
	shown, err := json.Marshal(protocol.AssistantConfirmation{Method: protocol.MethodDailyDrive, Params: params, Daily: &card.Card})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err = e.db.AddAssistantCard(t.Context(), &store.AssistantCard{ID: id, MemberID: member, Method: protocol.MethodDailyDrive, Params: string(params),
		Card: string(shown), Origin: "{}", State: protocol.AssistantCardRunning, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
}

func resizeSteps(sizes ...uint) []protocol.DailyStep {
	var steps []protocol.DailyStep
	for i := 0; i+1 < len(sizes); i += 2 {
		steps = append(steps, protocol.DailyStep{Kind: protocol.DailyStepResize, Cols: sizes[i], Rows: sizes[i+1]})
	}
	return steps
}

func (e *testEnv) shellSteps(steps ...protocol.DailyStep) protocol.DailyDriveParams {
	return protocol.DailyDriveParams{Action: protocol.DailyDriveTerminalSteps, RunID: string(e.run.ID), Terminal: "shell", Steps: steps}
}

func surfaceFree(t *testing.T, e *testEnv, incarnation string) {
	t.Helper()
	if snap, held := e.srv.cfg.Control.SurfaceStatus(string(e.run.ID), control.Surface{Kind: control.SurfaceTerminal, ID: "shell", Incarnation: incarnation}); held {
		t.Fatalf("the batch left the terminal held: %+v", snap)
	}
}

// TestDailyDrivePrincipalFromSocket: the principal of a card's run is the
// member's Assistant, from the socket the call came in on: params cannot
// name one, and the member's own client and a connector cannot run it.
func TestDailyDrivePrincipalFromSocket(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	start := protocol.DailyDriveParams{Action: protocol.DailyDriveTerminalStart, RunID: string(e.run.ID)}
	for _, field := range []string{`"principal":{"kind":"member"}`, `"kind":"member"`, `"member_id":"mem-other"`} {
		raw := json.RawMessage(`{"action":"terminal_start","run_id":"` + string(e.run.ID) + `",` + field + `}`)
		if _, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodDailyDriveCard, raw); perr == nil || perr.Code != protocol.CodeInvalidParams {
			t.Errorf("card naming %s = %+v, want refused", field, perr)
		}
	}
	card := mustDriveCard(t, e, start)
	if _, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodDailyDriveCard, repoParams(t, start)); perr == nil || perr.Code != protocol.CodeDenied {
		t.Errorf("card read from the member's own client = %+v, want refused", perr)
	}
	if _, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodDailyDrive, card.Params); perr == nil || perr.Code != protocol.CodeDenied {
		t.Errorf("run from the member's own client = %+v, want refused", perr)
	}
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	if _, perr := connector.Call(t.Context(), protocol.MethodDailyDrive, card.Params); perr == nil {
		t.Error("run from a connector passed")
	}
	if _, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodDailyDrive, card.Params); perr == nil || perr.Code != protocol.CodeDenied {
		t.Errorf("run from the Assistant without a card = %+v, want refused", perr)
	}
	if got := dev.sent("start"); len(got) != 0 {
		t.Fatalf("a refused start ran: %v", got)
	}
	if _, perr := runDrive(t, e, e.member.ID, "card-start", card, card.Params); perr != nil {
		t.Fatalf("approved start = %+v", perr)
	}
	want := control.Principal{Kind: control.PrincipalAssistant, MemberID: e.member.ID}
	dev.mu.Lock()
	defer dev.mu.Unlock()
	if !slices.Equal(dev.calls, []string{`start:["/bin/bash" "-l"]:80x24`}) || len(dev.callers) != 1 || dev.callers[0] != want {
		t.Fatalf("approved start sent %v as %+v, want one start as %+v", dev.calls, dev.callers, want)
	}
}

// TestTerminalStepsStayWithThePerson: a card starts the account shell,
// resizes and stops a terminal; a step that types into a terminal, and a
// start with a command, are refused before any card.
func TestTerminalStepsStayWithThePerson(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	for _, kind := range []string{"text", "paste", "key", "mouse"} {
		raw := json.RawMessage(`{"action":"terminal_steps","run_id":"` + string(e.run.ID) + `","terminal_id":"shell","steps":[{"kind":"` + kind + `"}]}`)
		_, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodDailyDriveCard, raw)
		if perr == nil || perr.Code != protocol.CodeDenied || perr.Message != protocol.DailyTerminalTypingRefusal {
			t.Errorf("%s step = %+v, want %q", kind, perr, protocol.DailyTerminalTypingRefusal)
		}
	}
	raw := json.RawMessage(`{"action":"terminal_steps","run_id":"` + string(e.run.ID) + `","terminal_id":"shell","steps":[{"kind":"text","text":"ls\n"}]}`)
	if _, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodDailyDriveCard, raw); perr == nil || perr.Message != protocol.DailyTerminalTypingRefusal {
		t.Errorf("step with text = %+v, want %q", perr, protocol.DailyTerminalTypingRefusal)
	}
	for _, command := range []string{`["/bin/bash","-lc","make"]`, `["/bin/bash"]`, `[]`} {
		raw = json.RawMessage(`{"action":"terminal_start","run_id":"` + string(e.run.ID) + `","command":` + command + `}`)
		_, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodDailyDriveCard, raw)
		if perr == nil || perr.Code != protocol.CodeDenied || perr.Message != terminalCommandRefusal {
			t.Errorf("start with command %s = %+v, want %q", command, perr, terminalCommandRefusal)
		}
	}
	card := mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveTerminalStart, RunID: string(e.run.ID), Cols: 120, Rows: 40})
	if card.Card.Body == nil || card.Card.Body.Kind != protocol.DailyBodyCommand || card.Card.Body.Text != "/bin/bash -l" {
		t.Errorf("start card body = %+v, want the account shell", card.Card.Body)
	}
	if got := dev.sent(""); len(got) != 0 {
		t.Fatalf("making cards sent %v", got)
	}
}

// TestTerminalCardPinsTheIncarnation: a steps or stop card pins the
// terminal's incarnation, shown cut; a terminal started again under the
// same name refuses the batch and sends nothing.
func TestTerminalCardPinsTheIncarnation(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	for i, p := range []protocol.DailyDriveParams{
		e.shellSteps(resizeSteps(100, 30)...),
		{Action: protocol.DailyDriveTerminalStop, RunID: string(e.run.ID), Terminal: "shell"},
	} {
		card := mustDriveCard(t, e, p)
		if v := factValueOf(card.Card.Facts, "incarnation"); v != shellOne[:32] {
			t.Fatalf("%s card incarnation fact = %q, want %q", p.Action, v, shellOne[:32])
		}
		dev.mu.Lock()
		dev.terminals["shell"].Incarnation = shellTwo
		dev.mu.Unlock()
		_, perr := runDrive(t, e, e.member.ID, fmt.Sprintf("card-pin-%d", i), card, card.Params)
		if perr == nil || perr.Message != "Not run: terminal shell changed after this card was made." {
			t.Fatalf("%s on a new incarnation = %+v", p.Action, perr)
		}
		dev.mu.Lock()
		dev.terminals["shell"].Incarnation = shellOne
		dev.mu.Unlock()
	}
	if got := dev.sent(""); len(got) != 0 {
		t.Fatalf("refused cards sent %v", got)
	}
}

func factValueOf(facts []protocol.DailyFact, name string) string {
	for _, f := range facts {
		if f.Name == name {
			return f.Value
		}
	}
	return ""
}

// TestDailyDriveSendsOnlyCardSteps: the run sends the card's steps in
// order and nothing else, and params whose steps differ from the card's
// send nothing.
func TestDailyDriveSendsOnlyCardSteps(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	card := mustDriveCard(t, e, e.shellSteps(resizeSteps(100, 30, 120, 40, 90, 20)...))
	rows := card.Card.Body.Rows
	if card.Card.Body.Kind != protocol.DailyBodyTable || len(rows) != 4 || !slices.Equal(rows[1], []string{"1", "resize to 100 × 30"}) || !slices.Equal(rows[3], []string{"3", "resize to 90 × 20"}) {
		t.Fatalf("steps table = %+v", card.Card.Body)
	}
	var tampered protocol.DailyDriveParams
	if err := json.Unmarshal(card.Params, &tampered); err != nil {
		t.Fatal(err)
	}
	tampered.Steps[1].Cols = 500
	raw, err := json.Marshal(tampered)
	if err != nil {
		t.Fatal(err)
	}
	if _, perr := runDrive(t, e, e.member.ID, "card-tampered", card, raw); perr == nil || !strings.HasPrefix(perr.Message, "Not run:") {
		t.Fatalf("steps other than the card's = %+v, want refused", perr)
	}
	if got := dev.sent(""); len(got) != 0 {
		t.Fatalf("tampered steps sent %v", got)
	}
	out, perr := runDrive(t, e, e.member.ID, "card-steps", card, card.Params)
	if perr != nil || out.Done != 3 || out.Total != 3 {
		t.Fatalf("approved steps = %+v, %+v", out, perr)
	}
	want := []string{"acquire", "resize:shell:100x30", "resize:shell:120x40", "resize:shell:90x20"}
	if got := dev.sent(""); !slices.Equal(got, want) {
		t.Fatalf("sent %v, want %v", got, want)
	}
	surfaceFree(t, e, shellOne)
}

// TestAssistantLeaseYieldsToPersonTakeover: a person who takes the
// terminal mid-batch ends it; the next step is not sent and the card says
// who took over.
func TestAssistantLeaseYieldsToPersonTakeover(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	card := mustDriveCard(t, e, e.shellSteps(resizeSteps(100, 30, 120, 40, 90, 20)...))
	_, pat := addMember(t, e, "Pat", domain.RoleCollaborator, false)
	person := control.Principal{Kind: control.PrincipalMember, MemberID: pat.ID}
	dev.afterStep = func(step int) {
		if step == 1 {
			if _, _, err := e.srv.cfg.Control.AcquireSurface(string(e.run.ID), control.Surface{Kind: control.SurfaceTerminal, ID: "shell", Incarnation: shellOne},
				person, "tab", true, 0, func() error { return nil }); err != nil {
				t.Error(err)
			}
		}
	}
	_, perr := runDrive(t, e, e.member.ID, "card-takeover", card, card.Params)
	if want := "Stopped at step 2: Pat took over."; perr == nil || perr.Message != want {
		t.Fatalf("batch after a takeover = %+v, want %q", perr, want)
	}
	if got := dev.sent("resize"); !slices.Equal(got, []string{"resize:shell:100x30"}) {
		t.Fatalf("sent %v after the takeover", got)
	}
	if snap, held := e.srv.cfg.Control.SurfaceStatus(string(e.run.ID), control.Surface{Kind: control.SurfaceTerminal, ID: "shell", Incarnation: shellOne}); !held || snap.Principal != person {
		t.Fatalf("after the batch the terminal is held by %+v, %v; want the person", snap, held)
	}
}

// endedBy runs a three-step batch whose first step is followed by end, and
// returns the run's refusal.
func endedBy(t *testing.T, end func(e *testEnv, card string)) *protocol.Error {
	t.Helper()
	e, dev := newDriveEnv(t)
	card := mustDriveCard(t, e, e.shellSteps(resizeSteps(100, 30, 120, 40, 90, 20)...))
	id := "card-" + strings.ReplaceAll(t.Name(), "/", "-")
	dev.afterStep = func(step int) {
		if step == 1 {
			end(e, id)
		}
	}
	_, perr := runDrive(t, e, e.member.ID, id, card, card.Params)
	if got := dev.sent("resize"); !slices.Equal(got, []string{"resize:shell:100x30"}) {
		t.Fatalf("sent %v after the batch ended", got)
	}
	surfaceFree(t, e, shellOne)
	return perr
}

// TestAssistantLeaseEndsOnStop: the card's Stop, from the member's own
// client, ends the batch before its next step and frees the terminal. The
// Assistant cannot press it, nor another member.
func TestAssistantLeaseEndsOnStop(t *testing.T) {
	t.Parallel()
	perr := endedBy(t, func(e *testEnv, card string) {
		stop := repoParams(t, protocol.DailyDriveStopParams{CardID: card})
		if _, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodDailyDriveStop, stop); perr == nil || perr.Code != protocol.CodeDenied {
			t.Errorf("Stop from the Assistant = %+v, want refused", perr)
		}
		_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
		if raw, perr := e.srv.dispatch(t.Context(), bob.ID, protocol.MethodDailyDriveStop, stop); perr != nil || string(raw) != `{"stopped":false}` {
			t.Errorf("Stop from another member = %s, %+v, want nothing stopped", raw, perr)
		}
		if raw, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodDailyDriveStop, stop); perr != nil || string(raw) != `{"stopped":true}` {
			t.Errorf("Stop = %s, %+v", raw, perr)
		}
	})
	if perr == nil || perr.Message != "Stopped at step 2: you pressed Stop steps." {
		t.Fatalf("batch after Stop = %+v", perr)
	}
}

// TestAssistantLeaseEndsOnOff: turning the Assistant off ends the batch
// before its next step.
func TestAssistantLeaseEndsOnOff(t *testing.T) {
	t.Parallel()
	perr := endedBy(t, func(e *testEnv, _ string) {
		settings, err := e.db.AssistantSettings(t.Context(), e.member.ID)
		if err != nil {
			t.Error(err)
		}
		settings.Off = true
		if err = e.db.PutAssistantSettings(t.Context(), e.member.ID, settings); err != nil {
			t.Error(err)
		}
	})
	if perr == nil || perr.Message != "Stopped at step 2: the Assistant was turned off." {
		t.Fatalf("batch after Off = %+v", perr)
	}
}

// TestAssistantLeaseEndsOnPause: pausing the Assistant ends the batch
// before its next step.
func TestAssistantLeaseEndsOnPause(t *testing.T) {
	t.Parallel()
	perr := endedBy(t, func(e *testEnv, _ string) {
		if _, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodDelegatePause, json.RawMessage(`{}`)); perr != nil {
			t.Error(perr)
		}
	})
	if perr == nil || perr.Message != "Stopped at step 2: the Assistant was paused." {
		t.Fatalf("batch after Pause = %+v", perr)
	}
}

// TestDailyDriveRechecksSteerPerStep: steer on the session is read again
// before each step; a session handed to a teammate and protected mid-batch
// gets no further step.
func TestDailyDriveRechecksSteerPerStep(t *testing.T) {
	t.Parallel()
	perr := endedBy(t, func(e *testEnv, _ string) {
		_, pat := addMember(t, e, "Pat", domain.RoleSuperAdmin, false)
		e.run.MemberID, e.run.Protected = pat.ID, true
		if err := e.store.UpdateRun(t.Context(), e.run); err != nil {
			t.Error(err)
		}
		if err := e.store.SetRunProtected(t.Context(), e.run.ID, true); err != nil {
			t.Error(err)
		}
		if _, err := e.store.SetMemberRole(t.Context(), e.member.ID, domain.RoleCollaborator, pat.ID); err != nil {
			t.Error(err)
		}
	})
	if perr == nil || !strings.HasPrefix(perr.Message, "Stopped at step 2: ") {
		t.Fatalf("batch after the session was handed over = %+v", perr)
	}
}

// TestDailyDriveBatchLimits: a batch holds 1 to 20 steps, each a resize
// within the terminal's bounds.
func TestDailyDriveBatchLimits(t *testing.T) {
	t.Parallel()
	e, _ := newDriveEnv(t)
	many := make([]uint, 0, 2*(protocol.DailyDriveMaxSteps+1))
	for range protocol.DailyDriveMaxSteps + 1 {
		many = append(many, 80, 24)
	}
	for name, c := range map[string]struct {
		p    protocol.DailyDriveParams
		want string
	}{
		"21 steps": {e.shellSteps(resizeSteps(many...)...), "daily.drive: the batch has 21 steps; a card holds at most 20 steps."},
		"no steps": {e.shellSteps(), "daily.drive: terminal_steps takes 1 to 20 steps."},
		"too wide": {e.shellSteps(resizeSteps(501, 24)...), "daily.drive: step 1 resizes to 501 × 24; a terminal is 1 to 500 columns and rows."},
		"no rows":  {e.shellSteps(resizeSteps(80, 0)...), "daily.drive: step 1 resizes to 80 × 0; a terminal is 1 to 500 columns and rows."},
	} {
		if _, perr := driveCard(t, e, e.member.ID, c.p); perr == nil || perr.Message != c.want {
			t.Errorf("%s = %+v, want %q", name, perr, c.want)
		}
	}
	if _, perr := driveCard(t, e, e.member.ID, e.shellSteps(resizeSteps(many[:2*protocol.DailyDriveMaxSteps]...)...)); perr != nil {
		t.Errorf("20 steps = %+v", perr)
	}
}

// TestDailyDriveRefusesAHeldTerminal: a terminal someone is driving gets
// no card, and one taken after the card was made runs nothing.
func TestDailyDriveRefusesAHeldTerminal(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	surface := control.Surface{Kind: control.SurfaceTerminal, ID: "shell", Incarnation: shellOne}
	card := mustDriveCard(t, e, e.shellSteps(resizeSteps(100, 30)...))
	agent := control.Principal{Kind: control.PrincipalRunAgent, RunID: e.run.ID}
	if _, _, err := e.srv.cfg.Control.AcquireSurface(string(e.run.ID), surface, agent, "agent", false, 0, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	const want = "Someone is driving shell. The Assistant waits until it is free."
	if _, perr := driveCard(t, e, e.member.ID, e.shellSteps(resizeSteps(100, 30)...)); perr == nil || perr.Message != want || perr.Reason() != protocol.ErrorReasonDailyRefusal {
		t.Errorf("card on a held terminal = %+v, want %q", perr, want)
	}
	if _, perr := runDrive(t, e, e.member.ID, "card-held", card, card.Params); perr == nil || perr.Message != want {
		t.Errorf("run on a terminal taken after the card = %+v, want %q", perr, want)
	}
	if got := dev.sent("resize"); len(got) != 0 {
		t.Fatalf("sent %v to a held terminal", got)
	}
}

// TestTerminalStartChecksAuthority: a start card is made, and its approved
// call runs, only while the member may steer the session.
func TestTerminalStartChecksAuthority(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	start := protocol.DailyDriveParams{Action: protocol.DailyDriveTerminalStart, RunID: string(e.run.ID)}
	card := mustDriveCard(t, e, start)
	_, pat := addMember(t, e, "Pat", domain.RoleSuperAdmin, false)
	e.run.MemberID, e.run.Protected = pat.ID, true
	if err := e.store.UpdateRun(t.Context(), e.run); err != nil {
		t.Fatal(err)
	}
	if err := e.store.SetRunProtected(t.Context(), e.run.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.SetMemberRole(t.Context(), e.member.ID, domain.RoleCollaborator, pat.ID); err != nil {
		t.Fatal(err)
	}
	if _, perr := driveCard(t, e, e.member.ID, start); perr == nil {
		t.Error("start card on a session the member cannot steer passed")
	}
	if _, perr := runDrive(t, e, e.member.ID, "card-start-steer", card, card.Params); perr == nil {
		t.Error("approved start on a session the member can no longer steer passed")
	}
	if got := dev.sent("start"); len(got) != 0 {
		t.Fatalf("a refused start sent %v", got)
	}
}

// TestTerminalCardRefusesASleepingSession: a terminal card is not made
// on a session that is not awake, in the browser card's fixed words, and
// nothing is started.
func TestTerminalCardRefusesASleepingSession(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	dev.mu.Lock()
	dev.asleep = fmt.Errorf("%w: the session is asleep; wake it first", scheduler.ErrInvalidTransition)
	dev.mu.Unlock()
	start := protocol.DailyDriveParams{Action: protocol.DailyDriveTerminalStart, RunID: string(e.run.ID)}
	if _, perr := driveCard(t, e, e.member.ID, start); perr == nil || perr.Message != "daily.drive: the session is not awake; wake or resume it, then ask again" || perr.Reason() != protocol.ErrorReasonDailyRefusal {
		t.Errorf("start card on a sleeping session = %+v, want fixed words", perr)
	}
	resize := protocol.DailyDriveParams{Action: protocol.DailyDriveTerminalSteps, RunID: string(e.run.ID), Terminal: "shell", Steps: []protocol.DailyStep{{Kind: protocol.DailyStepResize, Cols: 100, Rows: 30}}}
	if _, perr := driveCard(t, e, e.member.ID, resize); perr == nil || perr.Message != "daily.drive: the session is not awake; wake or resume it, then ask again" || perr.Reason() != protocol.ErrorReasonDailyRefusal {
		t.Errorf("resize card on a sleeping session = %+v, want fixed words", perr)
	}
	if got := dev.sent("start"); len(got) != 0 {
		t.Fatalf("a start card on a sleeping session sent %v", got)
	}
}

// TestADriveCardApprovedAsleepRunsNothing: a terminal or browser card made
// while the session was awake and approved once it sleeps is refused by
// the approval's own read of the session, in the fixed words, with no call
// that is not a card's read, so nothing runs and nothing wakes.
func TestADriveCardApprovedAsleepRunsNothing(t *testing.T) {
	t.Parallel()
	const words = "daily.drive: the session is not awake; wake or resume it, then ask again"
	e, dev := newDriveEnv(t)
	srv := &tools.Server{Caller: e.srv.AssistantLocal(e.member.ID), Member: string(e.member.ID), Access: true, Actions: true}
	var cards []protocol.AssistantConfirmation
	for _, p := range []protocol.DailyDriveParams{
		{Action: protocol.DailyDriveTerminalStart, RunID: string(e.run.ID)},
		e.shellSteps(resizeSteps(100, 30)...),
		{Action: protocol.DailyDriveTerminalStop, RunID: string(e.run.ID), Terminal: "shell"},
		{Action: protocol.DailyDriveBrowserOpen, RunID: string(e.run.ID), URL: "http://localhost:3000/"},
		e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 100}),
		{Action: protocol.DailyDriveBrowserClose, RunID: string(e.run.ID)},
	} {
		c := protocol.AssistantConfirmation{Method: protocol.MethodDailyDrive, Params: repoParams(t, p)}
		if perr := srv.Summarize(t.Context(), &c); perr != nil {
			t.Fatalf("%s card while awake: %v", p.Action, perr)
		}
		cards = append(cards, c)
	}
	dev.mu.Lock()
	dev.asleep = fmt.Errorf("%w: the session is asleep; wake it first", scheduler.ErrInvalidTransition)
	dev.forRun, dev.calls = nil, nil
	dev.mu.Unlock()
	for _, c := range cards {
		if perr := srv.Recheck(t.Context(), c); perr == nil || perr.Message != words {
			t.Errorf("%s approved asleep = %+v, want %q", c.Summary, perr, words)
		}
	}
	dev.mu.Lock()
	defer dev.mu.Unlock()
	if len(dev.forRun) != 0 || len(dev.calls) != 0 {
		t.Fatalf("approvals on a sleeping session called %v and sent %v", dev.forRun, dev.calls)
	}
}

// TestTerminalStartRunsTheShellItShows: the approved start runs exactly the
// command its card shows, with no other shell in its place.
func TestTerminalStartRunsTheShellItShows(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	card := mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveTerminalStart, RunID: string(e.run.ID)})
	if card.Card.Body.Text != "/bin/bash -l" {
		t.Fatalf("start card command = %q", card.Card.Body.Text)
	}
	if _, perr := runDrive(t, e, e.member.ID, "card-start-shell", card, card.Params); perr != nil {
		t.Fatal(perr)
	}
	if got := dev.sent("start"); !slices.Equal(got, []string{`start:["/bin/bash" "-l"]:80x24`}) {
		t.Fatalf("start sent %v", got)
	}
}

// TestTerminalStartCardNamesHomeAndSignIn: on a shared account the start
// card says the shell runs with the session owner's home and identity, and
// names the account whose agent sign-in the sandbox holds apart.
func TestTerminalStartCardNamesHomeAndSignIn(t *testing.T) {
	t.Parallel()
	e, _ := newDriveEnv(t)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	if _, err := e.db.ShareAccount(t.Context(), bob.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.run.AccountMemberID = bob.ID
	if err := e.store.UpdateRun(t.Context(), e.run); err != nil {
		t.Fatal(err)
	}
	card := mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveTerminalStart, RunID: string(e.run.ID)})
	lines := map[string]string{}
	for _, l := range card.Card.Lines {
		lines[l.Label] = l.Value
	}
	if lines["Runs with"] != "your Cloudfield home and git identity" || lines["Runs as"] != "" || lines["Agent sign-in"] != "Bob's, shared with you" {
		t.Fatalf("start card lines = %+v", card.Card.Lines)
	}
	if factValueOf(card.Card.Facts, "member") != string(e.member.ID) || factValueOf(card.Card.Facts, "agent_login") != string(bob.ID) {
		t.Fatalf("start card facts = %+v", card.Card.Facts)
	}
}

// TestTerminalStartCardNamesTheHomeAfterAHandoff: a handed-off session's
// shell runs in its launcher's home, which its card shows and pins.
func TestTerminalStartCardNamesTheHomeAfterAHandoff(t *testing.T) {
	t.Parallel()
	e, _ := newDriveEnv(t)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	if _, err := e.db.ShareAccount(t.Context(), e.member.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	e.run.HomeMemberID, e.run.MemberID = e.member.ID, bob.ID
	if err := e.store.UpdateRun(t.Context(), e.run); err != nil {
		t.Fatal(err)
	}
	card, perr := driveCard(t, e, bob.ID, protocol.DailyDriveParams{Action: protocol.DailyDriveTerminalStart, RunID: string(e.run.ID)})
	if perr != nil {
		t.Fatal(perr)
	}
	lines := map[string]string{}
	for _, l := range card.Card.Lines {
		lines[l.Label] = l.Value
	}
	home := cmp.Or(e.member.DisplayName, string(e.member.ID))
	if lines["Session"] != "yours" || lines["Runs with"] != home+"'s Cloudfield home and git identity" || lines["Runs as"] != "" || lines["Agent sign-in"] != home+"'s" {
		t.Fatalf("start card lines = %+v", card.Card.Lines)
	}
	if factValueOf(card.Card.Facts, "member") != string(e.member.ID) {
		t.Fatalf("start card facts = %+v", card.Card.Facts)
	}
	moved := card.Card
	moved.Facts = slices.Clone(card.Card.Facts)
	for i := range moved.Facts {
		if moved.Facts[i].Name == "member" {
			moved.Facts[i].Value = string(bob.ID)
		}
	}
	if drivePin(&driveChange{card: moved}) == drivePin(&driveChange{card: card.Card}) {
		t.Fatal("the start card's pin leaves out whose home the shell runs in")
	}
	e.run.AccountMemberID = bob.ID
	if err := e.store.UpdateRun(t.Context(), e.run); err != nil {
		t.Fatal(err)
	}
	if _, perr := runDrive(t, e, bob.ID, "card-sign-in-moved", card, card.Params); perr == nil || perr.Code != protocol.CodeConflict {
		t.Fatalf("start after the agent sign-in changed = %+v, want refused", perr)
	}
}

// TestTerminalStartCardNamesARestrictedSandbox: the start card of a
// session whose newest sandbox started confined says it runs in that
// sandbox without the owner's GitHub login, after a handoff and with
// assistant-carry-answers off too; an ordinary session, and a carried one
// whose sandbox holds the login, keep the home and git identity line.
func TestTerminalStartCardNamesARestrictedSandbox(t *testing.T) {
	t.Parallel()
	e, _ := newDriveEnv(t)
	var on atomic.Bool
	on.Store(true)
	e.srv.cfg.CarryAnswersOn = func(context.Context) bool { return on.Load() }
	e.srv.cfg.Carry = carry.NewService(e.db, e.db, nil)
	restricted := protocol.DailyLine{Label: "Runs with", Value: "this session's restricted sandbox, without the owner's GitHub login"}
	start := time.Now()
	sandbox := func(confined bool) {
		t.Helper()
		start = start.Add(time.Second)
		if err := e.db.RecordCarrySandbox(t.Context(), store.CarrySandbox{RunID: e.run.ID, Sandbox: "sb", Confined: confined, StartedAt: start}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(name string, member domain.MemberID, want protocol.DailyLine) {
		t.Helper()
		card, perr := driveCard(t, e, member, protocol.DailyDriveParams{Action: protocol.DailyDriveTerminalStart, RunID: string(e.run.ID)})
		if perr != nil {
			t.Fatalf("%s: %v", name, perr)
		}
		if len(card.Card.Lines) < 3 || card.Card.Lines[2] != want {
			t.Errorf("%s: start card lines = %+v, want %+v third", name, card.Card.Lines, want)
		}
	}
	runsWith := protocol.DailyLine{Label: "Runs with", Value: "your Cloudfield home and git identity"}
	check("an ordinary session", e.member.ID, runsWith)
	carried(t, e, e.member.ID, e.run.ID)
	sandbox(false)
	check("a carried session with its owner's GitHub login", e.member.ID, runsWith)
	sandbox(true)
	check("a carried session in its restricted sandbox", e.member.ID, restricted)
	on.Store(false)
	check("a restricted session with assistant-carry-answers off", e.member.ID, restricted)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	if _, err := e.db.ShareAccount(t.Context(), e.member.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	e.run.HomeMemberID, e.run.MemberID = e.member.ID, bob.ID
	if err := e.store.UpdateRun(t.Context(), e.run); err != nil {
		t.Fatal(err)
	}
	check("a restricted session handed to another member", e.member.ID, restricted)
}

// TestTerminalStartCardPinsTheSessionOwner: a start card pins whose
// session it is by member, so another member of the same name taking the
// session runs nothing.
func TestTerminalStartCardPinsTheSessionOwner(t *testing.T) {
	t.Parallel()
	e, _ := newDriveEnv(t)
	_, pat := addMember(t, e, "Pat", domain.RoleCollaborator, false)
	_, other := addMember(t, e, "Pat", domain.RoleCollaborator, false)
	e.run.HomeMemberID, e.run.AccountMemberID, e.run.MemberID = e.member.ID, e.member.ID, pat.ID
	if err := e.store.UpdateRun(t.Context(), e.run); err != nil {
		t.Fatal(err)
	}
	card := mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveTerminalStart, RunID: string(e.run.ID)})
	if !slices.Contains(card.Card.Lines, protocol.DailyLine{Label: "Session", Value: "Pat's"}) {
		t.Fatalf("start card lines = %+v", card.Card.Lines)
	}
	e.run.MemberID = other.ID
	if err := e.store.UpdateRun(t.Context(), e.run); err != nil {
		t.Fatal(err)
	}
	if _, perr := runDrive(t, e, e.member.ID, "card-owner-moved", card, card.Params); perr == nil || perr.Message != "Not run: terminal start changed after this card was made." {
		t.Fatalf("start after another Pat took the session = %+v, want refused", perr)
	}
	e.run.MemberID = e.member.ID
	if err := e.store.UpdateRun(t.Context(), e.run); err != nil {
		t.Fatal(err)
	}
	card = mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveTerminalStart, RunID: string(e.run.ID)})
	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunHandoff, protocol.RunHandoffParams{RunID: string(e.run.ID), ToMemberID: string(pat.ID)}, nil); err != nil {
		t.Fatal(err)
	}
	if _, perr := runDrive(t, e, e.member.ID, "card-handed-off", card, card.Params); perr == nil || perr.Message != "Not run: terminal start changed after this card was made." {
		t.Fatalf("start after a handoff = %+v, want refused", perr)
	}
}

// TestTerminalStopNeedsAConfirmedEnd: a stop succeeds only when the
// terminal's process is seen to end; one that times out first fails.
func TestTerminalStopNeedsAConfirmedEnd(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	dev.stopLate = true
	card := mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveTerminalStop, RunID: string(e.run.ID), Terminal: "shell"})
	_, perr := runDrive(t, e, e.member.ID, "card-stop-late", card, card.Params)
	if want := "Stop not confirmed: terminal shell's process was not seen to end; it may still be running."; perr == nil || perr.Message != want {
		t.Fatalf("stop that timed out = %+v, want %q", perr, want)
	}
	surfaceFree(t, e, shellOne)
	entries, err := e.db.ListAudit(t.Context(), store.AuditQuery{Member: e.member.ID, Method: protocol.MethodDailyDrive, Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Code != protocol.CodeStopUnconfirmed || entries[0].Approval != store.ApprovalCard || entries[0].CardID != "card-stop-late" {
		t.Fatalf("audit = %+v, want a stop not confirmed (%d) from card-stop-late", entries, protocol.CodeStopUnconfirmed)
	}
}

// TestOnlyAnUnconfirmedStopWritesItsCode: the code of a stop whose end was
// not seen is written by that failure alone, so its audit rows can be told
// apart from every other failure.
func TestOnlyAnUnconfirmedStopWritesItsCode(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	var sites []string
	for _, dir := range []string{".", "../protocol", "../scheduler", "../assistant", "../assistant/tools", "../ops", "../control"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range files {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(fset, name, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok && id.Name == "CodeStopUnconfirmed" {
					sites = append(sites, fset.Position(id.Pos()).String())
				}
				return true
			})
		}
	}
	if len(sites) != 2 {
		t.Fatalf("CodeStopUnconfirmed appears at %q, want its definition and the unconfirmed stop only", sites)
	}
	codes := []int{protocol.CodeParse, protocol.CodeInvalidRequest, protocol.CodeMethodNotFound, protocol.CodeInvalidParams, protocol.CodeInternal,
		protocol.CodeNotFound, protocol.CodeDenied, protocol.CodeInvalidState, protocol.CodeConflict, protocol.CodeUnavailable, protocol.CodeUpgradeRequired}
	if slices.Contains(codes, protocol.CodeStopUnconfirmed) {
		t.Fatalf("CodeStopUnconfirmed %d is another code too", protocol.CodeStopUnconfirmed)
	}
}

// TestDriveCardIsNoUseOfTheSession: what a card reads to be made is no
// use of the session; what its approved run calls is.
func TestDriveCardIsNoUseOfTheSession(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	card := mustDriveCard(t, e, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 10}))
	dev.mu.Lock()
	carded, ran := slices.Clone(dev.forCard), len(dev.forRun)
	dev.mu.Unlock()
	if !slices.Contains(carded, protocol.MethodDevBrowserPages) || ran != 0 {
		t.Fatalf("making the card called %v for a card and %d methods as use", carded, ran)
	}
	if _, perr := runDrive(t, e, e.member.ID, "card-use", card, card.Params); perr != nil {
		t.Fatal(perr)
	}
	dev.mu.Lock()
	defer dev.mu.Unlock()
	if len(dev.forCard) != len(carded) || !slices.Contains(dev.forRun, protocol.MethodDevBrowserAction) {
		t.Fatalf("the approved run called %v for a card and %v as use", dev.forCard[len(carded):], dev.forRun)
	}
}

// TestDriveCardRunsAfterARetitle: the session's title, shown on the card
// as its target only, is no part of what the approved call checks, for a
// terminal and for the browser, whatever words or length the title has.
func TestDriveCardRunsAfterARetitle(t *testing.T) {
	t.Parallel()
	for _, title := range []string{"", "terminal", "shell", "browser", "Start a terminal", strings.Repeat("a long title ", 10)} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()
			e, _ := newDriveEnv(t)
			e.run.Title = title
			if err := e.store.UpdateRun(t.Context(), e.run); err != nil {
				t.Fatal(err)
			}
			cards := []protocol.DailyDriveCardResult{
				mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveTerminalStart, RunID: string(e.run.ID)}),
				mustDriveCard(t, e, e.shellSteps(resizeSteps(100, 30)...)),
				mustDriveCard(t, e, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 10})),
			}
			for i, want := range []string{"Start a terminal", "Resize terminal shell", "Use the browser"} {
				if got := cards[i].Card; got.Title != want || !strings.HasPrefix(push.RunTitle(e.run), strings.TrimSuffix(got.Target.Label, "…")) {
					t.Errorf("card %q for %q, want %q for the session's title", got.Title, got.Target.Label, want)
				}
			}
			e.run.Title = "Renamed while the card waited"
			if err := e.store.UpdateRun(t.Context(), e.run); err != nil {
				t.Fatal(err)
			}
			for i, card := range cards {
				if _, perr := runDrive(t, e, e.member.ID, fmt.Sprintf("card-retitled-%d", i), card, card.Params); perr != nil {
					t.Errorf("%s after a retitle = %+v", card.Card.Title, perr)
				}
			}
		})
	}
}

// TestDriveAuditKeepsTheCardWhenTheCallEnds: a batch whose tool call goes
// away mid-batch is still recorded as run from its approved card.
func TestDriveAuditKeepsTheCardWhenTheCallEnds(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	card := mustDriveCard(t, e, e.shellSteps(resizeSteps(100, 30, 120, 40)...))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dev.afterStep = func(step int) {
		if step == 1 {
			cancel()
		}
	}
	if _, perr := runDriveIn(ctx, t, e, e.member.ID, "card-gone", card, card.Params); perr == nil {
		t.Fatal("a batch whose call went away ran to its end")
	}
	entries, err := e.db.ListAudit(t.Context(), store.AuditQuery{Member: e.member.ID, Method: protocol.MethodDailyDrive, Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Approval != store.ApprovalCard || entries[0].CardID != "card-gone" {
		t.Fatalf("audit = %+v, want the batch recorded from card-gone", entries)
	}
}

// TestDailyDriveStopBeforeTheBatchStarts: Stop on a card that runs but
// whose batch has not started yet is kept, and the batch then sends
// nothing. Stop on a card that is not running, or not the member's,
// stops nothing.
func TestDailyDriveStopBeforeTheBatchStarts(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	card := mustDriveCard(t, e, e.shellSteps(resizeSteps(100, 30)...))
	runningDriveCard(t, e, e.member.ID, "card-early", card, card.Params)
	stop := func(member domain.MemberID, id string) string {
		raw, perr := e.srv.dispatch(t.Context(), member, protocol.MethodDailyDriveStop, repoParams(t, protocol.DailyDriveStopParams{CardID: id}))
		if perr != nil {
			t.Fatal(perr)
		}
		return string(raw)
	}
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	if got := stop(bob.ID, "card-early"); got != `{"stopped":false}` {
		t.Errorf("Stop by another member = %s", got)
	}
	if got := stop(e.member.ID, "card-none"); got != `{"stopped":false}` {
		t.Errorf("Stop on no running card = %s", got)
	}
	if got := stop(e.member.ID, "card-early"); got != `{"stopped":true}` {
		t.Fatalf("Stop before the batch = %s", got)
	}
	raw, perr := e.srv.AssistantLocal(e.member.ID).Call(grants.WithVoucher(t.Context(), grants.Voucher{Card: "card-early"}), protocol.MethodDailyDrive, card.Params)
	if perr == nil || perr.Message != "Stopped: you pressed Stop steps." {
		t.Fatalf("batch after an early Stop = %s, %+v", raw, perr)
	}
	if got := dev.sent(""); len(got) != 0 {
		t.Fatalf("a stopped batch sent %v", got)
	}
}

// stopsApproved is an Assistant that records the Stops of approved cards.
type stopsApproved struct {
	AssistantService
	mu      sync.Mutex
	stopped []string
}

func (a *stopsApproved) StopApproved(_ context.Context, _ domain.MemberID, id, why string) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stopped = append(a.stopped, id+": "+why)
	return true, nil
}

func pressDriveStop(t *testing.T, e *testEnv, id string) string {
	t.Helper()
	raw, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodDailyDriveStop, repoParams(t, protocol.DailyDriveStopParams{CardID: id}))
	if perr != nil {
		t.Fatal(perr)
	}
	return string(raw)
}

// TestDailyDriveStopOnAnApprovedCard: a Stop taken while the card is
// approved and not yet running ends the card before anything claims it.
func TestDailyDriveStopOnAnApprovedCard(t *testing.T) {
	t.Parallel()
	e, _ := newDriveEnv(t)
	svc := &stopsApproved{}
	e.srv.cfg.Services.Assistant = svc
	card := mustDriveCard(t, e, e.shellSteps(resizeSteps(100, 30)...))
	runningDriveCard(t, e, e.member.ID, "card-approved", card, card.Params)
	if ok, err := e.db.MoveAssistantCard(t.Context(), e.member.ID, "card-approved", []string{protocol.AssistantCardRunning}, store.AssistantCardMove{State: protocol.AssistantCardApproved}); err != nil || !ok {
		t.Fatalf("move to approved = %v, %v", ok, err)
	}
	if got := pressDriveStop(t, e, "card-approved"); got != `{"stopped":true}` {
		t.Fatalf("Stop on the approved card = %s", got)
	}
	if want := []string{"card-approved: Stopped: you pressed Stop steps."}; !slices.Equal(svc.stopped, want) {
		t.Fatalf("Stops = %q, want %q", svc.stopped, want)
	}
}

// TestDailyDriveStopEndsWithTheLastStep: once the last step is done, a
// Stop has nothing to stop, while the batch still gives up its lease.
func TestDailyDriveStopEndsWithTheLastStep(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	steps := resizeSteps(100, 30)
	card := mustDriveCard(t, e, e.shellSteps(steps...))
	var got []string
	dev.mu.Lock()
	dev.holderChanged = func() {
		dev.mu.Lock()
		done := dev.steps
		dev.mu.Unlock()
		if done == len(steps) {
			got = append(got, pressDriveStop(t, e, "card-last"))
		}
	}
	dev.mu.Unlock()
	if out, perr := runDrive(t, e, e.member.ID, "card-last", card, card.Params); perr != nil || out.Done != len(steps) {
		t.Fatalf("batch = %+v, %+v", out, perr)
	}
	if !slices.Equal(got, []string{`{"stopped":false}`}) {
		t.Fatalf("Stop while the batch gave up its lease = %q, want nothing to stop", got)
	}
}

// TestDailyDriveStopAfterTheBatchEnded: a Stop after the batch's last
// step, while its card still reads running, has nothing to stop.
func TestDailyDriveStopAfterTheBatchEnded(t *testing.T) {
	t.Parallel()
	e, _ := newDriveEnv(t)
	card := mustDriveCard(t, e, e.shellSteps(resizeSteps(100, 30)...))
	if _, perr := runDrive(t, e, e.member.ID, "card-ended", card, card.Params); perr != nil {
		t.Fatal(perr)
	}
	if got := pressDriveStop(t, e, "card-ended"); got != `{"stopped":false}` {
		t.Fatalf("Stop after the batch ended = %s", got)
	}
}

// TestKeptDriveStopsExpire: a kept Stop whose call never arrives goes on
// its own.
func TestKeptDriveStopsExpire(t *testing.T) {
	t.Parallel()
	var b driveBatches
	b.keep("mem-1", "card-1", time.Now().Add(-driveStopKept))
	deadline := time.Now().Add(5 * time.Second)
	for {
		b.mu.Lock()
		n := len(b.stopped)
		b.mu.Unlock()
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("a kept Stop past its time is still kept")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// offDuringRead turns the Assistant off while the batch reads read, once
// dev has sent a step, and fails that read as the ended call makes it.
type offDuringRead struct {
	store.Store
	srv    *Server
	dev    *driveDev
	read   string
	member domain.MemberID
	once   sync.Once
}

func (g *offDuringRead) end(ctx context.Context, read string) error {
	g.dev.mu.Lock()
	sent := g.dev.steps
	g.dev.mu.Unlock()
	var err error
	if read == g.read && sent == 1 {
		g.once.Do(func() {
			g.srv.drives.endAll(g.member, errDriveOff)
			err = fmt.Errorf("store: read %s: %w", read, ctx.Err())
		})
	}
	return err
}

func (g *offDuringRead) AssistantSettings(ctx context.Context, member domain.MemberID) (store.AssistantSettings, error) {
	if err := g.end(ctx, "settings"); err != nil {
		return store.AssistantSettings{}, err
	}
	return g.Store.AssistantSettings(ctx, member)
}

func (g *offDuringRead) GetPause(ctx context.Context, member domain.MemberID) (*store.Pause, error) {
	if err := g.end(ctx, "pause"); err != nil {
		return nil, err
	}
	return g.Store.GetPause(ctx, member)
}

// TestDrivePauseAfterAStepRanKeepsThatStep: a Pause that fails a step
// after the step took effect, in its readback or the check after it, ends
// the batch with that step counted as run.
func TestDrivePauseAfterAStepRanKeepsThatStep(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		steps []uint
		want  string
	}{
		"before the last step": {[]uint{100, 30, 110, 32, 120, 34}, "Stopped at step 3: the Assistant was paused."},
		"at the last step":     {[]uint{100, 30, 110, 32}, "Stopped after step 2: the Assistant was paused."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, dev := newDriveEnv(t)
			card := mustDriveCard(t, e, e.shellSteps(resizeSteps(c.steps...)...))
			dev.afterStep = func(step int) {
				if step == 2 {
					if _, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodDelegatePause, json.RawMessage(`{}`)); perr != nil {
						t.Error(perr)
					}
					dev.mu.Lock()
					dev.ranThen = errors.New("the Assistant is paused")
					dev.mu.Unlock()
				}
			}
			if _, perr := runDrive(t, e, e.member.ID, "card-paused", card, card.Params); perr == nil || perr.Message != c.want {
				t.Fatalf("batch paused after step 2 ran = %+v, want %q", perr, c.want)
			}
		})
	}
}

// TestDriveOffDuringItsChecksKeepsTheStepsRun: Assistant Off that ends a
// batch while it reads the Assistant's settings or pause before a step
// ends it before that step, with the steps it ran kept.
func TestDriveOffDuringItsChecksKeepsTheStepsRun(t *testing.T) {
	t.Parallel()
	for _, read := range []string{"settings", "pause"} {
		t.Run(read, func(t *testing.T) {
			t.Parallel()
			e, dev := newDriveEnv(t)
			card := mustDriveCard(t, e, e.shellSteps(resizeSteps(100, 30, 110, 32, 120, 34)...))
			e.srv.cfg.Store = &offDuringRead{Store: e.store, srv: e.srv, dev: dev, read: read, member: e.member.ID}
			_, perr := runDrive(t, e, e.member.ID, "card-off-in-"+read, card, card.Params)
			if want := "Stopped at step 2: the Assistant was turned off."; perr == nil || perr.Message != want {
				t.Fatalf("Off during the %s read = %+v, want %q", read, perr, want)
			}
		})
	}
}

// TestDailyTerminalNamedAsItsTab: a card names a shell the server numbered
// as its tab in the Terminal reads it, Shell 2 for tab-2, in its title,
// its Terminal line and what the steps say when they do not run.
func TestDailyTerminalNamedAsItsTab(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	dev.mu.Lock()
	dev.terminals["tab-2"] = &protocol.DevTerminal{TerminalID: "tab-2", Incarnation: shellTwo, Name: "tab-2", StartedBy: "member", Cols: 80, Rows: 24, Process: protocol.DevProcessState{State: "running"}}
	dev.mu.Unlock()
	p := protocol.DailyDriveParams{Action: protocol.DailyDriveTerminalSteps, RunID: string(e.run.ID), Terminal: "tab-2", Steps: resizeSteps(100, 30)}
	card := mustDriveCard(t, e, p)
	if card.Card.Title != "Resize terminal Shell 2" || !slices.Contains(card.Card.Lines, protocol.DailyLine{Label: "Terminal", Value: "Shell 2"}) {
		t.Fatalf("card for tab-2 = %q, lines %+v", card.Card.Title, card.Card.Lines)
	}
	stop := mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveTerminalStop, RunID: string(e.run.ID), Terminal: "tab-2"})
	if stop.Card.Title != "Stop terminal Shell 2" {
		t.Fatalf("stop card for tab-2 = %q", stop.Card.Title)
	}
	surface := control.Surface{Kind: control.SurfaceTerminal, ID: "tab-2", Incarnation: shellTwo}
	agent := control.Principal{Kind: control.PrincipalRunAgent, RunID: e.run.ID}
	held, _, err := e.srv.cfg.Control.AcquireSurface(string(e.run.ID), surface, agent, "agent", false, 0, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, perr := driveCard(t, e, e.member.ID, p); perr == nil || perr.Message != "Someone is driving Shell 2. The Assistant waits until it is free." {
		t.Fatalf("card on a held tab-2 = %+v", perr)
	}
	if err := e.srv.cfg.Control.ReleaseSurface(string(e.run.ID), surface, agent, "agent", held.Generation, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	dev.mu.Lock()
	dev.terminals["tab-2"].Incarnation = shellOne
	dev.mu.Unlock()
	if _, perr := runDrive(t, e, e.member.ID, "card-tab-2", card, card.Params); perr == nil || perr.Message != "Not run: terminal Shell 2 changed after this card was made." {
		t.Fatalf("steps on a changed tab-2 = %+v", perr)
	}
}

// TestDailyTerminalCardsRefuseAnEndedShell: a resize or stop card on a
// shell whose process has ended is refused before it is made, and a shell
// that ends after its card fails the card in the same words.
func TestDailyTerminalCardsRefuseAnEndedShell(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	dev.mu.Lock()
	dev.terminals["tab-2"] = &protocol.DevTerminal{TerminalID: "tab-2", Incarnation: shellTwo, Name: "tab-2", StartedBy: "member", Cols: 80, Rows: 24, Process: protocol.DevProcessState{State: "running"}}
	dev.mu.Unlock()
	const ended = "daily.drive: Shell 2 has ended; start a new shell"
	resize := protocol.DailyDriveParams{Action: protocol.DailyDriveTerminalSteps, RunID: string(e.run.ID), Terminal: "tab-2", Steps: resizeSteps(100, 30, 120, 40)}
	stop := protocol.DailyDriveParams{Action: protocol.DailyDriveTerminalStop, RunID: string(e.run.ID), Terminal: "tab-2"}
	resizeCard, stopCard := mustDriveCard(t, e, resize), mustDriveCard(t, e, stop)

	dev.afterStep = func(step int) {
		if step == 1 {
			dev.mu.Lock()
			dev.terminals["tab-2"].Process.State = "exited"
			dev.mu.Unlock()
		}
	}
	if _, perr := runDrive(t, e, e.member.ID, "card-ends-mid-batch", resizeCard, resizeCard.Params); perr == nil || perr.Message != "Stopped at step 2: "+ended[len("daily.drive: "):] {
		t.Fatalf("resize whose shell ended after step 1 = %+v", perr)
	}
	dev.afterStep = nil

	for _, state := range []string{"exited", "stopped"} {
		dev.mu.Lock()
		dev.terminals["tab-2"].Process.State = state
		dev.mu.Unlock()
		for _, p := range []protocol.DailyDriveParams{resize, stop} {
			if _, perr := driveCard(t, e, e.member.ID, p); perr == nil || perr.Message != ended || perr.Reason() != protocol.ErrorReasonDailyRefusal {
				t.Fatalf("%s card on a %s shell = %+v, want %q", p.Action, state, perr, ended)
			}
		}
	}
	if _, perr := runDrive(t, e, e.member.ID, "card-stop-ended", stopCard, stopCard.Params); perr == nil || perr.Message != ended {
		t.Fatalf("stop approved after its shell ended = %+v, want %q", perr, ended)
	}
	if got := dev.sent("stop"); len(got) != 0 {
		t.Fatalf("sent %v to an ended shell", got)
	}
}
