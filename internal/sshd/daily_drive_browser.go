package sshd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/browser"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const browserLeaseLine = "Takes the browser only if nobody is driving it, for at most 2 minutes."

// A browser batch waits this long for a navigation or a wait step.
const (
	driveNavigateMS = 30000
	driveWaitMS     = 10000
)

// driveBrowserView is the session's browser as a card shows it: its
// incarnation, whether it runs, its selected page and that page's latest
// snapshot.
type driveBrowserView struct {
	session string
	running bool
	page    protocol.DevBrowserPage
	nodes   []protocol.DevBrowserNode
	// truncated marks a snapshot that stopped before the page's last
	// element.
	truncated bool
}

func browserDevSurface(session string) protocol.DevSurface {
	return protocol.DevSurface{Kind: string(control.SurfaceBrowser), ID: "browser", Incarnation: session}
}

// browserCard reads the session's browser, refuses one somebody is driving,
// and writes the card of an open, a batch of steps or a close.
func (s *Server) browserCard(ctx context.Context, member domain.MemberID, c *driveChange) *protocol.Error {
	p := c.p
	if p.Terminal != "" || p.Cols != 0 || p.Rows != 0 || len(p.Captures) > 0 || p.Notes != "" {
		return invalidParams(fmt.Sprintf("%s: %s names no terminal, size or captures", driveMethod, p.Action))
	}
	if p.Action != protocol.DailyDriveBrowserOpen && p.URL != "" {
		return invalidParams(fmt.Sprintf("%s: %s takes no url; a navigation is a step", driveMethod, p.Action))
	}
	if p.Action != protocol.DailyDriveBrowserSteps && len(p.Steps) > 0 {
		return invalidParams(fmt.Sprintf("%s: %s takes no steps", driveMethod, p.Action))
	}
	run := protocol.DevRunParams{RunID: string(c.run.ID)}
	var status protocol.DevBrowserStatusResult
	if err := s.devCallErr(ctx, member, c.run, protocol.MethodDevBrowserStatus, protocol.DevBrowserStatusParams{DevRunParams: run}, &status); err != nil {
		return browserRead(err)
	}
	if !status.Available {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: driveMethod + ": the browser is unavailable; the session's Browser tab says why"}
	}
	c.browser = driveBrowserView{session: status.SessionID, running: status.Running}
	if !status.Running {
		c.browser.session = ""
	}
	if c.browser.session != "" {
		var held protocol.DevControlStatusResult
		if err := s.devCallErr(ctx, member, c.run, protocol.MethodDevControlStatus, protocol.DevControlStatusParams{DevRunParams: run, Surface: browserDevSurface(c.browser.session)}, &held); err != nil {
			return browserRead(err)
		}
		if held.Controller != nil {
			return someoneDriving("the browser")
		}
	}
	if p.Action == protocol.DailyDriveBrowserOpen {
		return browserOpenCard(c)
	}
	if !status.Running || status.SelectedPageID == "" {
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("%s: the browser in session %s has no open page; open it first", driveMethod, c.run.ID)}
	}
	var pages protocol.DevBrowserPagesResult
	target := protocol.DevBrowserTarget{DevRunParams: run, SessionID: c.browser.session}
	if err := s.devCallErr(ctx, member, c.run, protocol.MethodDevBrowserPages, protocol.DevBrowserPagesParams{DevBrowserTarget: target}, &pages); err != nil {
		return browserRead(err)
	}
	at := slices.IndexFunc(pages.Pages, func(page protocol.DevBrowserPage) bool { return page.PageID == status.SelectedPageID })
	if at < 0 {
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("%s: the browser's selected page %s is gone", driveMethod, status.SelectedPageID)}
	}
	c.browser.page = pages.Pages[at]
	c.card.Lines = append(c.card.Lines,
		protocol.DailyLine{Label: "Page", Value: pageLine(c.browser.page.URL)},
		protocol.DailyLine{Label: "Title", Value: pageLine(cmpTitle(c.browser.page.Title))})
	c.card.Warning = browserLeaseLine
	c.card.Facts = []protocol.DailyFact{
		{Name: "incarnation", Label: "Browser incarnation", Value: cardDigest(c.browser.session)},
		{Name: "page_revision", Label: "Page revision", Value: strconv.FormatUint(c.browser.page.PageRevision, 10)},
	}
	if p.Action == protocol.DailyDriveBrowserClose {
		c.card.Title = "Close the browser"
		c.card.Confirm = "Close browser"
		c.card.Lost = "the page closes, with anything typed in it and not saved."
		return nil
	}
	// A snapshot gives every element a new id and ends the ids of the one
	// before, so only a card that names an element takes one, and only when
	// it is made; the approved step finds its element again.
	if !c.confirmed && slices.ContainsFunc(c.p.Steps, namesElement) {
		var snapshot protocol.DevBrowserSnapshotResult
		if err := s.devCallErr(ctx, member, c.run, protocol.MethodDevBrowserSnapshot, protocol.DevBrowserSnapshotParams{DevBrowserPageTarget: protocol.DevBrowserPageTarget{
			DevBrowserTarget: target, PageID: c.browser.page.PageID, PageRevision: c.browser.page.PageRevision}, MaxNodes: protocol.MaxDevSnapshotNodes}, &snapshot); err != nil {
			return browserRead(err)
		}
		c.browser.nodes, c.browser.truncated = snapshot.Nodes, snapshot.Truncated
	}
	rows, perr := browserStepRows(c)
	if perr != nil {
		return perr
	}
	var urls []string
	for _, step := range c.p.Steps {
		if step.Kind == protocol.DailyStepNavigate && step.URL != "" {
			urls = append(urls, step.URL)
		}
	}
	if perr = hostLines(c, urls...); perr != nil {
		return perr
	}
	c.card.Title = "Use the browser"
	c.card.Confirm = "Use the browser"
	c.card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyTable, Label: "Steps", Rows: rows}
	return nil
}

