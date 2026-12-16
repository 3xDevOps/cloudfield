package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"

	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	grants "github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/push"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

func init() {
	registerMethod(protocol.MethodDailyDriveCard, (*Server).dailyDriveCard)
	registerMethod(protocol.MethodDailyDrive, (*Server).dailyDrive)
	registerMethod(protocol.MethodDailyDriveStop, (*Server).dailyDriveStop)
}

const driveMethod = protocol.MethodDailyDrive

const (
	terminalTypingRefusal  = driveMethod + ": only you type into a terminal, in the session's Terminal tab; the Assistant starts, resizes and stops a terminal"
	terminalCommandRefusal = driveMethod + ": only you start a terminal with a command, in the session's Terminal tab; the Assistant starts the account shell"
	driveLeaseLine         = "Takes the terminal only if nobody is driving it, for at most 2 minutes."
)

// Why a batch ended before its last step.
var (
	errDriveStop  = errors.New("you pressed Stop")
	errDriveOff   = errors.New("the Assistant was turned off")
	errDrivePause = errors.New("the Assistant was paused")
	errDriveTime  = errors.New("2 minutes passed")
)

// driveBatches are the batches running cards of members run, by card id,
// so the card's Stop, Assistant Off and Assistant Pause end them.
type driveBatches struct {
	mu      sync.Mutex
	running map[string]driveBatch
}

type driveBatch struct {
	member domain.MemberID
	end    context.CancelCauseFunc
}

func (b *driveBatches) add(card string, member domain.MemberID, end context.CancelCauseFunc) func() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.running == nil {
		b.running = map[string]driveBatch{}
	}
	b.running[card] = driveBatch{member: member, end: end}
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		delete(b.running, card)
	}
}

// stop ends the batch of member's card, and reports whether one ran.
func (b *driveBatches) stop(member domain.MemberID, card string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	batch, ok := b.running[card]
	if !ok || batch.member != member {
		return false
	}
	batch.end(errDriveStop)
	return true
}

// endAll ends every batch of member's with why.
func (b *driveBatches) endAll(member domain.MemberID, why error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, batch := range b.running {
		if batch.member == member {
			batch.end(why)
		}
	}
}

// driveChange is a daily.drive as its card shows it, with the run
// and terminal it acts on.
type driveChange struct {
	p        protocol.DailyDriveParams
	card     protocol.DailyCard
	run      *domain.Run
	terminal protocol.DevTerminal
}

// decodeDrive decodes params as the card shows them, and refuses what only
// a person does before anything else: a step that types into a terminal,
// and a start with a command.
func decodeDrive(raw json.RawMessage) (protocol.DailyDriveParams, *protocol.Error) {
	var shape struct {
		Command json.RawMessage `json:"command"`
		Steps   []struct {
			Kind string `json:"kind"`
		} `json:"steps"`
	}
	if json.Unmarshal(raw, &shape) == nil {
		if shape.Command != nil {
			return protocol.DailyDriveParams{}, &protocol.Error{Code: protocol.CodeDenied, Message: terminalCommandRefusal}
		}
		for _, step := range shape.Steps {
			if slices.Contains([]string{"text", "paste", "key", "mouse"}, step.Kind) {
				return protocol.DailyDriveParams{}, &protocol.Error{Code: protocol.CodeDenied, Message: terminalTypingRefusal}
			}
		}
	}
	return decodeLaunchParams[protocol.DailyDriveParams](raw)
}

func (s *Server) dailyDriveCard(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if perr := s.assistantCardRead(ctx, protocol.MethodDailyDriveCard); perr != nil {
		return nil, perr
	}
	p, perr := decodeDrive(raw)
	if perr != nil {
		return nil, perr
	}
	p.Incarnation, p.Pin = "", ""
	c, perr := s.readDriveChange(ctx, member, p)
	if perr != nil {
		return nil, perr
	}
	c.p.Incarnation = c.terminal.Incarnation
	c.p.Pin = protocol.DailyDigest(&c.card)
	params, err := json.Marshal(c.p)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: driveMethod + ": " + err.Error()}
	}
	return protocol.DailyDriveCardResult{Params: params, Card: c.card}, nil
}

