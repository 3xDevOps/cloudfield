package domain

import (
	"fmt"
	"strings"
	"unicode"
)

// ViaAssistant is the Via of a message the member's assistant sent into a
// session or posted to its room. The server sets it from the assistant's
// connection; CheckClientName refuses it as a connector's client name.
const ViaAssistant = "the Assistant"

// CheckClientName refuses a connector client name that holds a control,
// invisible, Hangul filler or direction character, or that is ViaAssistant
// or ViaAgentMail once trimmed and case-folded.
func CheckClientName(name string) error {
	for _, r := range name {
		if hiddenRune(r) {
			return fmt.Errorf("client name %q holds %U, a control, invisible or direction character", name, r)
		}
	}
	switch trimmed := strings.TrimSpace(name); {
	case strings.EqualFold(trimmed, ViaAssistant):
		return fmt.Errorf("client name %q is reserved: %q marks what a member's Assistant sends", name, ViaAssistant)
	case strings.EqualFold(trimmed, ViaAgentMail):
		return fmt.Errorf("client name %q is reserved: %q marks the server's mail wake notices", name, ViaAgentMail)
	}
	return nil
}

// hiddenRune is a control character or in a source of Unicode's
// Default_Ignorable_Code_Point: Cf (the direction characters among them),
// Other_Default_Ignorable_Code_Point (the Hangul fillers) and
// Variation_Selector. It takes all of Cf, so the few visible format
// characters that property leaves out, such as U+0600, are refused too.
func hiddenRune(r rune) bool {
	return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}

// Sender is how a room message's sender reads in text: name, then the fixed
// words "'s Assistant" for exactly ViaAssistant, or the connector client and
// the word connector in parentheses for any other via but ViaAgentMail.
func Sender(name, via string) string {
	switch via {
	case "", ViaAgentMail:
		return name
	case ViaAssistant:
		return name + "'s Assistant"
	}
	return ConnectorSender(name, via)
}

// maxClientRunes bounds the client name ConnectorSender shows, so a
// clipped line still ends with the word connector.
const maxClientRunes = 80

// ConnectorSender is Sender for a message connector client sent.
func ConnectorSender(name, client string) string {
	if r := []rune(client); len(r) > maxClientRunes {
		client = string(r[:maxClientRunes-1]) + "\u2026"
	}
	return name + " (" + client + " connector)"
}
