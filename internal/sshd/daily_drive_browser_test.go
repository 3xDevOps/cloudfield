package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/browser"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/push"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Browser incarnations as the companion writes them.
const (
	browserOne = "5e1f0a9b8c7d6e5f4a3b2c1d0e9f8a7b6c5d4e3f2a1b0c9d"
	browserTwo = "a0b1c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2f3"
)

// driveBrowser is the session's browser: its incarnation and its one page.
type driveBrowser struct {
	session string
	page    protocol.DevBrowserPage
	// waitTimesOut makes every wait end unmatched at its timeout.
	waitTimesOut bool
	// lands, when set, is where the next navigation, reload, open or
	// action ends up, as after a redirect or a link.
	lands string
	// fails, when set, is the companion's failure of every action, wait,
	// page list and browser acquire, in the page's own words or its
	// transport's.
	fails error
	// unavailable, when set, is why the browser is unavailable, in the
	// companion's words.
	unavailable string
	// older answers a reset bound to its page as a companion that knows
	// only the plain reset does.
	older bool
	// loadingReads is how many page lists still find the page loading,
	// with no title yet.
	loadingReads int
	// preview is a member sharing a desktop preview: every browser call of
	// the Assistant fails as the scheduler fails it.
	preview bool
}

func newDriveBrowser() driveBrowser {
	return driveBrowser{
		session: browserOne,
		page: protocol.DevBrowserPage{SessionID: browserOne, PageID: "page-1", PageRevision: 3, ViewportID: "vp-1",
			URL: "http://localhost:3000/login", Title: "Sign in", Width: 1280, Height: 800},
	}
}

func driveCaptures() []protocol.DevArtifact {
	return []protocol.DevArtifact{
		{ID: "0f1e2d3c4b5a69788796a5b4c3d2e1f0", Source: "browser", URL: "http://localhost:3000/login", CapturedAt: "2026-12-15T10:00:00.000000000Z", ContentType: "image/png", Width: 1280, Height: 800},
		{ID: "9a8b7c6d5e4f30211203f4e5d6c7b8a9", Source: "terminal", TerminalID: "shell", CapturedAt: "2026-12-15T10:05:00.000000000Z", ContentType: "image/png", Width: 640, Height: 384},
	}
}

func browserSurfaceOf(session string) control.Surface {
	return control.Surface{Kind: control.SurfaceBrowser, ID: "browser", Incarnation: session}
}

// browserCall answers the browser and capture methods; ok is false for
// any other method.
func (d *driveDev) browserCall(run domain.Run, p control.Principal, method string, raw json.RawMessage, admit func() error) (any, error, bool) {
	d.mu.Lock()
	preview := d.browser.preview
	d.mu.Unlock()
	if preview && p.Kind == control.PrincipalAssistant && (strings.HasPrefix(method, "dev.browser.") || strings.Contains(string(raw), `"kind":"browser"`)) {
		return nil, scheduler.ErrDesktopPreview, true
	}
	fenced := func(session string, fence protocol.DevControlFence, call string, do func()) error {
		err := d.ctl.AdmitSurface(string(run.ID), browserSurfaceOf(session), p, fence.ControlSessionID, fence.ControlGeneration, func() error {
			if err := admit(); err != nil {
				return err
			}
			d.record(p, call)
			d.mu.Lock()
			defer d.mu.Unlock()
			if do != nil {
				do()
			}
			return nil
		})
		if err == nil {
			d.stepped()
		}
		return err
	}
	page := func() protocol.DevBrowserPage {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.browser.page
	}
	switch method {
	case protocol.MethodDevBrowserStatus:
		d.mu.Lock()
		defer d.mu.Unlock()
		b := d.browser
		if b.unavailable != "" {
			return protocol.DevBrowserStatusResult{DevCapability: protocol.DevCapability{Available: false, Reason: b.unavailable}}, nil, true
		}
		return protocol.DevBrowserStatusResult{DevCapability: protocol.DevCapability{Available: true}, Running: b.session != "", State: "running",
			SessionID: b.session, SelectedPageID: b.page.PageID}, nil, true
	case protocol.MethodDevBrowserPages:
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.browser.fails != nil {
			return nil, fmt.Errorf("browser pages: %w", d.browser.fails), true
		}
		out := protocol.DevBrowserPagesResult{Pages: []protocol.DevBrowserPage{}, SelectedPageID: d.browser.page.PageID}
		if d.browser.page.PageID != "" {
			page := d.browser.page
			if d.browser.loadingReads > 0 {
				d.browser.loadingReads--
				page.Loading, page.Title = true, ""
			}
			out.Pages = append(out.Pages, page)
		}
		return out, nil, true
	case protocol.MethodDevBrowserOpen:
		var req protocol.DevBrowserOpenParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err, true
		}
		fence := req.DevControlFence
		if req.SessionID == "" {
			snap, _, err := d.ctl.AcquireSurface(string(run.ID), browserSurfaceOf(browserOne), p, req.ControlSessionID, false, 0, admit)
			if err != nil {
				return nil, err, true
			}
			fence = protocol.DevControlFence{ControlSessionID: snap.SessionID, ControlGeneration: snap.Generation}
			d.mu.Lock()
			fails := d.browser.fails
			d.mu.Unlock()
			if fails != nil {
				// A first open that fails gives back the lease it took, as
				// the scheduler does, and hands none off.
				_ = d.ctl.ReleaseSurface(string(run.ID), browserSurfaceOf(browserOne), p, snap.SessionID, snap.Generation, func() error { return nil })
				return nil, fmt.Errorf("browser open: %w", fails), true
			}
		}
		err := fenced(browserOne, fence, "open:"+req.URL, func() {
			d.browser.session = browserOne
			d.browser.page = protocol.DevBrowserPage{SessionID: browserOne, PageID: "page-1", PageRevision: 1, ViewportID: "vp-1", URL: cmp.Or(d.browser.lands, req.URL), Title: "Shop", Width: 1280, Height: 800}
			d.browser.lands = ""
		})
		if err != nil {
			return nil, err, true
		}
		return protocol.DevBrowserOpenResult{Page: page(), Control: fence}, nil, true
	case protocol.MethodDevBrowserNavigate:
		var req protocol.DevBrowserNavigateParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err, true
		}
		err := fenced(req.SessionID, req.DevControlFence, "navigate:"+req.Direction+req.URL, func() {
			d.browser.page.PageRevision++
			if req.URL != "" {
				d.browser.page.URL = req.URL
			}
			if d.browser.lands != "" {
				d.browser.page.URL, d.browser.lands = d.browser.lands, ""
			}
		})
		return protocol.DevBrowserNavigateResult{Page: page()}, err, true
	case protocol.MethodDevBrowserAction:
		var req protocol.DevBrowserActionParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err, true
		}
		if err := (browser.Request{Operation: req.Action, SessionID: req.SessionID, PageID: req.PageID, PageRevision: req.PageRevision, NodeID: req.NodeID,
			ViewportID: req.ViewportID, Values: req.Values, X: req.X, Y: req.Y, DeltaX: req.DeltaX, DeltaY: req.DeltaY}).Validate(); err != nil {
			return nil, err, true
		}
		d.mu.Lock()
		fails := d.browser.fails
		d.mu.Unlock()
		if fails != nil {
			return nil, fmt.Errorf("browser action: %w", fails), true
		}
		call := fmt.Sprintf("%s:%g,%g", req.Action, req.DeltaX, req.DeltaY)
		err := fenced(req.SessionID, req.DevControlFence, call, func() {
			if d.browser.lands != "" {
				d.browser.page.PageRevision++
				d.browser.page.URL, d.browser.lands = d.browser.lands, ""
			}
		})
		return protocol.DevBrowserActionResult{Page: page()}, err, true
	case protocol.MethodDevBrowserViewport:
		var req protocol.DevBrowserViewportParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err, true
		}
		err := fenced(req.SessionID, req.DevControlFence, fmt.Sprintf("viewport:%dx%d", req.Width, req.Height), func() {
			d.browser.page.Width, d.browser.page.Height = req.Width, req.Height
		})
		return protocol.DevBrowserViewportResult{Page: page()}, err, true
	case protocol.MethodDevBrowserWait:
		var req protocol.DevBrowserWaitParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err, true
		}
		d.record(p, fmt.Sprintf("wait:%s:%s", req.Condition, req.Text))
		d.stepped()
		d.mu.Lock()
		timedOut, fails := d.browser.waitTimesOut, d.browser.fails
		d.mu.Unlock()
		if fails != nil {
			return nil, fmt.Errorf("browser wait: %w", fails), true
		}
		return protocol.DevBrowserWaitResult{Page: page(), Matched: !timedOut, TimedOut: timedOut}, nil, true
	case protocol.MethodDevBrowserReset:
		var req protocol.DevBrowserResetParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err, true
		}
		d.mu.Lock()
		older := d.browser.older
		d.mu.Unlock()
		if older {
			return nil, fmt.Errorf("browser reset: %w", &browser.Error{Code: "invalid_request", Message: "Unknown browser operation"}), true
		}
		d.mu.Lock()
		moved := req.PageID != d.browser.page.PageID || req.PageRevision != d.browser.page.PageRevision || req.Host != hostOf(d.browser.page.URL)
		d.mu.Unlock()
		if moved {
			return nil, fmt.Errorf("browser reset: %w", &browser.Error{Code: "stale_target", Message: "Page changed before reset"}), true
		}
		err := fenced(req.SessionID, req.DevControlFence, fmt.Sprintf("reset:%s:%d:%s", req.PageID, req.PageRevision, req.Host), func() {
			d.browser.session, d.browser.page = browserTwo, protocol.DevBrowserPage{}
		})
		return protocol.DevBrowserResetResult{SessionID: browserTwo}, err, true
	case protocol.MethodDevBrowserClose:
		var req protocol.DevBrowserCloseParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err, true
		}
		err := fenced(req.SessionID, req.DevControlFence, "close:"+req.PageID, func() { d.browser.page = protocol.DevBrowserPage{} })
		return protocol.DevBrowserCloseResult{Closed: err == nil}, err, true
	case protocol.MethodDevArtifactList:
		d.mu.Lock()
		defer d.mu.Unlock()
		return protocol.DevArtifactListResult{Artifacts: slices.Clone(d.captures)}, nil, true
	case protocol.MethodDevArtifactDelete:
		var req protocol.DevArtifactDeleteParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err, true
		}
		d.record(p, "delete:"+req.ArtifactID)
		d.mu.Lock()
		d.captures = slices.DeleteFunc(d.captures, func(a protocol.DevArtifact) bool { return a.ID == req.ArtifactID })
		d.mu.Unlock()
		d.stepped()
		d.mu.Lock()
		ran := d.ranThen
		d.mu.Unlock()
		if ran != nil {
			return nil, &scheduler.CallRanError{Err: ran}, true
		}
		return protocol.DevArtifactDeleteResult{Deleted: true}, nil, true
	case protocol.MethodDevArtifactRetain:
		var req protocol.DevArtifactRetainParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err, true
		}
		d.record(p, fmt.Sprintf("retain:%v:%s:%s", req.ArtifactIDs, req.IdempotencyKey, req.VerificationNotes))
		d.mu.Lock()
		ran := d.ranThen
		d.mu.Unlock()
		if ran != nil {
			return nil, &scheduler.CallRanError{Err: ran}, true
		}
		return protocol.DevArtifactRetainResult{PacketID: "pkt-1"}, nil, true
	}
	return nil, nil, false
}

