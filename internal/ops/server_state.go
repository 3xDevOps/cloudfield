package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type serverStateInput struct {
	Action      string `json:"action"`
	RunID       string `json:"run_id,omitempty" jsonschema:"for held"`
	WorkspaceID string `json:"workspace_id,omitempty" jsonschema:"for cost and budget"`
	Limit       int    `json:"limit,omitempty" jsonschema:"audit rows, default and most 50; log lines, 1 to 500, default 200"`
	Level       string `json:"level,omitempty" jsonschema:"for log: lowest level; default info"`
	Grep        string `json:"grep,omitempty" jsonschema:"for log: only lines holding this text, at most 200 bytes"`
	SinceMS     int64  `json:"since_ms,omitempty" jsonschema:"for log: only lines at or after this Unix time in milliseconds"`
}

const (
	maxAuditRows      = 50
	maxLoadContainers = 10
)

// serverStateMethods is the method each action of cloudfield_server_state
// reads, but for load, which summarizes system.stats, version and log.
var serverStateMethods = map[string]string{
	"disk":     protocol.MethodServerDisk,
	"capacity": protocol.MethodServerCapacity,
	"held":     protocol.MethodRunHeld,
	"hosts":    protocol.MethodHostList,
	"edge":     protocol.MethodServerEdge,
	"sysbox":   protocol.MethodServerSysboxStatus,
	"cost":     protocol.MethodCostReport,
	"budget":   protocol.MethodBudgetGet,
	"audit":    protocol.MethodAuditList,
}

var serverStateOps = []Op{
	opOf("cloudfield_server_state", "Read server state", "", true, "",
		"Use this when the user asks whether the server is full, slow or current: version, disk, capacity, load, held (a session's CPU wait, run_id), "+
			"hosts, edge, sysbox, cost or budget (workspace_id), audit (their history), or log (the server's own log, super admins only)."+untrustedRule, serverState).
		enum("action", "version", "disk", "capacity", "load", "held", "hosts", "edge", "sysbox", "cost", "budget", "audit", "log").
		enum("level", "debug", "info", "warn", "error").
		offer(TierRead).behindAccess().
		calling(protocol.MethodServerUpdateStatus, protocol.MethodServerDisk, protocol.MethodServerCapacity, protocol.MethodSystemStats,
			protocol.MethodRunHeld, protocol.MethodHostList, protocol.MethodServerEdge, protocol.MethodServerSysboxStatus,
			protocol.MethodCostReport, protocol.MethodBudgetGet, protocol.MethodAuditList, protocol.MethodServerLogTail),
}

func serverState(ctx context.Context, c calls, in serverStateInput) (string, any, error) {
	if in.Action == "load" {
		var stats protocol.SystemStatsResult
		if err := c.read(ctx, protocol.MethodSystemStats, protocol.SystemStatsParams{}, &stats); err != nil {
			return "", nil, err
		}
		return "", summarizeLoad(stats), nil
	}
	if in.Action == "version" {
		return versionState(ctx, c)
	}
	if in.Action == "log" {
		return serverLog(ctx, c, protocol.ServerLogTailParams{Limit: in.Limit, Level: in.Level, Grep: in.Grep, SinceMS: in.SinceMS})
	}
	var params any
	switch in.Action {
	case "held":
		params = protocol.RunIDParams{RunID: in.RunID}
	case "cost":
		params = protocol.CostReportParams{WorkspaceID: in.WorkspaceID}
	case "budget":
		params = protocol.BudgetGetParams{WorkspaceID: in.WorkspaceID}
	case "audit":
		params = protocol.AuditListParams{Limit: min(max(in.Limit, 0), maxAuditRows)}
	}
	var out json.RawMessage
	if err := c.read(ctx, serverStateMethods[in.Action], params, &out); err != nil {
		return "", nil, err
	}
	return "", map[string]any{in.Action: out}, nil
}

// versionState is server.update_status with the newest release's notes,
// whose text, unsigned, goes under untrusted.
func versionState(ctx context.Context, c calls) (string, any, error) {
	var status map[string]any
	if err := c.read(ctx, protocol.MethodServerUpdateStatus, protocol.ServerUpdateStatusParams{Notes: true}, &status); err != nil {
		return "", nil, err
	}
	out := map[string]any{"version": status}
	if notes, ok := status["notes"].(map[string]any); ok && notes["text"] != nil {
		out["untrusted"] = map[string]any{"release_notes": notes["text"]}
		delete(notes, "text")
	}
	return "", out, nil
}

