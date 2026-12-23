package ptyhost

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAQueryIsReportedAnsweredOnceItsReplyIsDelivered(t *testing.T) {
	const query, reply = "\x1b[6n", "\x1b[1;1R"
	off := recordedOutputs[0].output
	resume := func(t *testing.T, quiet TerminalSequence, writes ...string) *answeringAtt {
		t.Helper()
		h, err := New(Config{TranscriptDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = h.Close() })
		att := &answeringAtt{fakeAtt: newFakeAtt()}
		t.Cleanup(func() { _ = att.inR.Close(); _ = att.inW.Close(); _ = att.outW.Close() })
		key := RunShellSession("answered", "t1")
		if err := h.ResumeDevelopmentSession(context.Background(), key, att, 120, 30, TerminalPosition{Epoch: "epoch-1"}, quiet, 0); err != nil {
			t.Fatal(err)
		}
		total := 0
		for _, output := range writes {
			att.writeOutput(t, output)
			total += len(output)
		}
		waitFor(t, "the output", func() bool {
			o, err := h.ReadSessionOutput(key, OutputRequest{})
			return err == nil && o.Position.Sequence == TerminalSequence(total)
		})
		if _, err := h.ObserveSession(key); !errors.Is(err, ErrSnapshotUnavailable) {
			t.Fatalf("ObserveSession = %v, want ErrSnapshotUnavailable", err)
		}
		return att
	}

	for _, tc := range []struct {
		name     string
		writes   []string
		answered int
		replies  string
	}{
		{"one write", []string{query + off}, len(query), reply},
		{"a query on either side", []string{query + off + query}, len(query), reply},
		{"text around the query", []string{"\r" + query + "\r" + off}, 1 + len(query), reply},
		{"clear then query", []string{"\x1b[2J" + query + off}, 4 + len(query), reply},
		{"a query in two writes", []string{query[:2], query[2:] + off}, len(query), reply},
		{"a reply in flight", []string{query, query + off}, 2 * len(query), reply + reply},
		{"a color query", []string{"\x1b]4;1;?\x07" + off}, len("\x1b]4;1;?\x07"), "\x1b]4;1;rgb:cdcd/0000/0000\x1b\\"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			att := resume(t, 0, tc.writes...)
			if got := att.answered.Load(); got >= uint64(tc.answered) {
				t.Fatalf("answered position = %d before any reply was read, want under %d", got, tc.answered)
			}
			input := att.captureStdin()
			waitFor(t, "the answered position", func() bool { return att.answered.Load() == uint64(tc.answered) })
			waitFor(t, "the replies", func() bool { return input.String() == tc.replies })

			again := resume(t, TerminalSequence(tc.answered), tc.writes...)
			input = again.captureStdin()
			time.Sleep(50 * time.Millisecond)
			if got := input.String(); got != "" {
				t.Fatalf("replies after a resume = %q, want none", got)
			}
			if got := again.answered.Load(); got != uint64(tc.answered) {
				t.Fatalf("answered position after a resume = %d, want %d", got, tc.answered)
			}
		})
	}
}
