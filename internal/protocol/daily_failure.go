package protocol

import (
	"cmp"
	"encoding/json"
)

// DailyFailure is the failure the reply of a daily write reports while
// the call itself succeeded: its error, as an install that exited
// non-zero or an import whose fetch failed, or the error of the commit or
// push it made. Empty when it did what it was asked.
func DailyFailure(result json.RawMessage) string {
	type failed struct {
		Error string `json:"error"`
	}
	var r struct {
		Error  string `json:"error"`
		Commit failed `json:"commit"`
		Push   failed `json:"push"`
	}
	if json.Unmarshal(result, &r) != nil {
		return ""
	}
	return cmp.Or(r.Error, r.Commit.Error, r.Push.Error)
}