// dailyDrive runs a card's action on a session's terminal as the member's
// Assistant, only from a card a person approved, and only while the
// terminal and the card the server makes now are the ones approved.
func (s *Server) dailyDrive(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if !fromAssistant(ctx) || !s.cfg.AssistantActions {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: driveMethod + ": only the Assistant calls this, from a card you approve, while the server's assistant-actions option is on"}
	}
	if perr := s.cardCall(ctx, member, driveMethod, raw); perr != nil {
		return nil, perr
	}
	p, perr := decodeDrive(raw)
	if perr != nil {
		return nil, perr
	}
	pin, incarnation := p.Pin, p.Incarnation
	if pin == "" {
		return nil, invalidParams(driveMethod + ": pin is required: a card runs only as " + protocol.MethodDailyDriveCard + " shows it")
	}
	p.Incarnation, p.Pin = "", ""
	c, perr := s.readDriveChange(ctx, member, p)
	if perr != nil {
		return nil, perr
	}
	if c.terminal.Incarnation != incarnation || protocol.DailyDigest(&c.card) != pin {
		return nil, notRun("terminal " + cmp.Or(p.Terminal, "start"))
	}
	if p.Action == protocol.DailyDriveTerminalStart {
		return s.driveStart(ctx, member, c)
	}
	return s.driveBatch(ctx, member, grants.VoucherOf(ctx).Card, c)
}

// dailyDriveStop is a running card's Stop, from the member's own client.
func (s *Server) dailyDriveStop(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	if fromAssistant(ctx) || id.connector != "" {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: protocol.MethodDailyDriveStop + ": only you press a card's Stop, in the Cloudfield app"}
	}
	p, perr := decodeLaunchParams[protocol.DailyDriveStopParams](raw)
	if perr != nil {
		return nil, perr
	}
	return protocol.DailyDriveStopResult{Stopped: s.drives.stop(member, p.CardID)}, nil
}

// readDriveChange reads the session and terminal p acts on, as member,
// and writes its card.
func (s *Server) readDriveChange(ctx context.Context, member domain.MemberID, p protocol.DailyDriveParams) (driveChange, *protocol.Error) {
	if p.RunID == "" {
		return driveChange{}, invalidParams(driveMethod + ": run_id is required")
	}
	run, err := s.reachableRun(ctx, member, domain.RunID(p.RunID))
	if err != nil {
		return driveChange{}, rpcError(err)
	}
	label := []rune(secretscreen.Text(push.RunTitle(run)))
	if len(label) > protocol.DailyTitleMaxRunes {
		label = append(label[:protocol.DailyTitleMaxRunes-1], '…')
	}
	owner := "yours"
	if run.MemberID != member {
		m, err := s.cfg.Store.GetMember(ctx, run.MemberID)
		if err != nil {
			return driveChange{}, rpcError(err)
		}
		owner = cmp.Or(m.DisplayName, string(m.ID)) + "'s"
	}
	c := driveChange{p: p, run: run, card: protocol.DailyCard{
		Target: protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: p.RunID, Label: string(label)},
		Lines:  []protocol.DailyLine{{Label: "Session", Value: owner}},
	}}
	switch p.Action {
	case protocol.DailyDriveTerminalStart:
		err := s.startCard(ctx, member, &c)
		if err != nil {
			return c, err
		}
	case protocol.DailyDriveTerminalSteps, protocol.DailyDriveTerminalStop:
		if err := s.terminalStepsCard(ctx, member, &c); err != nil {
			return c, err
		}
	default:
		return c, invalidParams(fmt.Sprintf("%s: action %q: the actions are terminal_start, terminal_steps and terminal_stop", driveMethod, p.Action))
	}
	if screenedCard(driveMethod, &c.card) != nil {
		return c, &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(secretShown, driveMethod)}
	}
	return c, protocol.ValidateDailyCard(driveMethod, &c.card)
}

func (s *Server) startCard(ctx context.Context, member domain.MemberID, c *driveChange) *protocol.Error {
	p := c.p
	if p.Terminal != "" || len(p.Steps) > 0 {
		return invalidParams(driveMethod + ": terminal_start takes cols and rows; it names no terminal and no steps")
	}
	c.p.Cols, c.p.Rows = cmp.Or(p.Cols, 80), cmp.Or(p.Rows, 24)
	if perr := terminalSize(fmt.Sprintf("%s: terminal_start is", driveMethod), c.p.Cols, c.p.Rows); perr != nil {
		return perr
	}
	account, err := s.cfg.Store.GetMember(ctx, c.run.AccountMember())
	if err != nil {
		return rpcError(err)
	}
	as := cmp.Or(account.DisplayName, string(account.ID))
	if account.ID == member {
		as = "you"
	}
	c.card.Title, c.card.Confirm = "Start a terminal", "Start terminal"
	c.card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyCommand, Label: "Command", Text: "/bin/bash -l"}
	c.card.Lines = append(c.card.Lines,
		protocol.DailyLine{Label: "Runs in", Value: "The session's checkout, as " + as},
		protocol.DailyLine{Label: "Size", Value: fmt.Sprintf("%d × %d", c.p.Cols, c.p.Rows)})
	c.card.Warning = "This session's agent sign-in is in this sandbox."
	c.card.Facts = []protocol.DailyFact{{Name: "account", Label: "Runs as", Value: string(account.ID)}}
	return nil
}

