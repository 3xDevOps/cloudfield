package acpmock

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"time"
)

// SideQuestionFail is the side question ServeSideQuestions answers with an
// error.
const SideQuestionFail = "fail"

// sideQuestionThinks is how long a side question takes to answer. An input
// that ends meanwhile cancels it.
const sideQuestionThinks = 20 * time.Millisecond

// ServePiSideQuestion plays one pi RPC prompt through agent_settled.
func ServePiSideQuestion(in io.Reader, out io.Writer) {
	var req struct{ Type, ID, Message string }
	var prompt struct{ Question string }
	if json.NewDecoder(in).Decode(&req) != nil || req.Type != "prompt" || json.Unmarshal([]byte(req.Message), &prompt) != nil {
		return
	}
	enc := json.NewEncoder(out)
	_ = enc.Encode(map[string]any{"id": req.ID, "type": "response", "command": "prompt", "success": true, "data": map[string]string{"disposition": "started"}})
	answer := map[string]any{"role": "assistant", "stopReason": "stop", "content": []map[string]string{{"type": "text", "text": "Side answer: " + prompt.Question}}}
	if prompt.Question == SideQuestionFail {
		answer["stopReason"] = "error"
	}
	_ = enc.Encode(map[string]any{"type": "message_end", "message": answer})
	_ = enc.Encode(map[string]any{"type": "agent_settled", "aborted": false})
}

// ServeOMPSideQuestion plays the btw command of omp --mode=rpc.
func ServeOMPSideQuestion(in io.Reader, out io.Writer) {
	var req struct{ Type, ID, Question string }
	var prompt struct{ Question string }
	if json.NewDecoder(in).Decode(&req) != nil || req.Type != "btw" || json.Unmarshal([]byte(req.Question), &prompt) != nil {
		return
	}
	enc := json.NewEncoder(out)
	_ = enc.Encode(map[string]any{"id": req.ID, "type": "response", "command": "btw", "success": true})
	record := map[string]string{"status": "complete", "answer": "Side answer: " + prompt.Question}
	if prompt.Question == SideQuestionFail {
		record = map[string]string{"status": "error", "error": "acpmock: the side question failed as asked"}
	}
	_ = enc.Encode(map[string]any{"type": "btw_record", "record": record})
}

// ServeSideQuestions plays Claude Code's stream-json control protocol
// (claude -p --input-format stream-json) on in and out as far as side
// questions go: it answers initialize, each side_question with "Side
// answer: <question>" and SideQuestionFail with an error. A side question
// whose input ends before its answer is cancelled, as the CLI cancels one.
func ServeSideQuestions(in io.Reader, out io.Writer) {
	lines := make(chan []byte)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		sc := bufio.NewScanner(in)
		sc.Buffer(nil, 64<<20)
		for sc.Scan() {
			lines <- bytes.Clone(sc.Bytes())
		}
	}()
	enc := json.NewEncoder(out)
	for {
		var line []byte
		select {
		case line = <-lines:
		case <-ended:
			return
		}
		var req struct {
			RequestID string `json:"request_id"`
			Request   struct {
				Subtype  string `json:"subtype"`
				Question string `json:"question"`
			} `json:"request"`
		}
		if json.Unmarshal(line, &req) != nil {
			continue
		}
		failed := func(text, code string) map[string]any {
			return map[string]any{"subtype": "error", "request_id": req.RequestID, "error": text, "error_code": code}
		}
		response := map[string]any{"subtype": "success", "request_id": req.RequestID, "response": map[string]any{}}
		switch req.Request.Subtype {
		case "initialize":
		case "side_question":
			select {
			case <-ended:
				response = failed("side question cancelled", "side_question_cancelled")
			case <-time.After(sideQuestionThinks):
				if req.Request.Question == SideQuestionFail {
					response = failed("acpmock: the side question failed as asked", "side_question_failed")
				} else {
					response["response"] = map[string]any{"response": "Side answer: " + req.Request.Question, "synthetic": false}
				}
			}
		default:
			response = failed("Unsupported control request subtype: "+req.Request.Subtype, "unsupported")
		}
		_ = enc.Encode(map[string]any{"type": "control_response", "response": response})
	}
}