func (e *testEnv) browserSteps(steps ...protocol.DailyStep) protocol.DailyDriveParams {
	return protocol.DailyDriveParams{Action: protocol.DailyDriveBrowserSteps, RunID: string(e.run.ID), Steps: steps}
}

func browserFree(t *testing.T, e *testEnv) {
	t.Helper()
	if snap, held := e.srv.cfg.Control.SurfaceStatus(string(e.run.ID), browserSurfaceOf(browserOne)); held {
		t.Fatalf("the batch left the browser held: %+v", snap)
	}
}

// TestDailyBrowserStepsNameNoElement: a step that names an element by
// role, name or values is refused, in the by-hand sentence, before
// anything is sent.
func TestDailyBrowserStepsNameNoElement(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	for _, field := range []string{`"role":"list"`, `"name":"Orders"`, `"values":["Platform"]`} {
		raw := json.RawMessage(`{"action":"browser_steps","run_id":"` + string(e.run.ID) + `","steps":[{"kind":"scroll","delta_y":10,` + field + `}]}`)
		if _, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodDailyDriveCard, raw); perr == nil || perr.Message != protocol.DailyBrowserByHandRefusal {
			t.Errorf("scroll naming %s = %+v, want %q", field, perr, protocol.DailyBrowserByHandRefusal)
		}
	}
	if got := dev.sent(""); len(got) != 0 {
		t.Fatalf("refused steps sent %v", got)
	}
}

// TestDailyBrowserWaitTimeoutStopsTheBatch: a wait that times out stops
// the batch at that step, which is not done, and sends no later step.
func TestDailyBrowserWaitTimeoutStopsTheBatch(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	card := mustDriveCard(t, e, e.browserSteps(
		protocol.DailyStep{Kind: protocol.DailyStepWait, Condition: "text", Match: "Saved"},
		protocol.DailyStep{Kind: protocol.DailyStepReset},
	))
	dev.mu.Lock()
	dev.browser.waitTimesOut = true
	dev.mu.Unlock()
	_, perr := runDrive(t, e, e.member.ID, "card-wait", card, card.Params)
	if want := "Stopped at step 1: the wait timed out after 10 seconds."; perr == nil || perr.Message != want {
		t.Fatalf("batch whose wait timed out = %+v, want %q", perr, want)
	}
	if got := dev.sent("reset"); len(got) != 0 {
		t.Fatalf("sent %v after the wait timed out", got)
	}
}

// TestDailyBrowserOrdinaryURLsShowWhole: an ordinary address, with a
// number in its path or a query, shows whole on the card; an address shaped
// like a secret refuses the card whole, never shown blanked.
func TestDailyBrowserOrdinaryURLsShowWhole(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	dev.mu.Lock()
	dev.browser.page.URL = "http://localhost:3000/orders/42?tab=items"
	dev.mu.Unlock()
	card := mustDriveCard(t, e, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepNavigate, URL: "http://localhost:3000/orders/43?tab=items&page=2"}))
	if got := card.Card.Body.Rows[1][1]; got != "navigate: http://localhost:3000/orders/43?tab=items&page=2" {
		t.Fatalf("step row = %q", got)
	}
	if !slices.Contains(card.Card.Lines, protocol.DailyLine{Label: "Page", Value: "http://localhost:3000/orders/42?tab=items"}) {
		t.Fatalf("lines = %+v", card.Card.Lines)
	}
	open := mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveBrowserOpen, RunID: string(e.run.ID), URL: "http://localhost:3000/orders/7"})
	if open.Card.Body.Text != "http://localhost:3000/orders/7" {
		t.Fatalf("open URL = %q", open.Card.Body.Text)
	}
	for _, ordinary := range []string{"http://auth.localhost:3000/cb?code=1", "http://token.example.test/", "http://localhost:3000/settings#password"} {
		card := mustDriveCard(t, e, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepNavigate, URL: ordinary}))
		if got := card.Card.Body.Rows[1][1]; got != "navigate: "+ordinary {
			t.Errorf("step row = %q, want %s whole", got, ordinary)
		}
	}
	for _, secret := range []string{
		"http://localhost:3000/reset/Zx9Qw8Er7Ty6Ui5Op4As3Df2Gh1Jk0L",
		"http://auth.localhost:3000/cb?token=Zx9Qw8Er7Ty6Ui5Op4As3Df2Gh1Jk0L",
		"http://auth.localhost:3000/cb?password=hunter2",
	} {
		if _, perr := driveCard(t, e, e.member.ID, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepNavigate, URL: secret})); perr == nil || perr.Code != protocol.CodeDenied {
			t.Errorf("navigate to %s = %+v, want refused", secret, perr)
		}
	}
}

// TestDailyBrowserNavigateStaysOnItsHost: a card shows each host its
// steps go to on a line of its own; an address with sign-in details and a
// step back or forward are refused; a page that lands on another host than
// the one approved stops the batch before the next step.
func TestDailyBrowserNavigateStaysOnItsHost(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	card := mustDriveCard(t, e, e.browserSteps(
		protocol.DailyStep{Kind: protocol.DailyStepNavigate, URL: "http://shop.example.test/orders/42?tab=items"},
		protocol.DailyStep{Kind: protocol.DailyStepNavigate, URL: "http://localhost:3000/a"},
		protocol.DailyStep{Kind: protocol.DailyStepNavigate, URL: "http://shop.example.test/cart"},
	))
	var hosts []string
	for _, l := range card.Card.Lines {
		if l.Label == "Host" {
			hosts = append(hosts, l.Value)
		}
	}
	if !slices.Equal(hosts, []string{"shop.example.test", "localhost:3000"}) {
		t.Fatalf("Host lines = %q", hosts)
	}
	open := mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveBrowserOpen, RunID: string(e.run.ID), URL: "http://localhost:3000/"})
	if !slices.Contains(open.Card.Lines, protocol.DailyLine{Label: "Host", Value: "localhost:3000"}) {
		t.Fatalf("open card lines = %+v", open.Card.Lines)
	}
	for _, p := range []protocol.DailyDriveParams{
		e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepNavigate, URL: "http://pat:hunter2@localhost:3000/"}),
		{Action: protocol.DailyDriveBrowserOpen, RunID: string(e.run.ID), URL: "http://pat@localhost:3000/"},
	} {
		if _, perr := driveCard(t, e, e.member.ID, p); perr == nil || !strings.HasSuffix(perr.Message, "an address with a user name or password in it; a card never sends sign-in details in a URL") {
			t.Errorf("%+v = %+v, want refused", p, perr)
		}
	}
	for _, way := range []string{"back", "forward"} {
		_, perr := driveCard(t, e, e.member.ID, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepNavigate, Direction: way}))
		if want := "daily.drive: step 1 goes " + way + ", whose address the card cannot show; navigate to a URL instead"; perr == nil || perr.Message != want {
			t.Errorf("navigate %s = %+v, want %q", way, perr, want)
		}
	}
	away := mustDriveCard(t, e, e.browserSteps(
		protocol.DailyStep{Kind: protocol.DailyStepNavigate, URL: "http://localhost:3000/settings"},
		protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 10},
	))
	dev.mu.Lock()
	dev.browser.lands = "http://sso.example.test/login?next=%2Fsettings"
	dev.mu.Unlock()
	out, perr := runDrive(t, e, e.member.ID, "card-away", away, away.Params)
	if perr == nil || perr.Message != "Stopped at step 2: the page left the host the card showed." ||
		protocol.DailyCardMessage(perr) != "Stopped at step 2: the page went to sso.example.test, not localhost:3000." {
		t.Fatalf("batch that left its host = %+v, %+v", out, perr)
	}
	if got := dev.sent("scroll"); len(got) != 0 {
		t.Fatalf("sent %v after the page left its host", got)
	}
	dev.mu.Lock()
	dev.browser.page.URL = "http://localhost:3000/settings"
	dev.mu.Unlock()
	last := mustDriveCard(t, e, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepNavigate, URL: "http://localhost:3000/a"}))
	dev.mu.Lock()
	dev.browser.lands = "http://sso.example.test/"
	dev.mu.Unlock()
	if _, perr := runDrive(t, e, e.member.ID, "card-last", last, last.Params); perr == nil || perr.Message != "Stopped after step 1: the page left the host the card showed." ||
		protocol.DailyCardMessage(perr) != "Stopped after step 1: the page went to sso.example.test, not localhost:3000." {
		t.Fatalf("last step that left its host = %+v", perr)
	}
	same := mustDriveCard(t, e, e.browserSteps(
		protocol.DailyStep{Kind: protocol.DailyStepNavigate, URL: "http://localhost:3000/a"},
		protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 10},
	))
	dev.mu.Lock()
	dev.browser.lands = "http://localhost:3000/b"
	dev.mu.Unlock()
	if out, perr := runDrive(t, e, e.member.ID, "card-same", same, same.Params); perr != nil || out.Done != 2 {
		t.Fatalf("redirect on the same host = %+v, %+v, want both steps done", out, perr)
	}
}

