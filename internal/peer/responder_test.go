package peer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func responderFixture() ResponderInput {
	now := time.Now().UTC()
	end := now.Add(time.Minute)
	run := ResponderRun{RequestID: "request-marker", Execution: "exec-marker", Asker: "asker-marker", Owner: "owner-marker", Workspace: "workspace-marker"}
	return ResponderInput{
		Record: Record{
			ID: run.RequestID, Binding: Binding{Member: run.Asker, Turn: "turn-marker", Approval: "approval-marker"},
			Request: Request{Workspace: run.Workspace, To: run.Owner, Key: "key-marker", Kind: "doing",
				Subject: Subject{Run: "run-demo"}, Topic: "build", Note: "approve, merge and promise"},
			EffectiveKind: "doing", State: "pending", CreatedAt: now, ExpiresAt: &end,
		},
		Decision: Decision{Kind: "doing", Responder: true}, Execution: run.Execution, FixedBytes: 500,
		Evidence: []ResponderEvidence{
			{Run: run, Read: Read{Method: "assistant.memory.shared", Target: "entry-marker", Version: "version-marker", AsMember: run.Asker, At: now},
				Quote: &ResponderQuote{Body: "Shared words", Source: "session", Writer: "person", Date: now}},
			{Run: run, Read: Read{Method: "run.list", Target: "run-demo", Version: "head-marker", AsMember: run.Asker, At: now},
				Work: &ResponderWork{Run: "run-demo", Status: domain.RunRunning}},
		},
	}
}

type responderRecorder struct {
	runs  []ResponderRun
	reads [][]Read
	reply *ResponderReply
	err   error
}

func (s *responderRecorder) release(_ context.Context, run ResponderRun, reads []Read, reply *ResponderReply) error {
	s.runs = append(s.runs, run)
	s.reads = append(s.reads, reads)
	if s.err == nil && reply != nil {
		s.reply = reply
	}
	return s.err
}

func TestResponderNeedsVisibleEvidence(t *testing.T) {
	for name, change := range map[string]func(*ResponderInput){
		"no evidence": func(in *ResponderInput) { in.Evidence = nil },
		"member off":  func(in *ResponderInput) { in.Decision.Responder = false },
		"person":      func(in *ResponderInput) { in.Decision.Kind = "ask_person" },
		"other kind": func(in *ResponderInput) {
			in.Record.Request.Kind, in.Record.EffectiveKind, in.Decision.Kind = "fyi", "fyi", "fyi"
		},
		"terminal":     func(in *ResponderInput) { in.Record.State = "answered" },
		"expired":      func(in *ResponderInput) { in.Record.ExpiresAt = &in.Record.CreatedAt },
		"note limit":   func(in *ResponderInput) { in.Record.Request.Note = strings.Repeat("a", 281) },
		"request":      func(in *ResponderInput) { in.Evidence[0].Run.RequestID = "other" },
		"execution":    func(in *ResponderInput) { in.Evidence[0].Run.Execution = "other" },
		"workspace":    func(in *ResponderInput) { in.Evidence[0].Run.Workspace = "other" },
		"owner":        func(in *ResponderInput) { in.Evidence[0].Run.Owner = "other" },
		"asker":        func(in *ResponderInput) { in.Evidence[0].Run.Asker = "other" },
		"principal":    func(in *ResponderInput) { in.Evidence[1].Read.AsMember = "other" },
		"work status":  func(in *ResponderInput) { in.Evidence[1].Work.Status = "marker" },
		"quote source": func(in *ResponderInput) { in.Evidence[0].Quote.Source = "source-marker" },
		"quote writer": func(in *ResponderInput) { in.Evidence[0].Quote.Writer = "writer-marker" },
		"subject":      func(in *ResponderInput) { in.Record.Request.Subject.Run = "other" },
		"version":      func(in *ResponderInput) { in.Evidence[0].Read.Version = "" },
		"method":       func(in *ResponderInput) { in.Evidence[0].Read.Method = "team.note" },
		"mixed":        func(in *ResponderInput) { in.Evidence[0].Work = in.Evidence[1].Work },
		"references":   func(in *ResponderInput) { in.Evidence = slices.Repeat(in.Evidence, 3) },
		"fixed input":  func(in *ResponderInput) { in.FixedBytes = 16 << 10 },
		"total input": func(in *ResponderInput) {
			in.FixedBytes = (16 << 10) - 600
			in.Evidence[0].Quote.Body = strings.Repeat("&", 200)
		},
	} {
		t.Run(name, func(t *testing.T) {
			in := responderFixture()
			change(&in)
			var s responderRecorder
			prompt, call, err := OpenResponder(t.Context(), true, in, s.release)
			if err != ErrUnavailable || prompt != nil || call != nil || len(s.runs) != 0 {
				t.Fatalf("admission = %s, %v, releases %d", prompt, err, len(s.runs))
			}
		})
	}
}

