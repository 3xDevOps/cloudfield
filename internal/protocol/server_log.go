package protocol

import "time"

// MethodServerLogTail reads the newest lines of the running server's log,
// redacted as they were written. Super admins only.
const MethodServerLogTail = "server.log.tail"

// ServerLogTailParams narrows server.log.tail. Limit is 1 to 500 lines,
// 200 when zero; Level is the lowest level returned (debug, info, warn or
// error); Grep keeps lines whose redacted text holds it, at most 200
// bytes; SinceMS keeps lines at or after that Unix time in milliseconds.
type ServerLogTailParams struct {
	Limit   int    `json:"limit,omitempty"`
	Level   string `json:"level,omitempty"`
	Grep    string `json:"grep,omitempty"`
	SinceMS int64  `json:"since_ms,omitempty"`
}

// ServerLogTailResult holds the newest matching lines, oldest first, at
// most 32 KiB of them. StartedAt is when this server process began
// keeping lines; DroppedBefore counts the lines it no longer keeps.
type ServerLogTailResult struct {
	Lines         []ServerLogLine `json:"lines"`
	StartedAt     time.Time       `json:"started_at"`
	DroppedBefore int64           `json:"dropped_before"`
}

// ServerLogLine is one record. String attribute values are redacted unless
// their key is on the log's allow-list.
type ServerLogLine struct {
	T     time.Time      `json:"t"`
	Level string         `json:"level"`
	Msg   string         `json:"msg"`
	Attrs map[string]any `json:"attrs,omitempty"`
}