// TestDailyBrowserEveryStepStaysOnItsHost: a scroll or any other step that
// lands on another host than the one approved stops the batch, the last
// step's too; a reset runs only on the page the steps left it at.
func TestDailyBrowserEveryStepStaysOnItsHost(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	cont := protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 10}
	away := mustDriveCard(t, e, e.browserSteps(cont, protocol.DailyStep{Kind: protocol.DailyStepViewport, Width: 390, Height: 844}))
	dev.mu.Lock()
	dev.browser.lands = "http://sso.example.test/login"
	dev.mu.Unlock()
	if _, perr := runDrive(t, e, e.member.ID, "card-scroll-away", away, away.Params); perr == nil || perr.Message != "Stopped at step 2: the page left the host the card showed." {
		t.Fatalf("scroll that left its host = %+v", perr)
	}
	if got := dev.sent("viewport"); len(got) != 0 {
		t.Fatalf("sent %v after the scroll left its host", got)
	}
	dev.mu.Lock()
	dev.browser.page.URL = "http://localhost:3000/login"
	dev.mu.Unlock()
	last := mustDriveCard(t, e, e.browserSteps(cont))
	dev.mu.Lock()
	dev.browser.lands = "http://sso.example.test/login"
	dev.mu.Unlock()
	if _, perr := runDrive(t, e, e.member.ID, "card-scroll-last", last, last.Params); perr == nil || !strings.HasPrefix(perr.Message, "Stopped after step 1: ") {
		t.Fatalf("last scroll that left its host = %+v", perr)
	}
	dev.mu.Lock()
	dev.browser.page.URL = "http://localhost:3000/login"
	dev.mu.Unlock()
	reset := mustDriveCard(t, e, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 10}, protocol.DailyStep{Kind: protocol.DailyStepReset}))
	// The run reads the pages once to check the card, then again before
	// the reset.
	reads := 0
	dev.mu.Lock()
	dev.before = func(method string) {
		if method == protocol.MethodDevBrowserPages {
			if reads++; reads < 2 {
				return
			}
			dev.mu.Lock()
			dev.browser.page.PageRevision++
			dev.mu.Unlock()
		}
	}
	dev.mu.Unlock()
	if _, perr := runDrive(t, e, e.member.ID, "card-reset-moved", reset, reset.Params); perr == nil || perr.Message != "Stopped at step 2: the page changed; the browser was not reset." {
		t.Fatalf("reset after the page changed = %+v", perr)
	}
	if got := dev.sent("reset"); len(got) != 0 {
		t.Fatalf("sent %v after the page changed", got)
	}
	dev.mu.Lock()
	dev.before, dev.browser.lands = nil, ""
	dev.mu.Unlock()
	reset = mustDriveCard(t, e, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 10}, protocol.DailyStep{Kind: protocol.DailyStepReset}))
	dev.mu.Lock()
	dev.before = func(method string) {
		if method == protocol.MethodDevBrowserReset {
			dev.mu.Lock()
			dev.browser.page.PageRevision++
			dev.mu.Unlock()
		}
	}
	dev.mu.Unlock()
	if _, perr := runDrive(t, e, e.member.ID, "card-reset-raced", reset, reset.Params); perr == nil || perr.Message != "Stopped at step 2: the page changed; the browser was not reset." {
		t.Fatalf("reset the browser refused for a changed page = %+v", perr)
	}
	if got := dev.sent("reset"); len(got) != 0 {
		t.Fatalf("sent %v after the page changed", got)
	}
	dev.mu.Lock()
	dev.before = nil
	dev.mu.Unlock()
	reset = mustDriveCard(t, e, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 10}, protocol.DailyStep{Kind: protocol.DailyStepReset}))
	dev.mu.Lock()
	page := dev.browser.page
	dev.mu.Unlock()
	if out, perr := runDrive(t, e, e.member.ID, "card-reset", reset, reset.Params); perr != nil || out.Done != 2 {
		t.Fatalf("approved reset = %+v, %+v", out, perr)
	}
	if got, want := dev.sent("reset"), fmt.Sprintf("reset:%s:%d:localhost:3000", page.PageID, page.PageRevision); !slices.Equal(got, []string{want}) {
		t.Fatalf("sent %v, want the reset bound to its page: %s", got, want)
	}
}

// TestDailyBrowserCardShowsTheAddressVisited: a card shows, pins and runs
// an address as the browser serializes it, so the page the browser reports
// is on the host the card shows.
func TestDailyBrowserCardShowsTheAddressVisited(t *testing.T) {
	t.Parallel()
	for raw, visited := range map[string]string{
		"http://LOCALHOST:80/":            "http://localhost/",
		"http://bücher.example/a":         "http://xn--bcher-kva.example/a",
		"http://127.1:3000/":              "http://127.0.0.1:3000/",
		"http://[0:0:0:0:0:0:0:1]:3000/x": "http://[::1]:3000/x",
	} {
		t.Run(raw, func(t *testing.T) {
			t.Parallel()
			e, dev := newDriveEnv(t)
			card := mustDriveCard(t, e, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepNavigate, URL: raw}))
			if rows := card.Card.Body.Rows; rows[1][1] != "navigate: "+visited || !slices.Contains(card.Card.Lines, protocol.DailyLine{Label: "Host", Value: hostOf(visited)}) {
				t.Fatalf("card = %+v, want it to show %s", card.Card, visited)
			}
			dev.mu.Lock()
			dev.browser.lands = visited
			dev.mu.Unlock()
			if out, perr := runDrive(t, e, e.member.ID, "card-visit", card, card.Params); perr != nil || out.Done != 1 {
				t.Fatalf("approved navigation = %+v, %+v", out, perr)
			}
			if got := dev.sent("navigate"); !slices.Equal(got, []string{"navigate:" + visited}) {
				t.Fatalf("sent %v, want %s", got, visited)
			}
		})
	}
}

// TestDailyBrowserPageTellsTheAssistantNothing: a drive's result carries no
// page address or title, and a failure the page causes reaches the
// Assistant in fixed words, never the page's own.
func TestDailyBrowserPageTellsTheAssistantNothing(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	card := mustDriveCard(t, e, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepNavigate, URL: "http://localhost:3000/settings"}))
	runningDriveCard(t, e, e.member.ID, "card-quiet", card, card.Params)
	raw, perr := e.srv.AssistantLocal(e.member.ID).Call(grants.WithVoucher(t.Context(), grants.Voucher{Card: "card-quiet"}), protocol.MethodDailyDrive, card.Params)
	if perr != nil {
		t.Fatal(perr)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if _, ok := out["url"]; ok {
		t.Errorf("result = %s, want no page address", raw)
	}
	if _, ok := out["title"]; ok {
		t.Errorf("result = %s, want no page title", raw)
	}
	scroll := mustDriveCard(t, e, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 10}))
	pageWords := &browser.Error{Code: "timeout", Message: "Locator.click: <div>Order 42 for Pat</div> intercepts pointer events"}
	dev.mu.Lock()
	dev.before = func(method string) {
		if method == protocol.MethodDevBrowserAction {
			dev.mu.Lock()
			dev.browser.fails = pageWords
			dev.mu.Unlock()
		}
	}
	dev.mu.Unlock()
	if _, perr := runDrive(t, e, e.member.ID, "card-fails", scroll, scroll.Params); perr == nil || perr.Message != "Stopped at step 1: the browser did not complete the step." {
		t.Errorf("page-side failure = %+v, want the fixed words", perr)
	}
}

// TestDailyBrowserWaitEndsAtATakeover: a wait holds no fence of its own,
// so a person who takes the browser before a wait or during one ends the
// batch at that wait, and is named even when the page changed under the
// wait too.
func TestDailyBrowserWaitEndsAtATakeover(t *testing.T) {
	t.Parallel()
	wait := protocol.DailyStep{Kind: protocol.DailyStepWait, Condition: "text", Match: "Order placed"}
	for name, c := range map[string]struct {
		steps   []protocol.DailyStep
		at      int
		want    string
		waits   int
		changed bool
	}{
		"during":               {[]protocol.DailyStep{wait}, 1, "Stopped at step 1: Pat took over.", 1, false},
		"before":               {[]protocol.DailyStep{{Kind: protocol.DailyStepScroll, DeltaY: 10}, wait}, 1, "Stopped at step 2: Pat took over.", 0, false},
		"during, page changed": {[]protocol.DailyStep{wait}, 1, "Stopped at step 1: Pat took over.", 1, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, dev := newDriveEnv(t)
			_, pat := addMember(t, e, "Pat", domain.RoleCollaborator, false)
			card := mustDriveCard(t, e, e.browserSteps(c.steps...))
			dev.afterStep = func(step int) {
				if step == c.at {
					if _, _, err := e.srv.cfg.Control.AcquireSurface(string(e.run.ID), browserSurfaceOf(browserOne), control.Principal{Kind: control.PrincipalMember, MemberID: pat.ID},
						"tab", true, 0, func() error { return nil }); err != nil {
						t.Error(err)
					}
					if c.changed {
						dev.mu.Lock()
						dev.browser.fails = &browser.Error{Code: "stale_target", Message: "Page navigated during wait"}
						dev.mu.Unlock()
					}
				}
			}
			if _, perr := runDrive(t, e, e.member.ID, "card-"+strings.ReplaceAll(name, " ", ""), card, card.Params); perr == nil || perr.Message != c.want {
				t.Fatalf("batch = %+v, want %q", perr, c.want)
			}
			if got := dev.sent("wait"); len(got) != c.waits {
				t.Errorf("sent waits %v, want %d", got, c.waits)
			}
		})
	}
}

// TestDailyBrowserCardRefusesAHeldBrowser: a browser someone drives gets
// no card, in the fixed words an approval shows as they are.
func TestDailyBrowserCardRefusesAHeldBrowser(t *testing.T) {
	t.Parallel()
	e, _ := newDriveEnv(t)
	_, pat := addMember(t, e, "Pat", domain.RoleCollaborator, false)
	if _, _, err := e.srv.cfg.Control.AcquireSurface(string(e.run.ID), browserSurfaceOf(browserOne), control.Principal{Kind: control.PrincipalMember, MemberID: pat.ID},
		"tab", false, 0, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	const want = "Someone is driving the browser. The Assistant waits until it is free."
	if _, perr := driveCard(t, e, e.member.ID, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 100})); perr == nil || perr.Message != want || perr.Reason() != protocol.ErrorReasonDailyRefusal {
		t.Fatalf("card on a held browser = %+v, want %q", perr, want)
	}
}

