package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	grants "github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/push"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func init() {
	registerMethod(protocol.MethodDailyDriveCard, (*Server).dailyDriveCard)
	registerMethod(protocol.MethodDailyDrive, (*Server).dailyDrive)
	registerMethod(protocol.MethodDailyDriveStop, (*Server).dailyDriveStop)
}

const driveMethod = protocol.MethodDailyDrive

const (
	terminalCommandRefusal = driveMethod + ": only you start a terminal with a command, in the session's Terminal tab; the Assistant starts the account shell"
	driveLeaseLine         = "Takes the terminal only if nobody is driving it, for at most 2 minutes."
)

// accountShell is the command a start card shows and runs, given in full so
// that no other shell runs in its place.
var accountShell = []string{"/bin/bash", "-l"}

// Why a batch ended before its last step.
var (
	errDriveStop  = errors.New("you pressed Stop steps")
	errDriveOff   = errors.New("the Assistant was turned off")
	errDrivePause = errors.New("the Assistant was paused")
	errDriveTime  = errors.New("2 minutes passed")
)

// errStopUnconfirmed is a terminal stop whose process was not seen to end
// by the stop's deadline.
var errStopUnconfirmed = errors.New("terminal stop not confirmed")

// driveBatches are the batches running cards of members run, by card id,
// so the card's Stop, Assistant Off and Assistant Pause end them. A Stop
// on a running card whose call has not arrived yet is kept until it does;
// a batch that ended is remembered so that a Stop after it, while its card
// still reads running, has nothing to stop.
type driveBatches struct {
	mu      sync.Mutex
	running map[string]driveBatch
	stopped map[string]driveStop
	ended   map[string]driveStop
}

type driveBatch struct {
	member domain.MemberID
	end    context.CancelCauseFunc
}

type driveStop struct {
	member domain.MemberID
	at     time.Time
}

// driveStopKept bounds how long a Stop waits for its card's call, and an
// ended batch is remembered: past a card's ten minutes to be answered and
// its batch's two to run.
const driveStopKept = 15 * time.Minute

// remember records member's card in m from at, until driveStopKept after.
func (b *driveBatches) remember(m *map[string]driveStop, card string, member domain.MemberID, at time.Time) {
	if *m == nil {
		*m = map[string]driveStop{}
	}
	entry := driveStop{member: member, at: at}
	(*m)[card] = entry
	time.AfterFunc(driveStopKept-time.Since(at), func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if (*m)[card] == entry {
			delete(*m, card)
		}
	})
}

// add registers the batch of member's card, and reports whether its Stop
// was already pressed. remove, called once or more, ends its Stop.
func (b *driveBatches) add(card string, member domain.MemberID, end context.CancelCauseFunc) (remove func(), stopped bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.running == nil {
		b.running = map[string]driveBatch{}
	}
	if early, ok := b.stopped[card]; ok && early.member == member {
		delete(b.stopped, card)
		stopped = true
	}
	b.running[card] = driveBatch{member: member, end: end}
	return sync.OnceFunc(func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		delete(b.running, card)
		b.remember(&b.ended, card, member, time.Now())
	}), stopped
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

