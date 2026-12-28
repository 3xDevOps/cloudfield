package scheduler

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// copyFrameMax bounds one answer of a copier, which can hold every message of
// a conversation.
const copyFrameMax = 10 << 20

// copyReadMax bounds all a copier answers. Copilot's lists what its tools
// printed too, twice.
const copyReadMax = 128 << 20

var errCopierExited = errors.New("the agent's CLI exited before it copied the conversation")

// sentMessage is a message people sent, as the agent's CLI lists it.
type sentMessage struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

func sentTexts(messages []sentMessage) []string {
	texts := make([]string, len(messages))
	for i, m := range messages {
		texts[i] = m.Text
	}
	return texts
}

// conversationCopy is what the agent's CLI made of a conversation up to a
// message.
type conversationCopy struct {
	ID       string
	Messages []sentMessage
	// Cost is the running cost the agent counts on from in the copy.
	Cost float64
	// File is where the agent keeps the copy, set when Cost is to be read
	// from it.
	File string `json:"-"`
	// Stray is a conversation the agent's CLI opened in place of the one
	// asked for.
	Stray string `json:"-"`
	// Empty is a copy the agent could not open, as nothing before the
	// message is left in its conversation.
	Empty bool
}

// copier speaks to the program an agent's CopyArgs start for a conversation.
type copier interface {
	// messages are those people sent in it, oldest first.
	messages() ([]sentMessage, error)
	// copyBefore copies it up to message id.
	copyBefore(id string) (conversationCopy, error)
}

// copyConversation copies the agent's conversation up to the message at with
// its CLI in r's sandbox, and checks that the copy ends there. The copy of
// what is before the first message has no ID: a new conversation.
func (s *Scheduler) copyConversation(ctx context.Context, r *domain.Run, profile harness.Profile, conversation string, at acphost.Sent) (made conversationCopy, err error) {
	managed, ok := s.cfg.Runtime.(runtime.ManagedExecRuntime)
	if !ok {
		return made, fmt.Errorf("%w: the runtime cannot run a managed exec", runtime.ErrExecUnavailable)
	}
	live, err := s.ResolveLiveRun(ctx, r.ID, true)
	if err != nil {
		return made, err
	}
	started := time.Now()
	exec, err := managed.StartExecPipe(ctx, live.ContainerID, runtime.ExecSpec{
		Argv: profile.CopyCommand(conversation), WorkingDir: s.cfg.WorktreeMount,
		Env: slices.Clone(enhancedExecEnv), CreationKey: "copy-" + rand.Text(),
	})
	if err != nil {
		return made, fmt.Errorf("start the agent's CLI: %w", err)
	}
	made, err = talk(ctx, s, exec, errCopierExited, func(in io.WriteCloser, out io.Reader) (conversationCopy, error) {
		limited := &io.LimitedReader{R: out, N: copyReadMax}
		c := newCopier(profile.Name, conversation, in, limited)
		copied, copyErr := copyBefore(c, at)
		if limited.N <= 0 {
			return conversationCopy{}, fmt.Errorf("the agent's CLI sent more than %d MiB", copyReadMax>>20)
		}
		if rpc, ok := c.(*rpcCopier); ok {
			copied.Stray = rpc.stray
		}
		if copied.ID != "" {
			// omp still copies the files that go with the conversation, and
			// exits after them once its input ends.
			_ = in.Close()
			_, _ = io.Copy(io.Discard, out)
		}
		return copied, copyErr
	})
	if made.Stray != "" {
		// omp also opens a conversation somebody went on with elsewhere,
		// which is older and stays.
		if strayErr := s.removeConversation(context.WithoutCancel(ctx), r, r.Harness, made.Stray, started); strayErr != nil {
			slog.Warn("scheduler: remove the conversation the agent's CLI left", "run", r.ID, "conversation", made.Stray, "error", strayErr)
		}
	}
	if err != nil || made.File == "" {
		return made, err
	}
	code, head, stderr, err := s.cfg.Runtime.Exec(ctx, live.ContainerID, []string{"head", "-n", "2", made.File}, s.cfg.WorktreeMount)
	if err == nil && code != 0 {
		err = fmt.Errorf("exit %d: %s", code, stderr)
	}
	if err == nil {
		made.Cost, err = forkCost(head)
	}
	if err != nil {
		return made, fmt.Errorf("read the cost of the copy: %w", err)
	}
	return made, nil
}

// forkCost is the cost omp counts on from in a copy, whose header records it:
// with that of every subagent of the conversation, removed ones too.
func forkCost(head string) (float64, error) {
	for line := range strings.Lines(head) {
		var header struct {
			Type         string
			ForkBaseline struct{ Own, Subagents float64 }
		}
		if json.Unmarshal([]byte(line), &header) == nil && header.Type == "session" {
			return header.ForkBaseline.Own + header.ForkBaseline.Subagents, nil
		}
	}
	return 0, errors.New("it has no header")
}

