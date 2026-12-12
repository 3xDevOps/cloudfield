package scheduler

import (
	"bufio"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"slices"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// omp --resume opens the live session for writing. Give a separate,
// ephemeral invocation just the recent main chat instead, never thoughts,
// tool output, attachments or messages from before a conversation reset.
func (s *Scheduler) ompSidePrompt(id domain.RunID, question string, history []SideExchange) ([]byte, error) {
	page, err := s.ACPHistory(id, 0, 256)
	if err != nil {
		return nil, fmt.Errorf("read the conversation: %w", err)
	}
	return ompSideInput(page.Items, question, history)
}

func ompSideInput(items []acphost.Item, question string, history []SideExchange) ([]byte, error) {
	const maxBytes = 32 << 10
	type message struct {
		Role string `json:"role"`
		Text string `json:"text"`
	}
	var chat []message
	left := maxBytes
	for _, item := range slices.Backward(items) {
		// Standard may have started a different conversation. Restoring
		// that conversation successfully does not emit a reset.
		if left <= 0 || item.Kind == acphost.KindReset || item.Notice != nil && item.Notice.Title == switchedFromStandard {
			break
		}
		m := item.Message
		if item.Kind != acphost.KindMessage || m == nil || m.ParentID != "" || m.Text == "" {
			continue
		}
		text := m.Text[max(0, len(m.Text)-left):]
		chat = append(chat, message{m.Role, text})
		left -= len(text)
	}
	slices.Reverse(chat)
	// Keep the most recent complete exchanges that fit alongside the chat.
	left = maxBytes
	for i, exchange := range slices.Backward(history) {
		left -= len(exchange.Question) + len(exchange.Response)
		if left < 0 {
			history = history[i+1:]
			break
		}
	}
	data, err := json.Marshal(struct {
		Conversation []message      `json:"conversation"`
		History      []SideExchange `json:"history,omitempty"`
		Question     string         `json:"question"`
	}{chat, history, question})
	if err != nil {
		return nil, fmt.Errorf("encode the side question: %w", err)
	}
	return data, nil
}

// A single btw request owns this ephemeral RPC session. Unlike a print-mode
// prompt it does not expand @file mentions, even on CLIs with --no-tools.
func askOMPSideQuestion(in io.Writer, out io.Reader, prompt []byte) (string, error) {
	if err := json.NewEncoder(in).Encode(map[string]string{"type": "btw", "id": sideQuestionID, "question": string(prompt)}); err != nil {
		return "", fmt.Errorf("%w: %w", errSideQuestionExited, err)
	}
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, sideQuestionLineMax)
	for lines.Scan() {
		var frame struct {
			Type, ID, Error string
			Success         bool
			Record          struct{ Status, Answer, Error string }
		}
		if json.Unmarshal(lines.Bytes(), &frame) != nil {
			continue
		}
		switch {
		case frame.Type == "response" && frame.ID == sideQuestionID && !frame.Success:
			return "", fmt.Errorf("the agent's CLI could not answer: %s", truncateRunes(frame.Error, sideQuestionErrorMax))
		case frame.Type == "btw_record" && frame.Record.Status == "complete":
			return sideQuestionAnswer(frame.Record.Answer)
		case frame.Type == "btw_record" && frame.Record.Status != "running":
			return "", fmt.Errorf("the agent's CLI could not answer: %s", truncateRunes(cmp.Or(frame.Record.Error, frame.Record.Status), sideQuestionErrorMax))
		}
	}
	if err := lines.Err(); err != nil {
		return "", fmt.Errorf("read the agent's CLI: %w", err)
	}
	return "", errSideQuestionExited
}