func terminalSize(what string, cols, rows uint) *protocol.Error {
	if cols < 1 || rows < 1 || cols > protocol.MaxDevTerminalDimension || rows > protocol.MaxDevTerminalDimension {
		return invalidParams(fmt.Sprintf("%s %d × %d; a terminal is 1 to %d columns and rows.", what, cols, rows, protocol.MaxDevTerminalDimension))
	}
	return nil
}

func (s *Server) terminalStepsCard(ctx context.Context, member domain.MemberID, c *driveChange) *protocol.Error {
	p := c.p
	if p.Terminal == "" {
		return invalidParams(fmt.Sprintf("%s: %s names terminal_id", driveMethod, p.Action))
	}
	if p.Cols != 0 || p.Rows != 0 {
		return invalidParams(fmt.Sprintf("%s: %s takes no cols or rows; a resize is a step", driveMethod, p.Action))
	}
	steps := p.Steps
	switch {
	case p.Action == protocol.DailyDriveTerminalStop && len(steps) > 0:
		return invalidParams(driveMethod + ": terminal_stop takes no steps")
	case p.Action == protocol.DailyDriveTerminalSteps && len(steps) > protocol.DailyDriveMaxSteps:
		return invalidParams(fmt.Sprintf("%s: the batch has %d steps; a card holds at most %d steps.", driveMethod, len(steps), protocol.DailyDriveMaxSteps))
	case p.Action == protocol.DailyDriveTerminalSteps && len(steps) == 0:
		return invalidParams(fmt.Sprintf("%s: terminal_steps takes 1 to %d steps.", driveMethod, protocol.DailyDriveMaxSteps))
	}
	rows := [][]string{{"Step", "Exactly what is sent"}}
	for i, step := range steps {
		if step.Kind != protocol.DailyStepResize {
			return invalidParams(fmt.Sprintf("%s: step %d is %q; a terminal step is a resize", driveMethod, i+1, step.Kind))
		}
		if perr := terminalSize(fmt.Sprintf("%s: step %d resizes to", driveMethod, i+1), step.Cols, step.Rows); perr != nil {
			return perr
		}
		rows = append(rows, []string{strconv.Itoa(i + 1), fmt.Sprintf("resize to %d × %d", step.Cols, step.Rows)})
	}
	terminal, perr := s.driveTerminal(ctx, member, c.run, p.Terminal)
	if perr != nil {
		return perr
	}
	c.terminal = terminal
	if p.Action == protocol.DailyDriveTerminalStop {
		c.card.Title, c.card.Confirm = "Stop terminal "+terminal.TerminalID, "Stop terminal"
		c.card.Lost = "ends the terminal's process and anything running in it."
	} else {
		c.card.Title, c.card.Confirm = "Resize terminal "+terminal.TerminalID, "Resize"
		c.card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyTable, Label: "Steps", Rows: rows}
	}
	startedBy := map[string]string{string(control.PrincipalRunAgent): "The session's agent", string(control.PrincipalAssistant): "The Assistant"}[terminal.StartedBy]
	c.card.Lines = append(c.card.Lines,
		protocol.DailyLine{Label: "Terminal", Value: terminal.TerminalID},
		protocol.DailyLine{Label: "Started by", Value: cmp.Or(startedBy, "A person")},
		protocol.DailyLine{Label: "Size now", Value: fmt.Sprintf("%d × %d", terminal.Cols, terminal.Rows)})
	c.card.Warning = driveLeaseLine
	c.card.Facts = []protocol.DailyFact{
		{Name: "incarnation", Label: "Terminal incarnation", Value: cardDigest(terminal.Incarnation)},
		{Name: "process", Label: "Process", Value: terminal.Process.State},
	}
	return nil
}

