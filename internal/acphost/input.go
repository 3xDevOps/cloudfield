package acphost

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"sync/atomic"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/acpkeeper"
)

// agentInput ends the connection on a failed write: the agent takes no more
// input, and its output may stay open long after. It also reports when a
// turn's session/prompt is on the wire.
type agentInput struct {
	io.WriteCloser
	output *io.PipeWriter
	broken atomic.Bool

	mu     sync.Mutex
	unsent chan struct{}
	// promptID is the JSON-RPC id of the session/prompt awaiting its answer.
	promptID string
	// promptTag and steerTag name what the next session/prompt and the next
	// steer deliver, and promptTurn is the turn that prompt starts, for a
	// writer that records them.
	promptTag, steerTag string
	finishSteerWrite    func()
	promptTurn          int64
	promptDelivery      int64
	// written is Config.OnPromptWritten.
	written func(turn int64, err error)
}

// keeperWriter is a keeper attachment: it records what a request delivers
// and acks the agent's output once it is handled.
type keeperWriter interface {
	WriteTagged(p []byte, tag string, turn, delivery int64) (int, error)
	Handled(seq uint64)
	AbortWrite()
}

type rpcHead struct {
	Method string          `json:"method"`
	ID     json.RawMessage `json:"id"`
}

func (in *agentInput) Write(p []byte) (int, error) {
	var m rpcHead
	method := ""
	for _, name := range []string{acp.AgentMethodSessionPrompt, acpkeeper.AdoptMethod, methodSteering} {
		if bytes.Contains(p, []byte(`"`+name+`"`)) && json.Unmarshal(p, &m) == nil && m.Method == name {
			method = name
			break
		}
	}
	prompt := method == acp.AgentMethodSessionPrompt || method == acpkeeper.AdoptMethod
	tag, turn, delivery := "", int64(0), int64(0)
	in.mu.Lock()
	switch {
	case prompt:
		// Before the write: the agent can answer before Write returns.
		in.promptID = string(m.ID)
		tag, in.promptTag = in.promptTag, ""
		turn, in.promptTurn = in.promptTurn, 0
		delivery, in.promptDelivery = in.promptDelivery, 0
	case method == methodSteering:
		tag, in.steerTag = in.steerTag, ""
		if in.finishSteerWrite != nil {
			defer in.finishSteerWrite()
			in.finishSteerWrite = nil
		}
	}
	in.mu.Unlock()
	var n int
	var err error
	if kept, ok := in.WriteCloser.(keeperWriter); ok && (tag != "" || turn != 0) {
		n, err = kept.WriteTagged(p, tag, turn, delivery)
	} else {
		n, err = in.WriteCloser.Write(p)
	}
	if err != nil {
		in.broken.Store(true)
		_ = in.output.Close()
	}
	if prompt {
		in.mu.Lock()
		if in.unsent != nil {
			close(in.unsent)
			in.unsent = nil
		}
		in.mu.Unlock()
		if in.written != nil && method == acp.AgentMethodSessionPrompt {
			in.written(turn, err)
		}
	}
	return n, err
}

// answersPrompt reports whether line, one line of the agent's output, is its
// answer to the latest session/prompt.
func (in *agentInput) answersPrompt(line []byte) bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	var m rpcHead
	if in.promptID == "" || !bytes.Contains(line, []byte(`"id"`)) || json.Unmarshal(line, &m) != nil ||
		m.Method != "" || string(m.ID) != in.promptID {
		return false
	}
	in.promptID = ""
	return true
}

// sendingPrompt holds a cancel back until the next session/prompt, which
// delivers what tag names and starts turn, is written, or until the returned
// release is called.
func (in *agentInput) sendingPrompt(tag string, turn int64) func() {
	unsent := make(chan struct{})
	in.mu.Lock()
	in.unsent = unsent
	in.promptTag, in.promptTurn = tag, turn
	in.mu.Unlock()
	return func() {
		in.mu.Lock()
		defer in.mu.Unlock()
		if in.unsent == unsent {
			close(unsent)
			in.unsent = nil
		}
	}
}

func (in *agentInput) promptUnsent() <-chan struct{} {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.unsent
}

// gatedReader holds back reads until open is closed: the SDK's receive loop
// starts inside NewConnection and reads the logger SetLogger writes.
type gatedReader struct {
	open <-chan struct{}
	r    io.Reader
}

func (g gatedReader) Read(p []byte) (int, error) {
	<-g.open
	return g.r.Read(p)
}

// relay copies the agent's output to the SDK, with answeredMarker behind the
// answer to each session/prompt.
func (c *Conn) relay(dst *io.PipeWriter, src io.Reader) {
	br := bufio.NewReaderSize(src, 64<<10)
	defer func() { _ = dst.Close() }()
	for {
		line, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			line = bytes.Clone(line)
			for errors.Is(err, bufio.ErrBufferFull) && len(line) < 12<<20 {
				var more []byte
				more, err = br.ReadSlice('\n')
				line = append(line, more...)
			}
		}
		if err != nil && !errors.Is(err, io.EOF) {
			_ = dst.CloseWithError(err)
			return
		}
		if len(line) == 0 {
			return
		}
		// An 8 MiB image fits in 12 MiB of JSON, but not in the SDK's
		// 10 MiB scanner after base64 encoding. Only bridge notifications.
		if len(line) > 10<<20 {
			var msg struct {
				rpcHead
				Params json.RawMessage `json:"params"`
			}
			if json.Unmarshal(line, &msg) != nil || len(msg.ID) != 0 || msg.Method != acp.ClientMethodSessionUpdate {
				_ = dst.CloseWithError(bufio.ErrTooLong)
				return
			}
			select {
			case c.largeUpdate <- msg.Params:
			case <-c.rpc.Done():
				return
			}
			line = []byte(`{"jsonrpc":"2.0","method":"` + c.largeMarker + `"}` + "\n")
		}
		c.noteRequest(line)
		answered := c.w.answersPrompt(line)
		if answered {
			c.answers.Add(1)
		}
		if _, err = dst.Write(line); err != nil {
			return
		}
		if answered {
			if _, err = dst.Write(answeredLine); err != nil {
				return
			}
		}
	}
}

// noteRequest records the JSON-RPC id of an agent request that waits for a
// person, for its handler.
func (c *Conn) noteRequest(line []byte) {
	if !bytes.Contains(line, []byte(acp.ClientMethodSessionRequestPermission)) && !bytes.Contains(line, []byte(acp.ClientMethodElicitationCreate)) {
		return
	}
	var m struct {
		rpcHead
		Params json.RawMessage `json:"params"`
	}
	if json.Unmarshal(line, &m) != nil || len(m.ID) == 0 ||
		(m.Method != acp.ClientMethodSessionRequestPermission && m.Method != acp.ClientMethodElicitationCreate) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rpcIDs[string(m.Params)] = append(c.rpcIDs[string(m.Params)], string(m.ID))
}

// takeRPCID returns the JSON-RPC id noteRequest recorded for the request
// with params, the oldest first among identical ones.
func (c *Conn) takeRPCID(params json.RawMessage) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := c.rpcIDs[string(params)]
	if len(ids) == 0 {
		return ""
	}
	if len(ids) == 1 {
		delete(c.rpcIDs, string(params))
	} else {
		c.rpcIDs[string(params)] = ids[1:]
	}
	return ids[0]
}