// TestDailyBrowserCardLeavesItsOwnersHold: a browser the card's own member
// drives gets no card, and a card made before they took it runs nothing,
// leaving their lease as it was.
func TestDailyBrowserCardLeavesItsOwnersHold(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	steps := e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 100})
	card := mustDriveCard(t, e, steps)
	owner := control.Principal{Kind: control.PrincipalMember, MemberID: e.member.ID}
	held, _, err := e.srv.cfg.Control.AcquireSurface(string(e.run.ID), browserSurfaceOf(browserOne), owner, "tab", false, 0, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	const want = "Someone is driving the browser. The Assistant waits until it is free."
	if _, perr := driveCard(t, e, e.member.ID, steps); perr == nil || perr.Message != want {
		t.Errorf("card on a browser its own member drives = %+v, want %q", perr, want)
	}
	if _, perr := runDrive(t, e, e.member.ID, "card-owner-holds", card, card.Params); perr == nil || perr.Message != want {
		t.Errorf("card approved while its own member drives = %+v, want %q", perr, want)
	}
	now, ok := e.srv.cfg.Control.SurfaceStatus(string(e.run.ID), browserSurfaceOf(browserOne))
	if !ok || now.Principal != owner || now.SessionID != "tab" || now.Generation != held.Generation {
		t.Fatalf("the member's lease is %+v (held %v), want theirs at generation %d", now, ok, held.Generation)
	}
	if got := dev.sent(""); len(got) != 0 {
		t.Fatalf("sent %v while the member drives", got)
	}
}

// TestDailyBrowserStopWhileTheBatchTakesTheBrowser: a Stop pressed while
// the batch is still taking the browser reads as the member's.
func TestDailyBrowserStopWhileTheBatchTakesTheBrowser(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	card := mustDriveCard(t, e, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 10}))
	dev.mu.Lock()
	dev.before = func(method string) {
		if method != protocol.MethodDevControlAcquire {
			return
		}
		if _, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodDailyDriveStop, repoParams(t, protocol.DailyDriveStopParams{CardID: "card-stop-acquire"})); perr != nil {
			t.Error(perr)
		}
		dev.mu.Lock()
		dev.browser.fails = context.Canceled
		dev.mu.Unlock()
	}
	dev.mu.Unlock()
	if _, perr := runDrive(t, e, e.member.ID, "card-stop-acquire", card, card.Params); perr == nil || perr.Message != "Stopped: you pressed Stop steps." {
		t.Fatalf("batch stopped while it took the browser = %+v", perr)
	}
}

// TestDailyBrowserFailuresInFixedWords: why the browser is unavailable,
// and a failure the companion reports while a card reads the browser or a
// batch takes it, reach the Assistant in fixed words.
func TestDailyBrowserFailuresInFixedWords(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	click := e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 10})
	card := mustDriveCard(t, e, click)
	pageWords := &browser.Error{Code: "resource_limit", Message: "Companion operation queue is full at <div>Order 42 for Pat</div>"}
	dev.mu.Lock()
	dev.browser.fails = pageWords
	dev.mu.Unlock()
	if _, perr := driveCard(t, e, e.member.ID, click); perr == nil || perr.Message != "daily.drive: the browser could not read the page; ask again in a moment" {
		t.Errorf("card read that failed = %+v", perr)
	}
	dev.mu.Lock()
	dev.browser.fails = nil
	dev.before = func(method string) {
		if method == protocol.MethodDevControlAcquire {
			dev.mu.Lock()
			dev.browser.fails = pageWords
			dev.mu.Unlock()
		}
	}
	dev.mu.Unlock()
	if _, perr := runDrive(t, e, e.member.ID, "card-acquire-fails", card, card.Params); perr == nil || perr.Message != "Stopped: the browser did not complete the step." {
		t.Errorf("batch whose acquire failed = %+v, want fixed words", perr)
	}
	dev.mu.Lock()
	dev.before, dev.browser.fails = nil, fmt.Errorf("%w: the session is asleep; wake it first", scheduler.ErrInvalidTransition)
	dev.mu.Unlock()
	if _, perr := driveCard(t, e, e.member.ID, click); perr == nil || perr.Message != "daily.drive: the session is not awake; wake or resume it, then ask again" || perr.Reason() != protocol.ErrorReasonDailyRefusal {
		t.Errorf("card read of a sleeping session = %+v, want fixed words", perr)
	}
	transport := fmt.Errorf("browser companion: %w", errors.New("read tcp 10.0.0.2:51234: connection reset after <title>Order 42 for Pat</title>"))
	dev.mu.Lock()
	dev.before, dev.browser.fails = nil, transport
	dev.mu.Unlock()
	if _, perr := driveCard(t, e, e.member.ID, click); perr == nil || perr.Message != "daily.drive: the browser could not read the page; ask again in a moment" {
		t.Errorf("card read that lost the companion = %+v", perr)
	}
	dev.mu.Lock()
	dev.browser.fails = nil
	dev.before = func(method string) {
		if method == protocol.MethodDevControlAcquire {
			dev.mu.Lock()
			dev.browser.fails = transport
			dev.mu.Unlock()
		}
	}
	dev.mu.Unlock()
	if _, perr := runDrive(t, e, e.member.ID, "card-acquire-breaks", card, card.Params); perr == nil || perr.Message != "Stopped: the browser did not complete the step." {
		t.Errorf("batch whose acquire lost the companion = %+v, want fixed words", perr)
	}
	dev.mu.Lock()
	dev.browser.fails = nil
	dev.before = func(method string) {
		if method == protocol.MethodDevBrowserAction {
			dev.mu.Lock()
			dev.browser.fails = transport
			dev.mu.Unlock()
		}
	}
	dev.mu.Unlock()
	if _, perr := runDrive(t, e, e.member.ID, "card-step-breaks", card, card.Params); perr == nil || perr.Message != "Stopped at step 1: the browser did not complete the step." {
		t.Errorf("step that lost the companion = %+v, want fixed words", perr)
	}
	dev.mu.Lock()
	dev.browser.fails = nil
	dev.before = func(method string) {
		if method == protocol.MethodDevBrowserAction {
			dev.mu.Lock()
			dev.browser.fails = &scheduler.CallRanError{Err: pageWords}
			dev.mu.Unlock()
		}
	}
	dev.mu.Unlock()
	if _, perr := runDrive(t, e, e.member.ID, "card-step-ran", card, card.Params); perr == nil || perr.Message != "Stopped after step 1: the browser did not complete the step." {
		t.Errorf("step that failed after it took effect = %+v, want it counted, in fixed words", perr)
	}
	deadline := fmt.Errorf("browser companion did not become ready: %w: %v", context.DeadlineExceeded,
		errors.New("dial unix /var/lib/cloudfield/browser/run-1/control/browser.sock: connect: no such file or directory"))
	dev.mu.Lock()
	dev.before, dev.browser.fails = nil, deadline
	dev.mu.Unlock()
	if _, perr := driveCard(t, e, e.member.ID, click); perr == nil || perr.Message != "daily.drive: the browser could not read the page; ask again in a moment" {
		t.Errorf("card read that timed out = %+v, want fixed words", perr)
	}
	dev.mu.Lock()
	dev.browser.fails = nil
	dev.before = func(method string) {
		if method == protocol.MethodDevBrowserAction {
			dev.mu.Lock()
			dev.browser.fails = deadline
			dev.mu.Unlock()
		}
	}
	dev.mu.Unlock()
	if _, perr := runDrive(t, e, e.member.ID, "card-step-times-out", card, card.Params); perr == nil || perr.Message != "Stopped at step 1: the browser did not complete the step." {
		t.Errorf("step that timed out = %+v, want fixed words", perr)
	}
	dev.mu.Lock()
	dev.before = nil
	dev.browser.fails, dev.browser.unavailable = nil, "chromium exited: <title>Order 42 for Pat</title>"
	dev.mu.Unlock()
	if _, perr := driveCard(t, e, e.member.ID, click); perr == nil || perr.Message != "daily.drive: the browser is unavailable; the session's Browser tab says why" || perr.Reason() != protocol.ErrorReasonDailyRefusal {
		t.Errorf("unavailable browser = %+v, want the fixed words as a daily refusal", perr)
	}
}

// TestDailyBrowserCutAddressKeepsItsHost: an address the browser cut
// inside an escape still has the host its start names, for a reset and for
// a step that lands on another host.
func TestDailyBrowserCutAddressKeepsItsHost(t *testing.T) {
	t.Parallel()
	cut := func(host string) string {
		return ("https://" + host + "/" + strings.Repeat("a/", 1016) + "%20more")[:2048]
	}
	e, dev := newDriveEnv(t)
	dev.mu.Lock()
	dev.browser.page.URL = cut("a.test")
	dev.mu.Unlock()
	reset := mustDriveCard(t, e, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 10}, protocol.DailyStep{Kind: protocol.DailyStepReset}))
	if _, perr := runDrive(t, e, e.member.ID, "card-cut-reset", reset, reset.Params); perr != nil {
		t.Fatalf("reset on a cut address = %+v", perr)
	}
	if got := dev.sent("reset"); !slices.Equal(got, []string{"reset:page-1:3:a.test"}) {
		t.Fatalf("sent %v, want the reset bound to host a.test", got)
	}
	e, dev = newDriveEnv(t)
	dev.mu.Lock()
	dev.browser.page.URL = cut("a.test")
	dev.mu.Unlock()
	away := mustDriveCard(t, e, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 10}, protocol.DailyStep{Kind: protocol.DailyStepViewport, Width: 390, Height: 844}))
	dev.mu.Lock()
	dev.browser.lands = cut("b.test")
	dev.mu.Unlock()
	if _, perr := runDrive(t, e, e.member.ID, "card-cut-away", away, away.Params); perr == nil || perr.Message != "Stopped at step 2: the page left the host the card showed." {
		t.Fatalf("step that left a cut address's host = %+v", perr)
	}
	dev.mu.Lock()
	dev.browser.page.URL, dev.browser.lands = cut("a.test"), "https://[bad/"
	dev.mu.Unlock()
	away = mustDriveCard(t, e, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 10}, protocol.DailyStep{Kind: protocol.DailyStepViewport, Width: 390, Height: 844}))
	if _, perr := runDrive(t, e, e.member.ID, "card-no-host", away, away.Params); perr == nil || perr.Message != "Stopped at step 2: the page left the host the card showed." {
		t.Fatalf("step that landed where no host can be told = %+v", perr)
	}
}

// TestDailyBrowserAddressCutInItsAuthorityHasNoHost: an address the browser
// cut at its full length before its authority ended names no host the card
// can trust, so a step that lands there stops the card.
func TestDailyBrowserAddressCutInItsAuthorityHasNoHost(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	dev.mu.Lock()
	dev.browser.page.URL = "https://a.test/"
	dev.mu.Unlock()
	card := mustDriveCard(t, e, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 10}, protocol.DailyStep{Kind: protocol.DailyStepViewport, Width: 390, Height: 844}))
	dev.mu.Lock()
	dev.browser.lands = ("https://" + strings.Repeat("u", 2033) + "@a.test.other.test/")[:2048]
	dev.mu.Unlock()
	if _, perr := runDrive(t, e, e.member.ID, "card-cut-authority", card, card.Params); perr == nil || perr.Message != "Stopped at step 2: the page left the host the card showed." {
		t.Fatalf("step that landed on an address cut inside its authority = %+v", perr)
	}
}