// driveTerminal reads run's terminal id, as member's Assistant, and refuses
// one somebody is driving.
func (s *Server) driveTerminal(ctx context.Context, member domain.MemberID, run *domain.Run, id string) (protocol.DevTerminal, *protocol.Error) {
	var list protocol.DevTerminalListResult
	if perr := s.devCall(ctx, member, run, protocol.MethodDevTerminalList, protocol.DevTerminalListParams{DevRunParams: protocol.DevRunParams{RunID: string(run.ID)}}, &list); perr != nil {
		return protocol.DevTerminal{}, perr
	}
	at := slices.IndexFunc(list.Terminals, func(t protocol.DevTerminal) bool { return t.TerminalID == id })
	if at < 0 {
		return protocol.DevTerminal{}, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: session %s has no terminal %s", driveMethod, run.ID, id)}
	}
	terminal := list.Terminals[at]
	var status protocol.DevControlStatusResult
	if perr := s.devCall(ctx, member, run, protocol.MethodDevControlStatus, protocol.DevControlStatusParams{DevRunParams: protocol.DevRunParams{RunID: string(run.ID)},
		Surface: terminalSurface(terminal)}, &status); perr != nil {
		return terminal, perr
	}
	if status.Controller != nil {
		return terminal, someoneDriving(id)
	}
	return terminal, nil
}

func someoneDriving(terminal string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("Someone is driving %s. The Assistant waits until it is free.", terminal)}
}

func terminalSurface(t protocol.DevTerminal) protocol.DevSurface {
	return protocol.DevSurface{Kind: string(control.SurfaceTerminal), ID: t.TerminalID, Incarnation: t.Incarnation}
}

// devCall calls the development broker as member's Assistant, with steer
// on the run, the member and the session's login checked as for a
// person's call, and decodes its result into out.
func (s *Server) devCall(ctx context.Context, member domain.MemberID, run *domain.Run, method string, params, out any) *protocol.Error {
	if err := s.devCallErr(ctx, member, run, method, params, out); err != nil {
		return rpcError(err)
	}
	return nil
}

func (s *Server) devCallErr(ctx context.Context, member domain.MemberID, run *domain.Run, method string, params, out any) error {
	_, _, authorize, err := s.developmentAuthority(ctx, member, string(run.ID))
	if err != nil {
		return err
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	result, err := s.cfg.Services.Development.Call(ctx, *run, control.Principal{Kind: control.PrincipalAssistant, MemberID: member}, method, raw, authorize)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, out)
}

func (s *Server) driveStart(ctx context.Context, member domain.MemberID, c driveChange) (any, *protocol.Error) {
	var started protocol.DevTerminalStartResult
	if perr := s.devCall(ctx, member, c.run, protocol.MethodDevTerminalStart, protocol.DevTerminalStartParams{DevRunParams: protocol.DevRunParams{RunID: string(c.run.ID)},
		Cols: c.p.Cols, Rows: c.p.Rows}, &started); perr != nil {
		return nil, perr
	}
	return protocol.DailyDriveResult{Done: 1, Total: 1, Terminal: cutTerminal(started.Terminal)}, nil
}

func cutTerminal(t protocol.DevTerminal) *protocol.DevTerminal {
	t.Incarnation = cardDigest(t.Incarnation)
	return &t
}

