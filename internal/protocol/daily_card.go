package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// DailyCard is the card of an action behind the server's
// assistant-actions option. The server writes it from the call's typed
// params and its own reads, and shows every input whole: a card over a
// limit is refused, never cut.
type DailyCard struct {
	Title  string      `json:"title"`
	Target DailyTarget `json:"target"`
	Lines  []DailyLine `json:"lines"`
	Body   *DailyBody  `json:"body,omitempty"`
	// Facts are what the card was made on; the server reads them again
	// before the call runs and runs nothing when one changed.
	Facts []DailyFact `json:"facts"`
	// Confirm and Keep are the words of the approve and decline buttons;
	// empty Keep reads Decline. Lost, set only for an action that cannot be
	// undone, says what is lost. Warning is one line shown beside the
	// buttons.
	Confirm string `json:"confirm,omitempty"`
	Keep    string `json:"keep,omitempty"`
	Lost    string `json:"lost,omitempty"`
	Warning string `json:"warning,omitempty"`
}

// DailyCardFailure is a daily call's failure whose card shows the person
// more than the Assistant is told: message is the Assistant's, card the
// card's.
func DailyCardFailure(code int, message, card string) *Error {
	data, _ := json.Marshal(struct {
		Card string `json:"card"`
	}{card})
	return &Error{Code: code, Message: message, Data: data}
}

// DailyCardMessage is what err's card shows: its card words when it has
// them, its message otherwise.
func DailyCardMessage(err *Error) string {
	var data struct {
		Card string `json:"card"`
	}
	if json.Unmarshal(err.Data, &data) == nil && data.Card != "" {
		return data.Card
	}
	return err.Message
}

// SameDailyCard reports whether a and b are one card but for their
// targets' labels and the values of their unpinned lines.
func SameDailyCard(a, b *DailyCard) bool {
	if a == nil || b == nil {
		return a == b
	}
	return reflect.DeepEqual(PinnedDailyCard(*a), PinnedDailyCard(*b))
}

// PinnedDailyCard is c as the check before its run compares it: without
// its target's label and the values of its unpinned lines.
func PinnedDailyCard(c DailyCard) DailyCard {
	c.Target.Label = ""
	c.Lines = slices.Clone(c.Lines)
	for i := range c.Lines {
		if c.Lines[i].Unpinned {
			c.Lines[i].Value = ""
		}
	}
	return c
}

// DailyDigest is the SHA-256, in hex, of c as the server encodes it into
// every card it stores and sends. The dashboard returns the digest of the
// card it drew when it approves it.
func DailyDigest(c *DailyCard) string {
	// A DailyCard holds only strings, which always encode.
	raw, _ := json.Marshal(c)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// DailyTarget is what the action acts on, pinned by Kind and ID. Label,
// such as a session's title, is for display only: the check before the run
// leaves it out, so a new title alone never refuses the run. A card names
// its target's title in Label and nowhere else.
type DailyTarget struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Label string `json:"label"`
}

// Kinds of DailyTarget.
const (
	DailyTargetRun         = "run"
	DailyTargetWorkspace   = "workspace"
	DailyTargetQuestion    = "question"
	DailyTargetEnvironment = "environment"
	DailyTargetTerminal    = "terminal"
	DailyTargetMemory      = "memory"
)

type DailyLine struct {
	Label string `json:"label"`
	Value string `json:"value"`
	// Unpinned marks a line shown for reading only, such as a page's title,
	// which the page may change at any time: the check before the run
	// leaves its value out.
	Unpinned bool `json:"unpinned,omitempty"`
}

// DailyBody is the one long input a card shows: Text for a text, diff or
// command body, Rows for a table, whose first row is its header. A card
// with a second input, such as a commit's message beside its files, shows
// it as a line, which keeps its line breaks. Times names the table columns
// whose cells are RFC 3339 times, which the dashboard shows in its clock.
type DailyBody struct {
	Kind  string     `json:"kind"`
	Label string     `json:"label"`
	Text  string     `json:"text,omitempty"`
	Rows  [][]string `json:"rows,omitempty"`
	Times []int      `json:"times,omitempty"`
}

// Kinds of DailyBody.
const (
	DailyBodyText    = "text"
	DailyBodyDiff    = "diff"
	DailyBodyCommand = "command"
	DailyBodyTable   = "table"
)

// DailyFact is one fact a card was made on: Name is the server's, Label
// what the card shows, Value as read when the card was made.
type DailyFact struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Value string `json:"value"`
}

// Limits of a DailyCard. They keep a card and its params inside one tool
// socket line.
const (
	DailyTitleMaxRunes = 120
	DailyLabelMaxRunes = 40
	DailyLineMaxRunes  = 1000
	DailyMaxLines      = 16
	DailyBodyMaxBytes  = 32 << 10
	DailyBodyMaxLines  = 1000
	DailyTableMaxRows  = 200
	DailyTableMaxCells = 8
)