// pageLine is text as a card line shows it: whole, or cut before its first
// character a card cannot show or to fit the line, marked with how many
// characters it keeps. An address is not cut inside a percent escape.
func pageLine(text string) string {
	end := len(text)
	if at, bad := protocol.DailyUnshown(text); bad {
		end = at
	}
	kept := []rune(text[:end])
	if end == len(text) && len(kept) <= protocol.DailyLineMaxRunes {
		return text
	}
	mark := fmt.Sprintf("cut at %d characters: ", protocol.DailyLineMaxRunes)
	shown := string(kept[:min(len(kept), protocol.DailyLineMaxRunes-utf8.RuneCountInString(mark))])
	if at := strings.LastIndexByte(shown, '%'); strings.Contains(shown, "://") && at >= 0 && at >= len(shown)-2 {
		shown = shown[:at]
	}
	return fmt.Sprintf("cut at %d characters: %s", utf8.RuneCountInString(shown), shown)
}

func cmpTitle(title string) string {
	if title == "" {
		return "(none)"
	}
	return title
}

func browserOpenCard(c *driveChange) *protocol.Error {
	if perr := driveURL("browser_open opens", &c.p.URL); perr != nil {
		return perr
	}
	c.card.Title = "Open the browser"
	c.card.Confirm = "Open browser"
	c.card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "URL", Text: c.p.URL}
	browser, incarnation := "Not started; opening starts it", "none"
	if c.browser.session != "" {
		browser, incarnation = "Running; opens a new page", cardDigest(c.browser.session)
		c.card.Warning = browserLeaseLine
	}
	c.card.Lines = append(c.card.Lines, protocol.DailyLine{Label: "Browser", Value: browser})
	if perr := hostLines(c, c.p.URL); perr != nil {
		return perr
	}
	c.card.Facts = []protocol.DailyFact{{Name: "incarnation", Label: "Browser incarnation", Value: incarnation}}
	return nil
}

// driveURL sets *raw to the address as the browser serializes it, or
// refuses one that is not an http or https address or has sign-in details.
func driveURL(what string, raw *string) *protocol.Error {
	visited, err := browserURL(*raw)
	if errors.Is(err, errUserInfo) {
		return invalidParams(fmt.Sprintf("%s: %s an address with a user name or password in it; a card never sends sign-in details in a URL", driveMethod, what))
	}
	if err != nil {
		return invalidParams(fmt.Sprintf("%s: %s %q; a URL is an http or https address", driveMethod, what, *raw))
	}
	*raw = visited
	return nil
}

