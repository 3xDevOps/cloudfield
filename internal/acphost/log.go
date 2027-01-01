package acphost

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

var errItemPayload = errors.New("acphost: invalid history item")
var ErrLogClosed = errors.New("acphost: item log closed")
var ErrLogReadOnly = errors.New("acphost: item log opened read-only")
var ErrHistoryExpired = errors.New("acphost: requested conversation history has expired")

// HistoryPage describes one atomic snapshot of the retained public items.
// OldestSeq is the first retained sequence, not necessarily on this page.
type HistoryPage struct {
	Items           []Item
	OldestSeq       int64
	TruncatedBefore bool
}

// SubscriptionReplay is the replay boundary captured before live delivery starts.
type SubscriptionReplay struct {
	Items           []Item
	OldestSeq       int64
	TruncatedBefore bool
	Reset           bool
	Epoch           int64
	Seq             int64
}

// Log is append-only JSONL history. A private prefix checkpoint from an older
// compacted log preserves its missing-history boundary and is never an Item.
type Log struct {
	mu      sync.Mutex
	path    string
	f       *os.File
	readers int
	logIndex
	readOnly bool
}

// Read-only logs can share this metadata, but never an index with a writer.
type logIndex struct {
	seqs      []int64
	offsets   []int64
	size      int64
	last      itemHeader
	turnStart int64
	openTurn  bool
	mode      string
	changeSeq int64
	prefixSeq int64
	cuts      []cut
}

type itemHeader struct {
	Seq   int64 `json:"seq"`
	Epoch int64 `json:"epoch"`
	Turn  int64 `json:"turn"`
	Kind  Kind  `json:"kind"`
}

// The legacy checkpoint describes state before a previously compacted suffix.
// Its reserved key cannot be produced by Item.encode; new logs never write it.
type logCheckpoint struct {
	Last     itemHeader `json:"last"`
	OpenTurn bool       `json:"open_turn"`
	Mode     string     `json:"mode,omitempty"`
}

type logRecord struct {
	itemHeader
	Mode       string         `json:"mode,omitempty"`
	Change     *AgentChange   `json:"agent_change,omitempty"`
	Unwind     *Unwind        `json:"unwind,omitempty"`
	Checkpoint *logCheckpoint `json:"_acphost_checkpoint,omitempty"`
	Continues  *logContinues  `json:"_acphost_continues,omitempty"`
}

// SealedHistoryDigest hashes a complete, immutable item log from sequence one.
// Unlike live replay, a sealed copy cannot omit a prefix or a torn last line.
func SealedHistoryDigest(history io.Reader) ([sha256.Size]byte, error) {
	h := sha256.New()
	if err := scanSealedHistory(history, func(_ Item, line []byte) error {
		_, _ = h.Write(line)
		return nil
	}); err != nil {
		return [sha256.Size]byte{}, err
	}
	return [sha256.Size]byte(h.Sum(nil)), nil
}

// A disconnected controller writes these notices outside a conversation turn.
const (
	AgentFailedNotice = "Enhanced agent failed"
	NotRestoredNotice = "Conversation not restored"
)