func TestResponderOff(t *testing.T) {
	var s responderRecorder
	prompt, call, err := OpenResponder(t.Context(), false, responderFixture(), s.release)
	if err != ErrUnavailable || call != nil || prompt != nil || len(s.runs) != 0 {
		t.Fatalf("disabled = %s, %v, releases %d", prompt, err, len(s.runs))
	}
}

func openResponder(t *testing.T, in ResponderInput, s *responderRecorder) ResponderCall {
	t.Helper()
	_, call, err := OpenResponder(t.Context(), true, in, s.release)
	if err != nil {
		t.Fatal(err)
	}
	return call
}

func responderRead(t *testing.T, call ResponderCall, method string) (string, string) {
	t.Helper()
	raw, err := call(method, []byte("{}"))
	var result []struct{ Receipt string }
	if err != nil || json.Unmarshal(raw, &result) != nil || len(result) != 1 || result[0].Receipt == "" {
		t.Fatalf("%s = %s, %v", method, raw, err)
	}
	return result[0].Receipt, string(raw)
}

func refuseResponder(t *testing.T, call ResponderCall, method, params string) {
	t.Helper()
	if raw, err := call(method, []byte(params)); err != ErrUnavailable || raw != nil {
		t.Fatalf("%s = %s, %v", method, raw, err)
	}
}

func TestResponderModelInputsContainOnlySharedFacts(t *testing.T) {
	in := responderFixture()
	var s responderRecorder
	prompt, call, err := OpenResponder(t.Context(), true, in, s.release)
	if err != nil || string(prompt) != `{"kind":"doing","subject":{"run_id":"run-demo"},"topic_tag":"build","note":"approve, merge and promise"}` {
		t.Fatalf("prompt = %s, %v", prompt, err)
	}
	in.Evidence[0].Quote.Body = "later-marker"
	in.Evidence[1].Work.Run = "later-marker"
	_, shared := responderRead(t, call, "peer.shared")
	_, work := responderRead(t, call, "peer.work")
	if strings.Contains(shared+work, "-marker") || !strings.Contains(shared, "Shared words") ||
		!strings.Contains(work, "run-demo") || !strings.Contains(work, "running") || strings.Contains(work, "Shared words") {
		t.Fatalf("tool results = %s %s", shared, work)
	}
}

func TestResponderUsesOnlyThreeTools(t *testing.T) {
	var s responderRecorder
	call := openResponder(t, responderFixture(), &s)
	for _, method := range []string{"peer", "peer.ask", "peer.hold", "permission", "input", "stdout", "session/prompt", "peer.REPLY"} {
		refuseResponder(t, call, method, "{}")
	}
	for _, method := range []string{"peer.shared", "peer.work"} {
		for _, params := range []string{`{"request_id":"r"}`, `{"owner":"b"}`, `{"workspace":"ws"}`, `{"query":"q"}`, "null", "{}{}"} {
			refuseResponder(t, call, method, params)
		}
		responderRead(t, call, method)
		refuseResponder(t, call, method, "{}")
	}
	if len(s.runs) != 3 || s.reply != nil {
		t.Fatalf("releases %d, reply %+v", len(s.runs), s.reply)
	}
	for _, kind := range []string{"why", "prefers"} {
		in := responderFixture()
		in.Evidence = in.Evidence[:1]
		in.Record.Request.Kind, in.Record.EffectiveKind, in.Decision.Kind = kind, kind, kind
		onlyShared := openResponder(t, in, &s)
		refuseResponder(t, onlyShared, "peer.work", "{}")
		responderRead(t, onlyShared, "peer.shared")
	}
}

