package attribution

import (
	"io"
	"os"

	"golang.org/x/term"
)

// Colors styles terminal text by the role it plays. The zero value, and
// any stream ColorsFor turns down, passes text through unchanged.
type Colors struct{ on bool }

// ColorsFor colors w only when it is a terminal, NO_COLOR is unset or empty
// (https://no-color.org), TERM is not dumb, and the console processes
// escape codes, which on Windows it is asked to do here.
func ColorsFor(w io.Writer) Colors {
	f, ok := w.(*os.File)
	return Colors{on: ok && colorAllowed(term.IsTerminal(int(f.Fd())), os.Getenv("NO_COLOR"), os.Getenv("TERM")) && virtualTerminal(f)}
}

func colorAllowed(terminal bool, noColor, termName string) bool {
	return terminal && noColor == "" && termName != "dumb"
}

// Cmd marks a command to type, in bold brand orange.
func (c Colors) Cmd(s string) string { return c.paint("\x1b[1m"+ANSI("#f58231"), s) }

// Done marks what just succeeded, in green.
func (c Colors) Done(s string) string { return c.paint("\x1b[32m", s) }

// Warn marks what needs attention, such as a deadline, in yellow.
func (c Colors) Warn(s string) string { return c.paint("\x1b[33m", s) }

// Dim marks a side note.
func (c Colors) Dim(s string) string { return c.paint("\x1b[2m", s) }

// Member renders a name in its member's color.
func (c Colors) Member(hex, name string) string {
	if !c.on {
		return name
	}
	return Sprint(hex, name)
}

func (c Colors) paint(seq, s string) string {
	if !c.on {
		return s
	}
	return seq + s + "\x1b[0m"
}