// FrozenHistory opens the exact independently recorded prefix of an
// immutable log. The controller may append disconnect notices after a
// freeze. Preserve those for viewers without treating them as agent work.
func FrozenHistory(history io.ReaderAt, want [sha256.Size]byte) (*io.SectionReader, error) {
	if history == nil || want == ([sha256.Size]byte{}) {
		return nil, errItemPayload
	}
	h := sha256.New()
	var length, epoch int64
	sealed := false
	err := scanSealedHistory(io.NewSectionReader(history, 0, math.MaxInt64), func(it Item, line []byte) error {
		if !sealed && length > 0 && it.Kind == KindNotice && bytes.Equal(h.Sum(nil), want[:]) {
			sealed = true
		}
		if sealed {
			if it.Kind != KindNotice || it.Notice == nil || it.Notice.Severity != "error" || it.Notice.Action != nil || it.Time.IsZero() ||
				it.Notice.Title != AgentFailedNotice && it.Notice.Title != NotRestoredNotice {
				return errItemPayload
			}
			notice := Item{Seq: it.Seq, Epoch: epoch, Time: it.Time, Kind: KindNotice, Notice: it.Notice}
			b, err := notice.encode()
			if err != nil || !bytes.Equal(line[:len(line)-1], b) {
				return errItemPayload
			}
			return nil
		}
		_, _ = h.Write(line)
		length += int64(len(line))
		epoch = it.Epoch
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(h.Sum(nil), want[:]) {
		return nil, errItemPayload
	}
	return io.NewSectionReader(history, 0, length), nil
}

func scanSealedHistory(history io.Reader, visit func(Item, []byte) error) error {
	r := bufio.NewReaderSize(history, MaxItemBytes+1)
	var seq int64
	for {
		line, err := r.ReadSlice('\n')
		if err == io.EOF {
			if len(line) != 0 || seq == 0 {
				return errItemPayload
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("acphost: read sealed history: %w", err)
		}
		// Both the index and a subsequent item read must see a public item.
		var record logRecord
		var item Item
		if json.Unmarshal(line, &record) != nil || record.Checkpoint != nil || record.Continues != nil ||
			json.Unmarshal(line, &item) != nil || item.Seq != seq+1 || item.Kind == "" {
			return errItemPayload
		}
		if err = visit(item, line); err != nil {
			return err
		}
		seq = item.Seq
	}
}

// OpenLog opens or creates the item log. A torn final line is cut off; any
// other unreadable line is an error. Existing history is never compacted.
// As with appends, the caller must own the run's sole writer.
func OpenLog(path string) (*Log, error) {
	return OpenLogWithDurability(path, false)
}

// OpenLogWithDurability optionally makes each append synchronous so that
// fanout and the sequence index only advance after the record is on disk.
func OpenLogWithDurability(path string, durable bool) (*Log, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("acphost: create item log directory: %w", err)
	}
	flags := os.O_RDWR | os.O_CREATE | os.O_APPEND
	if durable {
		flags |= os.O_SYNC
	}
	f, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return nil, fmt.Errorf("acphost: open item log: %w", err)
	}
	if durable {
		if err := syncDir(filepath.Dir(path)); err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("acphost: sync item log directory: %w", err)
		}
	}
	l := &Log{path: path, f: f}
	if err := l.index(); err != nil {
		_ = f.Close()
		return nil, err
	}
	return l, nil
}

// OpenLogReadOnly captures a snapshot of the current file and its byte boundary.
// A final line without its newline is ignored, never cut off.
func OpenLogReadOnly(path string) (*Log, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("acphost: open item log: %w", err)
	}
	l := &Log{path: path, f: f, readOnly: true}
	if err := l.index(); err != nil {
		_ = f.Close()
		return nil, err
	}
	return l, nil
}

func (l *Log) index() error {
	info, err := l.f.Stat()
	if err != nil {
		return fmt.Errorf("acphost: stat item log: %w", err)
	}
	return l.indexSize(info.Size())
}

func (l *Log) indexSize(size int64) error {
	r := bufio.NewReaderSize(io.NewSectionReader(l.f, 0, size), 64<<10)
	var off int64
	for {
		line, err := r.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			if len(line) > 0 && !l.readOnly {
				if terr := l.f.Truncate(off); terr != nil {
					return fmt.Errorf("acphost: cut torn item log line: %w", terr)
				}
			}
			break
		}
		if err != nil {
			return fmt.Errorf("acphost: read item log: %w", err)
		}
		var record logRecord
		if err := json.Unmarshal(line, &record); err != nil {
			return fmt.Errorf("acphost: item log %s line at byte %d: %w", l.path, off, err)
		}
		if record.Continues != nil {
			if off != 0 || record.Continues.Seq < 0 {
				return fmt.Errorf("acphost: invalid item log continuation at byte %d", off)
			}
			l.last = itemHeader{Seq: record.Continues.Seq}
		} else if record.Checkpoint != nil {
			if off != 0 || record.Checkpoint.Last.Seq <= 0 {
				return fmt.Errorf("acphost: invalid item log checkpoint at byte %d", off)
			}
			l.prefixSeq = record.Checkpoint.Last.Seq
			l.last, l.openTurn, l.mode = record.Checkpoint.Last, record.Checkpoint.OpenTurn, record.Checkpoint.Mode
		} else {
			if record.Seq <= l.last.Seq {
				return fmt.Errorf("acphost: non-increasing item sequence at byte %d", off)
			}
			l.note(record.itemHeader, record.Mode, record.Change, record.Unwind, off)
		}
		off += int64(len(line))
	}
	l.size = off
	return nil
}

