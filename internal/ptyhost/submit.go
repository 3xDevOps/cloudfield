package ptyhost

import "bytes"

// submitScanner tells an Enter that submits a line from a carriage return
// inside a bracketed paste, whose lines stay a draft. A paste, and either
// of its markers, can arrive split across writes.
type submitScanner struct {
	pasting bool
	recent  []byte
}

func (sc *submitScanner) submits(p []byte) bool {
	submitted := false
	for i, b := range p {
		sc.recent = append(sc.recent, b)
		if n := len(sc.recent) - len(pasteStart); n > 0 {
			sc.recent = sc.recent[n:]
		}
		switch {
		case bytes.Equal(sc.recent, []byte(pasteStart)):
			sc.pasting = true
		case bytes.Equal(sc.recent, []byte(pasteEnd)):
			sc.pasting = false
		case b == '\r' && !sc.pasting && (i == 0 || p[i-1] != esc):
			submitted = true
		}
	}
	return submitted
}
