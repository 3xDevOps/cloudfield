// Package serverlog keeps the newest records of the server's own log in
// memory, for super admins to read. Each record is redacted as it is
// written, so the ring never holds a value a reader may not see: a string
// attribute is kept only under a key on the allow-list, and a kept value,
// like the message, has its absolute paths, IP addresses and known secret
// shapes replaced.
package serverlog

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"log/slog"
	"net"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
)

// allowed are the keys whose string values are kept. Any other string
// value is [redacted], so a key nobody reviewed, such as a setup script,
// never reaches a reader. Adding a key needs a reviewer.
var allowed = map[string]bool{
	"run": true, "member": true, "workspace": true, "vm": true, "container": true,
	"host": true, "device": true, "method": true, "tier": true, "outcome": true,
	"action": true, "card": true, "state": true, "status": true, "agent": true,
	"error": true,
}

const (
	redacted = "[redacted]"
	maxRunes = 300
	// maxTailBytes bounds the lines one Tail returns, as JSON.
	maxTailBytes = 32 << 10
)

// Ring is the newest records of this process's log, redacted.
type Ring struct {
	mu       sync.Mutex
	lines    []protocol.ServerLogLine
	sizes    []int
	bytes    int
	dropped  int64
	started  time.Time
	maxLines int
	maxBytes int
}

// New returns a ring of at most 20,000 records or 4 MiB of them.
func New() *Ring {
	return &Ring{started: time.Now(), maxLines: 20_000, maxBytes: 4 << 20}
}

// Install makes the default logger also keep each record in a new ring,
// and returns the ring. Lines reach stderr as before.
func Install() *Ring {
	r := New()
	slog.SetDefault(slog.New(r.Handler(slog.Default().Handler())))
	// SetDefault points the log package at the new handler, and the
	// default handler it wraps writes through the log package, which
	// deadlocks until the log package writes to stderr again.
	log.SetOutput(os.Stderr)
	log.SetFlags(log.LstdFlags)
	return r
}

// Handler is next, with each record it handles also kept in r.
func (r *Ring) Handler(next slog.Handler) slog.Handler {
	return &handler{ring: r, next: next}
}

func (r *Ring) add(line protocol.ServerLogLine) {
	b, _ := json.Marshal(line)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, line)
	r.sizes = append(r.sizes, len(b))
	r.bytes += len(b)
	n := 0
	for len(r.lines)-n > r.maxLines || (r.bytes > r.maxBytes && len(r.lines)-n > 1) {
		r.bytes -= r.sizes[n]
		n++
	}
	r.lines, r.sizes = r.lines[n:], r.sizes[n:]
	r.dropped += int64(n)
}

// Query narrows Tail: at most Limit lines, at or above Level, whose
// redacted text holds Grep, at or after Since.
type Query struct {
	Limit int
	Level slog.Level
	Grep  string
	Since time.Time
}

// Tail is the newest lines q matches, oldest first, at most 32 KiB of
// them as JSON.
func (r *Ring) Tail(q Query) protocol.ServerLogTailResult {
	r.mu.Lock()
	defer r.mu.Unlock()
	res := protocol.ServerLogTailResult{Lines: []protocol.ServerLogLine{}, StartedAt: r.started, DroppedBefore: r.dropped}
	size := 0
	for i := len(r.lines) - 1; i >= 0 && len(res.Lines) < q.Limit; i-- {
		line := r.lines[i]
		if levelOf(line.Level) < q.Level || line.T.Before(q.Since) || (q.Grep != "" && !holds(line, q.Grep)) {
			continue
		}
		if size += r.sizes[i]; size > maxTailBytes {
			break
		}
		res.Lines = append(res.Lines, line)
	}
	for i, j := 0, len(res.Lines)-1; i < j; i, j = i+1, j-1 {
		res.Lines[i], res.Lines[j] = res.Lines[j], res.Lines[i]
	}
	return res
}

// ParseLevel is the slog level named debug, info, warn or error.
func ParseLevel(name string) (slog.Level, error) {
	var l slog.Level
	if err := l.UnmarshalText([]byte(name)); err != nil {
		return 0, fmt.Errorf("level %q: want debug, info, warn or error", name)
	}
	return l, nil
}