func (l *Log) note(h itemHeader, mode string, change *AgentChange, unwind *Unwind, off int64) {
	l.seqs = append(l.seqs, h.Seq)
	l.offsets = append(l.offsets, off)
	l.last = h
	switch h.Kind {
	case KindTurnStart:
		l.openTurn, l.turnStart = true, h.Seq
	case KindTurnEnd, KindReset:
		l.openTurn = false
	}
	if h.Kind == KindReset && change != nil {
		l.mode, l.changeSeq = "", h.Seq
	}
	if h.Kind == KindModeChange {
		l.mode = mode
	}
	if h.Kind == KindUnwind && unwind != nil {
		if n := len(l.cuts); unwind.Undo && n > 0 {
			// A copy: a cached index can share the array.
			l.cuts = slices.Clone(l.cuts[:n-1])
		}
		l.cuts = append(l.cuts, cut{unwind.From, h.Seq})
	}
}

// Append assigns a globally increasing sequence, epoch and timestamp.
func (l *Log) Append(it *Item) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return ErrLogClosed
	}
	if l.readOnly {
		return ErrLogReadOnly
	}
	it.Seq = l.last.Seq + 1
	it.Epoch = l.last.Epoch
	if it.Kind == KindReset {
		it.Epoch++
	}
	if it.Time.IsZero() {
		it.Time = time.Now().UTC()
	}
	b, err := it.encode()
	if err != nil {
		return fmt.Errorf("%w: encode item: %w", errItemPayload, err)
	}
	if len(b) > MaxItemBytes {
		return fmt.Errorf("%w: encoded item exceeds %d bytes", errItemPayload, MaxItemBytes)
	}
	b = append(b, '\n')
	if n, appendErr := l.f.Write(b); appendErr != nil || n != len(b) {
		if appendErr == nil {
			appendErr = io.ErrShortWrite
		}
		appendErr = fmt.Errorf("acphost: append item: %w", appendErr)
		if terr := l.f.Truncate(l.size); terr != nil {
			appendErr = errors.Join(appendErr, fmt.Errorf("acphost: cut partial item log line, log closed: %w", terr))
			if closeErr := l.closeLocked(); closeErr != nil {
				appendErr = errors.Join(appendErr, fmt.Errorf("acphost: close poisoned item log: %w", closeErr))
			}
			return appendErr
		}
		return appendErr
	}
	l.note(itemHeader{Seq: it.Seq, Epoch: it.Epoch, Turn: it.Turn, Kind: it.Kind}, it.Mode, it.AgentChange, it.Unwind, l.size)
	l.size += int64(len(b))
	return nil
}

type logRead struct {
	log      *Log
	file     *os.File
	from, to int64
}

// span captures an immutable byte range while holding mu. Reads do not block
// appends; Close keeps the descriptor alive until these reads finish.
func (l *Log) span(start, end int) logRead {
	r := logRead{log: l, file: l.f}
	if l.f != nil {
		l.readers++
	}
	if start < end {
		r.from, r.to = l.offsets[start], l.size
		if end < len(l.offsets) {
			r.to = l.offsets[end]
		}
	}
	return r
}

func (r logRead) items() ([]Item, error) {
	if r.file == nil {
		return nil, ErrLogClosed
	}
	defer func() {
		r.log.mu.Lock()
		defer r.log.mu.Unlock()
		r.log.readers--
		if r.log.f == nil && r.log.readers == 0 {
			_ = r.file.Close()
		}
	}()
	return readItems(r.file, r.from, r.to)
}

// ReadAfter returns retained items with Seq greater than seq, oldest first.
// A limit of zero or less means no limit. Use History or Replay for gap metadata.
func (l *Log) ReadAfter(seq int64, limit int) ([]Item, error) {
	l.mu.Lock()
	start := sort.Search(len(l.seqs), func(i int) bool { return l.seqs[i] > seq })
	end := len(l.seqs)
	if limit > 0 && end-start > limit {
		end = start + limit
	}
	r := l.span(start, end)
	l.mu.Unlock()
	return r.items()
}

// ReadBefore returns the newest retained items with Seq less than seq that no
// unwind removed from the conversation, oldest first. It stops short of limit
// at the items one removed, so only an empty page means there are no more.
func (l *Log) ReadBefore(seq int64, limit int) ([]Item, error) {
	l.mu.Lock()
	start, end := l.keptLocked(seq)
	if limit > 0 && end-start > limit {
		start = end - limit
	}
	r := l.span(start, end)
	l.mu.Unlock()
	return r.items()
}

