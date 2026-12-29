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
	"unicode/utf16"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/browser"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const browserLeaseLine = "Takes the browser only if nobody is driving it, for at most 2 minutes."

// A browser batch waits this long for a navigation or a wait step.
const (
	driveNavigateMS = 30000
	driveWaitMS     = 10000
	// driveLoadWait is how long a card waits for its page to load and have
	// its title before it is refused.
	driveLoadWait = 5 * time.Second
)

// driveBrowserView is the session's browser as a card shows it: its
// incarnation, whether it runs and its selected page.
type driveBrowserView struct {
	session string
	running bool
	page    protocol.DevBrowserPage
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
	var rows [][]string
	switch p.Action {
	case protocol.DailyDriveBrowserOpen:
		if perr := driveURL("browser_open opens", &c.p.URL); perr != nil {
			return perr
		}
	case protocol.DailyDriveBrowserSteps:
		var perr *protocol.Error
		if rows, perr = browserStepRows(c); perr != nil {
			return perr
		}
	}
	run := protocol.DevRunParams{RunID: string(c.run.ID)}
	var status protocol.DevBrowserStatusResult
	if err := s.devCallErr(ctx, member, c.run, protocol.MethodDevBrowserStatus, protocol.DevBrowserStatusParams{DevRunParams: run}, &status); err != nil {
		return browserRead(err)
	}
	if !status.Available {
		return &protocol.Error{Code: protocol.CodeUnavailable, Data: dailyRefusal, Message: driveMethod + ": the browser is unavailable; the session's Browser tab says why"}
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
		return &protocol.Error{Code: protocol.CodeConflict, Message: driveMethod + ": the session's browser has no open page; open it first"}
	}
	target := protocol.DevBrowserTarget{DevRunParams: run, SessionID: c.browser.session}
	for settled := time.Now().Add(driveLoadWait); ; {
		var pages protocol.DevBrowserPagesResult
		if err := s.devCallErr(ctx, member, c.run, protocol.MethodDevBrowserPages, protocol.DevBrowserPagesParams{DevBrowserTarget: target}, &pages); err != nil {
			return browserRead(err)
		}
		at := slices.IndexFunc(pages.Pages, func(page protocol.DevBrowserPage) bool { return page.PageID == status.SelectedPageID })
		if at < 0 {
			return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("%s: the browser's selected page %s is gone", driveMethod, status.SelectedPageID)}
		}
		c.browser.page = pages.Pages[at]
		if !c.browser.page.Loading {
			break
		}
		if time.Now().After(settled) {
			return &protocol.Error{Code: protocol.CodeConflict, Message: driveMethod + ": the page is still loading; ask again when it stops"}
		}
		select {
		case <-ctx.Done():
			return rpcError(context.Cause(ctx))
		case <-time.After(250 * time.Millisecond):
		}
	}
	c.card.Lines = append(c.card.Lines,
		protocol.DailyLine{Label: "Page", Value: pageLine(c.browser.page.URL)},
		protocol.DailyLine{Label: "Title", Value: pageLine(cmpTitle(c.browser.page.Title)), Unpinned: true})
	c.card.Warning = browserLeaseLine
	c.card.Facts = []protocol.DailyFact{
		{Name: "incarnation", Label: "Browser incarnation", Value: browserIncarnation(c.browser.session)},
		{Name: "page_revision", Label: "Page revision", Value: strconv.FormatUint(c.browser.page.PageRevision, 10)},
	}
	if p.Action == protocol.DailyDriveBrowserClose {
		c.card.Title = "Close the browser"
		c.card.Confirm = "Close browser"
		c.card.Lost = "the page closes, with anything typed in it and not saved."
		return nil
	}
	var urls []string
	for _, step := range c.p.Steps {
		if step.Kind == protocol.DailyStepNavigate && step.URL != "" {
			urls = append(urls, step.URL)
		}
	}
	if perr := hostLines(c, urls...); perr != nil {
		return perr
	}
	c.card.Title, c.card.Confirm = "Use the browser", "Use the browser"
	if c.p.Steps[len(c.p.Steps)-1].Kind == protocol.DailyStepReset {
		c.card.Title, c.card.Confirm = "Use and reset the browser", "Reset browser"
		if len(c.p.Steps) == 1 {
			c.card.Title = "Reset the browser"
		}
		c.card.Lost = "every page in the session's browser closes, with anything typed in it and not saved."
	}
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
	c.card.Title = "Open the browser"
	c.card.Confirm = "Open browser"
	c.card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "URL", Text: c.p.URL}
	browser, incarnation := "Not started; opening starts it", "none"
	if c.browser.session != "" {
		browser, incarnation = "Running; opens a new page", browserIncarnation(c.browser.session)
		c.card.Warning = browserLeaseLine
	}
	c.card.Lines = append(c.card.Lines, protocol.DailyLine{Label: "Browser", Value: browser})
	if perr := hostLines(c, c.p.URL); perr != nil {
		return perr
	}
	c.card.Facts = []protocol.DailyFact{{Name: "incarnation", Label: "Browser incarnation", Value: incarnation}}
	return nil
}