// keep records the Stop of member's running card whose call has not
// arrived, unless its batch registered meanwhile, which it then ends, and
// reports whether the Stop is taken: not when the card's batch has ended.
func (b *driveBatches) keep(member domain.MemberID, card string, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if batch, ok := b.running[card]; ok && batch.member == member {
		batch.end(errDriveStop)
		return true
	}
	if done, ok := b.ended[card]; ok && done.member == member {
		return false
	}
	b.remember(&b.stopped, card, member, now)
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

// driveChange is a daily.drive as its card shows it, with the run and
// the terminal, browser or captures it acts on. confirmed marks the card
// made again when the approved call runs.
type driveChange struct {
	p         protocol.DailyDriveParams
	card      protocol.DailyCard
	run       *domain.Run
	terminal  protocol.DevTerminal
	browser   driveBrowserView
	captures  []protocol.DevArtifact
	confirmed bool
}

// incarnation is the terminal's or browser's incarnation the card pins.
func (c *driveChange) incarnation() string {
	if strings.HasPrefix(c.p.Action, "browser_") {
		return c.browser.session
	}
	return c.terminal.Incarnation
}

// decodeDrive decodes params as the card shows them, and refuses what only
// a person does before anything else: a step that clicks, chooses or types
// in a page or types into a terminal, and a start with a command.
func decodeDrive(raw json.RawMessage) (protocol.DailyDriveParams, *protocol.Error) {
	if perr := protocol.DailyDriveRefusal(driveMethod, raw); perr != nil {
		return protocol.DailyDriveParams{}, perr
	}
	var shape struct {
		Command json.RawMessage `json:"command"`
	}
	if json.Unmarshal(raw, &shape) == nil && shape.Command != nil {
		return protocol.DailyDriveParams{}, &protocol.Error{Code: protocol.CodeDenied, Message: terminalCommandRefusal}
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
	p.Incarnation, p.Page, p.Pin = "", "", ""
	c, perr := s.readDriveChange(ctx, member, p, false)
	if perr != nil {
		return nil, perr
	}
	c.p.Incarnation = c.incarnation()
	c.p.Page = c.browser.page.PageID
	c.p.Pin = drivePin(&c)
	params, err := json.Marshal(c.p)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: driveMethod + ": " + err.Error()}
	}
	return protocol.DailyDriveCardResult{Params: params, Card: c.card}, nil
}

// dailyDrive runs a card's action on a session's terminal, browser or
// captures as the member's Assistant, only from a card a person approved,
// and only while what it acts on and the card the server makes now are the
// ones approved.
func (s *Server) dailyDrive(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if !fromAssistant(ctx) || !s.cfg.AssistantActions {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: driveMethod + ": only the Assistant calls this, from a card you approve, while the server's assistant-actions option is on"}
	}
	p, perr := decodeDrive(raw)
	if perr != nil {
		return nil, perr
	}
	if perr = s.cardCall(ctx, member, driveMethod, raw); perr != nil {
		return nil, perr
	}
	card := grants.VoucherOf(ctx).Card
	ctx, end := context.WithCancelCause(ctx)
	defer end(nil)
	remove, stopped := s.drives.add(card, member, end)
	defer remove()
	if stopped {
		end(errDriveStop)
	}
	if perr = s.driveHalted(ctx, member, "Stopped: ", time.Time{}); perr != nil {
		return nil, perr
	}
	pin, incarnation, page := p.Pin, p.Incarnation, p.Page
	if pin == "" {
		return nil, invalidParams(driveMethod + ": pin is required: a card runs only as " + protocol.MethodDailyDriveCard + " shows it")
	}
	p.Incarnation, p.Page, p.Pin = "", "", ""
	c, perr := s.readDriveChange(ctx, member, p, true)
	if perr != nil {
		if halted := s.driveHalted(ctx, member, "Stopped: ", time.Time{}); halted != nil {
			return nil, halted
		}
		return nil, perr
	}
	if c.incarnation() != incarnation || c.browser.page.PageID != page || drivePin(&c) != pin {
		what := "terminal start"
		if c.terminal.TerminalID != "" {
			what = "terminal " + c.terminal.ShellName()
		}
		switch {
		case strings.HasPrefix(p.Action, "browser_"):
			what = "the browser"
		case strings.HasPrefix(p.Action, "captures_"):
			what = "the captures"
		}
		return nil, notRun(what)
	}
	switch p.Action {
	case protocol.DailyDriveTerminalStart:
		return s.driveStart(ctx, member, c)
	case protocol.DailyDriveTerminalSteps, protocol.DailyDriveTerminalStop:
		return s.driveBatch(ctx, member, card, c, s.terminalBatch(member, c), remove)
	case protocol.DailyDriveCapturesKeep:
		return s.driveKeep(ctx, member, card, c)
	case protocol.DailyDriveCapturesDrop:
		return s.driveDelete(ctx, member, c)
	}
	return s.driveBatch(ctx, member, card, c, s.browserBatch(member, c), remove)
}

// drivePin is the digest of c's card that its approved call checks: all of
// it but the session's title and the values of its unpinned lines, which
// a card shows and the session or its page may change.
func drivePin(c *driveChange) string {
	card := protocol.PinnedDailyCard(c.card)
	return protocol.DailyDigest(&card)
}