// TestDailyBrowserStepsCheckedBeforeTheBrowser: a card's steps and address
// are checked before the session's browser is read, and a browser with no
// open page is said without the session's id.
func TestDailyBrowserStepsCheckedBeforeTheBrowser(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	dev.mu.Lock()
	dev.browser.session, dev.browser.page = "", protocol.DevBrowserPage{}
	dev.mu.Unlock()
	for params, want := range map[string]protocol.DailyDriveParams{
		"daily.drive: step 1 goes back, whose address the card cannot show; navigate to a URL instead":                                e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepNavigate, Direction: "back"}),
		"daily.drive: step 1 navigates to an address with a user name or password in it; a card never sends sign-in details in a URL": e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepNavigate, URL: "http://pat:secret@localhost:3000/"}),
		"daily.drive: browser_open opens an address with a user name or password in it; a card never sends sign-in details in a URL":  {Action: protocol.DailyDriveBrowserOpen, RunID: string(e.run.ID), URL: "http://pat:secret@localhost:3000/"},
	} {
		if _, perr := driveCard(t, e, e.member.ID, want); perr == nil || perr.Message != params {
			t.Errorf("card of %+v = %+v, want %q", want, perr, params)
		}
	}
	dev.mu.Lock()
	reads := slices.Clone(dev.forCard)
	dev.mu.Unlock()
	if len(reads) != 0 {
		t.Errorf("refused steps read %v", reads)
	}
	closing := protocol.DailyDriveParams{Action: protocol.DailyDriveBrowserClose, RunID: string(e.run.ID)}
	if _, perr := driveCard(t, e, e.member.ID, closing); perr == nil || perr.Message != "daily.drive: the session's browser has no open page; open it first" {
		t.Errorf("close of a browser with no page = %+v", perr)
	}
}

// TestDailyBrowserIncarnationIsHexDigits: a browser whose incarnation is a
// UUID is shown as its first 32 hex digits, without hyphens.
func TestDailyBrowserIncarnationIsHexDigits(t *testing.T) {
	t.Parallel()
	const uuid = "d059f243-0d9a-4d49-b79c-fd51f029aa11"
	e, dev := newDriveEnv(t)
	dev.mu.Lock()
	dev.browser.session, dev.browser.page.SessionID = uuid, uuid
	dev.mu.Unlock()
	for _, p := range []protocol.DailyDriveParams{
		e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 10}),
		{Action: protocol.DailyDriveBrowserOpen, RunID: string(e.run.ID), URL: "http://localhost:3000/"},
	} {
		card := mustDriveCard(t, e, p)
		if i := slices.IndexFunc(card.Card.Facts, func(f protocol.DailyFact) bool { return f.Name == "incarnation" }); i < 0 || card.Card.Facts[i].Value != "d059f2430d9a4d49b79cfd51f029aa11" {
			t.Errorf("%s facts = %+v, want the incarnation as 32 hex digits", p.Action, card.Card.Facts)
		}
	}
}

// TestDailyStepRanOnlyByItsOwnCall: a step counts as run when its own call
// took effect: a reset whose page check is ended after it read the pages
// is not sent and not counted, and a capture delete that took effect
// before Off ended its call is.
func TestDailyStepRanOnlyByItsOwnCall(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	card := mustDriveCard(t, e, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 10}, protocol.DailyStep{Kind: protocol.DailyStepReset}))
	reads := 0
	dev.mu.Lock()
	dev.before = func(method string) {
		if method != protocol.MethodDevBrowserPages {
			return
		}
		if reads++; reads == 2 {
			if _, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodDelegatePause, json.RawMessage(`{}`)); perr != nil {
				t.Error(perr)
			}
			dev.mu.Lock()
			dev.browser.fails = &scheduler.CallRanError{Err: errors.New("the Assistant is paused")}
			dev.mu.Unlock()
		}
	}
	dev.mu.Unlock()
	if _, perr := runDrive(t, e, e.member.ID, "card-reset-check", card, card.Params); perr == nil || perr.Message != "Stopped at step 2: the Assistant was paused." {
		t.Fatalf("reset whose check was paused = %+v, want it not run", perr)
	}
	if got := dev.sent("reset"); len(got) != 0 {
		t.Fatalf("sent %v", got)
	}
	for name, c := range map[string]struct {
		ids  []string
		want string
	}{
		"before the last": {[]string{driveCaptures()[0].ID, driveCaptures()[1].ID}, "Stopped at step 2: "},
		"the last":        {[]string{driveCaptures()[0].ID}, "Stopped after step 1: "},
	} {
		e, dev := newDriveEnv(t)
		drop := mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveCapturesDrop, RunID: string(e.run.ID), Captures: c.ids})
		dev.mu.Lock()
		dev.ranThen = errors.New("the Assistant is off")
		dev.mu.Unlock()
		if _, perr := runDrive(t, e, e.member.ID, "card-drop-off", drop, drop.Params); perr == nil || !strings.HasPrefix(perr.Message, c.want) {
			t.Errorf("%s: delete that took effect before Off = %+v, want %q", name, perr, c.want)
		}
		if got := dev.sent("delete"); len(got) != 1 {
			t.Errorf("%s: sent %v, want the first delete only", name, got)
		}
	}
	ke, kdev := newDriveEnv(t)
	keep := mustDriveCard(t, ke, protocol.DailyDriveParams{Action: protocol.DailyDriveCapturesKeep, RunID: string(ke.run.ID), Captures: []string{driveCaptures()[0].ID, driveCaptures()[1].ID}})
	kdev.mu.Lock()
	kdev.ranThen = errors.New("the Assistant is off")
	kdev.mu.Unlock()
	if _, perr := runDrive(t, ke, ke.member.ID, "card-keep-off", keep, keep.Params); perr == nil || !strings.HasPrefix(perr.Message, "Stopped after step 2: ") {
		t.Errorf("keep that took effect before Off = %+v, want it counted", perr)
	}
}

// TestDailyBrowserResetSaysWhatItCloses: a card with a reset says so in
// its title and button and says, in its step and in what is lost, that every page in the session's browser
// closes; a browser too old to check the reset refuses it, closes nothing,
// and the card says what to do instead.
func TestDailyBrowserResetSaysWhatItCloses(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	card := mustDriveCard(t, e, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 10}, protocol.DailyStep{Kind: protocol.DailyStepReset}))
	if row := card.Card.Body.Rows[2]; row[1] != "reset: every page in the session's browser closes, and a new browser starts" {
		t.Errorf("reset row = %q", row)
	}
	if want := "every page in the session's browser closes, with anything typed in it and not saved."; card.Card.Lost != want {
		t.Errorf("lost = %q, want %q", card.Card.Lost, want)
	}
	if card.Card.Title != "Use and reset the browser" || card.Card.Confirm != "Reset browser" {
		t.Errorf("steps then a reset = %q / %q, want Use and reset the browser / Reset browser", card.Card.Title, card.Card.Confirm)
	}
	if only := mustDriveCard(t, e, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepReset})); only.Card.Title != "Reset the browser" || only.Card.Confirm != "Reset browser" {
		t.Errorf("a reset alone = %q / %q, want Reset the browser / Reset browser", only.Card.Title, only.Card.Confirm)
	}
	plain := mustDriveCard(t, e, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 10}))
	if plain.Card.Lost != "" || plain.Card.Title != "Use the browser" || plain.Card.Confirm != "Use the browser" {
		t.Errorf("a card with no reset = %q / %q, loses %q", plain.Card.Title, plain.Card.Confirm, plain.Card.Lost)
	}
	dev.mu.Lock()
	dev.browser.older = true
	dev.mu.Unlock()
	_, perr := runDrive(t, e, e.member.ID, "card-older", card, card.Params)
	if want := "Stopped at step 2: the session's browser is older than this server and cannot check a reset. Restart the session's browser, or reset it yourself in the Browser tab."; perr == nil || perr.Message != want {
		t.Fatalf("reset on an older browser = %+v, want %q", perr, want)
	}
	dev.mu.Lock()
	defer dev.mu.Unlock()
	if dev.browser.session != browserOne || dev.browser.page.PageID != "page-1" {
		t.Fatalf("an older browser's refused reset left %+v", dev.browser)
	}
}

// TestDailyBrowserFirstOpenFailureNamesNobody: a first open that fails
// before the browser's lease is handed off says the browser is
// unavailable, in fixed words, and names nobody as taking over.
func TestDailyBrowserFirstOpenFailureNamesNobody(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	dev.mu.Lock()
	dev.browser.session, dev.browser.page = "", protocol.DevBrowserPage{}
	dev.mu.Unlock()
	open := mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveBrowserOpen, RunID: string(e.run.ID), URL: "http://localhost:3000/"})
	dev.mu.Lock()
	dev.browser.fails = fmt.Errorf("browser companion did not become ready: %w: %v", context.DeadlineExceeded, errors.New("dial unix /run/browser.sock: connect: refused"))
	dev.mu.Unlock()
	_, perr := runDrive(t, e, e.member.ID, "card-first-open", open, open.Params)
	if want := "Stopped at step 1: the browser is unavailable; the session's Browser tab says why."; perr == nil || perr.Message != want {
		t.Fatalf("first open that failed = %+v, want %q", perr, want)
	}
	browserFree(t, e)
	for name, c := range map[string]struct {
		fails error
		want  string
	}{
		"stopped after it opened":   {&scheduler.CallRanError{Err: errors.New("the Assistant is off")}, "Stopped after step 1: the browser is unavailable; the session's Browser tab says why."},
		"lease lost before handoff": {fmt.Errorf("browser lease: %w", control.ErrStale), "Stopped at step 1: the browser is unavailable; the session's Browser tab says why."},
		"cancelled":                 {fmt.Errorf("browser open: %w", context.Canceled), "Stopped at step 1: the browser is unavailable; the session's Browser tab says why."},
	} {
		e, dev := newDriveEnv(t)
		dev.mu.Lock()
		dev.browser.session, dev.browser.page = "", protocol.DevBrowserPage{}
		dev.mu.Unlock()
		open := mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveBrowserOpen, RunID: string(e.run.ID), URL: "http://localhost:3000/"})
		dev.mu.Lock()
		dev.browser.fails = c.fails
		dev.mu.Unlock()
		if _, perr := runDrive(t, e, e.member.ID, "card-first-open", open, open.Params); perr == nil || perr.Message != c.want {
			t.Errorf("%s: first open = %+v, want %q", name, perr, c.want)
		}
		browserFree(t, e)
	}
}

