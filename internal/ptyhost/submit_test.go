package ptyhost

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A line counts as submitted once a person presses Enter on their attach.
// A draft, Alt+Enter's newline and the line breaks of a paste do not, however
// the paste and its markers are split across reads.
func TestSubmittedIsWhenAPersonPressedEnter(t *testing.T) {
	for name, keys := range map[string][]string{
		"draft":                  {"draft"},
		"newline in a draft":     {"one\x1b\r"},
		"paste":                  {"\x1b[200~one\rtwo\r\x1b[201~"},
		"paste split in text":    {"\x1b[200~one\r", "two\r", "\x1b[201~"},
		"paste split in begin":   {"\x1b[2", "00~one\rtwo\r\x1b[201~"},
		"paste split in end":     {"\x1b[200~one\rtwo\r\x1b[20", "1~"},
		"paste split after ESC":  {"\x1b[200~one\r\x1b", "[201~"},
		"paste split everywhere": {"\x1b[20", "0~one", "\r", "two\r\x1b", "[2", "01~"},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := newTestHost(t)
			run := domain.RunID("run-submit")
			key := RunSession(run)
			att := newFakeAtt()
			att.captureStdin()
			if err := h.StartSession(t.Context(), key, att); err != nil {
				t.Fatal(err)
			}
			a := startAttach(t, h, run, "bob", 80, 24, false)
			for _, k := range keys {
				a.typeKeys(t, k)
			}
			// The attach reads this focus report only after it recorded the
			// keys, and a report is nothing a person typed.
			a.typeKeys(t, "\x1b[I")
			if at := h.Submitted(key); !at.IsZero() {
				t.Fatalf("Submitted after %q = %v, want never", keys, at)
			}
			a.typeKeys(t, "\r")
			a.typeKeys(t, "\x1b[I")
			if h.Submitted(key).IsZero() {
				t.Fatalf("Enter after %q submitted nothing", keys)
			}
		})
	}
}
