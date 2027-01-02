package scheduler

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

const (
	// maxInstallTail bounds the text agent.install answers with.
	maxInstallTail = 8 << 10
	// maxInstallOutput is how much of an install's raw output is kept.
	maxInstallOutput = 256 << 10
	// maxInstallRead bounds the output of one agent.install.output.
	maxInstallRead = 64 << 10
	// installNetworkEvery is how often a running install's download is counted.
	installNetworkEvery = 2 * time.Second
)

// installLog is a member's running install, or their last one.
type installLog struct {
	name, command string
	started       time.Time

	mu    sync.Mutex
	phase string
	ended time.Time
	// dropped is how many bytes came before output.
	dropped int64
	output  []byte
	failure string
	// received counts from the bytes at network, the interfaces' total when
	// the command started.
	network, received int64
}

func (l *installLog) enter(phase string) {
	l.mu.Lock()
	l.phase = phase
	l.mu.Unlock()
}

func (l *installLog) finish(at time.Time, code int, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ended = at
	switch {
	case err != nil:
		l.failure = err.Error()
	case code != 0:
		l.failure = InstallExited(code)
	}
}

// InstallExited is the error of an install command that exited with code.
func InstallExited(code int) string {
	return fmt.Sprintf("the install command exited %d", code)
}

// countReceived keeps l.received until ctx ends.
func (s *Scheduler) countReceived(ctx context.Context, l *installLog, id runtime.ID) {
	for {
		total, ok := s.networkReceived(ctx, id)
		l.mu.Lock()
		switch {
		case ok && l.network == 0:
			l.network = total
		case ok:
			l.received = total - l.network
		}
		l.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(installNetworkEvery):
		}
	}
}

// networkReceived totals the received bytes /proc/net/dev lists for every
// interface but loopback.
func (s *Scheduler) networkReceived(ctx context.Context, id runtime.ID) (int64, bool) {
	code, out, _, err := s.cfg.Runtime.Exec(ctx, id, []string{"cat", "/proc/net/dev"}, "/")
	if err != nil || code != 0 {
		return 0, false
	}
	var total int64
	for line := range strings.Lines(out) {
		name, counters, found := strings.Cut(line, ":")
		fields := strings.Fields(counters)
		if !found || strings.TrimSpace(name) == "lo" || len(fields) == 0 {
			continue
		}
		if n, err := strconv.ParseInt(fields[0], 10, 64); err == nil {
			total += n
		}
	}
	return total, total > 0
}

// follow reads att to the exit code installScript ends with and closes it.
func (l *installLog) follow(ctx context.Context, att runtime.Attachment, token string) (int, error) {
	stop := context.AfterFunc(ctx, func() { _ = att.Close() })
	defer func() {
		stop()
		_ = att.Close()
	}()
	mark := []byte("\x1b]" + token + ";")
	buf := make([]byte, 32<<10)
	for {
		n, err := att.Stdout().Read(buf)
		if code, ended := l.write(buf[:n], mark); ended {
			return code, nil
		}
		switch {
		case ctx.Err() != nil:
			return 0, ctx.Err()
		case err != nil:
			return 0, err
		}
	}
}

func (l *installLog) write(p, mark []byte) (code int, ended bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	from := max(0, len(l.output)-len(mark)-len("255\a"))
	l.output = append(l.output, p...)
	if at := bytes.Index(l.output[from:], mark); at >= 0 {
		rest := l.output[from+at+len(mark):]
		if end := bytes.IndexByte(rest, '\a'); end >= 0 {
			code, err := strconv.Atoi(string(rest[:end]))
			if err == nil {
				l.output = l.output[:from+at]
				return code, true
			}
		}
	}
	if over := len(l.output) - maxInstallOutput; over > maxInstallOutput {
		if i := bytes.IndexByte(l.output[over:], '\n'); i >= 0 {
			over += i + 1
		}
		l.output = l.output[:copy(l.output, l.output[over:])]
		l.dropped += int64(over)
	}
	return 0, false
}

// tail is the end of the output as a terminal shows it, without control
// sequences.
func (l *installLog) tail() string {
	l.mu.Lock()
	raw := l.output[max(0, len(l.output)-maxInstallRead):]
	l.mu.Unlock()
	text := ptyhost.RenderText(raw, 80, 24)
	if over := len(text) - maxInstallTail; over > 0 {
		text = text[over:]
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			text = text[i+1:]
		}
	}
	return strings.ToValidUTF8(text, "")
}

// read answers with the output from offset. An offset outside what is kept,
// or one of another install than the one started at startedAt, reads from the
// start of it.
func (l *installLog) read(now time.Time, offset int64, startedAt string) protocol.AgentInstallOutputResult {
	l.mu.Lock()
	defer l.mu.Unlock()
	end := l.dropped + int64(len(l.output))
	started := l.started.UTC().Format(time.RFC3339Nano)
	if offset < l.dropped || offset > end || startedAt != "" && startedAt != started {
		offset = l.dropped
	}
	out := l.output[offset-l.dropped:]
	more := len(out) > maxInstallRead
	if more {
		out = out[:maxInstallRead]
	}
	if more || l.ended.IsZero() {
		out = out[:wholeRunes(out)]
	}
	result := protocol.AgentInstallOutputResult{
		Name: l.name, Command: l.command, Phase: l.phase, Running: l.ended.IsZero(),
		StartedAt: started, Error: l.failure, Received: l.received,
		Start: offset, Output: strings.ToValidUTF8(string(out), "\uFFFD"), Offset: offset + int64(len(out)), More: more,
	}
	if !l.ended.IsZero() {
		now = l.ended
		result.EndedAt = l.ended.UTC().Format(time.RFC3339Nano)
	}
	result.ElapsedMS = now.Sub(l.started).Milliseconds()
	return result
}

// wholeRunes is the length of p without a character cut short at its end.
func wholeRunes(p []byte) int {
	for back := 1; back < utf8.UTFMax && back <= len(p); back++ {
		if at := len(p) - back; utf8.RuneStart(p[at]) {
			if !utf8.FullRune(p[at:]) {
				return at
			}
			break
		}
	}
	return len(p)
}

// AgentInstallOutput reports member's running install, or the last one since
// the server started, with its output from offset. It is the zero result
// when there is none.
func (s *Scheduler) AgentInstallOutput(member domain.MemberID, offset int64, startedAt string) protocol.AgentInstallOutputResult {
	s.mu.Lock()
	log := s.installLogs[member]
	s.mu.Unlock()
	if log == nil {
		return protocol.AgentInstallOutputResult{}
	}
	return log.read(s.cfg.Now(), offset, startedAt)
}