// keptLocked is the index range of the newest run of items with Seq less than
// seq that no unwind removed.
func (l *Log) keptLocked(seq int64) (start, end int) {
	at := func(seq int64) int {
		return sort.Search(len(l.seqs), func(i int) bool { return l.seqs[i] >= seq })
	}
	end = at(seq)
	for moved := true; moved && end > 0; {
		moved = false
		for _, c := range l.cuts {
			if last := l.seqs[end-1]; c.from <= last && last < c.to {
				end, moved = at(c.from), true
				if end == 0 {
					break
				}
			}
		}
	}
	for _, c := range l.cuts {
		if to := at(c.to); to <= end {
			start = max(start, to)
		}
	}
	return start, end
}

// History captures page contents and any legacy missing-prefix boundary together.
func (l *Log) History(seq int64, limit int) (HistoryPage, error) {
	l.mu.Lock()
	end := sort.Search(len(l.seqs), func(i int) bool { return l.seqs[i] >= seq })
	start := 0
	if limit > 0 && end > limit {
		start = end - limit
	}
	page := HistoryPage{TruncatedBefore: l.prefixSeq > 0}
	if len(l.seqs) > 0 {
		page.OldestSeq = l.seqs[0]
	}
	r := l.span(start, end)
	l.mu.Unlock()
	var err error
	page.Items, err = r.items()
	return page, err
}

// Item distinguishes an expired identity from an identity never recorded.
func (l *Log) Item(seq int64) (Item, bool, error) {
	l.mu.Lock()
	if l.f == nil {
		l.mu.Unlock()
		return Item{}, false, ErrLogClosed
	}
	if seq > 0 && seq <= l.prefixSeq {
		l.mu.Unlock()
		return Item{}, false, fmt.Errorf("%w: %d", ErrHistoryExpired, seq)
	}
	start := sort.Search(len(l.seqs), func(i int) bool { return l.seqs[i] >= seq })
	end := start
	if start < len(l.seqs) && l.seqs[start] == seq {
		end++
	}
	r := l.span(start, end)
	l.mu.Unlock()
	items, err := r.items()
	if err != nil || len(items) == 0 {
		return Item{}, false, err
	}
	return items[0], true, nil
}

func (l *Log) beginReplay(afterSeq int64) (SubscriptionReplay, logRead) {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := SubscriptionReplay{Epoch: l.last.Epoch, Seq: l.last.Seq, TruncatedBefore: l.prefixSeq > 0}
	out.Reset = afterSeq > l.last.Seq || (afterSeq > 0 && afterSeq < l.prefixSeq)
	if out.Reset {
		afterSeq = 0
	}
	startSeq := ReplayStart(afterSeq, l.last.Seq)
	start := sort.Search(len(l.seqs), func(i int) bool { return l.seqs[i] > startSeq })
	if start < len(l.seqs) && (afterSeq <= 0 || l.seqs[start] > afterSeq+1) {
		out.OldestSeq = l.seqs[start]
	}
	return out, l.span(start, len(l.seqs))
}

// Replay is a read-only subscription snapshot without a live channel.
func (l *Log) Replay(afterSeq int64) (SubscriptionReplay, error) {
	out, r := l.beginReplay(afterSeq)
	var err error
	out.Items, err = r.items()
	return out, err
}

func readItems(f *os.File, from, to int64) ([]Item, error) {
	if from >= to {
		return nil, nil
	}
	buf := make([]byte, to-from)
	if _, err := f.ReadAt(buf, from); err != nil {
		if errors.Is(err, os.ErrClosed) {
			return nil, ErrLogClosed
		}
		return nil, fmt.Errorf("acphost: read item log: %w", err)
	}
	var items []Item
	for line := range bytes.Lines(buf) {
		var it Item
		if err := json.Unmarshal(line, &it); err != nil {
			return nil, fmt.Errorf("acphost: decode item: %w", err)
		}
		items = append(items, it)
	}
	return items, nil
}

func (l *Log) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.seqs)
}

func (l *Log) LastSeq() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.last.Seq
}

// TurnStartSeq is the Seq of the newest turn start, zero when there is none.
func (l *Log) TurnStartSeq() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.turnStart
}

// LastAgentChange returns the reset that changed agents, or a zero item
// for a session still using its original agent.
func (l *Log) LastAgentChange() (Item, error) {
	l.mu.Lock()
	seq := l.changeSeq
	l.mu.Unlock()
	if seq == 0 {
		return Item{}, nil
	}
	it, _, err := l.Item(seq)
	return it, err
}

// Mode includes the latest mode carried by a legacy prefix checkpoint.
func (l *Log) Mode() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.mode
}