// dailyDriveStop is a running card's Stop, from the member's own client.
func (s *Server) dailyDriveStop(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	if fromAssistant(ctx) || id.connector != "" {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: protocol.MethodDailyDriveStop + ": only you press a card's Stop steps, in the Cloudfield app"}
	}
	p, perr := decodeLaunchParams[protocol.DailyDriveStopParams](raw)
	if perr != nil {
		return nil, perr
	}
	if s.drives.stop(member, p.CardID) {
		return protocol.DailyDriveStopResult{Stopped: true}, nil
	}
	row, err := s.cfg.Store.AssistantCard(ctx, member, p.CardID)
	if errors.Is(err, store.ErrNotFound) {
		return protocol.DailyDriveStopResult{}, nil
	}
	if err != nil {
		return nil, rpcError(err)
	}
	if row.Method != driveMethod {
		return protocol.DailyDriveStopResult{}, nil
	}
	switch row.State {
	case protocol.AssistantCardApproved:
		svc := s.cfg.Services.Assistant
		if svc == nil {
			return nil, errAssistantUnavailable
		}
		stopped, err := svc.StopApproved(ctx, member, p.CardID, "Stopped: "+errDriveStop.Error()+".")
		if err != nil {
			return nil, assistantError(err)
		}
		if stopped {
			return protocol.DailyDriveStopResult{Stopped: true}, nil
		}
		// Claimed meanwhile: the Stop is kept for its call.
		row, err = s.cfg.Store.AssistantCard(ctx, member, p.CardID)
		if err != nil {
			return nil, rpcError(err)
		}
	}
	if row.State != protocol.AssistantCardRunning {
		return protocol.DailyDriveStopResult{}, nil
	}
	return protocol.DailyDriveStopResult{Stopped: s.drives.keep(member, p.CardID, time.Now())}, nil
}

// readDriveChange reads the session and the terminal, browser or captures
// p acts on, as member, and writes its card; confirmed when the approved
// call runs.
func (s *Server) readDriveChange(ctx context.Context, member domain.MemberID, p protocol.DailyDriveParams, confirmed bool) (driveChange, *protocol.Error) {
	if p.RunID == "" {
		return driveChange{}, invalidParams(driveMethod + ": run_id is required")
	}
	if !confirmed {
		ctx = scheduler.ForACard(ctx)
	}
	run, err := s.reachableRun(ctx, member, domain.RunID(p.RunID))
	if err != nil {
		return driveChange{}, rpcError(err)
	}
	label := []rune(secretscreen.Text(push.RunTitle(run)))
	if _, bad := protocol.DailyUnshown(string(label)); bad || slices.Contains(label, '\n') {
		// A title a card cannot show as it is names the session by its id.
		label = []rune(string(run.ID))
	}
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
	c := driveChange{p: p, run: run, confirmed: confirmed, card: protocol.DailyCard{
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
	case protocol.DailyDriveBrowserOpen, protocol.DailyDriveBrowserSteps, protocol.DailyDriveBrowserClose:
		if err := s.browserCard(ctx, member, &c); err != nil {
			return c, err
		}
	case protocol.DailyDriveCapturesKeep, protocol.DailyDriveCapturesDrop:
		if err := s.capturesCard(ctx, member, &c); err != nil {
			return c, err
		}
	default:
		return c, invalidParams(fmt.Sprintf("%s: action %q: the actions are terminal_start, terminal_steps, terminal_stop, browser_open, browser_steps, browser_close, captures_keep and captures_delete", driveMethod, p.Action))
	}
	if secretShaped(&c.card) {
		return c, &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(secretShown, driveMethod)}
	}
	return c, protocol.ValidateDailyCard(driveMethod, &c.card)
}

// secretShaped reports whether card shows anything shaped like a secret. An
// address is judged by the screen's rule for addresses, so an ordinary path
// or query shows whole; any other text must pass the screen unchanged. A
// card is refused whole rather than shown blanked.
func secretShaped(card *protocol.DailyCard) bool {
	texts := []string{card.Title, card.Target.Label, card.Warning, card.Lost}
	for _, l := range card.Lines {
		if l.Label == "Host" {
			if hostShaped(l.Value) {
				return true
			}
			continue
		}
		texts = append(texts, l.Value)
	}
	for _, f := range card.Facts {
		texts = append(texts, f.Label, f.Value)
	}
	if card.Body != nil {
		texts = append(texts, card.Body.Text)
		for _, row := range card.Body.Rows {
			texts = append(texts, row...)
		}
	}
	return slices.ContainsFunc(texts, func(text string) bool {
		if at := strings.Index(text, "://"); at >= 0 {
			start := strings.LastIndexByte(text[:at], ' ') + 1
			return secretscreen.Text(text[:start]) != text[:start] || urlShaped(text[start:])
		}
		return secretscreen.Text(text) != text
	})
}

