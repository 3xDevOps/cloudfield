package ops

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type screensInput struct {
	Action     string `json:"action"`
	RunID      string `json:"run_id"`
	TerminalID string `json:"terminal_id,omitempty" jsonschema:"from action terminals"`
	PageID     string `json:"page_id,omitempty" jsonschema:"default: the selected page"`
	After      string `json:"after,omitempty" jsonschema:"next of the last read; wait also takes a screen_revision"`
	Limit      int    `json:"limit,omitempty" jsonschema:"default 50"`
	TimeoutMS  int    `json:"timeout_ms,omitempty" jsonschema:"at most 30000"`
}

const (
	screensTerminals = "terminals"
	screensOutput    = "output"
	screensScreen    = "screen"
	screensWait      = "wait"
	screensBrowser   = "browser"
	screensPages     = "pages"
	screensConsole   = "console"
	screensNetwork   = "network"
	screensControl   = "control"
	screensPorts     = "ports"

	screensLimit = 50
	// screensPagesMax bounds the screen pages one read joins; a page holds
	// at most protocol.MaxDevScreenCells cells.
	screensPagesMax = 8
)

var screensOps = []Op{
	opOf("cloudfield_session_screens", "Read session screens", "", true, nextRuns,
		"Use this to read a session's dev terminals and preview browser as text: terminals, then output, screen or wait on one; "+
			"browser, pages, console, network; control: who controls a terminal, or the browser without terminal_id; ports. "+
			"Types, clicks and navigates nothing."+untrustedRule, readScreens).
		enum("action", screensTerminals, screensOutput, screensScreen, screensWait, screensBrowser, screensPages, screensConsole,
			screensNetwork, screensControl, screensPorts).
		offer(TierRead).behindAccess().
		calling(protocol.MethodDevTerminalList, protocol.MethodDevTerminalOutput, protocol.MethodDevTerminalScreen, protocol.MethodDevTerminalWait,
			protocol.MethodDevBrowserStatus, protocol.MethodDevBrowserPages, protocol.MethodDevBrowserConsole, protocol.MethodDevBrowserNetwork,
			protocol.MethodDevControlStatus, protocol.MethodDevPortList),
}

func readScreens(ctx context.Context, c calls, in screensInput) (string, any, error) {
	run := protocol.DevRunParams{RunID: in.RunID}
	switch in.Action {
	case screensTerminals:
		var res protocol.DevTerminalListResult
		if err := c.read(ctx, protocol.MethodDevTerminalList, protocol.DevTerminalListParams{DevRunParams: run}, &res); err != nil {
			return "", nil, err
		}
		rows := make([]map[string]any, 0, len(res.Terminals))
		for _, t := range res.Terminals {
			rows = append(rows, map[string]any{"terminal_id": t.TerminalID, "started_by": t.StartedBy, "cols": t.Cols, "rows": t.Rows,
				"process": t.Process, "untrusted": map[string]any{"name": clip(t.Name, 80)}})
		}
		return fmt.Sprintf("%d terminals in session %s.", len(rows), in.RunID), map[string]any{"run_id": in.RunID, "terminals": rows}, nil
	case screensOutput, screensScreen, screensWait:
		target, err := terminalTarget(ctx, c, in)
		if err != nil {
			return "", nil, err
		}
		return readTerminal(ctx, c, in, target)
	case screensControl:
		surface, err := controlSurface(ctx, c, in)
		if err != nil {
			return "", nil, err
		}
		var res protocol.DevControlStatusResult
		if err := c.read(ctx, protocol.MethodDevControlStatus, protocol.DevControlStatusParams{DevRunParams: run, Surface: surface}, &res); err != nil {
			return "", nil, err
		}
		out := map[string]any{"run_id": in.RunID, "surface": map[string]any{"kind": surface.Kind, "id": surface.ID}, "controller": nil}
		if res.Controller == nil {
			return fmt.Sprintf("Nobody controls the %s.", surface.Kind), out, nil
		}
		ctl := res.Controller
		out["controller"] = map[string]any{"kind": ctl.Kind, "member_id": ctl.MemberID, "run_id": ctl.RunID, "connected": ctl.Connected,
			"acquired_at": ctl.AcquiredAt, "expires_at": ctl.ExpiresAt}
		return fmt.Sprintf("The %s is controlled by %s.", surface.Kind, ctl.Kind), out, nil
	case screensPorts:
		var res protocol.DevPortListResult
		if err := c.read(ctx, protocol.MethodDevPortList, protocol.DevPortListParams{DevRunParams: run}, &res); err != nil {
			return "", nil, err
		}
		rows := make([]map[string]any, 0, len(res.Ports))
		for _, p := range res.Ports {
			rows = append(rows, map[string]any{"port": p.Port, "address": p.Address, "untrusted": map[string]any{"process": clip(p.Process, 80)}})
		}
		return fmt.Sprintf("%d listening ports in session %s.", len(rows), in.RunID), map[string]any{"run_id": in.RunID, "ports": rows}, nil
	case screensBrowser, screensPages, screensConsole, screensNetwork:
		return readBrowser(ctx, c, in)
	}
	return "", nil, invalid("action %q is not one of terminals, output, screen, wait, browser, pages, console, network, control, ports", in.Action)
}