// browserIncarnation is a browser's incarnation as a card shows it: its
// first 32 hex digits, the hyphens of a UUID left out.
func browserIncarnation(session string) string {
	return cardDigest(strings.ReplaceAll(session, "-", ""))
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

// hostOf is the host, with its port, of the address raw, read from its
// authority alone: the browser cuts a long address, maybe inside an escape
// of its path. An address at the browser's full cut length whose
// authority runs to its end may have been cut inside it, so it names no
// host.
func hostOf(raw string) string {
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return ""
	}
	end := strings.IndexAny(rest, "/?#")
	if end < 0 && len(utf16.Encode([]rune(raw))) >= browserURLKept {
		return ""
	}
	if end < 0 {
		end = len(rest)
	}
	u, err := url.Parse(scheme + "://" + rest[:end])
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

// browserStepRows checks c's steps and writes each as the card shows it.
func browserStepRows(c *driveChange) ([][]string, *protocol.Error) {
	steps := c.p.Steps
	if len(steps) == 0 || len(steps) > protocol.DailyDriveMaxSteps {
		return nil, invalidParams(fmt.Sprintf("%s: browser_steps takes 1 to %d steps.", driveMethod, protocol.DailyDriveMaxSteps))
	}
	rows := [][]string{{"Step", "Exactly what is sent"}}
	for i := range steps {
		step := &steps[i]
		n := i + 1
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
			text = "reset: every page in the session's browser closes, and a new browser starts"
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

func waitRow(step *protocol.DailyStep, n int) (string, *protocol.Error) {
	switch step.Condition {
	case "text", "url":
		if step.Match == "" {
			return "", invalidParams(fmt.Sprintf("%s: step %d waits for %s and names it in match", driveMethod, n, step.Condition))
		}
		return fmt.Sprintf("wait for %s: %q", step.Condition, step.Match), nil
	case "load":
		return "wait for the page to load", nil
	}
	return "", invalidParams(fmt.Sprintf("%s: step %d waits for %q; a wait is for text, url or load", driveMethod, n, step.Condition))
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
					Text: step.Match, TimeoutMS: driveWaitMS}, &waited)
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
				if refused := (*browser.Error)(nil); errors.As(err, &refused) {
					switch {
					case refused.Code == "stale_target":
						err = errNotReset
					case refused.Message == "Unknown browser operation":
						err = errResetUnchecked
					}
				}
			case protocol.DailyStepScroll:
				err = s.devCallErr(ctx, member, c.run, protocol.MethodDevBrowserAction, protocol.DevBrowserActionParams{DevBrowserPageTarget: target(hold), DevControlFence: hold.fence,
					Action: step.Kind, ViewportID: page.ViewportID, X: float64(page.Width / 2), Y: float64(page.Height / 2), DeltaX: step.DeltaX, DeltaY: step.DeltaY}, &next)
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
		if err == nil {
			return nil
		}
		words := browserWords(err)
		if hold.fence.ControlGeneration == 0 && (words == nil || errors.Is(err, control.ErrStale)) {
			// A first open that failed handed off no lease, so nobody took
			// it over, even when the lease it took was lost first.
			return keepRan(err, errBrowserUnavailable)
		}
		if words != nil {
			return keepRan(err, quiet(err))
		}
		if lost := s.stillHolds(c, member, hold); lost != nil {
			return keepRan(err, lost)
		}
		return keepRan(err, quiet(err))
	}
	return b
}

var errBrowserUnavailable = &protocol.Error{Code: protocol.CodeUnavailable, Message: "the browser is unavailable; the session's Browser tab says why."}

// errResetUnchecked is a browser that does not know the reset bound to its
// page, which it refuses before it closes anything.
var errResetUnchecked = &protocol.Error{Code: protocol.CodeConflict, Message: "the session's browser is older than this server and cannot check a reset. " +
	"Restart the session's browser, or reset it yourself in the Browser tab."}