// TestAssistantBrowserLeaseRules: a browser batch holds the browser only
// while it runs, and a person's takeover, the card's Stop, Assistant Off,
// Assistant Pause, the lease's two minutes and a browser reset each end it
// before its next step.
func TestAssistantBrowserLeaseRules(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		end  func(t *testing.T, e *testEnv, dev *driveDev, card string)
		want string
		held bool
	}{
		"takeover": {func(t *testing.T, e *testEnv, _ *driveDev, _ string) {
			_, pat := addMember(t, e, "Pat", domain.RoleCollaborator, false)
			if _, _, err := e.srv.cfg.Control.AcquireSurface(string(e.run.ID), browserSurfaceOf(browserOne), control.Principal{Kind: control.PrincipalMember, MemberID: pat.ID},
				"tab", true, 0, func() error { return nil }); err != nil {
				t.Error(err)
			}
		}, "Stopped at step 2: Pat took over.", true},
		"stop": {func(t *testing.T, e *testEnv, _ *driveDev, card string) {
			if _, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodDailyDriveStop, repoParams(t, protocol.DailyDriveStopParams{CardID: card})); perr != nil {
				t.Error(perr)
			}
		}, "Stopped at step 2: you pressed Stop steps.", false},
		"off": {func(t *testing.T, e *testEnv, _ *driveDev, _ string) {
			if err := e.db.PutAssistantSettings(t.Context(), e.member.ID, store.AssistantSettings{Off: true}); err != nil {
				t.Error(err)
			}
		}, "Stopped at step 2: the Assistant was turned off.", false},
		"pause": {func(t *testing.T, e *testEnv, _ *driveDev, _ string) {
			if _, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodDelegatePause, json.RawMessage(`{}`)); perr != nil {
				t.Error(perr)
			}
		}, "Stopped at step 2: the Assistant was paused.", false},
		"two minutes": {func(_ *testing.T, _ *testEnv, dev *driveDev, _ string) {
			dev.clock.add(control.AssistantLeaseMax + time.Second)
		}, "Stopped at step 2: 2 minutes passed.", false},
		"reset": {func(t *testing.T, e *testEnv, _ *driveDev, _ string) {
			if _, err := e.srv.cfg.Control.RevokeSurface(string(e.run.ID), browserSurfaceOf(browserOne), func() error { return nil }); err != nil {
				t.Error(err)
			}
		}, "Stopped at step 2: the Assistant no longer holds the browser.", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, dev := newDriveEnv(t)
			card := mustDriveCard(t, e, e.browserSteps(
				protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 10},
				protocol.DailyStep{Kind: protocol.DailyStepViewport, Width: 390, Height: 844},
				protocol.DailyStep{Kind: protocol.DailyStepNavigate, Direction: "reload"},
			))
			id := "card-" + strings.ReplaceAll(name, " ", "-")
			dev.afterStep = func(step int) {
				if step == 1 {
					c.end(t, e, dev, id)
				}
			}
			_, perr := runDrive(t, e, e.member.ID, id, card, card.Params)
			if perr == nil || perr.Message != c.want {
				t.Fatalf("batch = %+v, want %q", perr, c.want)
			}
			if got := dev.sent(""); !slices.Equal(got, []string{"acquire", "scroll:0,10"}) {
				t.Fatalf("sent %v", got)
			}
			if !c.held {
				browserFree(t, e)
			}
		})
	}
}

// TestDailyBrowserBatchSendsTheCardSteps: an approved batch takes the
// browser, sends the card's steps in order on the page it showed, and
// frees the browser; open and close each run on their own card.
func TestDailyBrowserBatchSendsTheCardSteps(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	card := mustDriveCard(t, e, e.browserSteps(
		protocol.DailyStep{Kind: protocol.DailyStepNavigate, URL: "http://localhost:3000/settings"},
		protocol.DailyStep{Kind: protocol.DailyStepWait, Condition: "text", Match: "Settings"},
		protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 400},
	))
	if got := card.Card.Body.Rows; len(got) != 4 || got[1][1] != "navigate: http://localhost:3000/settings" || got[2][1] != `wait for text: "Settings"` || got[3][1] != "scroll by 0, 400 at the middle of the view" {
		t.Fatalf("steps table = %q", got)
	}
	out, perr := runDrive(t, e, e.member.ID, "card-browser", card, card.Params)
	if perr != nil || out.Done != 3 {
		t.Fatalf("approved batch = %+v, %+v", out, perr)
	}
	want := []string{"acquire", "navigate:http://localhost:3000/settings", "wait:text:Settings", "scroll:0,400"}
	if got := dev.sent(""); !slices.Equal(got, want) {
		t.Fatalf("sent %v, want %v", got, want)
	}
	browserFree(t, e)

	closeCard := mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveBrowserClose, RunID: string(e.run.ID)})
	if closeCard.Card.Title != "Close the browser" || closeCard.Card.Target.Label != push.RunTitle(e.run) {
		t.Fatalf("close card title = %q", closeCard.Card.Title)
	}
	if _, perr = runDrive(t, e, e.member.ID, "card-close", closeCard, closeCard.Params); perr != nil {
		t.Fatalf("approved close = %+v", perr)
	}
	open := mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveBrowserOpen, RunID: string(e.run.ID), URL: "http://localhost:3000/"})
	if open.Card.Title != "Open the browser" || open.Card.Target.Label != push.RunTitle(e.run) {
		t.Fatalf("open card title = %q", open.Card.Title)
	}
	if out, perr = runDrive(t, e, e.member.ID, "card-open", open, open.Params); perr != nil || out.Done != 1 {
		t.Fatalf("approved open = %+v, %+v", out, perr)
	}
	if got := dev.sent("")[len(want):]; !slices.Equal(got, []string{"acquire", "close:page-1", "acquire", "open:http://localhost:3000/"}) {
		t.Fatalf("close and open sent %v", got)
	}
	browserFree(t, e)
}

// TestDailyBrowserCardRunsOnTheDocumentItShows: a card runs while its page
// reads the revision and address it was made on, which a frame inside the
// page, a same-address history change or a new title leaves as they were;
// after the page loads another document or its address changes, which
// moves its revision, nothing runs, also on a page that keeps changing its
// address.
func TestDailyBrowserCardRunsOnTheDocumentItShows(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	scroll := e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 400})
	card := mustDriveCard(t, e, scroll)
	if out, perr := runDrive(t, e, e.member.ID, "card-same", card, card.Params); perr != nil || out.Done != 1 {
		t.Fatalf("card on the page as it was made = %+v, %+v", out, perr)
	}
	browserFree(t, e)
	card = mustDriveCard(t, e, scroll)
	dev.mu.Lock()
	dev.browser.page.Title = "Sign in (2 new)"
	dev.mu.Unlock()
	if out, perr := runDrive(t, e, e.member.ID, "card-retitled", card, card.Params); perr != nil || out.Done != 1 {
		t.Fatalf("card on a page that changed its title = %+v, %+v", out, perr)
	}
	browserFree(t, e)
	for name, change := range map[string]func(*protocol.DevBrowserPage){
		"another document": func(p *protocol.DevBrowserPage) { p.PageRevision++ },
		"another address": func(p *protocol.DevBrowserPage) {
			p.URL += "?step=2"
			p.PageRevision++
		},
	} {
		changed := mustDriveCard(t, e, scroll)
		sent := len(dev.sent(""))
		dev.mu.Lock()
		change(&dev.browser.page)
		dev.mu.Unlock()
		if _, perr := runDrive(t, e, e.member.ID, "card-"+name, changed, changed.Params); perr == nil || perr.Message != "Not run: the browser changed after this card was made." {
			t.Errorf("card after %s = %+v, want it not run", name, perr)
		}
		if got := dev.sent("")[sent:]; len(got) != 0 {
			t.Errorf("card after %s sent %v", name, got)
		}
	}
	pushes := 0
	dev.mu.Lock()
	dev.before = func(method string) {
		if method == protocol.MethodDevBrowserPages {
			dev.mu.Lock()
			pushes++
			dev.browser.page.URL, dev.browser.page.PageRevision = fmt.Sprintf("http://localhost:3000/router?n=%d", pushes), dev.browser.page.PageRevision+1
			dev.mu.Unlock()
		}
	}
	dev.mu.Unlock()
	card = mustDriveCard(t, e, scroll)
	sent := len(dev.sent(""))
	if _, perr := runDrive(t, e, e.member.ID, "card-router", card, card.Params); perr == nil || perr.Message != "Not run: the browser changed after this card was made." {
		t.Errorf("card on a page that keeps pushing addresses = %+v, want it not run", perr)
	}
	if got := dev.sent("")[sent:]; len(got) != 0 {
		t.Errorf("card on a page that keeps pushing addresses sent %v", got)
	}
}

// TestDailyBrowserCardWaitsForThePageToLoad: a browser card is made once
// its page has loaded and has its title; a page still loading after the
// wait is refused in fixed words.
func TestDailyBrowserCardWaitsForThePageToLoad(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	scroll := e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 400})
	dev.mu.Lock()
	dev.browser.loadingReads = 3
	dev.mu.Unlock()
	// Only the poll timers should consume the load budget, even on a busy runner.
	synctest.Test(t, func(t *testing.T) {
		card := mustDriveCard(t, e, scroll)
		if at := slices.IndexFunc(card.Card.Lines, func(l protocol.DailyLine) bool { return l.Label == "Title" }); at < 0 || card.Card.Lines[at].Value != "Sign in" {
			t.Fatalf("card lines = %+v, want the title the page loaded", card.Card.Lines)
		}
		dev.mu.Lock()
		dev.browser.loadingReads = 1 << 20
		dev.mu.Unlock()
		if _, perr := driveCard(t, e, e.member.ID, scroll); perr == nil || perr.Message != "daily.drive: the page is still loading; ask again when it stops" {
			t.Fatalf("card on a page that keeps loading = %+v, want fixed words", perr)
		}
	})
}

