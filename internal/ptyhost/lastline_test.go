package ptyhost

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestLastLineRendersTheFinalOutputOfAnEndedSession(t *testing.T) {
	h, _ := newTestHost(t)
	run := domain.RunID("run-last-line")
	att := newFakeAtt()
	if err := h.StartSession(context.Background(), RunSession(run), att); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	long := strings.Repeat("x", 100)
	att.writeOutput(t, "working\r\nprogress 10%\rprogress 99%\r\n")
	att.writeOutput(t, "\x1b[31mError: "+long+"\x1b[0m\r\n\r\n   \r\n")
	_ = att.outW.Close()

	got, err := h.LastLine(context.Background(), run, 5*time.Second)
	if err != nil {
		t.Fatalf("LastLine: %v", err)
	}
	if want := "Error: " + long; got != want {
		t.Fatalf("LastLine = %q, want %q", got, want)
	}
}

func TestLastLineWithoutATranscript(t *testing.T) {
	h, _ := newTestHost(t)
	if _, err := h.LastLine(context.Background(), "run-never-started", time.Second); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("LastLine for a session that recorded nothing = %v, want os.ErrNotExist", err)
	}
}

func TestPlainLastLineControls(t *testing.T) {
	for _, tc := range []struct{ output, want string }{
		{"failed\r\n\x1b[31", "failed"},
		{"failed\r\n\x1b]0;title", "failed"},
		{"failed\r\n\x1b]0;title\x07", "failed"},
		{"failed\r\n\x1bP1$qpayload", "failed"},
		{"failed\r\n\u009d0;title\u009c", "failed"},
		{"failed\r\n\x1b", "failed"},
		{"failed\u009b0m", "failed"},
		{"\x1b[1;31mfailed\x1b[0m: caf\u00e9 日本\r\n", "failed: caf\u00e9 日本"},
		{"\x1b]8;;https://example.com/\x1b\\link\x1b]8;;\x1b\\", "link"},
		{"\x1b(B\x1b=text\x07", "text"},
		{"10%\r99%\r", "99%"},
		{"\x1b[0m\r\n", ""},
	} {
		if got := plainLastLine([]byte(tc.output)); got != tc.want {
			t.Errorf("plainLastLine(%q) = %q, want %q", tc.output, got, tc.want)
		}
	}
}

func TestRenderTextShowsWhatTheTerminalShows(t *testing.T) {
	t.Parallel()
	for _, test := range []struct{ name, output, want string }{
		{"a redrawn line once", "10%\r50%\r\x1b[32m100%\x1b[0m\r\ndone\r\n", "100%\ndone"},
		{"a wrapped line whole", strings.Repeat("a", 25) + "\r\nb", strings.Repeat("a", 25) + "\nb"},
		{"no window titles", "\x1b]0;npm\aadded 1 package", "added 1 package"},
	} {
		if got := RenderText([]byte(test.output), 20, 4); got != test.want {
			t.Errorf("%s: RenderText(%q) = %q, want %q", test.name, test.output, got, test.want)
		}
	}
}