// urlShaped judges an address part by part, so that a host and port are
// never read as a name and its value: sign-in details, a host label or
// path segment shaped like a token, or a query or fragment that holds a
// secret.
func urlShaped(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return true
	}
	return hostShaped(u.Host) || secretscreen.Shaped(u.Scheme+"://host"+u.EscapedPath()) ||
		secretscreen.Text(u.RawQuery) != u.RawQuery || secretscreen.Text(u.EscapedFragment()) != u.EscapedFragment()
}

// hostShaped reports whether a host, with its port, holds a label shaped
// like a token.
func hostShaped(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return slices.ContainsFunc(strings.Split(host, "."), func(label string) bool {
		return secretscreen.Shaped("http://host/"+label) || secretscreen.Text(label) != label
	})
}

func (s *Server) startCard(ctx context.Context, member domain.MemberID, c *driveChange) *protocol.Error {
	p := c.p
	if p.Terminal != "" {
		return invalidParams(driveMethod + ": terminal_start takes cols and rows; it names no terminal")
	}
	c.p.Cols, c.p.Rows = cmp.Or(p.Cols, 80), cmp.Or(p.Rows, 24)
	if perr := terminalSize(fmt.Sprintf("%s: terminal_start is", driveMethod), c.p.Cols, c.p.Rows); perr != nil {
		return perr
	}
	_, _, authorize, err := s.developmentAuthority(ctx, member, string(c.run.ID))
	if err != nil {
		return rpcError(err)
	}
	if err = authorize(ctx); err != nil {
		return rpcError(err)
	}
	var list protocol.DevTerminalListResult
	if err = s.devCallErr(ctx, member, c.run, protocol.MethodDevTerminalList, protocol.DevTerminalListParams{DevRunParams: protocol.DevRunParams{RunID: string(c.run.ID)}}, &list); err != nil {
		return terminalRead(err)
	}
	// The shell runs with the launcher's home and git identity, which a
	// handoff keeps; a shared account supplies only the agent sign-in.
	home, err := s.cfg.Store.GetMember(ctx, c.run.HomeMember())
	if err != nil {
		return rpcError(err)
	}
	account, err := s.cfg.Store.GetMember(ctx, c.run.AccountMember())
	if err != nil {
		return rpcError(err)
	}
	whose := func(m *domain.Member, you, them string) string {
		if m.ID == member {
			return you
		}
		return cmp.Or(m.DisplayName, string(m.ID)) + them
	}
	runsWith := protocol.DailyLine{Label: "Runs with", Value: whose(home, "your Cloudfield home and git identity", "'s Cloudfield home and git identity")}
	if s.cfg.CarryAnswersOn != nil && s.cfg.CarryAnswersOn(ctx) && s.cfg.Carry.Reads(carry.Viewer{Member: c.run.MemberID}).WireStillCarried(ctx, c.run) != nil {
		runsWith = protocol.DailyLine{Label: "Runs in", Value: "this session's restricted sandbox, without the owner's GitHub login"}
	}
	signIn := whose(account, "yours", "'s")
	if account.ID != home.ID {
		signIn += ", shared with " + whose(home, "you", "")
	}
	c.card.Title, c.card.Confirm = "Start a terminal", "Start terminal"
	c.card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyCommand, Label: "Command", Text: strings.Join(accountShell, " ")}
	c.card.Lines = append(c.card.Lines,
		protocol.DailyLine{Label: "Runs in", Value: "The session's checkout"},
		runsWith,
		protocol.DailyLine{Label: "Agent sign-in", Value: signIn},
		protocol.DailyLine{Label: "Size", Value: fmt.Sprintf("%d × %d", c.p.Cols, c.p.Rows)})
	c.card.Warning = "This session's agent sign-in is in this sandbox."
	c.card.Facts = []protocol.DailyFact{
		{Name: "member", Label: "Runs with", Value: string(home.ID)},
		{Name: "agent_login", Label: "Agent sign-in of", Value: string(account.ID)},
		{Name: "owner", Label: "Session of", Value: string(c.run.MemberID)},
	}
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
	case p.Action == protocol.DailyDriveTerminalSteps && len(steps) > protocol.DailyDriveMaxSteps:
		return invalidParams(fmt.Sprintf("%s: the batch has %d steps; a card holds at most %d steps.", driveMethod, len(steps), protocol.DailyDriveMaxSteps))
	case p.Action == protocol.DailyDriveTerminalSteps && len(steps) == 0:
		return invalidParams(fmt.Sprintf("%s: terminal_steps takes 1 to %d steps.", driveMethod, protocol.DailyDriveMaxSteps))
	}
	rows := [][]string{{"Step", "Exactly what is sent"}}
	for i, step := range steps {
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
		c.card.Title, c.card.Confirm = "Stop terminal "+terminal.ShellName(), "Stop terminal"
		c.card.Lost = "ends the terminal's process and anything running in it."
	} else {
		c.card.Title, c.card.Confirm = "Resize terminal "+terminal.ShellName(), "Resize"
		c.card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyTable, Label: "Steps", Rows: rows}
	}
	startedBy := map[string]string{string(control.PrincipalRunAgent): "The session's agent", string(control.PrincipalAssistant): "The Assistant"}[terminal.StartedBy]
	c.card.Lines = append(c.card.Lines,
		protocol.DailyLine{Label: "Terminal", Value: terminal.ShellName()},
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
	if err := s.devCallErr(ctx, member, run, protocol.MethodDevTerminalList, protocol.DevTerminalListParams{DevRunParams: protocol.DevRunParams{RunID: string(run.ID)}}, &list); err != nil {
		return protocol.DevTerminal{}, terminalRead(err)
	}
	at := slices.IndexFunc(list.Terminals, func(t protocol.DevTerminal) bool { return t.TerminalID == id })
	if at < 0 {
		return protocol.DevTerminal{}, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: session %s has no terminal %s", driveMethod, run.ID, id)}
	}
	terminal := list.Terminals[at]
	if state := terminal.Process.State; state == "exited" || state == "stopped" {
		return terminal, &protocol.Error{Code: protocol.CodeInvalidParams, Data: dailyRefusal, Message: driveMethod + ": " + shellEnded(terminal.ShellName())}
	}
	var status protocol.DevControlStatusResult
	if perr := s.devCall(ctx, member, run, protocol.MethodDevControlStatus, protocol.DevControlStatusParams{DevRunParams: protocol.DevRunParams{RunID: string(run.ID)},
		Surface: terminalSurface(terminal)}, &status); perr != nil {
		return terminal, perr
	}
	if status.Controller != nil {
		return terminal, someoneDriving(terminal.ShellName())
	}
	return terminal, nil
}

