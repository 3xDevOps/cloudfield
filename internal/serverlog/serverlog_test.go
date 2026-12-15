package serverlog

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

const token = "ghp_0123456789abcdefghijABCDEFGHIJ012345"

func logger(r *Ring) *slog.Logger {
	return slog.New(r.Handler(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug})))
}

func newest(t *testing.T, r *Ring) map[string]any {
	t.Helper()
	res := r.Tail(Query{Limit: 1, Level: slog.LevelDebug})
	if len(res.Lines) != 1 {
		t.Fatalf("tail = %d lines, want 1", len(res.Lines))
	}
	b, err := json.Marshal(res.Lines[0])
	if err != nil {
		t.Fatal(err)
	}
	var line map[string]any
	if err := json.Unmarshal(b, &line); err != nil {
		t.Fatal(err)
	}
	return line
}

// TestLogRedactsPathsAddressesAndTokens: a kept value and the message keep
// their words, with absolute paths, IP addresses and known secret shapes
// replaced.
func TestLogRedactsPathsAddressesAndTokens(t *testing.T) {
	r := New()
	logger(r).Error("serve: could not read /var/lib/cloudfield/config.json",
		"error", errors.New("open /home/dev/.netrc: dial tcp 10.0.0.5:22 and [fd00::1]:443 with "+token+" via https://user:pw@example.com/x?code=abc"),
		"run", "run-1")
	line := newest(t, r)
	attrs := line["attrs"].(map[string]any)
	msg, kept := line["msg"].(string), attrs["error"].(string)
	for _, raw := range []string{"/var/lib", "/home/dev", "10.0.0.5", "fd00::1", token, "user:pw", "code=abc"} {
		if strings.Contains(msg+kept, raw) {
			t.Errorf("%q survives in msg %q, error %q", raw, msg, kept)
		}
	}
	if msg != "serve: could not read <path>" {
		t.Errorf("msg = %q", msg)
	}
	for _, want := range []string{"open <path>: dial tcp <address>:22 and [<address>]:443 with [secret]", "https://example.com/x"} {
		if !strings.Contains(kept, want) {
			t.Errorf("error = %q, want it to hold %q", kept, want)
		}
	}
	if attrs["run"] != "run-1" {
		t.Errorf("run = %v, want run-1", attrs["run"])
	}
}

// TestLogRedactsAPathWithSpaces: an absolute path whose directories hold
// spaces reads <path> as a whole.
func TestLogRedactsAPathWithSpaces(t *testing.T) {
	r := New()
	logger(r).Error("save failed", "error", errors.New("open /srv/team share/acme api/notes.txt: no such file or directory"))
	if kept := newest(t, r)["attrs"].(map[string]any)["error"]; kept != "open <path>: no such file or directory" {
		t.Errorf("error = %q", kept)
	}
}

// TestLogRedactsEveryKeyNotOnTheAllowList: a string under a key not on the
// allow-list is [redacted], whether logged with the record, before it or
// in a group; numbers, booleans and durations are kept. The setup script
// record carries the keys the runtime logs it with.
func TestLogRedactsEveryKeyNotOnTheAllowList(t *testing.T) {
	r := New()
	script := "#!/bin/sh\nexport PASSWORD=hunter2\n./setup"
	logger(r).With("output", "hunter2").Warn("runtime: setup script exited nonzero",
		"container", "c1", "working_dir", "/srv/x", "script", script, "exit_code", 3)
	attrs := newest(t, r)["attrs"].(map[string]any)
	for _, key := range []string{"output", "working_dir", "script"} {
		if attrs[key] != redacted {
			t.Errorf("%s = %v, want %s", key, attrs[key], redacted)
		}
	}
	if attrs["container"] != "c1" || attrs["exit_code"] != float64(3) {
		t.Errorf("container, exit_code = %v, %v", attrs["container"], attrs["exit_code"])
	}
	logger(r).WithGroup("g").Warn("grouped", "path", "/srv/x", "client_ip", "192.0.2.7", "run", "run-1",
		"exit", 3, "ok", true, "took", 2*time.Second, slog.Any("detail", errors.New("hunter2")))
	attrs = newest(t, r)["attrs"].(map[string]any)
	for _, key := range []string{"g.path", "g.client_ip", "g.run", "g.detail"} {
		if attrs[key] != redacted {
			t.Errorf("%s = %v, want %s", key, attrs[key], redacted)
		}
	}
	if attrs["g.exit"] != float64(3) || attrs["g.ok"] != true || attrs["g.took"] != "2s" {
		t.Errorf("exit, ok, took = %v, %v, %v", attrs["g.exit"], attrs["g.ok"], attrs["g.took"])
	}
}