// driveBatch takes the terminal's lease for the card, sends the card's
// steps in order and gives the lease up when they end. It stops before a
// step once the card's Stop, Assistant Off or Pause, a person's takeover
// or the lease's two minutes end the batch.
func (s *Server) driveBatch(ctx context.Context, member domain.MemberID, card string, c driveChange) (any, *protocol.Error) {
	ctx, end := context.WithCancelCause(ctx)
	defer end(nil)
	ctx, cancel := context.WithTimeoutCause(ctx, control.AssistantLeaseMax, errDriveTime)
	defer cancel()
	defer s.drives.add(card, member, end)()
	if perr := s.driveHalted(ctx, member, 0); perr != nil {
		return nil, perr
	}
	surface := terminalSurface(c.terminal)
	target := protocol.DevTerminalTarget{DevRunParams: protocol.DevRunParams{RunID: string(c.run.ID)}, TerminalID: c.terminal.TerminalID, Incarnation: c.terminal.Incarnation}
	var acquired protocol.DevControlAcquireResult
	err := s.devCallErr(ctx, member, c.run, protocol.MethodDevControlAcquire, protocol.DevControlAcquireParams{
		DevControlStatusParams: protocol.DevControlStatusParams{DevRunParams: target.DevRunParams, Surface: surface}, ControlSessionID: card}, &acquired)
	if errors.Is(err, control.ErrOccupied) {
		return nil, someoneDriving(c.terminal.TerminalID)
	}
	if err != nil {
		return nil, rpcError(err)
	}
	fence := acquired.Controller.DevControlFence
	defer func() {
		// Giving up its own lease needs no authority, so a batch that lost
		// steer frees the terminal too. A lease a takeover or its deadline
		// already ended has nothing left to give up.
		_ = s.cfg.Control.ReleaseSurface(string(c.run.ID), control.Surface{Kind: control.SurfaceTerminal, ID: surface.ID, Incarnation: surface.Incarnation},
			control.Principal{Kind: control.PrincipalAssistant, MemberID: member}, fence.ControlSessionID, fence.ControlGeneration, func() error { return nil })
	}()
	steps := c.p.Steps
	if c.p.Action == protocol.DailyDriveTerminalStop {
		steps = []protocol.DailyStep{{}}
	}
	result := protocol.DailyDriveResult{Total: len(steps)}
	for i, step := range steps {
		if perr := s.driveHalted(ctx, member, i+1); perr != nil {
			return nil, perr
		}
		var err error
		if c.p.Action == protocol.DailyDriveTerminalStop {
			var stopped protocol.DevTerminalStopResult
			err = s.devCallErr(ctx, member, c.run, protocol.MethodDevTerminalStop, protocol.DevTerminalStopParams{DevTerminalTarget: target, DevControlFence: fence}, &stopped)
			result.Terminal = cutTerminal(stopped.Terminal)
		} else {
			var resized protocol.DevTerminalResizeResult
			err = s.devCallErr(ctx, member, c.run, protocol.MethodDevTerminalResize, protocol.DevTerminalResizeParams{DevTerminalTarget: target, DevControlFence: fence,
				Cols: step.Cols, Rows: step.Rows}, &resized)
			result.Terminal = cutTerminal(resized.Terminal)
		}
		if err != nil {
			if perr := s.driveHalted(ctx, member, i+1); perr != nil {
				return nil, perr
			}
			if errors.Is(err, control.ErrStale) {
				return nil, s.tookOver(ctx, member, c, i+1)
			}
			return nil, &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("Stopped at step %d: %s", i+1, rpcError(err).Message)}
		}
		result.Done++
	}
	return result, nil
}

// driveHalted is the end of a batch before step, or before it took the
// terminal at step 0, that the card's Stop, Assistant Off or Pause or the
// lease's deadline made.
func (s *Server) driveHalted(ctx context.Context, member domain.MemberID, step int) *protocol.Error {
	why := context.Cause(ctx)
	if why == nil {
		settings, err := s.cfg.Store.AssistantSettings(ctx, member)
		if err != nil {
			return rpcError(err)
		}
		pause, err := s.cfg.Store.GetPause(ctx, member)
		if err != nil {
			return rpcError(err)
		}
		switch {
		case settings.Off:
			why = errDriveOff
		case pause != nil:
			why = errDrivePause
		}
	}
	switch {
	case why == nil:
		return nil
	case errors.Is(why, errDriveOff), errors.Is(why, errDrivePause):
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("Stopped: %s.", why)}
	case step == 0:
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("Stopped: %s.", why)}
	}
	return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("Stopped at step %d: %s.", step, why)}
}

// tookOver names who holds c's terminal now that the Assistant's lease
// was displaced before step.
func (s *Server) tookOver(ctx context.Context, member domain.MemberID, c driveChange, step int) *protocol.Error {
	var status protocol.DevControlStatusResult
	who := "someone"
	if s.devCall(ctx, member, c.run, protocol.MethodDevControlStatus, protocol.DevControlStatusParams{DevRunParams: protocol.DevRunParams{RunID: string(c.run.ID)},
		Surface: terminalSurface(c.terminal)}, &status) == nil && status.Controller != nil {
		switch holder := status.Controller; {
		case holder.Kind == string(control.PrincipalRunAgent):
			who = "the session's agent"
		case holder.MemberID == string(member) && holder.Kind == string(control.PrincipalMember):
			who = "you"
		case holder.Kind == string(control.PrincipalMember):
			if m, err := s.cfg.Store.GetMember(ctx, domain.MemberID(holder.MemberID)); err == nil {
				who = cmp.Or(m.DisplayName, string(m.ID))
			}
		}
	}
	return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("Stopped at step %d: %s took over.", step, who)}
}