// hostOf is the host, with its port, of the address raw.
func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}

// hostLines adds one Host line for each host the card goes to, in order.
func hostLines(c *driveChange, urls ...string) *protocol.Error {
	var hosts []string
	for _, u := range urls {
		if h := hostOf(u); !slices.Contains(hosts, h) {
			hosts = append(hosts, h)
		}
	}
	if room := protocol.DailyMaxLines - len(c.card.Lines); len(hosts) > room {
		return invalidParams(fmt.Sprintf("%s: the steps go to %d hosts; this card shows at most %d", driveMethod, len(hosts), room))
	}
	for _, h := range hosts {
		c.card.Lines = append(c.card.Lines, protocol.DailyLine{Label: "Host", Value: h})
	}
	return nil
}

// browserStepRows checks c's steps and writes each as the card shows it,
// each named node by its role and name. When the approved call runs, a node
// no longer there, or no longer the same, refuses it.
func browserStepRows(c *driveChange) ([][]string, *protocol.Error) {
	steps := c.p.Steps
	if len(steps) == 0 || len(steps) > protocol.DailyDriveMaxSteps {
		return nil, invalidParams(fmt.Sprintf("%s: browser_steps takes 1 to %d steps.", driveMethod, protocol.DailyDriveMaxSteps))
	}
	rows := [][]string{{"Step", "Exactly what is sent"}}
	// left is the step that leaves the page the card shows, whose elements
	// are the only ones a card can name.
	left := 0
	for i := range steps {
		step := &steps[i]
		n := i + 1
		if step.Kind == protocol.DailyStepScroll && namesElement(*step) {
			return nil, invalidParams(fmt.Sprintf("%s: step %d scrolls inside an element; a scroll step turns the mouse wheel at the middle of the view", driveMethod, n))
		}
		if left > 0 && namesElement(*step) {
			return nil, invalidParams(fmt.Sprintf("%s: step %d names %s %s after step %d leaves the page the card shows; make another card on the page it reaches",
				driveMethod, n, step.Role, step.Name, left))
		}
		if perr := oneElement(c, step, n); perr != nil {
			return nil, perr
		}
		if left == 0 && (step.Kind == protocol.DailyStepNavigate || step.Kind == protocol.DailyStepReset) {
			left = n
		}
		node := step.Role + " " + step.Name
		var text string
		var perr *protocol.Error
		switch step.Kind {
		case protocol.DailyStepNavigate:
			switch {
			case step.URL != "" && step.Direction == "":
				perr = driveURL(fmt.Sprintf("step %d navigates to", n), &step.URL)
				text = "navigate: " + step.URL
			case step.URL == "" && step.Direction == "reload":
				text = "navigate: reload"
			case step.URL == "" && (step.Direction == "back" || step.Direction == "forward"):
				perr = invalidParams(fmt.Sprintf("%s: step %d goes %s, whose address the card cannot show; navigate to a URL instead", driveMethod, n, step.Direction))
			default:
				perr = invalidParams(fmt.Sprintf("%s: step %d navigates to a url, or back, forward or reload", driveMethod, n))
			}
		case protocol.DailyStepClick:
			perr, text = needsNode(step, n), "click: "+node
		case protocol.DailyStepSelect:
			quoted := make([]string, len(step.Values))
			for j, v := range step.Values {
				quoted[j] = strconv.Quote(v)
			}
			perr, text = needsNode(step, n), fmt.Sprintf("select_option: %s: %s", node, strings.Join(quoted, ", "))
			if perr == nil && len(step.Values) == 0 {
				perr = invalidParams(fmt.Sprintf("%s: step %d selects no values", driveMethod, n))
			}
		case protocol.DailyStepScroll:
			text = fmt.Sprintf("scroll by %g, %g at the middle of the view", step.DeltaX, step.DeltaY)
		case protocol.DailyStepViewport:
			text = fmt.Sprintf("viewport to %d × %d", step.Width, step.Height)
			if step.Width < 1 || step.Height < 1 {
				perr = invalidParams(fmt.Sprintf("%s: step %d sets the viewport to %d × %d", driveMethod, n, step.Width, step.Height))
			}
		case protocol.DailyStepWait:
			text, perr = waitRow(step, n)
		case protocol.DailyStepReset:
			text = "reset: a new browser; every page closes"
			if n != len(steps) {
				perr = invalidParams(fmt.Sprintf("%s: step %d resets the browser; a reset is the batch's last step", driveMethod, n))
			}
		}
		if perr != nil {
			return nil, perr
		}
		rows = append(rows, []string{strconv.Itoa(n), text})
	}
	return rows, nil
}