// terminalTarget is in's terminal at its current incarnation, from one
// list of the session's terminals.
func terminalTarget(ctx context.Context, c calls, in screensInput) (protocol.DevTerminalTarget, error) {
	target := protocol.DevTerminalTarget{DevRunParams: protocol.DevRunParams{RunID: in.RunID}, TerminalID: in.TerminalID}
	if in.TerminalID == "" {
		return target, invalid("%s needs terminal_id; action terminals lists them", in.Action)
	}
	var res protocol.DevTerminalListResult
	if err := c.read(ctx, protocol.MethodDevTerminalList, protocol.DevTerminalListParams{DevRunParams: target.DevRunParams}, &res); err != nil {
		return target, err
	}
	for _, t := range res.Terminals {
		if t.TerminalID == in.TerminalID {
			target.Incarnation = t.Incarnation
			return target, nil
		}
	}
	return target, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("session %s has no terminal %s; action terminals lists them", in.RunID, in.TerminalID)}
}

func readTerminal(ctx context.Context, c calls, in screensInput, target protocol.DevTerminalTarget) (string, any, error) {
	out := map[string]any{"run_id": in.RunID, "terminal_id": in.TerminalID}
	switch in.Action {
	case screensOutput:
		params := protocol.DevTerminalOutputParams{DevTerminalTarget: target, MaxBytes: maxText}
		if in.After != "" {
			after, err := outputCursor(in.After)
			if err != nil {
				return "", nil, err
			}
			params.After = &after
		}
		var res protocol.DevTerminalOutputResult
		if err := c.read(ctx, protocol.MethodDevTerminalOutput, params, &res); err != nil {
			return "", nil, err
		}
		out["next"], out["more"], out["missing_cursor"] = cursorText(res.Next), res.More, res.MissingCursor
		out["untrusted"] = map[string]any{"text": clip(res.Text, maxText)}
		return fmt.Sprintf("Output of terminal %s; call again with after %s for more.", in.TerminalID, cursorText(res.Next)), out, nil
	case screensScreen:
		params := protocol.DevTerminalScreenParams{DevTerminalTarget: target}
		var text strings.Builder
		var res protocol.DevTerminalScreenResult
		skipped, last := false, 0
		for page := range screensPagesMax {
			res = protocol.DevTerminalScreenResult{}
			if err := c.read(ctx, protocol.MethodDevTerminalScreen, params, &res); err != nil {
				return "", nil, err
			}
			if text.Len() > 0 && res.ColumnOffset == 0 {
				text.WriteByte('\n')
			}
			text.WriteString(res.Text)
			// The newest output ends on the cursor's row, or on the last row
			// of a full-screen program's screen.
			last = res.Cursor.Y
			if res.Alternate {
				last = int(res.Terminal.Rows) - 1
			}
			if res.NextRow == nil || *res.NextRow > last {
				break
			}
			params.RowOffset, params.ColumnOffset, params.ExpectedScreenRevision = *res.NextRow, res.NextColumn, res.ScreenRevision
			if from := last + 1 - (screensPagesMax-1)*protocol.MaxDevScreenCells/max(int(res.Terminal.Cols), 1); page == 0 && from > params.RowOffset {
				params.RowOffset, params.ColumnOffset, skipped = from, 0, true
				text.Reset()
			}
		}
		screen := []rune(strings.TrimRight(text.String(), " \n"))
		out["cols"], out["rows"], out["cursor"], out["screen_revision"], out["alternate"] = res.Terminal.Cols, res.Terminal.Rows, res.Cursor, res.ScreenRevision, res.Alternate
		out["truncated"] = skipped || (res.NextRow != nil && *res.NextRow <= last) || len(screen) > maxText
		if len(screen) > maxText {
			screen = append([]rune("…"), screen[len(screen)-maxText:]...)
		}
		out["untrusted"] = map[string]any{"text": string(screen)}
		return fmt.Sprintf("Screen of terminal %s at revision %d.", in.TerminalID, res.ScreenRevision), out, nil
	}
	params := protocol.DevTerminalWaitParams{DevTerminalTarget: target, TimeoutMS: in.TimeoutMS}
	switch {
	case strings.Contains(in.After, ":"):
		after, err := outputCursor(in.After)
		if err != nil {
			return "", nil, err
		}
		params.AfterOutput = &after
	case in.After != "":
		revision, err := strconv.ParseUint(in.After, 10, 64)
		if err != nil {
			return "", nil, invalid("after %q is neither an output next nor a screen_revision", in.After)
		}
		params.AfterScreenRevision = revision
	default:
		params.Exit = true
	}
	var res protocol.DevTerminalWaitResult
	if err := c.read(ctx, protocol.MethodDevTerminalWait, params, &res); err != nil {
		return "", nil, err
	}
	out["matched"], out["timed_out"], out["process"] = res.Matched, res.TimedOut, res.Terminal.Process
	out["next"], out["screen_revision"] = cursorText(res.Position), res.ScreenRevision
	if res.TimedOut {
		return fmt.Sprintf("Terminal %s did not change before the wait ended.", in.TerminalID), out, nil
	}
	return fmt.Sprintf("Terminal %s changed.", in.TerminalID), out, nil
}

