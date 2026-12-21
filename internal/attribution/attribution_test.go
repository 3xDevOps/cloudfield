package attribution

import (
	"os"
	"strings"
	"testing"
)

func TestNormalize(t *testing.T) {
	tests := []struct {
		in   string
		want string
		ok   bool
	}{
		{"#e6194b", "#e6194b", true},
		{"E6194B", "#e6194b", true},
		{"#AbCdEf", "#abcdef", true},
		{" #3cb44b ", "#3cb44b", true},
		{"", "", false},
		{"#fff", "", false},
		{"#e6194b0", "", false},
		{"#gggggg", "", false},
		{"red", "", false},
		{"##e6194b", "", false},
	}
	for _, tt := range tests {
		got, err := Normalize(tt.in)
		if tt.ok != (err == nil) {
			t.Errorf("Normalize(%q) err = %v, want ok=%v", tt.in, err, tt.ok)
			continue
		}
		if got != tt.want {
			t.Errorf("Normalize(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestANSIAndSprint(t *testing.T) {
	if got := ANSI("#ff0000"); got != "\x1b[38;2;255;0;0m" {
		t.Errorf("ANSI(#ff0000) = %q", got)
	}
	for _, bad := range []string{"", "#fff", "zzzzzz", "#zzzzzz"} {
		if got := ANSI(bad); got != "" {
			t.Errorf("ANSI(%q) = %q, want empty", bad, got)
		}
		if got := Sprint(bad, "ada"); got != "ada" {
			t.Errorf("Sprint(%q) = %q, want passthrough", bad, got)
		}
	}
	want := "\x1b[38;2;255;0;0mada\x1b[0m"
	if got := Sprint("#ff0000", "ada"); got != want {
		t.Errorf("Sprint = %q, want %q", got, want)
	}
}

func TestColorAllowed(t *testing.T) {
	for _, tc := range []struct {
		terminal      bool
		noColor, term string
		want          bool
	}{
		{true, "", "xterm-256color", true},
		{true, "", "", true},
		{false, "", "xterm-256color", false},
		{true, "1", "xterm-256color", false},
		{true, "", "dumb", false},
	} {
		if got := colorAllowed(tc.terminal, tc.noColor, tc.term); got != tc.want {
			t.Errorf("colorAllowed(%v, NO_COLOR=%q, TERM=%q) = %v, want %v", tc.terminal, tc.noColor, tc.term, got, tc.want)
		}
	}
}

func TestColorsForAPipeOrBufferIsPlain(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close() //nolint:errcheck // test pipe
	defer w.Close() //nolint:errcheck // test pipe
	for _, c := range []Colors{ColorsFor(w), ColorsFor(&strings.Builder{})} {
		if got := c.Cmd("cfd login") + c.Done("Done:") + c.Warn("expires") + c.Dim("note") + c.Member("#ff0000", "ada"); got != "cfd loginDone:expiresnoteada" {
			t.Errorf("plain stream got %q", got)
		}
	}
	on := Colors{on: true}
	if got := on.Cmd("cfd login"); got != "\x1b[1m\x1b[38;2;245;130;49mcfd login\x1b[0m" {
		t.Errorf("Cmd = %q", got)
	}
	if got := on.Warn("expires"); got != "\x1b[33mexpires\x1b[0m" {
		t.Errorf("Warn = %q", got)
	}
}