func namesElement(step protocol.DailyStep) bool {
	return step.Role != "" || step.Name != ""
}

// oneElement refuses a card whose step names an element the page it shows
// does not show exactly once. The approved step finds it again.
func oneElement(c *driveChange, step *protocol.DailyStep, n int) *protocol.Error {
	if !namesElement(*step) {
		return nil
	}
	if perr := needsNode(step, n); perr != nil || c.confirmed {
		return perr
	}
	switch found := len(matches(c.browser.nodes, step)); {
	case found > 1:
		return invalidParams(fmt.Sprintf("%s: step %d: the page shows %d %s %s; name one it shows once", driveMethod, n, found, step.Role, step.Name))
	case c.browser.truncated:
		return invalidParams(fmt.Sprintf("%s: step %d: the page is too large to tell whether it shows %s %s once", driveMethod, n, step.Role, step.Name))
	case found == 0:
		return invalidParams(fmt.Sprintf("%s: step %d: the page shows no %s %s", driveMethod, n, step.Role, step.Name))
	}
	return nil
}

// matches are the ids of the elements of nodes with step's role and name.
func matches(nodes []protocol.DevBrowserNode, step *protocol.DailyStep) []string {
	var found []string
	for _, node := range nodes {
		if node.NodeID != "" && node.Role == step.Role && node.Name == step.Name {
			found = append(found, node.NodeID)
		}
	}
	return found
}

func needsNode(step *protocol.DailyStep, n int) *protocol.Error {
	if step.Role == "" || step.Name == "" {
		return invalidParams(fmt.Sprintf("%s: step %d %s names an element by its role and name", driveMethod, n, step.Kind))
	}
	return nil
}

func waitRow(step *protocol.DailyStep, n int) (string, *protocol.Error) {
	switch step.Condition {
	case "text", "url":
		if step.Match == "" {
			return "", invalidParams(fmt.Sprintf("%s: step %d waits for %s and names it in match", driveMethod, n, step.Condition))
		}
		return fmt.Sprintf("wait for %s: %q", step.Condition, step.Match), nil
	case "visible", "hidden":
		if !namesElement(*step) {
			return "", needsNode(step, n)
		}
		return fmt.Sprintf("wait until %s %s is %s", step.Role, step.Name, step.Condition), nil
	case "load":
		return "wait for the page to load", nil
	}
	return "", invalidParams(fmt.Sprintf("%s: step %d waits for %q; a wait is for text, url, visible, hidden or load", driveMethod, n, step.Condition))
}

