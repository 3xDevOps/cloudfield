package domain

import (
	"strings"
	"testing"
)

func TestCheckClientName(t *testing.T) {
	for name, refused := range map[string]bool{
		ViaAssistant:           true,
		"THE ASSISTANT ":       true,
		"agent mail":           true,
		" Agent Mail ":         true,
		"agent mailer":         false,
		" the assistant\u00a0": true,
		"the\tAssistant":       true,
		"Chat\x7fGPT":          true,
		"Chat\u200bGPT":        true,
		"Chat\u2060GPT":        true,
		"Chat\u00adGPT":        true,
		"ChatGPT\ufe0f":        true,
		"Chat\u115fGPT":        true,
		"Chat\u1160GPT":        true,
		"Chat\u3164GPT":        true,
		"Chat\uffa0GPT":        true,
		"\u202eTPGtahC":        true,
		"Chat\u2066GPT\u2069":  true,
		"Chat\u200eGPT":        true,
		"Chat\u200fGPT":        true,
		"Chat\u061cGPT":        true,
		"the \u0410ssistant":   false,
		"the  Assistant":       false,
		"the Assistants":       false,
		"ChatGPT":              false,
		"Claude Code":          false,
		"\u0410\u0441\u0441\u0438\u0441\u0442\u0435\u043d\u0442": false,
		"\u52a9\u624b":                   false,
		"\u0645\u0633\u0627\u0639\u062f": false,
		"\uff54\uff48\uff45 bot":         false,
	} {
		if err := CheckClientName(name); (err != nil) != refused {
			t.Errorf("CheckClientName(%q) = %v, want refused %v", name, err, refused)
		}
	}
}

func TestSender(t *testing.T) {
	for _, c := range []struct{ via, want string }{
		{"", "Ada"},
		{ViaAgentMail, "Ada"},
		{ViaAssistant, "Ada's Assistant"},
		{"ChatGPT", "Ada (ChatGPT connector)"},
		{"the \u0410ssistant", "Ada (the \u0410ssistant connector)"},
		{"the assistant", "Ada (the assistant connector)"},
	} {
		if got := Sender("Ada", c.via); got != c.want {
			t.Errorf("Sender(Ada, %q) = %q, want %q", c.via, got, c.want)
		}
	}
	long := strings.Repeat("x", 600)
	if got, want := Sender("Ada", long), "Ada ("+strings.Repeat("x", 79)+"\u2026 connector)"; got != want {
		t.Errorf("Sender(Ada, 600 x) = %q, want the name cut to 80 runes", got)
	}
	if got, want := Sender("Ada", strings.Repeat("x", 80)), "Ada ("+strings.Repeat("x", 80)+" connector)"; got != want {
		t.Errorf("Sender(Ada, 80 x) = %q, want it whole", got)
	}
}
