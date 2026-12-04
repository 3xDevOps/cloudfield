package coordcli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// Text after -- is the rule, even when its last word is --help.
func TestKnowledgeProposeTakesHelpAfterDashesAsText(t *testing.T) {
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
}