func levelOf(name string) slog.Level {
	l, _ := ParseLevel(name)
	return l
}

func holds(line protocol.ServerLogLine, s string) bool {
	if strings.Contains(line.Msg, s) {
		return true
	}
	for k, v := range line.Attrs {
		if strings.Contains(k, s) || strings.Contains(fmt.Sprint(v), s) {
			return true
		}
	}
	return false
}

type handler struct {
	ring   *Ring
	next   slog.Handler
	attrs  map[string]any
	prefix string
}

func (h *handler) Enabled(ctx context.Context, l slog.Level) bool { return h.next.Enabled(ctx, l) }

func (h *handler) Handle(ctx context.Context, rec slog.Record) error {
	attrs := make(map[string]any, len(h.attrs)+rec.NumAttrs())
	for k, v := range h.attrs {
		attrs[k] = v
	}
	rec.Attrs(func(a slog.Attr) bool {
		put(attrs, h.prefix, a)
		return true
	})
	line := protocol.ServerLogLine{T: rec.Time, Level: rec.Level.String(), Msg: screen(rec.Message)}
	if len(attrs) > 0 {
		line.Attrs = attrs
	}
	h.ring.add(line)
	return h.next.Handle(ctx, rec)
}

func (h *handler) WithAttrs(as []slog.Attr) slog.Handler {
	attrs := make(map[string]any, len(h.attrs)+len(as))
	for k, v := range h.attrs {
		attrs[k] = v
	}
	for _, a := range as {
		put(attrs, h.prefix, a)
	}
	return &handler{ring: h.ring, next: h.next.WithAttrs(as), attrs: attrs, prefix: h.prefix}
}

func (h *handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	return &handler{ring: h.ring, next: h.next.WithGroup(name), attrs: h.attrs, prefix: h.prefix + name + "."}
}

// put adds a to attrs under prefix, redacted; a group's attributes go
// under its name.
func put(attrs map[string]any, prefix string, a slog.Attr) {
	v := a.Value.Resolve()
	if a.Key == "" && v.Kind() != slog.KindGroup {
		return
	}
	key := prefix + a.Key
	switch v.Kind() {
	case slog.KindGroup:
		if a.Key != "" {
			prefix = key + "."
		}
		for _, g := range v.Group() {
			put(attrs, prefix, g)
		}
	case slog.KindInt64, slog.KindUint64, slog.KindFloat64, slog.KindBool, slog.KindTime:
		attrs[key] = v.Any()
	case slog.KindDuration:
		attrs[key] = v.Duration().String()
	default:
		if !allowed[key] {
			attrs[key] = redacted
			return
		}
		attrs[key] = screen(v.String())
	}
}

// path is an absolute path that starts a value or follows a space, quote,
// equals sign, bracket or comma, with each next space-separated word that
// holds a slash, so a directory name with spaces stays inside it; a URL's
// slashes follow a colon and do not match. address is a run that may be an IP address, with a port; ipv4
// catches an IPv4 address inside a longer such run.
var (
	path    = regexp.MustCompile(`(^|[\s"'=(\[,])/[^\s"',)\]:]*(\s+[^\s"',)\]:/]*/[^\s"',)\]:]*)*`)
	address = regexp.MustCompile(`[0-9A-Fa-f]*[:.][0-9A-Fa-f:.]*[0-9A-Fa-f]`)
	ipv4    = regexp.MustCompile(`\b\d{1,3}(\.\d{1,3}){3}\b`)
)

// screen is s with known secret shapes and URL parts cut by secretscreen,
// absolute paths as <path>, IP addresses as <address>, and at most 300
// runes.
func screen(s string) string {
	s = secretscreen.Text(s)
	s = path.ReplaceAllString(s, "${1}<path>")
	s = address.ReplaceAllStringFunc(s, func(m string) string {
		if ip := net.ParseIP(m); ip != nil {
			return "<address>"
		}
		if host, port, err := net.SplitHostPort(m); err == nil && net.ParseIP(host) != nil {
			return "<address>:" + port
		}
		return m
	})
	s = ipv4.ReplaceAllString(s, "<address>")
	if utf8.RuneCountInString(s) > maxRunes {
		s = string([]rune(s)[:maxRunes])
	}
	return s
}
