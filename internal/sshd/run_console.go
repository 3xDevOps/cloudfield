package sshd

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"unicode"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	registerGuarded(protocol.MethodRunConsole, permissions.View, runTarget, (*Server).runConsole)
}

type interruptionReader interface {
	LastInterruption(domain.RunID, bool) *protocol.Interruption
	RunConsole(domain.RunID) ([]byte, error)
}

// The budget gate admits launches, not reads. Keep the scheduler's
// optional diagnostics available through both forms of the gate.
func (g budgetGate) interruptionReader() interruptionReader {
	reader, _ := g.RunController.(interruptionReader)
	return reader
}

func (s *Server) interruptions() interruptionReader {
	if gate, ok := s.cfg.Runs.(interface{ interruptionReader() interruptionReader }); ok {
		return gate.interruptionReader()
	}
	reader, _ := s.cfg.Runs.(interruptionReader)
	return reader
}

func (s *Server) lastInterruption(ctx context.Context, member domain.MemberID, run *domain.Run) *protocol.Interruption {
	reader := s.interruptions()
	if reader == nil || !signInsInPerson(ctx) || s.transcriptRefusal(ctx, member, run.ID) != nil {
		return nil
	}
	return reader.LastInterruption(run.ID, run.MemberID == member && run.Machine == "")
}

// A serial console can include output unrelated to the agent. Only the
// session owner in person can read it, even on a shared workspace.
func (s *Server) runConsole(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	id, perr := runIDParams(params)
	if perr != nil {
		return nil, perr
	}
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return nil, rpcError(err)
	}
	if run.MemberID != member || !signInsInPerson(ctx) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "Only the session owner can read its VM console from their own CLI."}
	}
	if perr := s.transcriptRefusal(ctx, member, run.ID); perr != nil {
		return nil, perr
	}
	reader := s.interruptions()
	if reader == nil || run.Machine != "" {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "VM console history is unavailable on this server."}
	}
	data, err := reader.RunConsole(run.ID)
	if os.IsNotExist(err) {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "No console from a stopped VM is available for this session. Consoles expire after seven days."}
	}
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "Could not read this session's VM console."}
	}
	// Output reaches a member's terminal as plain text, never as escape
	// sequences, cursor moves or bidirectional overrides from the guest.
	text := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || unicode.IsPrint(r) {
			return r
		}
		return -1
	}, strings.ToValidUTF8(string(data), "?"))
	return protocol.RunConsoleResult{Text: text}, nil
}
