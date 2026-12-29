package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

func init() {
	registerMethod(protocol.MethodServerRunLimits, (*Server).serverRunLimits)
	registerMethod(protocol.MethodServerLiveSessionLimit, (*Server).serverLiveSessionLimit)
}

func (s *Server) sessionBoot() operator.BootCeilings {
	return s.cfg.Operator.SessionBoot(s.cfg.SessionVMs)
}

// grantedLimits is what a launch that asked for limits of its own gets: at
// most what a session with none gets, field by field, unless a super admin
// launches it. An unset field stays unset. A waiting launch keeps what it
// was given when it was accepted; one stored before that was recorded is
// held to the server's limits now.
func (s *Server) grantedLimits(ctx context.Context, member domain.MemberID, attempt *launchAttempt, asked *protocol.RunLimits) (domain.RunLimits, error) {
	if attempt != nil && attempt.intent.Limits != nil {
		return s.sessionBoot().Clamp(*attempt.intent.Limits), nil
	}
	if asked == nil {
		return domain.RunLimits{}, nil
	}
	if s.superAdmin(ctx, member) && !s.cfg.Operator.Current().Managed {
		return s.sessionBoot().Clamp(domain.RunLimits{CPUs: asked.CPUs, MemoryBytes: asked.MemoryBytes, Pids: asked.Pids}), nil
	}
	saved, err := s.cfg.Store.ServerRunLimits(ctx)
	if err != nil {
		return domain.RunLimits{}, fmt.Errorf("%s: read the server's session limits: %w", protocol.MethodRunLaunch, err)
	}
	effective := s.sessionBoot().Resolve(s.cfg.RunLimits, saved, domain.RunLimits{})
	return domain.RunLimits{
		CPUs:        min(asked.CPUs, effective.CPUs),
		MemoryBytes: min(asked.MemoryBytes, effective.MemoryBytes),
		Pids:        min(asked.Pids, effective.Pids),
	}, nil
}

// limitsReceipt is a launch result's limits: what the launch's own limits
// were held to, and what it asked for when that is more.
func limitsReceipt(given domain.RunLimits, asked *protocol.RunLimits) (limits, limitsAsked *protocol.RunLimits) {
	wire := protocol.RunLimits{CPUs: given.CPUs, MemoryBytes: given.MemoryBytes, Pids: given.Pids}
	if wire != (protocol.RunLimits{}) {
		limits = &wire
	}
	if asked != nil && *asked != wire {
		limitsAsked = asked
	}
	return limits, limitsAsked
}

// limitsTexts names the fields a and b set. Memory is in GiB to two
// decimals, or as many more as it takes for unequal memory to read unequal.
func limitsTexts(a, b domain.RunLimits) (string, string) {
	decimals := 2
	gib := func(bytes int64) string {
		return strings.TrimRight(strings.TrimRight(strconv.FormatFloat(float64(bytes)/(1<<30), 'f', decimals, 64), "0"), ".")
	}
	for float64(a.MemoryBytes) != float64(b.MemoryBytes) && gib(a.MemoryBytes) == gib(b.MemoryBytes) {
		decimals++
	}
	text := func(l domain.RunLimits) string {
		var parts []string
		if l.CPUs == 1 {
			parts = append(parts, "1 CPU")
		} else if l.CPUs > 0 {
			parts = append(parts, strconv.FormatFloat(l.CPUs, 'f', -1, 64)+" CPUs")
		}
		if l.MemoryBytes > 0 {
			parts = append(parts, gib(l.MemoryBytes)+" GiB memory")
		}
		if l.Pids > 0 {
			parts = append(parts, strconv.FormatInt(l.Pids, 10)+" processes")
		}
		return strings.Join(parts, ", ")
	}
	return text(a), text(b)
}

func (s *Server) serverRunLimits(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.ServerRunLimitsParams](raw)
	if perr != nil {
		return nil, perr
	}
	var (
		limits domain.RunLimits
		err    error
	)
	if p.CPUs != nil || p.MemoryBytes != nil || p.Pids != nil {
		if s.cfg.Operator.Current().Managed {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "session limits set by your operator"}
		}
		if perr := s.requireSuperAdmin(ctx, member, protocol.MethodServerRunLimits); perr != nil {
			return nil, perr
		}
		var cpus float64
		var memory, pids int64
		if p.CPUs != nil {
			cpus = *p.CPUs
		}
		if p.MemoryBytes != nil {
			memory = *p.MemoryBytes
		}
		if p.Pids != nil {
			pids = *p.Pids
		}
		if err = scheduler.ValidateRunBudgets(cpus, memory, pids); err != nil {
			return nil, invalidParams(err.Error())
		}
		requested := domain.RunLimits{CPUs: cpus, MemoryBytes: memory, Pids: pids}
		if s.cfg.Operator.ClampRun(requested) != requested {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "session limits set by your operator"}
		}
		limits, err = s.cfg.Store.UpdateServerRunLimits(ctx, member, p.CPUs, p.MemoryBytes, p.Pids)
	} else {
		limits, err = s.cfg.Store.ServerRunLimits(ctx)
	}
	if err != nil {
		return nil, rpcError(err)
	}
	boot := s.sessionBoot()
	auto := boot.Resolve(s.cfg.RunLimits, domain.RunLimits{}, domain.RunLimits{})
	effective := boot.Resolve(s.cfg.RunLimits, limits, domain.RunLimits{})
	return protocol.ServerRunLimits{
		Limits:  protocol.RunLimits{CPUs: limits.CPUs, MemoryBytes: limits.MemoryBytes, Pids: limits.Pids},
		Default: protocol.RunLimits{CPUs: auto.CPUs, MemoryBytes: auto.MemoryBytes, Pids: auto.Pids},
		Effective: protocol.RunLimits{
			CPUs:        effective.CPUs,
			MemoryBytes: effective.MemoryBytes,
			Pids:        effective.Pids,
		},
	}, nil
}

func (s *Server) serverLiveSessionLimit(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.ServerLiveSessionLimitParams](raw)
	if perr != nil {
		return nil, perr
	}
	if perr := s.requireSuperAdmin(ctx, member, protocol.MethodServerLiveSessionLimit); perr != nil {
		return nil, perr
	}
	if p.MaxLiveSessionsPerMember != nil {
		if s.cfg.Operator.Current().Managed {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "session limits set by your operator"}
		}
		if *p.MaxLiveSessionsPerMember < 0 {
			return nil, invalidParams(fmt.Sprintf("max_live_sessions_per_member must be 0 (no limit) or more, not %d", *p.MaxLiveSessionsPerMember))
		}
		if err := s.cfg.Store.SetMaxLiveSessionsPerMember(ctx, member, *p.MaxLiveSessionsPerMember); err != nil {
			return nil, rpcError(err)
		}
	}
	limit, err := s.cfg.Store.MaxLiveSessionsPerMember(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	most, err := s.cfg.Store.MostLiveSessionsOfAMember(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.ServerLiveSessionLimit{MaxLiveSessionsPerMember: limit, MostLive: most}, nil
}