// TestDailyBrowserStepsStayWithThePerson: a step that types into a page is
// refused before any card, and a URL is http or https.
func TestDailyBrowserStepsStayWithThePerson(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	for _, kind := range []string{"fill", "key", "text", "paste", "pointer", "touch"} {
		raw := json.RawMessage(`{"action":"browser_steps","run_id":"` + string(e.run.ID) + `","steps":[{"kind":"` + kind + `","role":"textbox","name":"Email"}]}`)
		if _, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodDailyDriveCard, raw); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != protocol.DailyBrowserByHandRefusal {
			t.Errorf("%s step = %+v, want %q", kind, perr, protocol.DailyBrowserByHandRefusal)
		}
	}
	for _, url := range []string{"file:///etc/passwd", "javascript:alert(1)", "localhost:3000"} {
		if _, perr := driveCard(t, e, e.member.ID, protocol.DailyDriveParams{Action: protocol.DailyDriveBrowserOpen, RunID: string(e.run.ID), URL: url}); perr == nil || perr.Code != protocol.CodeInvalidParams {
			t.Errorf("open %s = %+v, want refused", url, perr)
		}
	}
	if got := dev.sent(""); len(got) != 0 {
		t.Fatalf("refused cards sent %v", got)
	}
}

// TestDailyDriveLeavesElementsToThePerson: a step that clicks, chooses an
// option or waits on an element is refused, in one sentence, when its card
// is read and when an approved card runs it, before anything is sent.
func TestDailyDriveLeavesElementsToThePerson(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	const want = "daily.drive: only you click, choose or type in a page; do it in the session's Browser tab"
	for i, step := range []string{
		`{"kind":"click","role":"button","name":"Sign in"}`,
		`{"kind":"select_option","role":"combobox","name":"Team","values":["Platform"]}`,
		`{"kind":"wait","condition":"visible","role":"heading","name":"Settings"}`,
		`{"kind":"wait","condition":"hidden","role":"dialog","name":"Loading"}`,
		`{"kind":"wait","condition":"visible"}`,
	} {
		raw := json.RawMessage(`{"action":"browser_steps","run_id":"` + string(e.run.ID) + `","steps":[{"kind":"scroll","delta_y":10},` + step + `]}`)
		if _, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodDailyDriveCard, raw); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want {
			t.Errorf("card of %s = %+v, want %q", step, perr, want)
		}
		if _, perr := runDrive(t, e, e.member.ID, fmt.Sprintf("card-element-%d", i), protocol.DailyDriveCardResult{Params: raw}, raw); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want {
			t.Errorf("approved %s = %+v, want %q", step, perr, want)
		}
	}
	if got := dev.sent(""); len(got) != 0 {
		t.Fatalf("refused element steps sent %v", got)
	}
}

// TestDailyDriveStepsCheckedBeforeAnyRead: daily.drive refuses a step only
// the member takes, whatever its case or the fields it carries, and steps
// on an action that takes none, before it looks up the session or reads
// anything of it.
func TestDailyDriveStepsCheckedBeforeAnyRead(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	n := 0
	for _, run := range []string{string(e.run.ID), "run-made-up"} {
		for step, want := range map[string]string{
			`"steps":[{"kind":"Click"}]`:                                        protocol.DailyBrowserByHandRefusal,
			`"steps":[{"kind":"wait","condition":"Visible"}]`:                   protocol.DailyBrowserByHandRefusal,
			`"steps":[{"kind":"scroll","delta_y":10,"node_id":"n1"}]`:           protocol.DailyBrowserByHandRefusal,
			`"steps":[{"kind":"scroll","delta_y":10,"role":"list"}]`:            protocol.DailyBrowserByHandRefusal,
			`"url":"http://localhost:3000/","steps":[{"kind":"scroll"}]`:        "daily.drive: browser_open takes no steps; only terminal_steps and browser_steps take steps",
			`"url":"http://localhost:3000/","steps":[{"kind":"Select_Option"}]`: protocol.DailyBrowserByHandRefusal,
			`"steps":[{"kind":"scroll","Kind":"Click"}]`:                        "daily.drive: step 1 is not a step; a step is a JSON object that names each field once, in lower case",
			`"steps":[{"kind":"scroll","kind":"click"}]`:                        "daily.drive: step 1 is not a step; a step is a JSON object that names each field once, in lower case",
			`"steps":[{"kind":5}]`:                                              "daily.drive: step 1 is not a step; a step is a JSON object that names each field once, in lower case",
			`"steps":[{"kind":"scroll","delta_y":10},[]]`:                       "daily.drive: step 2 is not a step; a step is a JSON object that names each field once, in lower case",
			`"steps":[{"kind":"\u017felect_option"}]`:                           protocol.DailyBrowserByHandRefusal,
		} {
			action := "browser_steps"
			if strings.Contains(step, `"url"`) {
				action = "browser_open"
			}
			raw := json.RawMessage(`{"action":"` + action + `","run_id":"` + run + `",` + step + `}`)
			if _, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodDailyDriveCard, raw); perr == nil || perr.Message != want {
				t.Errorf("card of %s on %s = %+v, want %q", step, run, perr, want)
			}
			n++
			if _, perr := runDrive(t, e, e.member.ID, fmt.Sprintf("card-precheck-%d", n), protocol.DailyDriveCardResult{Params: raw}, raw); perr == nil || perr.Message != want {
				t.Errorf("approved %s on %s = %+v, want %q", step, run, perr, want)
			}
		}
	}
	dev.mu.Lock()
	defer dev.mu.Unlock()
	if len(dev.forCard) != 0 || len(dev.forRun) != 0 {
		t.Fatalf("refused steps read %v and called %v", dev.forCard, dev.forRun)
	}
}

// TestDailyDriveStepKindsPerAction: a step of a kind its action does not
// take is refused before the session's browser or terminal is read.
func TestDailyDriveStepKindsPerAction(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	for _, c := range []struct {
		raw, want string
	}{
		{`{"action":"browser_steps","run_id":"` + string(e.run.ID) + `","steps":[{"kind":"hover"}]}`,
			`daily.drive: step 1 is "hover"; a browser step is navigate, scroll, viewport, wait or reset`},
		{`{"action":"browser_steps","run_id":"` + string(e.run.ID) + `","steps":[{"kind":"resize","cols":100,"rows":30}]}`,
			`daily.drive: step 1 is "resize"; a browser step is navigate, scroll, viewport, wait or reset`},
		{`{"action":"terminal_steps","run_id":"` + string(e.run.ID) + `","terminal_id":"shell","steps":[{"kind":"click"}]}`,
			`daily.drive: step 1 is "click"; a terminal step is a resize`},
	} {
		if _, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodDailyDriveCard, json.RawMessage(c.raw)); perr == nil || perr.Message != c.want {
			t.Errorf("%s = %+v, want %q", c.raw, perr, c.want)
		}
	}
	dev.mu.Lock()
	read := slices.Clone(dev.forCard)
	dev.mu.Unlock()
	if len(read) != 0 {
		t.Fatalf("refused cards read %v", read)
	}
}

// TestDailyBrowserPageLinesCutNotRefused: a page address or title longer
// than a card line, or holding a character a card cannot show, is cut and
// marked as cut on the card, which is still made.
func TestDailyBrowserPageLinesCutNotRefused(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	long := ("http://localhost:3000/" + strings.Repeat("docs/", 500))[:2048]
	dev.mu.Lock()
	dev.browser.page.URL, dev.browser.page.Title = long, "Orders\u202e for Pat\x07 today"
	dev.mu.Unlock()
	card := mustDriveCard(t, e, e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 10}))
	lines := map[string]string{}
	for _, l := range card.Card.Lines {
		lines[l.Label] = l.Value
	}
	if page := lines["Page"]; !strings.HasPrefix(page, "cut at ") || !strings.Contains(page, ": http://localhost:3000/docs/") || utf8.RuneCountInString(page) > protocol.DailyLineMaxRunes {
		t.Errorf("Page line = %q, want the address cut and marked", page)
	}
	if title := lines["Title"]; title != "cut at 6 characters: Orders" {
		t.Errorf("Title line = %q, want it cut before the first character a card cannot show", title)
	}
}

// TestDailyCardSessionTitleWithMarks: a session title holding a character
// a card cannot show, such as a direction mark, names the session by its
// id instead and blocks no card.
func TestDailyCardSessionTitleWithMarks(t *testing.T) {
	t.Parallel()
	e, _ := newDriveEnv(t)
	e.run.Title = "Fix\u200f login"
	if err := e.store.UpdateRun(t.Context(), e.run); err != nil {
		t.Fatal(err)
	}
	card := mustDriveCard(t, e, e.shellSteps(resizeSteps(100, 30)...))
	if card.Card.Target.Label != string(e.run.ID) {
		t.Fatalf("target label = %q, want the session's id", card.Card.Target.Label)
	}
}

// TestDailyCaptureDeleteListPinned: the delete card lists every capture
// with its time and kind, and a list that changed before Confirm deletes
// nothing.
func TestDailyCaptureDeleteListPinned(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	ids := []string{driveCaptures()[0].ID, driveCaptures()[1].ID}
	card := mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveCapturesDrop, RunID: string(e.run.ID), Captures: ids})
	rows := card.Card.Body.Rows
	if card.Card.Title != "Delete 2 captures" || len(rows) != 3 || !slices.Equal(card.Card.Body.Times, []int{1}) ||
		!slices.Equal(rows[0], []string{"Capture", "Taken", "Id"}) ||
		!slices.Equal(rows[1], []string{"Browser: http://localhost:3000/login", "2026-12-15T10:00:00Z", ids[0]}) ||
		!slices.Equal(rows[2], []string{"Terminal shell", "2026-12-15T10:05:00Z", ids[1]}) {
		t.Fatalf("delete card = %q, %q, times %v", card.Card.Title, rows, card.Card.Body.Times)
	}
	if card.Card.Lost != "the captures are deleted and cannot be brought back. Copies already kept as the session's evidence stay." {
		t.Fatalf("delete card lost line = %q", card.Card.Lost)
	}
	if _, perr := driveCard(t, e, e.member.ID, protocol.DailyDriveParams{Action: protocol.DailyDriveCapturesDrop, RunID: string(e.run.ID), Captures: []string{"00000000000000000000000000000000"}}); perr == nil {
		t.Error("card for a capture the session does not have passed")
	}
	dev.mu.Lock()
	dev.captures[1].CapturedAt = "2026-12-15T11:00:00.000000000Z"
	dev.mu.Unlock()
	if _, perr := runDrive(t, e, e.member.ID, "card-delete-changed", card, card.Params); perr == nil || !strings.HasPrefix(perr.Message, "Not run: ") {
		t.Fatalf("delete after the list changed = %+v, want refused", perr)
	}
	if got := dev.sent("delete"); len(got) != 0 {
		t.Fatalf("a refused delete sent %v", got)
	}
	card = mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveCapturesDrop, RunID: string(e.run.ID), Captures: ids})
	if out, perr := runDrive(t, e, e.member.ID, "card-delete", card, card.Params); perr != nil || out.Done != 2 {
		t.Fatalf("approved delete = %+v, %+v", out, perr)
	}
	if got := dev.sent("delete"); !slices.Equal(got, []string{"delete:" + ids[0], "delete:" + ids[1]}) {
		t.Fatalf("delete sent %v", got)
	}
}