// browserBatch sends a card's open, steps or close to the browser, each
// step on the page as the step before left it.
func (s *Server) browserBatch(member domain.MemberID, c driveChange) driveSurface {
	run := protocol.DevRunParams{RunID: string(c.run.ID)}
	b := driveSurface{surface: browserDevSurface(c.browser.session), name: "the browser", steps: 1}
	page := c.browser.page
	target := func(hold *driveHold) protocol.DevBrowserPageTarget {
		return protocol.DevBrowserPageTarget{DevBrowserTarget: protocol.DevBrowserTarget{DevRunParams: run, SessionID: hold.surface.Incarnation}, PageID: page.PageID, PageRevision: page.PageRevision}
	}
	done := func(next protocol.DevBrowserPage) {
		if next.PageID != "" {
			page = next
		}
	}
	switch c.p.Action {
	case protocol.DailyDriveBrowserOpen:
		b.send = func(ctx context.Context, _ int, hold *driveHold, _ *protocol.DailyDriveResult) error {
			var opened protocol.DevBrowserOpenResult
			err := s.devCallErr(ctx, member, c.run, protocol.MethodDevBrowserOpen, protocol.DevBrowserOpenParams{DevRunParams: run, DevControlFence: hold.fence,
				SessionID: hold.surface.Incarnation, URL: c.p.URL}, &opened)
			if hold.surface.Incarnation == "" && opened.Control.ControlGeneration != 0 {
				hold.surface.Incarnation, hold.fence = opened.Page.SessionID, opened.Control
			}
			done(opened.Page)
			if err == nil {
				err = stayed(opened.Page, hostOf(c.p.URL))
			}
			return err
		}
	case protocol.DailyDriveBrowserClose:
		b.send = func(ctx context.Context, _ int, hold *driveHold, _ *protocol.DailyDriveResult) error {
			var closed protocol.DevBrowserCloseResult
			return s.devCallErr(ctx, member, c.run, protocol.MethodDevBrowserClose, protocol.DevBrowserCloseParams{DevBrowserPageTarget: target(hold), DevControlFence: hold.fence}, &closed)
		}
	default:
		b.steps = len(c.p.Steps)
		// approved is the host the card shows the page on, and after a
		// navigation to an address, that address's host; every step must
		// leave the page there.
		approved := hostOf(page.URL)
		b.send = func(ctx context.Context, i int, hold *driveHold, _ *protocol.DailyDriveResult) error {
			step := c.p.Steps[i]
			var next struct {
				Page protocol.DevBrowserPage `json:"page"`
			}
			var node string
			if namesElement(step) {
				var err error
				if node, err = s.findElement(ctx, member, c, target(hold), &step); err != nil || node == "" {
					return err
				}
			}
			var err error
			switch step.Kind {
			case protocol.DailyStepNavigate:
				if step.URL != "" {
					approved = hostOf(step.URL)
				}
				err = s.devCallErr(ctx, member, c.run, protocol.MethodDevBrowserNavigate, protocol.DevBrowserNavigateParams{DevBrowserPageTarget: target(hold), DevControlFence: hold.fence,
					URL: step.URL, Direction: step.Direction, TimeoutMS: driveNavigateMS}, &next)
			case protocol.DailyStepViewport:
				err = s.devCallErr(ctx, member, c.run, protocol.MethodDevBrowserViewport, protocol.DevBrowserViewportParams{DevBrowserPageTarget: target(hold), DevControlFence: hold.fence,
					Width: step.Width, Height: step.Height}, &next)
			case protocol.DailyStepWait:
				if lost := s.stillHolds(c, member, hold); lost != nil {
					return lost
				}
				var waited protocol.DevBrowserWaitResult
				err = s.devCallErr(ctx, member, c.run, protocol.MethodDevBrowserWait, protocol.DevBrowserWaitParams{DevBrowserPageTarget: target(hold), Condition: step.Condition,
					NodeID: node, Text: step.Match, TimeoutMS: driveWaitMS}, &waited)
				next.Page = waited.Page
				if err == nil {
					err = s.stillHolds(c, member, hold)
				}
				if err == nil && !waited.Matched {
					err = &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("the wait timed out after %d seconds.", driveWaitMS/1000)}
				}
			case protocol.DailyStepReset:
				if err = s.samePage(ctx, member, c, target(hold)); err != nil {
					return err
				}
				var reset protocol.DevBrowserResetResult
				err = s.devCallErr(ctx, member, c.run, protocol.MethodDevBrowserReset, protocol.DevBrowserResetParams{DevBrowserTarget: target(hold).DevBrowserTarget, DevControlFence: hold.fence,
					PageID: page.PageID, PageRevision: page.PageRevision, Host: approved}, &reset)
				if refused := (*browser.Error)(nil); errors.As(err, &refused) && refused.Code == "stale_target" {
					err = errNotReset
				}
			case protocol.DailyStepScroll:
				err = s.devCallErr(ctx, member, c.run, protocol.MethodDevBrowserAction, protocol.DevBrowserActionParams{DevBrowserPageTarget: target(hold), DevControlFence: hold.fence,
					Action: step.Kind, ViewportID: page.ViewportID, X: float64(page.Width / 2), Y: float64(page.Height / 2), DeltaX: step.DeltaX, DeltaY: step.DeltaY}, &next)
			default:
				err = s.devCallErr(ctx, member, c.run, protocol.MethodDevBrowserAction, protocol.DevBrowserActionParams{DevBrowserPageTarget: target(hold), DevControlFence: hold.fence,
					Action: step.Kind, NodeID: node, Values: step.Values}, &next)
			}
			if err == nil && next.Page.PageID != "" {
				err = stayed(next.Page, approved)
			}
			done(next.Page)
			return err
		}
	}
	send := b.send
	// A takeover can make the browser fail the step it cut short; the
	// person who took over is named, not the failure.
	b.send = func(ctx context.Context, i int, hold *driveHold, out *protocol.DailyDriveResult) error {
		err := send(ctx, i, hold, out)
		if err != nil && !assistantMayRead(err) {
			if lost := s.stillHolds(c, member, hold); lost != nil {
				return keepRan(err, lost)
			}
		}
		return keepRan(err, quiet(err))
	}
	return b
}