func (l *Log) state() (last itemHeader, size int64, openTurn bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.last, l.size, l.openTurn
}

func (l *Log) closeLocked() error {
	f := l.f
	l.f = nil
	if l.readers == 0 {
		return f.Close()
	}
	return nil
}

// Close prevents new reads and appends; already captured reads finish normally.
func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	if err := l.closeLocked(); err != nil {
		return fmt.Errorf("acphost: close item log: %w", err)
	}
	return nil
}

func (l *Log) Delete() error {
	if err := l.Close(); err != nil {
		return err
	}
	if err := os.Remove(l.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("acphost: delete item log: %w", err)
	}
	return nil
}

// LastItem is the log's newest item of kind, or a zero Item when there is none
// or the log cannot be read.
func LastItem(log *Log, kind Kind) Item {
	for before := int64(math.MaxInt64); ; {
		items, err := log.ReadBefore(before, 512)
		if err != nil || len(items) == 0 {
			return Item{}
		}
		for i := len(items) - 1; i >= 0; i-- {
			if items[i].Kind == kind {
				return items[i]
			}
		}
		before = items[0].Seq
	}
}

// lastPlan is the main agent's newest plan since the log's last reset, nil
// when there is none or the log cannot be read.
func lastPlan(log *Log) []PlanEntry {
	for before := int64(math.MaxInt64); ; {
		items, err := log.ReadBefore(before, 512)
		if err != nil || len(items) == 0 {
			return nil
		}
		for i := len(items) - 1; i >= 0; i-- {
			switch it := items[i]; {
			case it.Kind == KindReset:
				return nil
			case it.Kind == KindPlan && it.PlanParentID == "":
				return it.Plan
			}
		}
		before = items[0].Seq
	}
}

// turnStop is the stop reason the prompt turn numbered turn ended with,
// looked up after item since, ok false when the newest 2048 items of the log
// hold no end of it there or the turn was the agent's own: the end of an
// autonomous turn is the host's guess. A session opened on a log whose last
// item has turn 0 numbers its turns from 1 again, and an item that could not
// be appended is missing, so an earlier opening's turn of that number must
// not answer.
func turnStop(log *Log, since, turn int64) (reason string, ok bool) {
	before := int64(math.MaxInt64)
	for range 4 {
		items, err := log.ReadBefore(before, 512)
		if err != nil || len(items) == 0 {
			return "", false
		}
		for i := len(items) - 1; i >= 0; i-- {
			if items[i].Seq <= since {
				return "", false
			}
			if items[i].Turn == turn && items[i].Kind == KindTurnEnd {
				return items[i].StopReason, !items[i].Autonomous
			}
		}
		before = items[0].Seq
	}
	return "", false
}

// LastMessage is the text of the main agent's last message in the log's
// newest turn, empty when that turn has none or the log cannot be read.
func LastMessage(log *Log) string {
	var id string
	var segments []string
scan:
	for before := int64(math.MaxInt64); ; {
		items, err := log.ReadBefore(before, 512)
		if err != nil || len(items) == 0 {
			break
		}
		for i := len(items) - 1; i >= 0; i-- {
			it := items[i]
			if it.Kind == KindTurnStart || it.Kind == KindReset {
				break scan
			}
			if it.Kind != KindMessage || it.Message == nil || it.Message.Role != "assistant" || it.Message.ParentID != "" ||
				(id != "" && it.Message.MessageID != id) {
				continue
			}
			id = it.Message.MessageID
			segments = append(segments, it.Message.Text)
		}
		before = items[0].Seq
	}
	slices.Reverse(segments)
	return strings.Join(segments, "")
}

// RunningTaskCalls returns, for every background task since the log's last
// reset, the tool call snapshot that last reported it when the task is still
// running. Calls without a task are ignored.
func RunningTaskCalls(log *Log) ([]Item, error) {
	var running []Item
	seen := map[string]bool{}
	for before := int64(math.MaxInt64); ; {
		items, err := log.ReadBefore(before, 512)
		if err != nil {
			return nil, err
		}
		if len(items) == 0 {
			return running, nil
		}
		for i := len(items) - 1; i >= 0; i-- {
			it := items[i]
			if it.Kind == KindReset {
				return running, nil
			}
			if it.Kind != KindToolCall || it.ToolCall == nil || it.ToolCall.Task == nil || seen[it.ToolCall.Task.ID] {
				continue
			}
			seen[it.ToolCall.Task.ID] = true
			if it.ToolCall.Task.Status == "running" {
				running = append(running, it)
			}
		}
		before = items[0].Seq
	}
}