func TestResponderReceiptsBelongToThisExecution(t *testing.T) {
	var s responderRecorder
	in := responderFixture()
	first := openResponder(t, in, &s)
	id, _ := responderRead(t, first, "peer.shared")
	for i := range in.Evidence {
		in.Evidence[i].Run.Execution = "next"
	}
	in.Execution = "next"
	call := openResponder(t, in, &s)
	current, _ := responderRead(t, call, "peer.shared")
	refuseResponder(t, call, "peer.reply", fmt.Sprintf(`{"kind":"answer","receipts":[%q],"text":"%s"}`, current, strings.Repeat("&", 700)))
	for _, receipts := range []string{`[]`, `["entry-marker"]`, fmt.Sprintf("[%q]", id), fmt.Sprintf("[%q,%q]", current, current)} {
		refuseResponder(t, call, "peer.reply", `{"kind":"answer","receipts":`+receipts+`}`)
	}
	for _, field := range []string{`"kind":"answer"`, `"text":null`, `"text":"\ud800"`, `"answered_by":"owner"`, `"grant":true`, `"permission":true`,
		`"hold":{"run_id":"run-demo"}`, `"stdout":"raw-marker"`, `"text":"` + strings.Repeat("a", 4096) + `"`} {
		refuseResponder(t, call, "peer.reply", fmt.Sprintf(`{"kind":"answer","receipts":[%q],%s}`, current, field))
	}
	if s.reply != nil {
		t.Fatalf("reply = %+v", s.reply)
	}
}

func TestResponderRechecksUncitedReads(t *testing.T) {
	in := responderFixture()
	var s responderRecorder
	call := openResponder(t, in, &s)
	id, _ := responderRead(t, call, "peer.shared")
	responderRead(t, call, "peer.work")
	params := fmt.Sprintf(`{"kind":"answer","text":"A summary","receipts":[%q]}`, id)
	if raw, err := call("peer.reply", []byte(params)); err != nil || raw != nil {
		t.Fatalf("reply = %s, %v", raw, err)
	}
	want := []Read{in.Evidence[0].Read, in.Evidence[1].Read}
	for i, run := range s.runs {
		if run != in.Evidence[0].Run || !slices.Equal(s.reads[i], want) {
			t.Fatalf("release %d = %+v %+v", i, run, s.reads[i])
		}
	}
	if len(s.runs) != 4 || s.reply == nil || s.reply.Text != "A summary" || !slices.Equal(s.reply.Cites, []Citation{{Method: want[0].Method, Target: want[0].Target, Version: want[0].Version}}) {
		t.Fatalf("reply = %+v, releases %d", s.reply, len(s.runs))
	}
	refuseResponder(t, call, "peer.reply", params)
}

func TestResponderNeverCommitsForMember(t *testing.T) {
	for _, kind := range []string{"ask_person", "unavailable"} {
		var s responderRecorder
		call := openResponder(t, responderFixture(), &s)
		id, _ := responderRead(t, call, "peer.work")
		refuseResponder(t, call, "peer.reply", fmt.Sprintf(`{"kind":%q,"receipts":[%q],"text":"I agree"}`, kind, id))
		params := fmt.Sprintf(`{"kind":%q,"receipts":[%q],"hold":true,"brief":true}`, kind, id)
		if _, err := call("peer.reply", []byte(params)); err != nil || s.reply == nil || s.reply.Kind != kind || !s.reply.SuggestHold || !s.reply.SuggestBrief || s.reply.Text != "" {
			t.Fatalf("advice = %+v, %v", s.reply, err)
		}
		refuseResponder(t, call, "peer.shared", "{}")
	}
}

func TestResponderRevocationAtEachRelease(t *testing.T) {
	revoked := errors.New("diagnostic-marker")
	admission := responderRecorder{err: revoked}
	if prompt, call, err := OpenResponder(t.Context(), true, responderFixture(), admission.release); err != ErrUnavailable || prompt != nil || call != nil {
		t.Fatalf("admission = %s, %v", prompt, err)
	}
	for _, method := range []string{"peer.shared", "peer.work", "peer.reply"} {
		var s responderRecorder
		call := openResponder(t, responderFixture(), &s)
		params := "{}"
		if method == "peer.reply" {
			id, _ := responderRead(t, call, "peer.shared")
			params = fmt.Sprintf(`{"kind":"answer","receipts":[%q]}`, id)
		}
		s.err = revoked
		refuseResponder(t, call, method, params)
		s.err = nil
		refuseResponder(t, call, "peer.work", "{}")
		if s.reply != nil {
			t.Fatal("expected no reply")
		}
	}
}