// terminalRead is the refusal of a terminal card whose read of the
// session failed: a session not awake in the browser card's fixed words.
func terminalRead(err error) *protocol.Error {
	if browserWords(err) == errNotAwake {
		return browserRead(err)
	}
	return rpcError(err)
}

func shellEnded(name string) string {
	return name + " has ended; start a new shell"
}

func someoneDriving(terminal string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeConflict, Data: dailyRefusal, Message: fmt.Sprintf("Someone is driving %s. The Assistant waits until it is free.", terminal)}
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
		Command: accountShell, Cols: c.p.Cols, Rows: c.p.Rows}, &started); perr != nil {
		return nil, perr
	}
	return protocol.DailyDriveResult{Done: 1, Total: 1, Terminal: cutTerminal(started.Terminal)}, nil
}

func cutTerminal(t protocol.DevTerminal) *protocol.DevTerminal {
	t.Incarnation = cardDigest(t.Incarnation)
	return &t
}

// driveHold is the surface a batch drives and its lease's fence. A browser
// that is not started has no incarnation yet: its open takes the lease.
type driveHold struct {
	surface protocol.DevSurface
	fence   protocol.DevControlFence
}

// driveSurface is what a batch drives: its surface, the name a card gives
// it, its steps, and send, which sends step i under hold.
type driveSurface struct {
	surface protocol.DevSurface
	name    string
	steps   int
	send    func(ctx context.Context, i int, hold *driveHold, out *protocol.DailyDriveResult) error
}