var errNotReset = &protocol.Error{Code: protocol.CodeConflict, Message: "the page changed; the browser was not reset."}

// samePage refuses a reset once the selected page is not the one, at the
// revision, the steps before it left: a reset closes every page.
func (s *Server) samePage(ctx context.Context, member domain.MemberID, c driveChange, page protocol.DevBrowserPageTarget) error {
	var pages protocol.DevBrowserPagesResult
	if err := s.devCallErr(ctx, member, c.run, protocol.MethodDevBrowserPages, protocol.DevBrowserPagesParams{DevBrowserTarget: page.DevBrowserTarget}, &pages); err != nil {
		// A read the call made took no effect; the reset did not run.
		if ran := (*scheduler.CallRanError)(nil); errors.As(err, &ran) {
			return ran.Err
		}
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

// browserRead is the refusal of a card whose read of the browser failed,
// in the words browserWords gives it, or fixed ones.
func browserRead(err error) *protocol.Error {
	switch words := browserWords(err); words {
	case nil:
		return &protocol.Error{Code: protocol.CodeConflict, Message: driveMethod + ": the browser could not read the page; ask again in a moment"}
	case errNotAwake:
		return &protocol.Error{Code: protocol.CodeConflict, Data: dailyRefusal, Message: driveMethod + ": " + errNotAwake.Message}
	case errDesktopPreview:
		return &protocol.Error{Code: protocol.CodeConflict, Data: dailyRefusal, Message: driveMethod + ": " + errDesktopPreview.Message}
	default:
		return rpcError(words)
	}
}

// quiet is a failure of a step in the words browserWords gives it, or
// fixed ones: nothing of a page, the browser or its connection reaches
// the Assistant.
func quiet(err error) error {
	if err == nil {
		return nil
	}
	if words := browserWords(err); words != nil {
		return words
	}
	return &protocol.Error{Code: protocol.CodeConflict, Message: "the browser did not complete the step."}
}

// keepRan is next, marked as a failure after its step took effect when err
// was one.
func keepRan(err, next error) error {
	if ran := (*scheduler.CallRanError)(nil); errors.As(err, &ran) && !errors.As(next, &ran) {
		return &scheduler.CallRanError{Err: next}
	}
	return next
}

// dailyRefusal is the Data of a card's refusal in fixed words for the
// session as it is, which its approval shows as it is.
var dailyRefusal = protocol.ReasonData(protocol.ErrorReasonDailyRefusal)

var errNotAwake = &protocol.Error{Code: protocol.CodeConflict, Data: dailyRefusal, Message: "the session is not awake; wake or resume it, then ask again"}

// errDesktopPreview is every browser read and step of a card while the
// member shares a desktop preview of the session: the Assistant drives
// only the server browser.
var errDesktopPreview = &protocol.Error{Code: protocol.CodeConflict, Data: dailyRefusal, Message: "this session is showing a desktop preview; the Assistant uses only the server browser. Switch the Browser tab to Server browser, then ask again"}

// browserWords is a failure of a browser card's call as the Assistant may
// read it, whose text is fixed whatever wrapped it: the server's own
// sentence or a page that left its host, as the call returned it; a lease
// lost or taken, or a refused authority or session, as its sentinel; a
// session not awake in one sentence. Any other failure, a deadline
// included, is nil.
func browserWords(err error) error {
	top := err
	if ran := (*scheduler.CallRanError)(nil); errors.As(err, &ran) {
		top = ran.Err
	}
	switch top := top.(type) {
	case *protocol.Error:
		return top
	case *pageLeft:
		return top
	}
	for _, known := range []error{control.ErrStale, control.ErrOccupied, permissions.ErrDenied, errWriteDenied, errMemberRemoved, errMemberPending,
		errNoSession, errSessionEnded, store.ErrNotFound} {
		if errors.Is(err, known) {
			return known
		}
	}
	if errors.Is(err, scheduler.ErrInvalidTransition) || errors.Is(err, scheduler.ErrNoLiveEnvironment) {
		return errNotAwake
	}
	if errors.Is(err, scheduler.ErrDesktopPreview) {
		return errDesktopPreview
	}
	return nil
}

// browserURLKept is how many characters of a page's address the browser
// companion keeps with a capture.
const browserURLKept = 2048

// capturesCard reads the session's captures, as member, and writes the
// card that keeps or deletes the ones p names, each with its time and kind.
func (s *Server) capturesCard(ctx context.Context, member domain.MemberID, c *driveChange) *protocol.Error {
	p := c.p
	if p.Terminal != "" || p.Cols != 0 || p.Rows != 0 || p.URL != "" {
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
	rows := [][]string{{"Capture", "Taken", "Id"}}
	size := len("Capture") + len("Taken") + len("Id")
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
		what := "Terminal " + protocol.DevTerminal{TerminalID: capture.TerminalID, Name: capture.TerminalID}.ShellName()
		switch {
		case len(capture.URL) >= browserURLKept:
			what = fmt.Sprintf("Browser, address cut at %d characters: %s", browserURLKept, capture.URL)
		case capture.URL != "":
			what = "Browser: " + capture.URL
		case capture.Source != "terminal":
			what = "Browser"
		}
		rows = append(rows, []string{what, taken, cardDigest(capture.ID)})
		size += len(what) + len(taken) + len(rows[len(rows)-1][2])
	}
	if size > protocol.DailyBodyMaxBytes {
		return invalidParams(fmt.Sprintf("%s: these captures make a table of %d bytes; a card shows at most %d bytes. Name fewer captures.", driveMethod, size, protocol.DailyBodyMaxBytes))
	}
	n := len(c.captures)
	noun := "captures"
	if n == 1 {
		noun = "capture"
	}
	table := &protocol.DailyBody{Kind: protocol.DailyBodyTable, Label: "Captures", Rows: rows, Times: []int{1}}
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
	if err := s.devCallErr(ctx, member, c.run, protocol.MethodDevArtifactRetain, protocol.DevArtifactRetainParams{DevRunParams: protocol.DevRunParams{RunID: string(c.run.ID)},
		ArtifactIDs: c.p.Captures, VerificationNotes: c.p.Notes, IdempotencyKey: card}, &kept); err != nil {
		if ran := (*scheduler.CallRanError)(nil); errors.As(err, &ran) {
			return nil, &protocol.Error{Code: protocol.CodeConflict, Message: stoppedAt(err, len(c.p.Captures)-1, len(c.p.Captures)) + rpcError(err).Message}
		}
		return nil, rpcError(err)
	}
	return protocol.DailyDriveResult{Done: len(c.p.Captures), Total: len(c.p.Captures), PacketID: kept.PacketID}, nil
}

// driveDelete deletes the card's captures in order. A delete that took
// effect before its call failed counts as run.
func (s *Server) driveDelete(ctx context.Context, member domain.MemberID, c driveChange) (any, *protocol.Error) {
	result := protocol.DailyDriveResult{Total: len(c.p.Captures)}
	for i, id := range c.p.Captures {
		var deleted protocol.DevArtifactDeleteResult
		err := s.devCallErr(ctx, member, c.run, protocol.MethodDevArtifactDelete, protocol.DevArtifactDeleteParams{DevRunParams: protocol.DevRunParams{RunID: string(c.run.ID)}, ArtifactID: id}, &deleted)
		if err != nil {
			return nil, &protocol.Error{Code: protocol.CodeConflict, Message: stoppedAt(err, i, len(c.p.Captures)) + rpcError(err).Message}
		}
		result.Done++
	}
	return result, nil
}

// stoppedAt is how a batch of n steps that failed at step i, from 0, says
// where it stopped: after that step when its call took effect.
func stoppedAt(err error, i, n int) string {
	if ran := (*scheduler.CallRanError)(nil); !errors.As(err, &ran) {
		return fmt.Sprintf("Stopped at step %d: ", i+1)
	}
	if i+1 == n {
		return fmt.Sprintf("Stopped after step %d: ", n)
	}
	return fmt.Sprintf("Stopped at step %d: ", i+2)
}

// pageLeft is a navigation that landed on another host than the approved
// one: the step ran, and the batch stops before its next step.
type pageLeft struct{ landed, approved string }

func (p *pageLeft) Error() string {
	return fmt.Sprintf("the page went to %s, not %s.", cmp.Or(p.landed, "an address with no host"), p.approved)
}

// stayed is a pageLeft when page is on another host than approved, or on
// an address whose host cannot be told.
func stayed(page protocol.DevBrowserPage, approved string) error {
	if landed := hostOf(page.URL); landed != approved || (landed == "" && strings.Contains(page.URL, "://")) {
		return &pageLeft{landed: landed, approved: approved}
	}
	return nil
}
