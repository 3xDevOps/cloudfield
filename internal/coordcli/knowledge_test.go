package coordcli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// Text after -- is the rule, even when its last word is --help, and a given
// --expires is sent even when zero, so the server refuses it.
func TestKnowledgeProposeSendsWhatItWasGiven(t *testing.T) {
	var got protocol.KnowledgeWriteParams
	s := newCLISocket(t, func(req protocol.Request) protocol.Response {
		if req.Method == protocol.MethodKnowledgePropose {
			if err := json.Unmarshal(req.Params, &got); err != nil {
				t.Error(err)
			}
		}
		return memoryResult(t, protocol.KnowledgeItemResult{Item: protocol.KnowledgeItem{ID: "kn-x", State: "proposed"}})
	})
	var out, errOut bytes.Buffer
	code, err := Run(t.Context(), []string{"knowledge", "propose", "--", "Never", "pass", "--help"},
		Config{Socket: s.path, In: strings.NewReader(""), Out: &out, ErrOut: &errOut})
	if err != nil || code != ExitOK {
		t.Fatalf("propose -- ... --help = %d, %v, stderr %q", code, err, errOut.String())
	}
	if got.Text != "Never pass --help" {
		t.Fatalf("proposed text = %q, out %q; want the words after --", got.Text, out.String())
	}

	code, err = Run(t.Context(), []string{"knowledge", "propose", "--directive", "--expires", "0s", "Hold merges"},
		Config{Socket: s.path, In: strings.NewReader(""), Out: &out, ErrOut: &errOut})
	if err != nil || code != ExitOK {
		t.Fatalf("propose --expires 0s = %d, %v, stderr %q", code, err, errOut.String())
	}
	if got.ExpiresAt == nil {
		t.Fatalf("propose --expires 0s sent %+v; want an expires_at for the server to refuse", got)
	}
}

// search --sessions asks for session outcomes only.
func TestKnowledgeSearchSendsSessions(t *testing.T) {
	var got protocol.KnowledgeSearchParams
	s := newCLISocket(t, func(req protocol.Request) protocol.Response {
		if err := json.Unmarshal(req.Params, &got); err != nil {
			t.Error(err)
		}
		return memoryResult(t, protocol.KnowledgeListResult{})
	})
	var out, errOut bytes.Buffer
	code, err := Run(t.Context(), []string{"knowledge", "search", "--sessions", "parser"},
		Config{Socket: s.path, In: strings.NewReader(""), Out: &out, ErrOut: &errOut})
	if err != nil || code != ExitOK || !got.Sessions || got.Words != "parser" {
		t.Fatalf("search --sessions = %d, %v, sent %+v; want sessions with the words", code, err, got)
	}
}