// TestLogRingNeverHoldsAnUnredactedValue: what the ring stores, not only
// what Tail returns, holds no secret, path or address of any record, and
// every string is at most 300 runes.
func TestLogRingNeverHoldsAnUnredactedValue(t *testing.T) {
	r := New()
	l := logger(r)
	long := strings.Repeat("é", 1000)
	for _, key := range []string{"error", "run", "script", "message", "text"} {
		l.Info("value under "+key, key, "password=hunter2 /etc/shadow 10.0.0.5 "+token+" "+long)
		l.Info("error under "+key, slog.Any(key, errors.New("password=hunter2 /etc/shadow 10.0.0.5 "+token)))
	}
	l.Info(long, "run", long)
	l.Info("message holds password=hunter2 /etc/shadow 10.0.0.5 " + token)
	r.mu.Lock()
	stored, err := json.Marshal(r.lines)
	var strs []string
	for _, line := range r.lines {
		strs = append(strs, line.Msg)
		for _, v := range line.Attrs {
			if s, ok := v.(string); ok {
				strs = append(strs, s)
			}
		}
	}
	r.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"hunter2", "/etc/shadow", "10.0.0.5", token} {
		if strings.Contains(string(stored), raw) {
			t.Errorf("the ring holds %q", raw)
		}
	}
	for _, s := range strs {
		if n := len([]rune(s)); n > maxRunes {
			t.Errorf("a stored string has %d runes, want at most %d", n, maxRunes)
		}
	}
}

// TestLogTailNarrowsAndKeepsTheNewest: Tail returns the newest matching
// lines oldest first, by level, grep and time; the ring drops its oldest
// lines past its size and counts them.
func TestLogTailNarrowsAndKeepsTheNewest(t *testing.T) {
	r := New()
	r.maxLines = 3
	l := logger(r)
	l.Info("one", "run", "a")
	l.Error("two", "run", "b")
	l.Debug("three", "run", "a")
	l.Warn("four", "run", "a")
	msgs := func(q Query) []string {
		var got []string
		for _, line := range r.Tail(q).Lines {
			got = append(got, line.Msg)
		}
		return strings.Fields(strings.Join(got, " "))
	}
	if got := msgs(Query{Limit: 10, Level: slog.LevelDebug}); strings.Join(got, " ") != "two three four" {
		t.Errorf("all = %v", got)
	}
	if got := msgs(Query{Limit: 10, Level: slog.LevelWarn}); strings.Join(got, " ") != "two four" {
		t.Errorf("warn and up = %v", got)
	}
	if got := msgs(Query{Limit: 1, Level: slog.LevelDebug, Grep: "a"}); strings.Join(got, " ") != "four" {
		t.Errorf("newest with a = %v", got)
	}
	if got := msgs(Query{Limit: 10, Level: slog.LevelDebug, Grep: "b"}); strings.Join(got, " ") != "two" {
		t.Errorf("with b = %v", got)
	}
	if got := msgs(Query{Limit: 10, Level: slog.LevelDebug, Since: time.Now().Add(time.Hour)}); len(got) != 0 {
		t.Errorf("since an hour ahead = %v", got)
	}
	if res := r.Tail(Query{Limit: 10}); res.DroppedBefore != 1 || res.StartedAt.IsZero() {
		t.Errorf("dropped_before, started_at = %d, %v", res.DroppedBefore, res.StartedAt)
	}
}