func (s *Server) terminalBatch(member domain.MemberID, c driveChange) driveSurface {
	target := protocol.DevTerminalTarget{DevRunParams: protocol.DevRunParams{RunID: string(c.run.ID)}, TerminalID: c.terminal.TerminalID, Incarnation: c.terminal.Incarnation}
	b := driveSurface{surface: terminalSurface(c.terminal), name: c.terminal.ShellName(), steps: len(c.p.Steps)}
	if c.p.Action == protocol.DailyDriveTerminalStop {
		b.steps = 1
		b.send = func(ctx context.Context, _ int, hold *driveHold, out *protocol.DailyDriveResult) error {
			var stopped protocol.DevTerminalStopResult
			err := s.devCallErr(ctx, member, c.run, protocol.MethodDevTerminalStop, protocol.DevTerminalStopParams{DevTerminalTarget: target, DevControlFence: hold.fence}, &stopped)
			out.Terminal = cutTerminal(stopped.Terminal)
			if err == nil && (!stopped.Stopped || stopped.TimedOut) {
				err = errStopUnconfirmed
			}
			return err
		}
		return b
	}
	b.send = func(ctx context.Context, i int, hold *driveHold, out *protocol.DailyDriveResult) error {
		var resized protocol.DevTerminalResizeResult
		err := s.devCallErr(ctx, member, c.run, protocol.MethodDevTerminalResize, protocol.DevTerminalResizeParams{DevTerminalTarget: target, DevControlFence: hold.fence,
			Cols: c.p.Steps[i].Cols, Rows: c.p.Steps[i].Rows}, &resized)
		out.Terminal = cutTerminal(resized.Terminal)
		return err
	}
	return b
}