// ValidateDailyCard refuses a card of method that is over a limit or holds
// text a card cannot show as it is sent, naming the field and the limit.
func ValidateDailyCard(method string, c *DailyCard) *Error {
	refuse := func(format string, args ...any) *Error {
		return &Error{Code: CodeInvalidParams, Message: method + ": " + fmt.Sprintf(format, args...)}
	}
	short := func(field, text string, maxRunes int) *Error {
		if at, bad := DailyUnshown(text); bad {
			return refuse("%s holds a control character at byte %d; a card shows text as it is sent.", field, at)
		}
		if n := utf8.RuneCountInString(text); n > maxRunes {
			return refuse("%s is %d characters; a card shows at most %d characters, whole.", field, n, maxRunes)
		}
		return nil
	}
	oneLine := func(field, text string, maxRunes int) *Error {
		if at := strings.IndexByte(text, '\n'); at >= 0 {
			return refuse("%s holds a line break at byte %d; it is one line.", field, at)
		}
		return short(field, text, maxRunes)
	}
	for _, f := range []struct {
		field, text string
		maxRunes    int
	}{
		{"title", c.Title, DailyTitleMaxRunes}, {"target label", c.Target.Label, DailyTitleMaxRunes},
		{"confirm", c.Confirm, DailyLabelMaxRunes}, {"keep", c.Keep, DailyLabelMaxRunes},
		{"lost", c.Lost, DailyLineMaxRunes}, {"warning", c.Warning, DailyLineMaxRunes},
	} {
		if rpcErr := oneLine(f.field, f.text, f.maxRunes); rpcErr != nil {
			return rpcErr
		}
	}
	if len(c.Lines) > DailyMaxLines {
		return refuse("the card has %d lines; a card shows at most %d lines.", len(c.Lines), DailyMaxLines)
	}
	for _, l := range c.Lines {
		if rpcErr := oneLine(fmt.Sprintf("line label %q", l.Label), l.Label, DailyLabelMaxRunes); rpcErr != nil {
			return rpcErr
		}
		if rpcErr := short(fmt.Sprintf("line %q", l.Label), l.Value, DailyLineMaxRunes); rpcErr != nil {
			return rpcErr
		}
	}
	for _, f := range c.Facts {
		if rpcErr := oneLine(fmt.Sprintf("fact label %q", f.Label), f.Label, DailyLabelMaxRunes); rpcErr != nil {
			return rpcErr
		}
		if rpcErr := short(fmt.Sprintf("fact %q", f.Label), f.Value, DailyLineMaxRunes); rpcErr != nil {
			return rpcErr
		}
	}
	if c.Body == nil {
		return nil
	}
	b := c.Body
	if rpcErr := oneLine("body label", b.Label, DailyLabelMaxRunes); rpcErr != nil {
		return rpcErr
	}
	size := len(b.Text)
	switch b.Kind {
	case DailyBodyText, DailyBodyDiff, DailyBodyCommand:
		if len(b.Rows) > 0 || len(b.Times) > 0 {
			return refuse("a %s body has no rows.", b.Kind)
		}
		if at, bad := DailyUnshown(b.Text); bad {
			return refuse("body holds a control character at byte %d; a card shows text as it is sent.", at)
		}
		if n := strings.Count(strings.TrimSuffix(b.Text, "\n"), "\n") + 1; n > DailyBodyMaxLines {
			return refuse("body has %d lines; a card shows at most %d lines, whole.", n, DailyBodyMaxLines)
		}
	case DailyBodyTable:
		if b.Text != "" {
			return refuse("a table body has no text.")
		}
		if len(b.Rows) > DailyTableMaxRows {
			return refuse("body has %d rows; a card shows at most %d rows, whole.", len(b.Rows), DailyTableMaxRows)
		}
		for i, row := range b.Rows {
			if len(row) > DailyTableMaxCells {
				return refuse("body row %d has %d cells; a card shows at most %d cells a row, whole.", i+1, len(row), DailyTableMaxCells)
			}
			for _, cell := range row {
				if at, bad := DailyUnshown(cell); bad {
					return refuse("body row %d holds a control character at byte %d; a card shows text as it is sent.", i+1, at)
				}
				size += len(cell)
			}
		}
		for _, column := range b.Times {
			for i, row := range b.Rows {
				if column < 0 || column >= len(row) {
					return refuse("body row %d has no column %d to show as a time.", i+1, column+1)
				}
				if _, err := time.Parse(time.RFC3339, row[column]); i > 0 && err != nil {
					return refuse("body row %d column %d is not an RFC 3339 time.", i+1, column+1)
				}
			}
		}
	default:
		return refuse("a body is text, diff, command or table, not %q.", b.Kind)
	}
	if size > DailyBodyMaxBytes {
		return refuse("body is %d bytes; a card shows at most %d bytes, whole. Send a smaller change.", size, DailyBodyMaxBytes)
	}
	return nil
}

// DailyUnshown is the byte offset of the first rune of text a card cannot show
// as it is sent: a byte that is not UTF-8, a control character other than
// a tab or a newline, or a bidirectional control.
func DailyUnshown(text string) (int, bool) {
	for i, r := range text {
		if r == utf8.RuneError || r != '\n' && r != '\t' && unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return i, true
		}
	}
	return 0, false
}
