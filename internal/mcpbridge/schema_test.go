package mcpbridge

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestQuestionProofStaysOutOfSessionTools(t *testing.T) {
	for _, owner := range []bool{false, true} {
		ask, err := askSchema(owner)
		if err != nil {
			t.Fatal(err)
		}
		report, err := reportSchema(true)
		if err != nil {
			t.Fatal(err)
		}
		for name, schema := range map[string]any{"aether_ask": ask, "aether_report": report} {
			raw, err := json.Marshal(schema)
			if err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{`"pictures"`, `"group"`, `"replaces"`} {
				if strings.Contains(string(raw), field) {
					t.Errorf("%s schema (owner %v) offers %s", name, owner, field)
				}
			}
		}
	}
}
