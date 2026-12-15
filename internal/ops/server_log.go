package ops

import (
	"context"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

var serverLogOps = []Op{
	opOf("aether_server_log", "Read the server log", "", true, "",
		"Use this when a super admin asks what the server itself logged, such as why a session failed to start: the newest lines of this server process, oldest first, with values under keys not on its allow-list, paths, addresses and known secret shapes redacted. Other members are refused."+untrustedRule, serverLog).
		enum("level", "debug", "info", "warn", "error").
		offer(TierRead).behindAccess().calling(protocol.MethodServerLogTail),
}

type serverLogInput struct {
	Limit   int    `json:"limit,omitempty" jsonschema:"lines, 1 to 500; default 200"`
	Level   string `json:"level,omitempty" jsonschema:"lowest level; default info"`
	Grep    string `json:"grep,omitempty" jsonschema:"only lines holding this text, at most 200 bytes"`
	SinceMS int64  `json:"since_ms,omitempty" jsonschema:"only lines at or after this Unix time in milliseconds"`
}

// Log lines quote agents, GitHub and command output, so they sit under
// untrusted.
type serverLogResult struct {
	StartedAt     time.Time      `json:"started_at"`
	DroppedBefore int64          `json:"dropped_before"`
	Untrusted     serverLogLines `json:"untrusted"`
}

type serverLogLines struct {
	Lines []protocol.ServerLogLine `json:"lines"`
}

func serverLog(ctx context.Context, c calls, in serverLogInput) (string, any, error) {
	var res protocol.ServerLogTailResult
	if err := c.read(ctx, protocol.MethodServerLogTail, protocol.ServerLogTailParams(in), &res); err != nil {
		return "", nil, err
	}
	summary := fmt.Sprintf("%d log lines; the server kept lines from %s", len(res.Lines), res.StartedAt.UTC().Format(time.RFC3339))
	if res.DroppedBefore > 0 {
		summary += fmt.Sprintf(" and has dropped %d older ones", res.DroppedBefore)
	}
	return summary, serverLogResult{StartedAt: res.StartedAt, DroppedBefore: res.DroppedBefore,
		Untrusted: serverLogLines{Lines: res.Lines}}, nil
}