// TestDailyCaptureCardsSendTheirFacts: a keep or delete card sends its
// facts as a list, empty or not, as the dashboard reads every card.
func TestDailyCaptureCardsSendTheirFacts(t *testing.T) {
	t.Parallel()
	e, _ := newDriveEnv(t)
	ids := []string{driveCaptures()[0].ID}
	for _, p := range []protocol.DailyDriveParams{
		{Action: protocol.DailyDriveCapturesKeep, RunID: string(e.run.ID), Captures: ids, Notes: "Sign-in works"},
		{Action: protocol.DailyDriveCapturesDrop, RunID: string(e.run.ID), Captures: ids},
	} {
		raw, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodDailyDriveCard, repoParams(t, p))
		if perr != nil {
			t.Fatal(perr)
		}
		var card struct {
			Card struct {
				Facts json.RawMessage `json:"facts"`
			} `json:"card"`
		}
		if err := json.Unmarshal(raw, &card); err != nil {
			t.Fatal(err)
		}
		if f := string(card.Card.Facts); f == "null" || !strings.HasPrefix(f, "[") {
			t.Errorf("%s card facts = %s, want a list", p.Action, f)
		}
	}
}

// TestDailyCaptureKeepTwentyWithNotes: a keep card for the most captures
// a card takes, with the longest notes, lists every capture in its table
// and shows the notes whole beside it.
func TestDailyCaptureKeepTwentyWithNotes(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	var ids []string
	dev.mu.Lock()
	dev.captures = nil
	for i := range protocol.DailyDriveMaxSteps {
		id := fmt.Sprintf("%032x", i+1)
		ids = append(ids, id)
		dev.captures = append(dev.captures, protocol.DevArtifact{ID: id, Source: "terminal", TerminalID: "shell", CapturedAt: "2026-12-15T10:00:00.000000000Z", ContentType: "image/png"})
	}
	dev.mu.Unlock()
	for _, notes := range []string{
		strings.Repeat("The team picker shows.\n", 100)[:protocol.DailyNotesMaxBytes],
		strings.Repeat("n", protocol.DailyNotesMaxBytes),
		strings.Repeat("Équipe é ", 186),
	} {
		card := mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveCapturesKeep, RunID: string(e.run.ID), Captures: ids, Notes: notes})
		if body := card.Card.Body; body == nil || body.Kind != protocol.DailyBodyTable || len(body.Rows) != len(ids)+1 {
			t.Fatalf("keep card body = %+v, want every capture in the table", body)
		}
		var shown strings.Builder
		for _, l := range card.Card.Lines {
			if strings.HasPrefix(l.Label, "Notes") {
				shown.WriteString(l.Value)
			}
		}
		if shown.String() != notes {
			t.Fatalf("keep card notes = %q, want them whole", shown.String())
		}
	}
}

// TestDailyCaptureLongAddresses: an address the browser kept only the
// first 2048 characters of is marked as cut on the card, and captures
// whose addresses make the card larger than a card shows are refused with
// the limit.
func TestDailyCaptureLongAddresses(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	cut := "http://localhost:3000/" + strings.Repeat("docs/", 500)
	cut = cut[:2048]
	var ids []string
	dev.mu.Lock()
	dev.captures = nil
	for i := range protocol.DailyDriveMaxSteps {
		id := fmt.Sprintf("%032x", i+1)
		ids = append(ids, id)
		dev.captures = append(dev.captures, protocol.DevArtifact{ID: id, Source: "browser", URL: cut, CapturedAt: "2026-12-15T10:00:00.000000000Z", ContentType: "image/png"})
	}
	dev.mu.Unlock()
	card := mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveCapturesKeep, RunID: string(e.run.ID), Captures: ids[:1]})
	if got, want := card.Card.Body.Rows[1][0], "Browser, address cut at 2048 characters: "+cut; got != want {
		t.Fatalf("cut address shown as %q, want %q", got, want)
	}
	for _, action := range []string{protocol.DailyDriveCapturesKeep, protocol.DailyDriveCapturesDrop} {
		_, perr := driveCard(t, e, e.member.ID, protocol.DailyDriveParams{Action: action, RunID: string(e.run.ID), Captures: ids})
		if perr == nil || perr.Code != protocol.CodeInvalidParams || !strings.HasSuffix(perr.Message, fmt.Sprintf("a card shows at most %d bytes. Name fewer captures.", protocol.DailyBodyMaxBytes)) {
			t.Errorf("%s of 20 long addresses = %+v, want refused with the limit", action, perr)
		}
	}
}

// TestDailyCaptureCardsSayWhatStays: a keep card says what is kept with
// the captures; a delete card says copies already kept stay.
func TestDailyCaptureCardsSayWhatStays(t *testing.T) {
	t.Parallel()
	e, _ := newDriveEnv(t)
	ids := []string{driveCaptures()[0].ID}
	keep := mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveCapturesKeep, RunID: string(e.run.ID), Captures: ids})
	if !slices.Contains(keep.Card.Lines, protocol.DailyLine{Label: "Kept with them", Value: "The session's checkout revision and its transcript"}) {
		t.Errorf("keep card lines = %+v", keep.Card.Lines)
	}
	drop := mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveCapturesDrop, RunID: string(e.run.ID), Captures: ids})
	if want := "the captures are deleted and cannot be brought back. Copies already kept as the session's evidence stay."; drop.Card.Lost != want {
		t.Errorf("delete card lost = %q, want %q", drop.Card.Lost, want)
	}
}

// TestDailyCaptureNotesLimit: notes kept with captures are at most 2 KiB
// and shown whole; the card's id keeps the captures once.
func TestDailyCaptureNotesLimit(t *testing.T) {
	t.Parallel()
	e, dev := newDriveEnv(t)
	ids := []string{driveCaptures()[0].ID}
	long := strings.Repeat("n", protocol.DailyNotesMaxBytes+1)
	if _, perr := driveCard(t, e, e.member.ID, protocol.DailyDriveParams{Action: protocol.DailyDriveCapturesKeep, RunID: string(e.run.ID), Captures: ids, Notes: long}); perr == nil || perr.Message != "daily.drive: Notes on kept captures are at most 2 KiB." {
		t.Errorf("notes over 2 KiB = %+v", perr)
	}
	notes := strings.Repeat("Sign-in shows the team picker. ", 70)[:protocol.DailyNotesMaxBytes]
	card := mustDriveCard(t, e, protocol.DailyDriveParams{Action: protocol.DailyDriveCapturesKeep, RunID: string(e.run.ID), Captures: ids, Notes: notes})
	if card.Card.Title != "Keep 1 capture" || len(card.Card.Lines) < 2 || card.Card.Lines[1].Label != "Notes" {
		t.Fatalf("keep card = %q, body %+v", card.Card.Title, card.Card.Body)
	}
	out, perr := runDrive(t, e, e.member.ID, "card-keep", card, card.Params)
	if perr != nil || out.PacketID != "pkt-1" {
		t.Fatalf("approved keep = %+v, %+v", out, perr)
	}
	if got := dev.sent("retain"); !slices.Equal(got, []string{fmt.Sprintf("retain:%v:card-keep:%s", ids, notes)}) {
		t.Fatalf("keep sent %v", got)
	}
}

// TestDailyBrowserCardsLeaveADesktopPreview: while the member shares a
// desktop preview, a browser card is refused before it is made, an
// approved one runs nothing, and steps under way stop before the next, all
// in the same fixed words; nothing is sent.
func TestDailyBrowserCardsLeaveADesktopPreview(t *testing.T) {
	t.Parallel()
	const words = "this session is showing a desktop preview; the Assistant uses only the server browser. Switch the Browser tab to Server browser, then ask again"
	e, dev := newDriveEnv(t)
	steps := e.browserSteps(protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 100}, protocol.DailyStep{Kind: protocol.DailyStepScroll, DeltaY: 200})
	card := mustDriveCard(t, e, steps)
	share := func(on bool) {
		dev.mu.Lock()
		dev.browser.preview = on
		dev.mu.Unlock()
	}
	share(true)
	for _, p := range []protocol.DailyDriveParams{
		{Action: protocol.DailyDriveBrowserOpen, RunID: string(e.run.ID), URL: "http://localhost:3000/"},
		steps,
		{Action: protocol.DailyDriveBrowserClose, RunID: string(e.run.ID)},
	} {
		if _, perr := driveCard(t, e, e.member.ID, p); perr == nil || perr.Message != "daily.drive: "+words || perr.Reason() != protocol.ErrorReasonDailyRefusal {
			t.Errorf("%s card with a desktop preview shared = %+v", p.Action, perr)
		}
	}
	if _, perr := runDrive(t, e, e.member.ID, "card-shared-after", card, card.Params); perr == nil || perr.Message != "daily.drive: "+words {
		t.Errorf("card approved after a desktop preview was shared = %+v", perr)
	}
	if got := dev.sent(""); len(got) != 0 {
		t.Fatalf("sent %v with a desktop preview shared", got)
	}
	share(false)
	dev.afterStep = func(step int) {
		if step == 1 {
			share(true)
		}
	}
	running := mustDriveCard(t, e, steps)
	if _, perr := runDrive(t, e, e.member.ID, "card-shared-during", running, running.Params); perr == nil || perr.Message != "Stopped at step 2: "+words {
		t.Errorf("steps when a desktop preview is shared after step 1 = %+v", perr)
	}
	if got := dev.sent(""); !slices.Equal(got, []string{"acquire", "scroll:0,100"}) {
		t.Fatalf("sent %v, want the lease and step 1 only", got)
	}

	share(false)
	dev.afterStep = nil
	dev.before = func(method string) {
		if method == protocol.MethodDevControlAcquire {
			share(true)
		}
	}
	taking := mustDriveCard(t, e, steps)
	if _, perr := runDrive(t, e, e.member.ID, "card-shared-at-lease", taking, taking.Params); perr == nil || perr.Message != "Stopped at step 1: "+words {
		t.Errorf("steps when a desktop preview is shared as the lease is taken = %+v", perr)
	}
	if got := dev.sent("scroll"); len(got) != 1 {
		t.Fatalf("sent %v after the lease was refused", got)
	}
}