// span is the least, mean and greatest of a measure over the samples.
type span struct {
	Min float64 `json:"min"`
	Avg float64 `json:"avg"`
	Max float64 `json:"max"`
}

func spanOf(samples []protocol.SystemHostSample, measure func(protocol.SystemHostSample) (float64, bool)) *span {
	var s *span
	var sum float64
	var n int
	for _, sample := range samples {
		v, ok := measure(sample)
		if !ok {
			continue
		}
		if s == nil {
			s = &span{Min: v, Max: v}
		}
		s.Min, s.Max = min(s.Min, v), max(s.Max, v)
		sum += v
		n++
	}
	if s != nil {
		s.Avg = sum / float64(n)
	}
	return s
}

func pressure(p func(protocol.SystemHostSample) *float64) func(protocol.SystemHostSample) (float64, bool) {
	return func(s protocol.SystemHostSample) (float64, bool) {
		if v := p(s); v != nil {
			return *v, true
		}
		return 0, false
	}
}

// summarizeLoad is system.stats as the assistant reads it: the latest
// sample and the retained hour's spans, never the samples, and the busiest
// containers, whose titles go under untrusted.
func summarizeLoad(stats protocol.SystemStatsResult) map[string]any {
	load := map[string]any{"host": stats.Host, "sample_count": len(stats.Samples)}
	if stats.HostError != "" {
		load["host_error"] = stats.HostError
	}
	if n := len(stats.Samples); n > 0 {
		load["latest"] = stats.Samples[n-1]
		spans := map[string]*span{
			"load1":                  spanOf(stats.Samples, func(s protocol.SystemHostSample) (float64, bool) { return s.Load1, true }),
			"cpu_percent":            spanOf(stats.Samples, func(s protocol.SystemHostSample) (float64, bool) { return s.CPUUser + s.CPUSystem, true }),
			"memory_available_bytes": spanOf(stats.Samples, func(s protocol.SystemHostSample) (float64, bool) { return float64(s.MemoryAvailableBytes), true }),
			"pressure_cpu":           spanOf(stats.Samples, pressure(func(s protocol.SystemHostSample) *float64 { return s.PressureCPU })),
			"pressure_memory":        spanOf(stats.Samples, pressure(func(s protocol.SystemHostSample) *float64 { return s.PressureMemory })),
			"pressure_io":            spanOf(stats.Samples, pressure(func(s protocol.SystemHostSample) *float64 { return s.PressureIO })),
		}
		maps.DeleteFunc(spans, func(_ string, s *span) bool { return s == nil })
		load["last_hour"] = spans
	}
	containers := stats.Containers[:min(len(stats.Containers), maxLoadContainers)]
	titles := map[string]string{}
	busiest := make([]protocol.SystemContainer, 0, len(containers))
	for _, ctr := range containers {
		if ctr.Title != "" {
			titles[ctr.OwnerID] = clip(ctr.Title, maxText)
		}
		ctr.Title = ""
		busiest = append(busiest, ctr)
	}
	load["containers"] = busiest
	if stats.ContainersError != "" {
		load["containers_error"] = stats.ContainersError
	}
	if stats.Others != nil {
		load["others"] = stats.Others
	}
	out := map[string]any{"load": load}
	if len(titles) > 0 {
		out["untrusted"] = map[string]any{"container_titles": titles}
	}
	return out
}

// serverLog is server.log.tail, whose lines quote agents, GitHub and
// command output, so they go under untrusted.
func serverLog(ctx context.Context, c calls, params protocol.ServerLogTailParams) (string, any, error) {
	var res protocol.ServerLogTailResult
	if err := c.read(ctx, protocol.MethodServerLogTail, params, &res); err != nil {
		return "", nil, err
	}
	summary := fmt.Sprintf("%d log lines; the server kept lines from %s", len(res.Lines), res.StartedAt.UTC().Format(time.RFC3339))
	if res.DroppedBefore > 0 {
		summary += fmt.Sprintf(" and has dropped %d older ones", res.DroppedBefore)
	}
	return summary, map[string]any{"log": map[string]any{"started_at": res.StartedAt, "dropped_before": res.DroppedBefore},
		"untrusted": map[string]any{"log_lines": res.Lines}}, nil
}
