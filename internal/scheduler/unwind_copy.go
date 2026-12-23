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
	"net/textproto"
	"slices"
	"strconv"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// copyFrameMax bounds one answer of a copier, which can hold every message of
// a conversation.
const copyFrameMax = 64 << 20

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

// copier speaks to the program an agent's CopyArgs start for a conversation.
type copier interface {
	// messages are those people sent in it, oldest first.
	messages() ([]sentMessage, error)
	// copyBefore copies it up to message id, and returns the copy's id and
	// what the agent lists as sent in that.
	copyBefore(id string) (string, []sentMessage, error)
}

// copyConversation copies the agent's conversation up to the message at with
// its CLI in run's sandbox, and checks that the copy ends there. The copy of
// what is before the first message is no conversation: "".
func (s *Scheduler) copyConversation(ctx context.Context, run domain.RunID, profile harness.Profile, conversation string, at acphost.Sent) (string, error) {
	managed, ok := s.cfg.Runtime.(runtime.ManagedExecRuntime)
	if !ok {
		return "", fmt.Errorf("%w: the runtime cannot run a managed exec", runtime.ErrExecUnavailable)
	}
	live, err := s.ResolveLiveRun(ctx, run, true)
	if err != nil {
		return "", err
	}
	exec, err := managed.StartExecPipe(ctx, live.ContainerID, runtime.ExecSpec{
		Argv: profile.CopyCommand(conversation), WorkingDir: s.cfg.WorktreeMount,
		Env: slices.Clone(enhancedExecEnv), CreationKey: "copy-" + rand.Text(),
	})
	if err != nil {
		return "", fmt.Errorf("start the agent's CLI: %w", err)
	}
	return talk(ctx, s, exec, errCopierExited, func(in io.Writer, out io.Reader) (string, error) {
		return copyBefore(newCopier(profile.Name, conversation, in, out), at)
	})
}

func copyBefore(c copier, at acphost.Sent) (string, error) {
	messages, err := c.messages()
	if err != nil {
		return "", err
	}
	texts := sentTexts(messages)
	n, err := at.Find(texts)
	if err != nil || n == 0 {
		return "", err
	}
	id, kept, err := c.copyBefore(messages[n].ID)
	if err != nil {
		return "", err
	}
	if !domain.ValidAgentSessionID(id) || !slices.Equal(sentTexts(kept), texts[:n]) {
		return "", errors.New("the agent's copy does not end at the message")
	}
	return id, nil
}

func newCopier(name, conversation string, in io.Writer, out io.Reader) copier {
	switch name {
	case "copilot":
		return &copilotCopier{in: in, out: bufio.NewReader(out), conversation: conversation}
	case "omp", "pi":
		c := &rpcCopier{lines: newLines(in, out), list: "get_fork_messages", fork: "fork"}
		if name == "omp" {
			c.list, c.fork = "get_branch_messages", "branch"
		}
		return c
	}
	return &scriptCopier{newLines(in, out)}
}

type jsonLines struct {
	in  io.Writer
	out *bufio.Scanner
}

func newLines(in io.Writer, out io.Reader) jsonLines {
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

func (c *scriptCopier) read() (id string, messages []sentMessage, err error) {
	line, err := c.next()
	if err != nil {
		return "", nil, err
	}
	var frame struct {
		ID       string
		Messages []sentMessage
	}
	err = json.Unmarshal(line, &frame)
	return frame.ID, frame.Messages, err
}

func (c *scriptCopier) messages() ([]sentMessage, error) {
	_, messages, err := c.read()
	return messages, err
}

func (c *scriptCopier) copyBefore(id string) (string, []sentMessage, error) {
	if _, err := io.WriteString(c.in, id+"\n"); err != nil {
		return "", nil, fmt.Errorf("%w: %w", errCopierExited, err)
	}
	return c.read()
}

// rpcCopier speaks pi's RPC mode, which omp shares but for the names of two
// commands. A fork moves the CLI to the copy.
type rpcCopier struct {
	lines      jsonLines
	list, fork string
}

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

func (c *rpcCopier) copyBefore(id string) (string, []sentMessage, error) {
	var forked struct{ Cancelled bool }
	var before, after struct{ SessionID string }
	if err := c.call("get_state", "", &before); err != nil {
		return "", nil, err
	}
	if err := c.call(c.fork, id, &forked); err != nil {
		return "", nil, err
	}
	if err := c.call("get_state", "", &after); err != nil {
		return "", nil, err
	}
	if forked.Cancelled || after.SessionID == before.SessionID {
		return "", nil, errors.New("the agent's CLI made no copy")
	}
	messages, err := c.messages()
	return after.SessionID, messages, err
}

// copilotCopier speaks the JSON-RPC of copilot --headless, whose messages
// follow a Content-Length header.
type copilotCopier struct {
	in           io.Writer
	out          *bufio.Reader
	conversation string
	calls        int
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
		header, err := textproto.NewReader(c.out).ReadMIMEHeader()
		if err != nil {
			return fmt.Errorf("%w: %w", errCopierExited, err)
		}
		n, err := strconv.Atoi(header.Get("Content-Length"))
		if err != nil || n < 0 || n > copyFrameMax {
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
	params := map[string]any{"sessionId": conversation, "max": 1000}
	for {
		var page struct {
			Events []struct {
				ID, Type string
				Data     json.RawMessage
			}
			Cursor  string
			HasMore bool
		}
		if err := c.call("sessions.readPersistedEvents", params, &page); err != nil {
			return nil, err
		}
		for _, e := range page.Events {
			if e.Type != "user.message" {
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

func (c *copilotCopier) copyBefore(id string) (string, []sentMessage, error) {
	var forked struct{ SessionID string }
	if err := c.call("sessions.fork", map[string]string{"sessionId": c.conversation, "toEventId": id}, &forked); err != nil {
		return "", nil, err
	}
	messages, err := c.sent(forked.SessionID)
	return forked.SessionID, messages, err
}