// PendingRequests are the requests the log shows pending since its last
// reset, oldest first.
func PendingRequests(log *Log) []Request {
	var pending []Request
	seen := map[string]bool{}
	for before := int64(math.MaxInt64); ; {
		items, err := log.ReadBefore(before, 512)
		if err != nil || len(items) == 0 {
			break
		}
		for i := len(items) - 1; i >= 0; i-- {
			it := items[i]
			if it.Kind == KindReset {
				slices.Reverse(pending)
				return pending
			}
			if it.Kind != KindRequest || it.Request == nil || seen[it.Request.ID] {
				continue
			}
			seen[it.Request.ID] = true
			if it.Request.Status == RequestPending {
				pending = append(pending, *it.Request)
			}
		}
		before = items[0].Seq
	}
	slices.Reverse(pending)
	return pending
}

// LoggedRequestRPCs are the agent's JSON-RPC ids of the requests an adopted
// session's keeper can send again and a person has a say in: every request
// of the log's last turn, and every request since its last reset that was
// not answered automatically, whose answer may not have reached the keeper
// however many turns ago it was given. An id an earlier agent process used
// counts too, so a later request of the same id waits for a person. ok is
// false when the log could not be read that far or holds a request with no
// id.
func LoggedRequestRPCs(log *Log) (ids map[string]bool, ok bool) {
	ids = map[string]bool{}
	lastTurn := true
	for before := int64(math.MaxInt64); ; {
		items, err := log.ReadBefore(before, 512)
		if err != nil {
			return ids, false
		}
		if len(items) == 0 {
			return ids, true
		}
		for i := len(items) - 1; i >= 0; i-- {
			switch it := items[i]; {
			case it.Kind == KindReset:
				return ids, true
			case it.Kind == KindTurnStart:
				lastTurn = false
			case it.Kind != KindRequest:
			case it.Request == nil || it.Request.RPCID == "":
				// It cannot be told from a request sent again.
				return ids, false
			case lastTurn || it.Request.Auto == nil:
				ids[it.Request.RPCID] = true
			}
		}
		before = items[0].Seq
	}
}

// Unprompted reports whether the log shows that no turn started since its
// last reset. A turn's start is logged before its prompt is sent, so the
// conversation opened there was sent none. It is false when the log cannot
// be read that far back.
func Unprompted(log *Log) bool {
	for before := int64(math.MaxInt64); ; {
		page, err := log.History(before, 512)
		if err != nil {
			return false
		}
		if len(page.Items) == 0 {
			return !page.TruncatedBefore
		}
		for i := len(page.Items) - 1; i >= 0; i-- {
			switch page.Items[i].Kind {
			case KindReset:
				return true
			case KindTurnStart:
				return false
			}
		}
		before = page.Items[0].Seq
	}
}

// Answered reports whether the agent answered a prompt since the log's last
// reset other than by failing it, as it does when it refuses one.
func Answered(log *Log) bool {
	for before := int64(math.MaxInt64); ; {
		items, err := log.ReadBefore(before, 512)
		if err != nil || len(items) == 0 {
			return false
		}
		for i := len(items) - 1; i >= 0; i-- {
			switch it := items[i]; {
			case it.Kind == KindReset:
				return false
			case it.Kind == KindTurnEnd && !it.Autonomous && it.StopReason != "error":
				return true
			}
		}
		before = items[0].Seq
	}
}

// Interrupted reports whether the agent session the log records lost work when
// its connection ended: its last turn ended interrupted, as a host that closed
// the connection logs it, or tasks the run waited for were live, and no turn
// started since.
func Interrupted(log *Log) bool {
	ended, started := false, false
	for before := int64(math.MaxInt64); ; {
		items, err := log.ReadBefore(before, 512)
		if err != nil || len(items) == 0 {
			return false
		}
		for i := len(items) - 1; i >= 0; i-- {
			switch it := items[i]; it.Kind {
			case KindReset:
				return false
			case KindTurnEnd:
				if !ended && it.StopReason == "interrupted" {
					return true
				}
				ended = true
			case KindTurnStart:
				started = true
			case KindBackground:
				if !started && (it.StopReason == "interrupted" || it.FollowUp || slices.ContainsFunc(it.Tasks, func(t Task) bool { return t.Holds })) {
					return true
				}
				started = true
			}
			if ended && started {
				return false
			}
		}
		before = items[0].Seq
	}
}