func copyBefore(c copier, at acphost.Sent) (conversationCopy, error) {
	messages, err := c.messages()
	if err != nil {
		return conversationCopy{}, err
	}
	texts := sentTexts(messages)
	n, err := at.Find(texts)
	if err != nil || n == 0 {
		return conversationCopy{}, err
	}
	made, err := c.copyBefore(messages[n].ID)
	if err != nil || made.Empty {
		return conversationCopy{}, err
	}
	if !domain.ValidAgentSessionID(made.ID) || !slices.Equal(sentTexts(made.Messages), texts[:n]) {
		return conversationCopy{}, errors.New("the agent's copy does not end at the message")
	}
	return made, nil
}

func newCopier(name, conversation string, in io.WriteCloser, out io.Reader) copier {
	switch name {
	case "copilot":
		return &copilotCopier{in: in, out: bufio.NewReader(out), conversation: conversation}
	case "omp", "pi":
		c := &rpcCopier{lines: newLines(in, out), conversation: conversation, list: "get_fork_messages", fork: "fork"}
		if name == "omp" {
			c.list, c.fork, c.omp = "get_branch_messages", "branch", true
		}
		return c
	}
	return &scriptCopier{newLines(in, out)}
}

type jsonLines struct {
	in  io.WriteCloser
	out *bufio.Scanner
}

func newLines(in io.WriteCloser, out io.Reader) jsonLines {
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, copyFrameMax)
	return jsonLines{in, lines}
}

func (l jsonLines) next() ([]byte, error) {
	if l.out.Scan() {
		return l.out.Bytes(), nil
	}
	return nil, cmp.Or(l.out.Err(), errCopierExited)
}

// scriptCopier speaks to a script of the harness package, which prints the
// messages, reads the id of one and prints the copy.
type scriptCopier struct{ jsonLines }

func (c *scriptCopier) read() (frame conversationCopy, err error) {
	line, err := c.next()
	if err == nil {
		err = json.Unmarshal(line, &frame)
	}
	return frame, err
}

func (c *scriptCopier) messages() ([]sentMessage, error) {
	frame, err := c.read()
	return frame.Messages, err
}

func (c *scriptCopier) copyBefore(id string) (conversationCopy, error) {
	if _, err := io.WriteString(c.in, id+"\n"); err != nil {
		return conversationCopy{}, fmt.Errorf("%w: %w", errCopierExited, err)
	}
	return c.read()
}

// rpcCopier speaks pi's RPC mode, which omp shares but for the names of two
// commands. A fork moves the CLI to the copy.
type rpcCopier struct {
	lines        jsonLines
	conversation string
	list, fork   string
	omp          bool
	// stray is what the CLI opened in place of a conversation the agent
	// holds: omp then goes on in a copy of the whole.
	stray string
}

type rpcState struct{ SessionID, SessionFile string }

func (c *rpcCopier) call(command, entry string, data any) error {
	request := map[string]string{"id": command, "type": command}
	if entry != "" {
		request["entryId"] = entry
	}
	if err := json.NewEncoder(c.lines.in).Encode(request); err != nil {
		return fmt.Errorf("%w: %w", errCopierExited, err)
	}
	for {
		line, err := c.lines.next()
		if err != nil {
			return err
		}
		var frame struct {
			Type, Command, Error string
			Success              bool
			Data                 json.RawMessage
		}
		if json.Unmarshal(line, &frame) != nil || frame.Type != "response" || frame.Command != command {
			continue
		}
		if !frame.Success {
			return fmt.Errorf("the agent's CLI refused %s: %s", command, frame.Error)
		}
		return json.Unmarshal(frame.Data, data)
	}
}

func (c *rpcCopier) messages() ([]sentMessage, error) {
	// An omp that is started again must find the first command unread.
	for ready := !c.omp; !ready; {
		line, err := c.lines.next()
		if err != nil {
			return nil, err
		}
		var frame struct{ Type string }
		ready = json.Unmarshal(line, &frame) == nil && frame.Type == "ready"
	}
	var opened rpcState
	if err := c.call("get_state", "", &opened); err != nil {
		return nil, err
	}
	if opened.SessionID != c.conversation {
		c.stray = opened.SessionID
	}
	return c.sent()
}