var errNotReset = &protocol.Error{Code: protocol.CodeConflict, Message: "the page changed; the browser was not reset."}

// samePage refuses a reset once the selected page is not the one, at the
// revision, the steps before it left: a reset closes every page.
func (s *Server) samePage(ctx context.Context, member domain.MemberID, c driveChange, page protocol.DevBrowserPageTarget) error {
	var pages protocol.DevBrowserPagesResult
	if err := s.devCallErr(ctx, member, c.run, protocol.MethodDevBrowserPages, protocol.DevBrowserPagesParams{DevBrowserTarget: page.DevBrowserTarget}, &pages); err != nil {
		return err
	}
	if pages.SelectedPageID != page.PageID || !slices.ContainsFunc(pages.Pages, func(p protocol.DevBrowserPage) bool {
		return p.PageID == page.PageID && p.PageRevision == page.PageRevision
	}) {
		return errNotReset
	}
	return nil
}

// stillHolds is control.ErrStale once the batch's lease is not exactly the
// one it took: a wait carries no fence, so a takeover meanwhile is seen
// only here.
func (s *Server) stillHolds(c driveChange, member domain.MemberID, hold *driveHold) error {
	held, ok := s.cfg.Control.SurfaceStatus(string(c.run.ID), control.Surface{Kind: control.SurfaceKind(hold.surface.Kind), ID: hold.surface.ID, Incarnation: hold.surface.Incarnation})
	if !ok || held.Principal != (control.Principal{Kind: control.PrincipalAssistant, MemberID: member}) ||
		held.SessionID != hold.fence.ControlSessionID || held.Generation != hold.fence.ControlGeneration {
		return control.ErrStale
	}
	return nil
}

// browserRead is the refusal of a card whose read of the browser failed:
// a failure the Assistant may read as it is, such as a refused
// authorization; any other, in the page's, the browser's or its
// connection's words, in fixed ones.
func browserRead(err error) *protocol.Error {
	if !assistantMayRead(err) {
		return &protocol.Error{Code: protocol.CodeConflict, Message: driveMethod + ": the browser could not read the page; ask again in a moment"}
	}
	return rpcError(err)
}

// quiet puts a failure the Assistant may not read in fixed words: nothing
// of a page, the browser or its connection reaches the Assistant.
func quiet(err error) error {
	if err != nil && !assistantMayRead(err) {
		return &protocol.Error{Code: protocol.CodeConflict, Message: "the browser did not complete the step."}
	}
	return err
}

// keepRan is next, marked as a failure after its step took effect when err
// was one.
func keepRan(err, next error) error {
	if ran := (*scheduler.CallRanError)(nil); errors.As(err, &ran) && !errors.As(next, &ran) {
		return &scheduler.CallRanError{Err: next}
	}
	return next
}

// assistantMayRead reports whether a failure of a browser card may reach the
// Assistant as it is: the server's own sentences, a lease lost or taken,
// and a refused authority or session, such as one asleep.
func assistantMayRead(err error) bool {
	var own *protocol.Error
	var left *pageLeft
	return errors.As(err, &own) || errors.As(err, &left) || errors.Is(err, control.ErrStale) || errors.Is(err, control.ErrOccupied) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, permissions.ErrDenied) || errors.Is(err, errWriteDenied) || errors.Is(err, errMemberRemoved) || errors.Is(err, errMemberPending) ||
		errors.Is(err, errNoSession) || errors.Is(err, errSessionEnded) || errors.Is(err, store.ErrNotFound) ||
		errors.Is(err, scheduler.ErrInvalidTransition)
}

// browserURLKept is how many characters of a page's address the browser
// companion keeps with a capture.
const browserURLKept = 2048

