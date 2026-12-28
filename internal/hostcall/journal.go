package hostcall

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
)

// keepAnswers is how long the journal keeps every call. Older calls are
// dropped at start, except the ones compact names, which hold what the
// next call is checked against.
const keepAnswers = 24 * time.Hour

const (
	phaseBegin = "begin"
	phaseEnd   = "end"
)

// line is one line of the journal: a call before the host acts on it, then
// again with its answer. The call is written without its spec and the
// answer without the VM's state: the spec's and the state's environments
// hold secrets.
type line struct {
	At    string          `json:"at"`
	Phase string          `json:"phase"`
	Call  json.RawMessage `json:"call"`
	Reply json.RawMessage `json:"reply,omitempty"`
	// Class is the answer's class, kept beside it: an agent from before
	// answers had one reads a line with it, and would refuse an answer
	// with a field it does not know.
	Class string `json:"class,omitempty"`
}

type entry struct {
	at    time.Time
	call  *hostpb.CallRequest
	reply *hostpb.CallReply
}

// write appends one line and syncs it. A failure breaks the runner: it
// takes no new call, since it could no longer answer a repeat of one.
// Called with mu held.
func (r *Runner) write(phase string, req *hostpb.CallRequest, reply *hostpb.CallReply) error {
	if r.broken != nil {
		return r.broken
	}
	data, err := marshalLine(time.Now(), phase, req, reply)
	if err == nil {
		_, err = r.journal.Write(data)
	}
	if err == nil {
		err = r.journal.Sync()
	}
	if err != nil {
		r.broken = fmt.Errorf("hostcall: write the journal: %w", err)
		return r.broken
	}
	return nil
}

func marshalLine(at time.Time, phase string, req *hostpb.CallRequest, reply *hostpb.CallReply) ([]byte, error) {
	stripped := proto.CloneOf(req)
	stripped.Spec = nil
	l := line{At: at.UTC().Format(time.RFC3339Nano), Phase: phase}
	var err error
	if l.Call, err = protojson.Marshal(stripped); err != nil {
		return nil, err
	}
	if reply != nil {
		reply = proto.CloneOf(reply)
		reply.State = nil
		l.Class, reply.RefusedClass = classOf(reply), ""
		if l.Reply, err = protojson.Marshal(reply); err != nil {
			return nil, err
		}
	}
	data, err := json.Marshal(l)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// readJournal returns the calls in the journal at path, in the order they
// began, each with its answer or, when it has none, an interrupted one. A
// line cut short by a crash is a call that never began.
func readJournal(path string) ([]*entry, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("hostcall: read the journal: %w", err)
	}
	lines := bytes.Split(data, []byte("\n"))
	// Every line is written whole, newline last: one with none never began.
	lines = lines[:len(lines)-1]
	var entries []*entry
	byID := map[string]*entry{}
	for n, raw := range lines {
		e, phase, err := parseLine(raw)
		if err != nil {
			return nil, fmt.Errorf("hostcall: the journal %s, line %d: %w", path, n+1, err)
		}
		id := e.call.GetOpId()
		if phase == phaseBegin {
			if byID[id] == nil {
				byID[id] = e
				entries = append(entries, e)
			}
			continue
		}
		if prior := byID[id]; prior != nil {
			prior.reply = e.reply
		}
	}
	for _, e := range entries {
		if e.reply == nil {
			e.reply = &hostpb.CallReply{OpId: e.call.GetOpId(), Status: StatusInterrupted, Error: interruptedError}
		}
	}
	return entries, nil
}

func parseLine(data []byte) (*entry, string, error) {
	var l line
	if err := json.Unmarshal(data, &l); err != nil {
		return nil, "", err
	}
	at, err := time.Parse(time.RFC3339Nano, l.At)
	if err != nil {
		return nil, "", err
	}
	e := &entry{at: at, call: &hostpb.CallRequest{}}
	if err = protojson.Unmarshal(l.Call, e.call); err != nil {
		return nil, "", err
	}
	switch l.Phase {
	case phaseBegin:
	case phaseEnd:
		e.reply = &hostpb.CallReply{}
		if err = protojson.Unmarshal(l.Reply, e.reply); err != nil {
			return nil, "", err
		}
		e.reply.RefusedClass = l.Class
		e.reply.RefusedClass = classOf(e.reply)
	default:
		return nil, "", fmt.Errorf("no phase %q", l.Phase)
	}
	return e, l.Phase, nil
}

// compact keeps every call younger than keepAnswers and the last call of
// each run. When apart it keeps the last call of each generation of each
// run, and the call that asked for the run's highest generation: no later
// one may ask for a lower. With it stays the last create of that generation
// that was answered done: what first starts the VM asks for that answer,
// and may first ask more than keepAnswers after it was given.
func compact(entries []*entry, now time.Time, apart bool) []*entry {
	of := func(e *entry) lane {
		if apart {
			return lane{e.call.GetRunId(), e.call.GetGeneration()}
		}
		return lane{run: e.call.GetRunId()}
	}
	newest := map[lane]*entry{}
	for _, e := range entries {
		n := newest[of(e)]
		if n == nil || (position{n.call.GetGeneration(), n.call.GetSeq()}).before(position{e.call.GetGeneration(), e.call.GetSeq()}) {
			newest[of(e)] = e
		}
	}
	top, made := map[string]*entry{}, map[string]*entry{}
	for _, e := range entries {
		if !apart || !makes(e.call) {
			continue
		}
		run := e.call.GetRunId()
		if t := top[run]; t == nil || t.call.GetGeneration() < e.call.GetGeneration() {
			top[run] = e
			delete(made, run)
		}
		if e.call.GetOp() == "create" && e.reply.GetStatus() == StatusDone && e.call.GetGeneration() == top[run].call.GetGeneration() {
			made[run] = e
		}
	}
	var kept []*entry
	for _, e := range entries {
		if newest[of(e)] == e || top[e.call.GetRunId()] == e || made[e.call.GetRunId()] == e || now.Sub(e.at) < keepAnswers {
			kept = append(kept, e)
		}
	}
	return kept
}

// rewriteJournal replaces the journal at path with entries, each a begin
// line and an end line, so that a call answered interrupted stays so.
func rewriteJournal(path string, entries []*entry) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".journal-*")
	if err != nil {
		return fmt.Errorf("hostcall: rewrite the journal: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	w := bufio.NewWriter(tmp)
	for _, e := range entries {
		for _, phase := range []string{phaseBegin, phaseEnd} {
			var reply *hostpb.CallReply
			if phase == phaseEnd {
				reply = e.reply
			}
			data, marshalErr := marshalLine(e.at, phase, e.call, reply)
			if marshalErr != nil {
				_ = tmp.Close()
				return fmt.Errorf("hostcall: rewrite the journal: %w", marshalErr)
			}
			_, _ = w.Write(data)
		}
	}
	err = w.Flush()
	if err == nil {
		err = tmp.Chmod(0o600)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err == nil {
		err = syncDir(filepath.Dir(path))
	}
	if err != nil {
		return fmt.Errorf("hostcall: rewrite the journal: %w", err)
	}
	return nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	err = d.Sync()
	if closeErr := d.Close(); err == nil {
		err = closeErr
	}
	return err
}