// controlSurface is the terminal in names, or the browser without one, at
// its current incarnation.
func controlSurface(ctx context.Context, c calls, in screensInput) (protocol.DevSurface, error) {
	if in.TerminalID != "" {
		target, err := terminalTarget(ctx, c, in)
		return protocol.DevSurface{Kind: "terminal", ID: target.TerminalID, Incarnation: target.Incarnation}, err
	}
	status, err := browserStatus(ctx, c, in.RunID)
	return protocol.DevSurface{Kind: "browser", ID: "browser", Incarnation: status.SessionID}, err
}

func browserStatus(ctx context.Context, c calls, runID string) (protocol.DevBrowserStatusResult, error) {
	var res protocol.DevBrowserStatusResult
	err := c.read(ctx, protocol.MethodDevBrowserStatus, protocol.DevBrowserStatusParams{DevRunParams: protocol.DevRunParams{RunID: runID}}, &res)
	return res, err
}

func readBrowser(ctx context.Context, c calls, in screensInput) (string, any, error) {
	status, err := browserStatus(ctx, c, in.RunID)
	if err != nil {
		return "", nil, err
	}
	out := map[string]any{"run_id": in.RunID}
	if in.Action == screensBrowser || status.SessionID == "" {
		out["available"], out["running"], out["state"], out["reason"] = status.Available, status.Running, status.State, status.Reason
		out["selected_page_id"] = status.SelectedPageID
		return fmt.Sprintf("Browser of session %s: %s.", in.RunID, status.State), out, nil
	}
	target := protocol.DevBrowserTarget{DevRunParams: protocol.DevRunParams{RunID: in.RunID}, SessionID: status.SessionID}
	var pages protocol.DevBrowserPagesResult
	if err = c.read(ctx, protocol.MethodDevBrowserPages, protocol.DevBrowserPagesParams{DevBrowserTarget: target}, &pages); err != nil {
		return "", nil, err
	}
	if in.Action == screensPages {
		rows := make([]map[string]any, 0, len(pages.Pages))
		for _, p := range pages.Pages {
			rows = append(rows, map[string]any{"page_id": p.PageID, "width": p.Width, "height": p.Height,
				"untrusted": map[string]any{"url": clip(p.URL, maxText), "title": clip(p.Title, maxText)}})
		}
		out["pages"], out["selected_page_id"] = rows, pages.SelectedPageID
		return fmt.Sprintf("%d pages open in session %s's browser.", len(rows), in.RunID), out, nil
	}
	pageID := in.PageID
	if pageID == "" {
		pageID = pages.SelectedPageID
	}
	page := protocol.DevBrowserPageTarget{DevBrowserTarget: target, PageID: pageID}
	found := false
	for _, p := range pages.Pages {
		if p.PageID == pageID {
			page.PageRevision, found = p.PageRevision, true
		}
	}
	if !found {
		return "", nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("session %s's browser has no page %q; action pages lists them", in.RunID, pageID)}
	}
	var after uint64
	if in.After != "" {
		if after, err = strconv.ParseUint(in.After, 10, 64); err != nil {
			return "", nil, invalid("after %q is not the next of a %s read", in.After, in.Action)
		}
	}
	limit := in.Limit
	if limit <= 0 {
		limit = screensLimit
	}
	out["page_id"] = pageID
	if in.Action == screensConsole {
		var res protocol.DevBrowserConsoleResult
		if err = c.read(ctx, protocol.MethodDevBrowserConsole, protocol.DevBrowserConsoleParams{DevBrowserPageTarget: page, After: after, Limit: limit}, &res); err != nil {
			return "", nil, err
		}
		rows := make([]map[string]any, 0, len(res.Entries))
		for _, e := range res.Entries {
			rows = append(rows, map[string]any{"sequence": e.Sequence, "time": e.Time, "level": e.Level,
				"untrusted": map[string]any{"text": clip(e.Text, maxText), "url": clip(e.URL, maxText)}})
		}
		out["entries"], out["next"], out["missing_cursor"], out["truncated"] = rows, strconv.FormatUint(res.Next, 10), res.MissingCursor, res.Truncated
		return fmt.Sprintf("%d console entries of page %s.", len(rows), pageID), out, nil
	}
	var res protocol.DevBrowserNetworkResult
	if err = c.read(ctx, protocol.MethodDevBrowserNetwork, protocol.DevBrowserNetworkParams{DevBrowserPageTarget: page, After: after, Limit: limit}, &res); err != nil {
		return "", nil, err
	}
	rows := make([]map[string]any, 0, len(res.Entries))
	for _, e := range res.Entries {
		rows = append(rows, map[string]any{"sequence": e.Sequence, "time": e.Time, "method": e.Method, "status": e.Status,
			"untrusted": map[string]any{"url": clip(e.URL, maxText), "failure": clip(e.Failure, maxText)}})
	}
	out["entries"], out["next"], out["missing_cursor"], out["truncated"] = rows, strconv.FormatUint(res.Next, 10), res.MissingCursor, res.Truncated
	return fmt.Sprintf("%d network requests of page %s.", len(rows), pageID), out, nil
}

// cursorText is an output cursor as the after of the next read takes it.
func cursorText(c protocol.DevOutputCursor) string {
	return c.Epoch + ":" + strconv.FormatUint(c.Sequence, 10)
}

func outputCursor(after string) (protocol.DevOutputCursor, error) {
	i := strings.LastIndex(after, ":")
	sequence, err := strconv.ParseUint(after[i+1:], 10, 64)
	if i < 0 || err != nil {
		return protocol.DevOutputCursor{}, invalid("after %q is not the next of an output read", after)
	}
	return protocol.DevOutputCursor{Epoch: after[:i], Sequence: sequence}, nil
}
