package hostcall

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
)

// The journal keeps the class of a refusal beside the answer and not in
// it, so an agent from before the class reads the answer as it always
// did, and gives it back after a restart. It keeps one of the four classes
// of a refused call and nothing else.
func TestJournalKeepsTheClassOfARefusalBesideItsAnswer(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	answers := map[string]*hostpb.CallReply{
		"op-memory":  {Status: StatusRefused, Error: "no room", RefusedClass: "memory"},
		"op-figures": {Status: StatusRefused, Error: "no room", RefusedClass: "4096 bytes of /var/lib"},
		"op-done":    {Status: StatusDone, RefusedClass: "disk"},
		"op-plain":   {Status: StatusRefused, Error: "no"},
	}
	do := func(_ context.Context, q *hostpb.CallRequest) *hostpb.CallReply { return answers[q.GetOpId()] }
	want := map[string]string{"op-memory": "memory", "op-figures": "", "op-done": "", "op-plain": ""}
	ids := []string{"op-memory", "op-figures", "op-done", "op-plain"}

	r := openRunner(t, path, do, time.Now())
	for i, id := range ids {
		if got := r.Call(context.Background(), req(id, "run-a", 1, int64(i+1), "admit")); got.GetRefusedClass() != want[id] {
			t.Errorf("the answer to %s has the class %q, want %q", id, got.GetRefusedClass(), want[id])
		}
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Unix(0, 409600000)
	extra, err := marshalLine(at, phaseEnd, req("op-figures", "run-a", 1, 2, "admit"), answers["op-figures"])
	if err != nil {
		t.Fatal(err)
	}
	classes := 0
	dec := json.NewDecoder(bytes.NewReader(append(data, extra...)))
	for dec.More() {
		var l struct {
			Class json.RawMessage `json:"class"`
			Reply json.RawMessage `json:"reply"`
		}
		if err := dec.Decode(&l); err != nil {
			t.Fatal(err)
		}
		if l.Class != nil {
			classes++
			if string(l.Class) != `"memory"` {
				t.Errorf("unexpected journal class %s", l.Class)
			}
		}
		if bytes.Contains(l.Reply, []byte("refused_class")) || bytes.Contains(l.Reply, []byte("refusedClass")) || bytes.Contains(l.Reply, []byte("4096")) {
			t.Errorf("unexpected class in reply %s", l.Reply)
		}
	}
	if classes != 1 {
		t.Fatalf("journal has %d classes, want one", classes)
	}

	// After a restart, with the journal compacted on the way.
	again := openRunner(t, path, do, time.Now())
	for _, id := range ids {
		got := again.Call(context.Background(), &hostpb.CallRequest{OpId: id, RunId: "run-a", Generation: 1})
		if !got.GetRepeat() || got.GetRefusedClass() != want[id] {
			t.Errorf("the repeat of %s after a restart is %v, want the class %q", id, got, want[id])
		}
	}
}

// A journal from before the class is read as it was, and one whose class
// is none this agent knows gives none.
func TestJournalReadsLinesWithAndWithoutAClass(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	at := time.Now().UTC().Format(time.RFC3339Nano)
	lines := ""
	for id, class := range map[string]string{"op-old": "", "op-disk": `,"class":"disk"`, "op-new": `,"class":"gpu"`, "op-done": `,"class":"cpu"`} {
		status := StatusRefused
		if id == "op-done" {
			status = StatusDone
		}
		call := `{"opId":"` + id + `","runId":"run-` + id + `","generation":"1","seq":"1","op":"admit"}`
		lines += `{"at":"` + at + `","phase":"begin","call":` + call + "}\n"
		lines += `{"at":"` + at + `","phase":"end","call":` + call + `,"reply":{"opId":"` + id + `","status":"` + status + `"}` + class + "}\n"
	}
	if err := os.WriteFile(path, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	r := openRunner(t, path, done, time.Now())
	for id, want := range map[string]string{"op-old": "", "op-disk": "disk", "op-new": "", "op-done": ""} {
		got := r.Call(context.Background(), &hostpb.CallRequest{OpId: id, RunId: "run-" + id, Generation: 1})
		if !got.GetRepeat() || got.GetRefusedClass() != want {
			t.Errorf("the answer read for %s is %v, want the class %q", id, got, want)
		}
	}
}
