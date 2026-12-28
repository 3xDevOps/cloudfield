package mcpbridge

import (
	"encoding/json"
	"strings"
	"testing"
)

// Group, pictures and replaces reach the session tools only where the
// server takes picture questions, without the picture fields it sets, and
// to owner's fields stay out of a peer-only cloudfield_ask.
func TestQuestionPicturesFollowTheServer(t *testing.T) {
	for _, owner := range []bool{false, true} {
		for _, pictures := range []bool{false, true} {
			ask, err := askSchema(owner, pictures)
			if err != nil {
				t.Fatal(err)
			}
			report, err := reportSchema(true, pictures)
			if err != nil {
				t.Fatal(err)
			}
			for name, schema := range map[string]any{"cloudfield_ask": ask, "cloudfield_report": report} {
				raw, err := json.Marshal(schema)
				if err != nil {
					t.Fatal(err)
				}
				offered := pictures && (owner || name == "cloudfield_report")
				for _, field := range []string{`"pictures"`, `"group"`, `"caption"`, `"alt"`} {
					if strings.Contains(string(raw), field) != offered {
						t.Errorf("%s schema (owner %v, pictures %v) offers %s: %v", name, owner, pictures, field, !offered)
					}
				}
				if want := offered && name == "cloudfield_ask"; strings.Contains(string(raw), `"replaces"`) != want {
					t.Errorf("%s schema (owner %v, pictures %v) offers replaces: %v", name, owner, pictures, !want)
				}
				for _, field := range []string{`"digest"`, `"revision"`, `"verified"`, `"width"`, `"expired"`} {
					if strings.Contains(string(raw), field) {
						t.Errorf("%s schema (owner %v, pictures %v) takes %s, which the server sets", name, owner, pictures, field)
					}
				}
			}
		}
	}
}