// driveBatch takes the surface's lease for the card, sends the card's
// steps in order and gives the lease up when they end. It stops before a
// step once the card's Stop, Assistant Off or Pause, a person's takeover
// or the lease's two minutes end the batch. Its Stop ends, by ended, once
// its last step returned, before it gives the lease up.
func (s *Server) driveBatch(ctx context.Context, member domain.MemberID, card string, c driveChange, b driveSurface, ended func()) (any, *protocol.Error) {
	ctx, cancel := context.WithTimeoutCause(ctx, control.AssistantLeaseMax, errDriveTime)
	defer cancel()
	deadline := s.cfg.Control.Now().Add(control.AssistantLeaseMax)
	hold := &driveHold{surface: b.surface, fence: protocol.DevControlFence{ControlSessionID: card}}
	if b.surface.Incarnation != "" {
		var acquired protocol.DevControlAcquireResult
		err := s.devCallErr(ctx, member, c.run, protocol.MethodDevControlAcquire, protocol.DevControlAcquireParams{
			DevControlStatusParams: protocol.DevControlStatusParams{DevRunParams: protocol.DevRunParams{RunID: string(c.run.ID)}, Surface: b.surface}, ControlSessionID: card}, &acquired)
		if err != nil {
			// A Stop, Off or Pause that ended the call reads as itself.
			if perr := s.driveHalted(ctx, member, "Stopped: ", deadline); perr != nil {
				return nil, perr
			}
		}
		if errors.Is(err, control.ErrOccupied) {
			return nil, someoneDriving(b.name)
		}
		if err != nil && b.surface.Kind == string(control.SurfaceBrowser) {
			if err = browserWords(err); err == nil {
				return nil, &protocol.Error{Code: protocol.CodeConflict, Message: "Stopped: the browser did not complete the step."}
			}
			if err == errDesktopPreview {
				return nil, &protocol.Error{Code: protocol.CodeConflict, Message: "Stopped at step 1: " + errDesktopPreview.Message}
			}
		}
		if err != nil {
			return nil, rpcError(err)
		}
		hold.fence = acquired.Controller.DevControlFence
	}
	defer func() {
		// Giving up its own lease needs no authority, so a batch that lost
		// steer frees the surface too. A lease a takeover or its deadline
		// already ended has nothing left to give up.
		if hold.fence.ControlGeneration == 0 {
			return
		}
		_ = s.cfg.Control.ReleaseSurface(string(c.run.ID), control.Surface{Kind: control.SurfaceKind(hold.surface.Kind), ID: hold.surface.ID, Incarnation: hold.surface.Incarnation},
			control.Principal{Kind: control.PrincipalAssistant, MemberID: member}, hold.fence.ControlSessionID, hold.fence.ControlGeneration, func() error { return nil })
	}()
	result := protocol.DailyDriveResult{Total: b.steps}
	for i := range b.steps {
		where := fmt.Sprintf("Stopped at step %d: ", i+1)
		if perr := s.driveHalted(ctx, member, where, deadline); perr != nil {
			return nil, perr
		}
		err := b.send(ctx, i, hold, &result)
		if i+1 == b.steps {
			ended()
		}
		if err != nil {
			// A step that took effect before it failed, or whose page left
			// its host, counts as run; the batch stops before the next.
			ran, left := (*scheduler.CallRanError)(nil), (*pageLeft)(nil)
			if errors.As(err, &ran) || errors.As(err, &left) {
				result.Done++
				where = fmt.Sprintf("Stopped at step %d: ", i+2)
				if i+1 == b.steps {
					where = fmt.Sprintf("Stopped after step %d: ", i+1)
				}
			}
			if perr := s.driveHalted(ctx, member, where, deadline); perr != nil {
				return nil, perr
			}
			if errors.Is(err, control.ErrStale) {
				return nil, s.tookOver(ctx, member, c, hold, b.name, where)
			}
			if left != nil {
				// The Assistant is told only the host the card showed; the
				// card shows where the page went too.
				return nil, protocol.DailyCardFailure(protocol.CodeConflict, where+"the page left the host the card showed.", where+left.Error())
			}
			if ran == nil && errors.Is(err, ptyhost.ErrSessionEnded) {
				return nil, &protocol.Error{Code: protocol.CodeConflict, Message: where + shellEnded(b.name)}
			}
			if errors.Is(err, errStopUnconfirmed) {
				return nil, &protocol.Error{Code: protocol.CodeStopUnconfirmed, Message: fmt.Sprintf("Stop not confirmed: terminal %s's process was not seen to end; it may still be running.", b.name)}
			}
			return nil, &protocol.Error{Code: protocol.CodeConflict, Message: where + rpcError(err).Message}
		}
		result.Done++
	}
	return result, nil
}

// driveHalted is the end of a batch, said after where, such as "Stopped
// at step 2: ", that the card's Stop, Assistant Off or Pause or the lease's
// deadline made.
func (s *Server) driveHalted(ctx context.Context, member domain.MemberID, where string, deadline time.Time) *protocol.Error {
	why := context.Cause(ctx)
	if why == nil && !deadline.IsZero() && !s.cfg.Control.Now().Before(deadline) {
		why = errDriveTime
	}
	if why == nil {
		settings, err := s.cfg.Store.AssistantSettings(ctx, member)
		var pause *store.Pause
		if err == nil {
			pause, err = s.cfg.Store.GetPause(ctx, member)
		}
		switch {
		case err != nil && context.Cause(ctx) != nil:
			// A Stop, Off or Pause that ended the call during a read
			// ends it before this step.
			why = context.Cause(ctx)
		case err != nil:
			return rpcError(err)
		case settings.Off:
			why = errDriveOff
		case pause != nil:
			why = errDrivePause
		}
	}
	if why == nil {
		return nil
	}
	return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("%s%s.", where, why)}
}

// tookOver names, after where, who holds the surface now that the
// Assistant's lease was displaced, or says the lease is gone.
func (s *Server) tookOver(ctx context.Context, member domain.MemberID, c driveChange, hold *driveHold, name string, where string) *protocol.Error {
	var status protocol.DevControlStatusResult
	if err := s.devCall(ctx, member, c.run, protocol.MethodDevControlStatus, protocol.DevControlStatusParams{DevRunParams: protocol.DevRunParams{RunID: string(c.run.ID)},
		Surface: hold.surface}, &status); err == nil && status.Controller == nil {
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("%sthe Assistant no longer holds %s.", where, name)}
	}
	who := "someone"
	if status.Controller != nil {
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
	return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("%s%s took over.", where, who)}
}