// capturesCard reads the session's captures, as member, and writes the
// card that keeps or deletes the ones p names, each with its time and kind.
func (s *Server) capturesCard(ctx context.Context, member domain.MemberID, c *driveChange) *protocol.Error {
	p := c.p
	if p.Terminal != "" || p.Cols != 0 || p.Rows != 0 || len(p.Steps) > 0 || p.URL != "" {
		return invalidParams(fmt.Sprintf("%s: %s takes capture_ids only", driveMethod, p.Action))
	}
	if p.Action == protocol.DailyDriveCapturesDrop && p.Notes != "" {
		return invalidParams(driveMethod + ": captures_delete takes no notes")
	}
	if len(p.Notes) > protocol.DailyNotesMaxBytes {
		return invalidParams(driveMethod + ": Notes on kept captures are at most 2 KiB.")
	}
	if len(p.Captures) == 0 || len(p.Captures) > protocol.DailyDriveMaxSteps {
		return invalidParams(fmt.Sprintf("%s: %s takes 1 to %d captures.", driveMethod, p.Action, protocol.DailyDriveMaxSteps))
	}
	var all []protocol.DevArtifact
	for after := ""; ; {
		var page protocol.DevArtifactListResult
		if perr := s.devCall(ctx, member, c.run, protocol.MethodDevArtifactList, protocol.DevArtifactListParams{DevRunParams: protocol.DevRunParams{RunID: string(c.run.ID)},
			After: after, Limit: protocol.MaxDevArtifactPage}, &page); perr != nil {
			return perr
		}
		all = append(all, page.Artifacts...)
		if page.Next == "" {
			break
		}
		after = page.Next
	}
	rows := [][]string{{"Capture", "Taken", "Kind"}}
	size := len("Capture") + len("Taken") + len("Kind")
	for _, id := range p.Captures {
		at := slices.IndexFunc(all, func(a protocol.DevArtifact) bool { return a.ID == id })
		if at < 0 || slices.ContainsFunc(c.captures, func(a protocol.DevArtifact) bool { return a.ID == id }) {
			return invalidParams(fmt.Sprintf("%s: session %s has no capture %s, or the card names it twice", driveMethod, c.run.ID, id))
		}
		capture := all[at]
		c.captures = append(c.captures, capture)
		taken := capture.CapturedAt
		if t, err := time.Parse(time.RFC3339Nano, taken); err == nil {
			taken = t.UTC().Format(time.RFC3339)
		}
		kind := capture.Source + ": " + capture.TerminalID
		switch {
		case len(capture.URL) >= browserURLKept:
			kind = fmt.Sprintf("%s, address cut at %d characters: %s", capture.Source, browserURLKept, capture.URL)
		case capture.URL != "":
			kind = capture.Source + ": " + capture.URL
		}
		rows = append(rows, []string{cardDigest(capture.ID), taken, kind})
		size += len(rows[len(rows)-1][0]) + len(taken) + len(kind)
	}
	if size > protocol.DailyBodyMaxBytes {
		return invalidParams(fmt.Sprintf("%s: these captures make a table of %d bytes; a card shows at most %d bytes. Name fewer captures.", driveMethod, size, protocol.DailyBodyMaxBytes))
	}
	n := len(c.captures)
	noun := "captures"
	if n == 1 {
		noun = "capture"
	}
	table := &protocol.DailyBody{Kind: protocol.DailyBodyTable, Label: "Captures", Rows: rows}
	c.card.Facts = []protocol.DailyFact{}
	if p.Action == protocol.DailyDriveCapturesDrop {
		c.card.Title, c.card.Confirm = fmt.Sprintf("Delete %d %s", n, noun), "Delete"
		c.card.Body = table
		c.card.Lost = "the captures are deleted and cannot be brought back. Copies already kept as the session's evidence stay."
		return nil
	}
	c.card.Title, c.card.Confirm = fmt.Sprintf("Keep %d %s", n, noun), "Keep"
	c.card.Body = table
	label := "Notes"
	for _, part := range noteLines(p.Notes) {
		c.card.Lines = append(c.card.Lines, protocol.DailyLine{Label: label, Value: part})
		label = "Notes, continued"
	}
	c.card.Lines = append(c.card.Lines, protocol.DailyLine{Label: "Kept for", Value: "Your team, as the session's evidence"},
		protocol.DailyLine{Label: "Kept with them", Value: "The session's checkout revision and its transcript"})
	return nil
}

