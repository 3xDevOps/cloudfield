package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

// accessTiers are the methods the assistant reaches only while the
// server's assistant-access option is on, by the bridge, the raw socket or
// an approved card.
var accessTiers = map[string]string{
	protocol.MethodDevTerminalList:   tierRead,
	protocol.MethodDevTerminalOutput: tierRead,
	protocol.MethodDevTerminalScreen: tierRead,
	protocol.MethodDevTerminalWait:   tierRead,
	protocol.MethodDevBrowserStatus:  tierRead,
	protocol.MethodDevBrowserPages:   tierRead,
	protocol.MethodDevBrowserConsole: tierRead,
	protocol.MethodDevBrowserNetwork: tierRead,
	protocol.MethodDevControlStatus:  tierRead,
	protocol.MethodDevPortList:       tierRead,
}

// fields is, per method of accessTiers, its params type and what
// secretscreen.Reply keeps of its reply: the fields the assistant
// receives, and where it names files. A method without an entry returns
// nothing.
var fields = map[string]secretscreen.Shape{
	protocol.MethodDevTerminalList: {Params: protocol.DevTerminalListParams{}, Fields: []string{"terminals"}},
	protocol.MethodDevTerminalOutput: {Params: terminalOutputParams{},
		Fields: []string{"terminal", "start", "next", "position", "text", "missing_cursor", "truncated", "more"}},
	protocol.MethodDevTerminalScreen: {Params: protocol.DevTerminalScreenParams{},
		Fields: []string{"terminal", "position", "screen_revision", "geometry_revision", "alternate", "cursor", "text",
			"row_offset", "column_offset", "next_row", "next_column", "truncated", "protocol_error"}},
	protocol.MethodDevTerminalWait: {Params: terminalWaitParams{},
		Fields: []string{"terminal", "position", "screen_revision", "geometry_revision", "matched", "timed_out", "missing_cursor", "truncated", "protocol_error"}},
	protocol.MethodDevBrowserStatus: {Params: protocol.DevBrowserStatusParams{},
		Fields: []string{"available", "reason", "running", "state", "session_id", "selected_page_id"}},
	protocol.MethodDevBrowserPages: {Params: protocol.DevBrowserPagesParams{},
		Fields: []string{"pages[].session_id", "pages[].page_id", "pages[].page_revision", "pages[].url", "pages[].title", "pages[].width", "pages[].height", "selected_page_id"}},
	protocol.MethodDevBrowserConsole: {Params: protocol.DevBrowserConsoleParams{}, Fields: []string{"entries", "next", "missing_cursor", "truncated"}},
	protocol.MethodDevBrowserNetwork: {Params: protocol.DevBrowserNetworkParams{}, Fields: []string{"entries", "next", "missing_cursor", "truncated"}},
	protocol.MethodDevControlStatus: {Params: protocol.DevControlStatusParams{},
		Fields: []string{"surface", "controller.kind", "controller.member_id", "controller.run_id", "controller.connected", "controller.acquired_at", "controller.expires_at"}},
	protocol.MethodDevPortList: {Params: protocol.DevPortListParams{}, Fields: []string{"ports"}},
}

// terminalOutputParams are protocol.DevTerminalOutputParams without
// format, so raw bytes, which the screen cannot read, are refused.
type terminalOutputParams struct {
	protocol.DevTerminalTarget
	After    *protocol.DevOutputCursor `json:"after,omitempty"`
	MaxBytes int                       `json:"max_bytes,omitempty"`
}

// terminalWaitParams are protocol.DevTerminalWaitParams without contains,
// which the server matches against the unscreened screen.
type terminalWaitParams struct {
	protocol.DevTerminalTarget
	AfterOutput         *protocol.DevOutputCursor `json:"after_output,omitempty"`
	AfterScreenRevision uint64                    `json:"after_screen_revision,omitempty"`
	Exit                bool                      `json:"exit,omitempty"`
	TimeoutMS           int                       `json:"timeout_ms"`
}

// tier is method's tier and whether the socket serves it: tiers always,
// accessTiers only with Access.
func (s *Server) tier(method string) (string, bool) {
	if tier, ok := tiers[method]; ok {
		return tier, true
	}
	tier, ok := accessTiers[method]
	return tier, ok && s.Access
}

// Reachable refuses a method the socket does not serve, as dispatch does,
// for a call that runs outside dispatch, such as an approved card's.
func (s *Server) Reachable(method string) *protocol.Error {
	if _, ok := s.tier(method); ok {
		return nil
	}
	return &protocol.Error{Code: protocol.CodeMethodNotFound, Message: fmt.Sprintf(
		"method not found: %s; allowed methods: %s", method, strings.Join(s.allowedMethods(), ", "))}
}

func (s *Server) allowedMethods() []string {
	names := slices.Collect(maps.Keys(tiers))
	if s.Access {
		names = slices.AppendSeq(names, maps.Keys(accessTiers))
	}
	slices.Sort(names)
	return names
}

func (s *Server) marked(ctx context.Context) bool {
	return s.Marked != nil && s.Marked(ctx)
}

func (s *Server) refuseAccess(method string) *protocol.Error {
	if s.RefuseAccess == nil {
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + " needs a turn the member started"}
	}
	return s.RefuseAccess(method)
}

// accessShape is what the screen keeps of method's reply, for a method of
// accessTiers, which is screened whatever its tier.
func accessShape(method string) (secretscreen.Shape, bool) {
	if _, ok := accessTiers[method]; !ok {
		return secretscreen.Shape{}, false
	}
	return fields[method], true
}

func screenError(method string, err error) *protocol.Error {
	code := protocol.CodeInternal
	switch {
	case errors.Is(err, secretscreen.ErrCredentialFile):
		code = protocol.CodeDenied
	case errors.Is(err, secretscreen.ErrParams):
		code = protocol.CodeInvalidParams
	}
	return &protocol.Error{Code: code, Message: method + ": " + err.Error()}
}

// screenReply is what leaves the socket of a call of accessTiers: its
// result through the screen, or its error through the text rule, without
// the error's data. received reports whether that holds text the call
// returned, which a reply the screen refused does not.
func screenReply(method string, shape secretscreen.Shape, params, result json.RawMessage, rpcErr *protocol.Error) (_ json.RawMessage, _ *protocol.Error, received bool) {
	if rpcErr != nil {
		return nil, &protocol.Error{Code: rpcErr.Code, Message: secretscreen.Text(rpcErr.Message)}, true
	}
	result, err := secretscreen.Reply(shape, params, result)
	if err != nil {
		return nil, screenError(method, err), false
	}
	return result, nil, true
}

// AccessMethodForTest adds method to accessTiers, confirmed or a read, and
// its shape to fields, until restore.
func AccessMethodForTest(method string, confirmed bool, shape secretscreen.Shape) (restore func()) {
	tier := tierRead
	if confirmed {
		tier = tierConfirmed
	}
	accessTiers[method], fields[method] = tier, shape
	return func() {
		delete(accessTiers, method)
		delete(fields, method)
	}
}
