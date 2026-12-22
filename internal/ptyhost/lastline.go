package ptyhost

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

const lastLineBytes = 16 << 10

// controlSequence matches what a terminal takes as control: a CSI sequence, a
// control string and an escape, each complete or cut short by the end.
var controlSequence = regexp.MustCompile(`(?:\x1b\[|\x{9b})[0-?]*[ -/]*[@-~]?` +
	`|(?:\x1b\]|\x{9d})[^\x07\x18\x1a\x1b\x{9c}]*(?:\x07|\x1b\\|\x{9c})?` +
	`|(?:\x1b[PX^_]|[\x{90}\x{98}\x{9e}\x{9f}])[^\x18\x1a\x1b\x{9c}]*(?:\x1b\\|\x{9c})?` +
	`|\x1b[ -/]*[0-~]?`)

// LastLine returns the last non-empty line of a run's agent terminal as a
// terminal renders it, or "" when nothing was recorded. A live session gets up
// to wait to end first: the PTY can still be draining after the container
// exited.
func (h *Host) LastLine(ctx context.Context, run domain.RunID, wait time.Duration) (string, error) {
	if err := validateRunID(run); err != nil {
		return "", fmt.Errorf("%w: %q", err, run)
	}
	key := RunSession(run)
	if s := h.lookup(key); s != nil {
		if err := s.awaitFinish(ctx, wait); err != nil {
			return "", err
		}
	}
	path := h.transcriptPath(key)
	data, err := readRecentCast(path, lastLineBytes)
	if err != nil {
		return "", err
	}
	header, err := newestCastHeader(path)
	if err != nil {
		return "", err
	}
	return renderLastLine(data, header.Width, header.Height)
}

func (s *session) awaitFinish(ctx context.Context, wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-s.done:
	case <-timer.C:
		return s.flushLiveTranscript()
	case <-ctx.Done():
		return ctx.Err()
	}
	s.mu.Lock()
	finished := s.finishDone
	s.mu.Unlock()
	if finished == nil {
		return nil
	}
	select {
	case <-finished:
	case <-timer.C:
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

func renderLastLine(data []byte, cols, rows uint) (string, error) {
	screen, err := newTerminalScreen(cols, rows)
	if err != nil {
		return "", err
	}
	defer screen.dispose()
	screen.work = "read the last line"
	screen.write(data)
	line := ""
	if screen.term != nil {
		screen.guard(func() { line = screen.lastLine() })
	}
	if screen.term == nil {
		line = plainLastLine(data)
	}
	return line, nil
}

func (s *terminalScreen) lastLine() string {
	buf, cols := s.term.Buffer(), int(s.cols)
	for y := buf.Lines.Length() - 1; y >= 0; y-- {
		line := buf.Lines.Get(y)
		if line == nil {
			continue
		}
		text := line.TranslateToString(true, 0, cols)
		for line.IsWrapped && y > 0 {
			y--
			line = buf.Lines.Get(y)
			if line == nil {
				break
			}
			text = line.TranslateToString(false, 0, cols) + text
		}
		if text = strings.TrimSpace(text); text != "" {
			return text
		}
	}
	return ""
}

// plainLastLine returns the last non-empty line of data without its control
// sequences.
func plainLastLine(data []byte) string {
	text := controlSequence.ReplaceAllString(strings.ToValidUTF8(string(data), ""), "")
	lines := strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == '\r' })
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, lines[i])
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}
