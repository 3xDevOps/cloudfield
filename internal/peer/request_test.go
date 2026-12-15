package peer

import (
	"errors"
	"strings"
	"testing"
)

const requestJSON = `{"workspace_id":"ws-demo","to_member":"mem-b","kind":"owner_of","subject":{"run_id":"run-demo"},"topic_tag":"release","idempotency_key":"one"}`

func TestPeerSenderFromBinding(t *testing.T) {
	r, err := Decode([]byte(requestJSON))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Validate(Binding{Member: "mem-a", Turn: "one"}); err != nil {
		t.Fatal(err)
	}
	for _, b := range []Binding{{Turn: "one"}, {Member: "mem-a"}, {Member: r.To, Turn: "one"}} {
		if err := r.Validate(b); !errors.Is(err, ErrInvalid) {
			t.Errorf("binding %+v: %v", b, err)
		}
	}
}

func TestPeerClosedPayload(t *testing.T) {
	for _, extra := range []string{
		`"from_member":"mem-a"`, `"turn":"turn-a"`, `"approval":"card"`, `"answered_by":"server"`,
		`"kind":"owner_of"`, `"KIND":"owner_of"`, `"\u006bind":"owner_of"`, `"note":null`, `"note":"words"`,
	} {
		if _, err := Decode([]byte("{" + extra + "," + requestJSON[1:])); !errors.Is(err, ErrInvalid) {
			t.Errorf("extra %s: %v", extra, err)
		}
	}
	for _, subject := range []string{
		`null`, `{}`, `"run-demo"`, `{"run_id":"run-a","run_id":"run-b"}`,
		`{"run_id":"run-a","id":"run-b"}`, `{"run_id":"run-a","branch":"main"}`,
		`{"run_id":"run-a","number":0}`, `{"run_id":"run-a","number":-0}`, `{"run_id":" "}`, `{"run_id":"run-a","until":1}`,
		`{"run_id":"run-a","repository":"team/repo","number":4}`,
	} {
		raw := strings.Replace(requestJSON, `{"run_id":"run-demo"}`, subject, 1)
		if _, err := Decode([]byte(raw)); !errors.Is(err, ErrInvalid) {
			t.Errorf("subject %s: %v", subject, err)
		}
	}
	for _, raw := range []string{requestJSON + "{}", "null", "", "[]",
		strings.Replace(requestJSON, "mem-b", "mem-\xff", 1),
		strings.Replace(requestJSON, "release", "two words", 1),
		strings.Replace(requestJSON, "one", "", 1),
	} {
		if _, err := Decode([]byte(raw)); !errors.Is(err, ErrInvalid) {
			t.Errorf("payload %q: %v", raw, err)
		}
	}
}

func TestPeerKeyBindsPayload(t *testing.T) {
	r, err := Decode([]byte(requestJSON))
	if err != nil {
		t.Fatal(err)
	}
	retry := r
	retry.Key = "two"
	if retry.Hash() != r.Hash() {
		t.Fatal("key changed payload hash")
	}
	for _, change := range []func(*Request){
		func(p *Request) { p.To = "mem-c" },
		func(p *Request) { p.Workspace = "ws-other" },
		func(p *Request) { p.Topic = "build" },
		func(p *Request) { p.Kind = "working_on" },
		func(p *Request) { p.Subject.Run = "run-other" },
		func(p *Request) { p.Note = "note" },
	} {
		next := r
		change(&next)
		if next.Hash() == r.Hash() {
			t.Errorf("same hash for %+v", next)
		}
	}
}

func TestPeerSubjectKinds(t *testing.T) {
	b := Binding{Member: "mem-a", Turn: "turn-a"}
	pr := Subject{Run: "run-x", Repository: "team/project", Number: 12}
	for _, tc := range []struct {
		kind    string
		subject Subject
		note    bool
	}{
		{"working_on", Subject{Path: "internal/peer"}, false},
		{"working_on", Subject{Branch: "docs/main"}, false},
		{"status", pr, false},
		{"owner_of", Subject{Run: "run-x"}, false},
		{"may_i", pr, false},
		{"decision", Subject{}, false},
		{"preference", Subject{}, false},
		{"why", pr, true},
		{"prefers", Subject{}, true},
		{"doing", Subject{Run: "run-x"}, true},
		{"hold", Subject{Run: "run-x", Until: 1}, false},
		{"ask_person", Subject{}, true},
		{"fyi", Subject{}, true},
	} {
		r := Request{Workspace: "ws-test", To: "mem-b", Topic: strings.Repeat("t", 64), Kind: tc.kind, Subject: tc.subject, Key: strings.Repeat("k", 256)}
		if err := r.Validate(b); err != nil {
			t.Errorf("%s: %v", tc.kind, err)
		}
		r.Note = strings.Repeat("ç", 140)
		if (r.Validate(b) == nil) != tc.note {
			t.Errorf("%s at note limit", tc.kind)
		}
		r.Note += "a"
		if r.Validate(b) == nil {
			t.Errorf("%s over note limit", tc.kind)
		}
		r.Note = ""
		r.Topic += "t"
		if r.Validate(b) == nil {
			t.Errorf("%s over topic limit", tc.kind)
		}
	}
}