func (c *rpcCopier) sent() ([]sentMessage, error) {
	var data struct {
		Messages []struct{ EntryID, Text string }
	}
	if err := c.call(c.list, "", &data); err != nil {
		return nil, err
	}
	messages := make([]sentMessage, len(data.Messages))
	for i, m := range data.Messages {
		messages[i] = sentMessage{ID: m.EntryID, Text: m.Text}
	}
	return messages, nil
}

func (c *rpcCopier) copyBefore(id string) (made conversationCopy, err error) {
	var forked struct{ Cancelled bool }
	var after rpcState
	if c.omp {
		// omp counts subagents of before it started once asked for these.
		if err = c.call("get_session_stats", "", new(any)); err != nil {
			return made, err
		}
	}
	if err = c.call(c.fork, id, &forked); err != nil {
		return made, err
	}
	if err = c.call("get_state", "", &after); err != nil {
		return made, err
	}
	if forked.Cancelled || after.SessionID == c.conversation || after.SessionID == c.stray {
		return made, errors.New("the agent's CLI made no copy")
	}
	made.ID = after.SessionID
	if c.omp {
		made.File = after.SessionFile
	}
	made.Messages, err = c.sent()
	return made, err
}

// copilotCopier speaks the JSON-RPC of copilot --headless, whose messages
// follow a Content-Length header.
type copilotCopier struct {
	in           io.Writer
	out          *bufio.Reader
	conversation string
	calls        int
}

// length reads the header of an answer, whose lines the reader's buffer bounds.
func (c *copilotCopier) length() (int, error) {
	for n := -1; ; {
		line, err := c.out.ReadSlice('\n')
		if err != nil {
			return 0, err
		}
		name, value, _ := strings.Cut(strings.TrimSpace(string(line)), ":")
		switch {
		case name == "":
			return n, nil
		case strings.EqualFold(name, "Content-Length"):
			if n, err = strconv.Atoi(strings.TrimSpace(value)); err != nil {
				return 0, err
			}
		}
	}
}

func (c *copilotCopier) call(method string, params, result any) error {
	c.calls++
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": c.calls, "method": method, "params": params})
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintf(c.in, "Content-Length: %d\r\n\r\n%s", len(body), body); err != nil {
		return fmt.Errorf("%w: %w", errCopierExited, err)
	}
	for {
		n, err := c.length()
		if err != nil {
			return fmt.Errorf("%w: %w", errCopierExited, err)
		}
		if n < 0 || n > copyFrameMax {
			return fmt.Errorf("unexpected answer of the agent's CLI: %d bytes", n)
		}
		frame := make([]byte, n)
		if _, err = io.ReadFull(c.out, frame); err != nil {
			return fmt.Errorf("%w: %w", errCopierExited, err)
		}
		var answer struct {
			ID     any
			Method string
			Result json.RawMessage
			Error  *struct{ Message string }
		}
		if err = json.Unmarshal(frame, &answer); err != nil {
			return fmt.Errorf("read the agent's CLI: %w", err)
		}
		if answer.Method != "" || answer.ID != float64(c.calls) {
			continue
		}
		if answer.Error != nil {
			return fmt.Errorf("the agent's CLI refused %s: %s", method, answer.Error.Message)
		}
		return json.Unmarshal(answer.Result, result)
	}
}

func (c *copilotCopier) sent(conversation string) ([]sentMessage, error) {
	var messages []sentMessage
	params := map[string]any{"sessionId": conversation, "max": 100}
	for {
		var page struct {
			Events []struct {
				ID, Type, AgentID string
				Data              json.RawMessage
			}
			Cursor  string
			HasMore bool
		}
		if err := c.call("sessions.readPersistedEvents", params, &page); err != nil {
			return nil, err
		}
		for _, e := range page.Events {
			// A subagent's prompt is one too.
			if e.Type != "user.message" || e.AgentID != "" {
				continue
			}
			var data struct{ Content string }
			if err := json.Unmarshal(e.Data, &data); err != nil {
				return nil, fmt.Errorf("read the agent's messages: %w", err)
			}
			messages = append(messages, sentMessage{ID: e.ID, Text: data.Content})
		}
		if !page.HasMore || page.Cursor == "" {
			return messages, nil
		}
		params["cursor"] = page.Cursor
	}
}

func (c *copilotCopier) messages() ([]sentMessage, error) {
	if err := c.call("connect", struct{}{}, new(any)); err != nil {
		return nil, err
	}
	return c.sent(c.conversation)
}

func (c *copilotCopier) copyBefore(id string) (made conversationCopy, err error) {
	var forked struct{ SessionID string }
	if err = c.call("sessions.fork", map[string]string{"sessionId": c.conversation, "toEventId": id}, &forked); err != nil {
		return made, err
	}
	made.ID = forked.SessionID
	made.Messages, err = c.sent(made.ID)
	return made, err
}
