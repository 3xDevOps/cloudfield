package sshd

import (
	"context"
	"encoding/json"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/serverlog"
)

func init() {
	registerMethod(protocol.MethodServerLogTail, (*Server).serverLogTail)
}

// LogReader reads the newest lines of the server's own log.
type LogReader interface {
	Tail(q serverlog.Query) protocol.ServerLogTailResult
}

// serverLogTail is for super admins only: the log interleaves every
// member's sessions, workspaces, devices and addresses.
func (s *Server) serverLogTail(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	if perr := s.requireSuperAdmin(ctx, member, protocol.MethodServerLogTail); perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.ServerLogTailParams](params)
	if perr != nil {
		return nil, perr
	}
	q := serverlog.Query{Limit: p.Limit, Grep: p.Grep}
	switch {
	case q.Limit == 0:
		q.Limit = 200
	case q.Limit < 0 || q.Limit > 500:
		return nil, invalidParams("server.log.tail: limit must be 1 to 500")
	}
	if len(p.Grep) > 200 {
		return nil, invalidParams("server.log.tail: grep must be at most 200 bytes")
	}
	if p.Level != "" {
		level, err := serverlog.ParseLevel(p.Level)
		if err != nil {
			return nil, invalidParams("server.log.tail: " + err.Error())
		}
		q.Level = level
	}
	if p.SinceMS > 0 {
		q.Since = time.UnixMilli(p.SinceMS)
	}
	if s.cfg.Services.Log == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "server.log.tail: this server keeps no log in memory"}
	}
	return s.cfg.Services.Log.Tail(q), nil
}
