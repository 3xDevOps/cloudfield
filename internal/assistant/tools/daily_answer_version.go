package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/ops"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// answerKey is the idempotency key of the Assistant's answer to version
// of question id, the same for every try of the same answer.
func answerKey(id string, version int, optionID, text string) string {
	answer := "text:" + text
	if optionID != "" {
		answer = "option:" + optionID
	}
	sum := sha256.Sum256([]byte(answer))
	return fmt.Sprintf("assistant-answer-%s-v%d-%s", id, version, hex.EncodeToString(sum[:])[:16])
}

// pinnedAnswer is req's params with the version read and the answer's
// key, replacing any the Assistant sent; with replayOnly, they ask only for
// the result that key already had.
func pinnedAnswer(req protocol.Request, p protocol.QuestionAnswerParams, version int, replayOnly bool) (json.RawMessage, *protocol.Error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(req.Params, &fields); err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": " + err.Error()}
	}
	delete(fields, "replay_only")
	fields["version"], _ = json.Marshal(version)
	fields["idempotency_key"], _ = json.Marshal(answerKey(p.QuestionID, version, p.OptionID, p.Text))
	if replayOnly {
		fields["replay_only"] = json.RawMessage("true")
	}
	params, err := json.Marshal(fields)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: req.Method + ": " + err.Error()}
	}
	return params, nil
}

// replayDailyAnswer returns, with no card, the result the Assistant's
// answer already had under its key, while assistant-actions is on: a retry
// after a lost reply gets the first answer's result, not a second card. A
// call with replay_only ends here, with the server's refusal when nothing
// was recorded; any other goes on to its card. A turn the Assistant
// started on its own replays nothing: its door decides every answer.
func (s *Server) replayDailyAnswer(ctx context.Context, req protocol.Request) (json.RawMessage, bool, *protocol.Error) {
	if req.Method != protocol.MethodQuestionAnswer || !s.Actions || s.Wake {
		return nil, false, nil
	}
	p, err := protocol.DecodeParams[protocol.QuestionAnswerParams](req.Params)
	if err != nil || p.QuestionID == "" {
		return nil, false, nil
	}
	params, rpcErr := pinnedAnswer(req, p, max(p.Version, 1), true)
	if rpcErr != nil {
		return nil, false, rpcErr
	}
	result, rpcErr := s.Caller.Call(ctx, req.Method, params)
	switch {
	case rpcErr == nil:
		return result, true, nil
	case p.ReplayOnly:
		return nil, false, rpcErr
	}
	return nil, false, nil
}

// pinAnswerVersion refuses an answer to a version q no longer has, or to
// none for a replaced q, or to a replaced q's version cloudfield_needs_attention
// has not returned in the conversation, and pins c's call to q's version and the
// answer's key. A call that already carries its pin is an approved card's, which a
// replacement since stops as a changed fact. The server's version pin
// refuses it again at run.
func pinAnswerVersion(req protocol.Request, p protocol.QuestionAnswerParams, q *protocol.AttentionQuestion, shown ShownVersions, c *protocol.AssistantConfirmation) *protocol.Error {
	version := max(p.Version, 1)
	if version != q.Version && p.IdempotencyKey == answerKey(p.QuestionID, version, p.OptionID, p.Text) {
		return replacedSince(q.Version)
	}
	if version != q.Version {
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
			"%s: question %s is at version %d now; read it again and answer that version", req.Method, q.ID, q.Version)}
	}
	if q.Version > 1 && (shown == nil || !shown.Seen(q.ID, q.Version)) {
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
			"%s: you have not read version %d of question %s; read it with cloudfield_get_session, then answer the version it shows", req.Method, q.Version, q.ID)}
	}
	params, rpcErr := pinnedAnswer(req, p, q.Version, false)
	if rpcErr != nil {
		return rpcErr
	}
	c.Params = params
	return nil
}

// replacedLine says how often the session replaced q, for a card's
// Version line; none for a question never replaced.
func replacedLine(q *protocol.AttentionQuestion) []protocol.DailyLine {
	switch {
	case q.Version <= 1:
		return nil
	case q.Version == 2:
		return []protocol.DailyLine{{Label: "Version", Value: "2 (the session replaced its question once)"}}
	}
	return []protocol.DailyLine{{Label: "Version", Value: fmt.Sprintf("%d (the session replaced its question %d times)", q.Version, q.Version-1)}}
}

// Only questions actually shown by the inbox or session detail count as read.
func (s *Server) sawVersions(params, result json.RawMessage) {
	p, err := protocol.DecodeParams[protocol.AttentionListParams](params)
	var res protocol.AttentionListResult
	if s.Shown == nil || err != nil || !p.Shown && p.ShownRunID == "" || json.Unmarshal(result, &res) != nil {
		return
	}
	if p.ShownRunID != "" {
		for _, list := range [][]protocol.AttentionItem{res.Items, res.Optional} {
			for _, it := range list {
				if it.RunID == p.ShownRunID && it.Question != nil {
					s.Shown.Saw(it.Question.ID, it.Question.Version)
				}
			}
		}
		return
	}
	for _, it := range ops.ShownAttention(res.Items) {
		if it.Question != nil {
			s.Shown.Saw(it.Question.ID, it.Question.Version)
		}
	}
}

// replacedSince refuses an approved answer to a question the session
// replaced since; it is at version now.
func replacedSince(version int) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeConflict, Data: factChanged, Message: fmt.Sprintf(
		"Nothing was run: the session replaced this question; it is at version %d now.", version)}
}

// AnswerReplaced refuses approved card c's answer when Needs you lists its
// question at another version than the one c pinned. A question Needs you
// no longer lists is left to the server, which judges it as it runs.
func (s *Server) AnswerReplaced(ctx context.Context, c protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.QuestionAnswerParams](c.Params)
	if err != nil {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: "Nothing was run: " + err.Error()}
	}
	var res protocol.AttentionListResult
	if rpcErr := s.call(ctx, protocol.MethodAttentionList, protocol.AttentionListParams{}, &res); rpcErr != nil {
		return &protocol.Error{Code: rpcErr.Code, Message: "Nothing was run: the question could not be read again: " + rpcErr.Message}
	}
	for it := range res.All() {
		if q := it.Question; it.Kind == protocol.AttentionKindAsk && q != nil && q.ID == p.QuestionID && q.Version != max(p.Version, 1) {
			return replacedSince(q.Version)
		}
	}
	return nil
}

// ReplacedOnRun is the server's refusal rpcErr of a question.answer to a
// version the session replaced, as the changed fact it is; nil for any
// other result.
func ReplacedOnRun(method string, rpcErr *protocol.Error) *protocol.Error {
	if method != protocol.MethodQuestionAnswer || rpcErr == nil || rpcErr.Code != protocol.CodeConflict {
		return nil
	}
	var refusal protocol.QuestionRefusal
	if json.Unmarshal(rpcErr.Data, &refusal) != nil || refusal.Reason != protocol.ErrorReasonVersionChanged {
		return nil
	}
	return replacedSince(refusal.Version)
}