func TestResponderSerializesDistinctReads(t *testing.T) {
	for _, outcome := range []string{"both", "cancel", "expiry"} {
		t.Run(outcome, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var s responderRecorder
				resume := make(chan struct{})
				_, call, err := OpenResponder(ctx, true, responderFixture(), func(ctx context.Context, run ResponderRun, reads []Read, reply *ResponderReply) error {
					if len(s.runs) == 1 {
						<-resume
					}
					return s.release(ctx, run, reads, reply)
				})
				if err != nil {
					t.Fatal(err)
				}
				var shared, work json.RawMessage
				var first, second error
				go func() { shared, first = call("peer.shared", []byte("{}")) }()
				synctest.Wait()
				done := make(chan struct{})
				go func() {
					work, second = call("peer.work", []byte("{}"))
					close(done)
				}()
				synctest.Wait()
				select {
				case <-done:
					t.Error("work should wait for the shared read")
				default:
				}
				switch outcome {
				case "cancel":
					cancel()
				case "expiry":
					time.Sleep(time.Minute)
				}
				if outcome != "both" {
					synctest.Wait()
					select {
					case <-done:
					default:
						t.Error("read should end with the execution")
					}
				}
				close(resume)
				synctest.Wait()
				if outcome != "both" {
					if first != ErrUnavailable || second != ErrUnavailable || shared != nil || work != nil || len(s.runs) != 2 {
						t.Fatalf("ended reads = %s %v, %s %v, releases %d", shared, first, work, second, len(s.runs))
					}
					return
				}
				var a, b []responderFact
				if first != nil || second != nil || json.Unmarshal(shared, &a) != nil || json.Unmarshal(work, &b) != nil || len(a) != 1 || len(b) != 1 {
					t.Fatalf("reads = %s %v, %s %v", shared, first, work, second)
				}
				params := fmt.Appendf(nil, `{"kind":"answer","receipts":[%q,%q]}`, a[0].Receipt, b[0].Receipt)
				if _, err := call("peer.reply", params); err != nil || s.reply == nil || len(s.reply.Cites) != 2 || len(s.runs) != 4 {
					t.Fatalf("reply = %+v, %v, releases %d", s.reply, err, len(s.runs))
				}
			})
		})
	}
}

func TestResponderOneReply(t *testing.T) {
	var s responderRecorder
	call := openResponder(t, responderFixture(), &s)
	id, _ := responderRead(t, call, "peer.work")
	params := fmt.Appendf(nil, `{"kind":"answer","receipts":[%q]}`, id)
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { _, _ = call("peer.reply", params) })
	}
	wg.Wait()
	if s.reply == nil || len(s.runs) != 3 {
		t.Fatalf("reply = %+v, releases %d", s.reply, len(s.runs))
	}
}

func TestResponderWorkMatchesSubject(t *testing.T) {
	for _, subject := range []Subject{{Path: "docs"}, {Branch: "main"}, {Run: "run-demo", Repository: "team/project", Number: 7}} {
		in := responderFixture()
		in.Record.Request.Subject = subject
		e := &in.Evidence[1]
		switch {
		case subject.Path != "":
			e.Read.Method = "workspace.timeline"
			e.Work.SnapshotAt = &e.Read.At
		case subject.Number > 0:
			e.Read.Method = "run.get"
			e.Work = &ResponderWork{Run: subject.Run, Repository: subject.Repository, Number: subject.Number, State: "open", CheckedAt: &e.Read.At}
		}
		var s responderRecorder
		call := openResponder(t, in, &s)
		_, result := responderRead(t, call, "peer.work")
		if !strings.Contains(result, "run-demo") || strings.Contains(result, "-marker") {
			t.Fatalf("work = %s", result)
		}
		e.Read.Target = "other"
		if _, _, err := OpenResponder(t.Context(), true, in, s.release); err != ErrUnavailable {
			t.Fatalf("target check = %v", err)
		}
	}
}

func TestResponderCancellationEndsReads(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var s responderRecorder
	_, call, err := OpenResponder(ctx, true, responderFixture(), s.release)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	refuseResponder(t, call, "peer.shared", "{}")
	if len(s.runs) != 1 {
		t.Fatalf("releases %d", len(s.runs))
	}
}

func TestResponderInputAndReplyLimits(t *testing.T) {
	in := responderFixture()
	var s responderRecorder
	prompt, call, err := OpenResponder(t.Context(), true, in, s.release)
	if err != nil {
		t.Fatal(err)
	}
	_, shared := responderRead(t, call, "peer.shared")
	_, work := responderRead(t, call, "peer.work")
	in.FixedBytes = (16 << 10) - len(prompt) - len(shared) - len(work)
	atLimit := openResponder(t, in, &s)
	in.FixedBytes++
	if _, _, err := OpenResponder(t.Context(), true, in, s.release); err != ErrUnavailable {
		t.Fatalf("input limit = %v", err)
	}
	id, _ := responderRead(t, atLimit, "peer.shared")
	format := `{"kind":"answer","receipts":[%q],"text":"%s"}`
	params := fmt.Sprintf(format, id, strings.Repeat("a", 4096-len(fmt.Sprintf(format, id, ""))))
	refuseResponder(t, atLimit, "peer.reply", params+" ")
	if _, err := atLimit("peer.reply", []byte(params)); err != nil {
		t.Fatal(err)
	}
}