// noteLines cuts notes into card lines, each as long as a line may be and
// ending after a space or line break where one falls in it; joined, they
// are the notes.
func noteLines(notes string) []string {
	var parts []string
	for rest := []rune(notes); len(rest) > 0; {
		n := min(len(rest), protocol.DailyLineMaxRunes)
		if n < len(rest) {
			if at := strings.LastIndexAny(string(rest[:n]), " \n"); at >= 0 {
				n = utf8.RuneCountInString(string(rest[:n])[:at]) + 1
			}
		}
		parts, rest = append(parts, string(rest[:n])), rest[n:]
	}
	return parts
}

// driveKeep keeps the card's captures once, under the card's id.
func (s *Server) driveKeep(ctx context.Context, member domain.MemberID, card string, c driveChange) (any, *protocol.Error) {
	var kept protocol.DevArtifactRetainResult
	if perr := s.devCall(ctx, member, c.run, protocol.MethodDevArtifactRetain, protocol.DevArtifactRetainParams{DevRunParams: protocol.DevRunParams{RunID: string(c.run.ID)},
		ArtifactIDs: c.p.Captures, VerificationNotes: c.p.Notes, IdempotencyKey: card}, &kept); perr != nil {
		return nil, perr
	}
	return protocol.DailyDriveResult{Done: len(c.p.Captures), Total: len(c.p.Captures), PacketID: kept.PacketID}, nil
}

// driveDelete deletes the card's captures in order.
func (s *Server) driveDelete(ctx context.Context, member domain.MemberID, c driveChange) (any, *protocol.Error) {
	result := protocol.DailyDriveResult{Total: len(c.p.Captures)}
	for i, id := range c.p.Captures {
		var deleted protocol.DevArtifactDeleteResult
		if perr := s.devCall(ctx, member, c.run, protocol.MethodDevArtifactDelete, protocol.DevArtifactDeleteParams{DevRunParams: protocol.DevRunParams{RunID: string(c.run.ID)}, ArtifactID: id}, &deleted); perr != nil {
			return nil, &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("Stopped at step %d: %s", i+1, perr.Message)}
		}
		result.Done++
	}
	return result, nil
}

// findElement finds the element step names on the page as it is now, and
// returns its id; none or several there stops the batch before the step.
// A wait until it is hidden, with none there, is met: no id and no error.
func (s *Server) findElement(ctx context.Context, member domain.MemberID, c driveChange, page protocol.DevBrowserPageTarget, step *protocol.DailyStep) (string, error) {
	var snapshot protocol.DevBrowserSnapshotResult
	if err := s.devCallErr(ctx, member, c.run, protocol.MethodDevBrowserSnapshot, protocol.DevBrowserSnapshotParams{DevBrowserPageTarget: page,
		MaxNodes: protocol.MaxDevSnapshotNodes}, &snapshot); err != nil {
		return "", err
	}
	found := matches(snapshot.Nodes, step)
	switch {
	case len(found) == 1 && !snapshot.Truncated:
		return found[0], nil
	case len(found) <= 1 && snapshot.Truncated:
		return "", &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("the page is too large to tell whether it shows %s %s once.", step.Role, step.Name)}
	case len(found) == 0 && step.Kind == protocol.DailyStepWait && step.Condition == "hidden":
		return "", nil
	case len(found) == 0:
		return "", &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("the page changed; %s %s is no longer there.", step.Role, step.Name)}
	}
	return "", &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("the page changed; it shows %d %s %s.", len(found), step.Role, step.Name)}
}

// pageLeft is a navigation that landed on another host than the approved
// one: the step ran, and the batch stops before its next step.
type pageLeft struct{ landed, approved string }

func (p *pageLeft) Error() string {
	return fmt.Sprintf("the page went to %s, not %s.", cmp.Or(p.landed, "an address with no host"), p.approved)
}

// stayed is a pageLeft when page is on another host than approved.
func stayed(page protocol.DevBrowserPage, approved string) error {
	if landed := hostOf(page.URL); landed != approved {
		return &pageLeft{landed: landed, approved: approved}
	}
	return nil
}
