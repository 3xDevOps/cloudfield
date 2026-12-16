package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func validDailyCard() *DailyCard {
	return &DailyCard{
		Title:  "Commit in session run-1",
		Target: DailyTarget{Kind: DailyTargetRun, ID: "run-1", Label: "Fix login"},
		Lines:  []DailyLine{{Label: "Branch", Value: "fix-login"}},
		Facts:  []DailyFact{{Name: "head", Label: "Head commit", Value: "abc123"}},
	}
}

func TestDailyCardRefusesAnOversizeBodyNamingTheLimit(t *testing.T) {
	c := validDailyCard()
	c.Body = &DailyBody{Kind: DailyBodyText, Label: "Notes", Text: strings.Repeat("a", DailyBodyMaxBytes+1)}
	rpcErr := ValidateDailyCard("daily.x", c)
	want := "daily.x: body is 32769 bytes; a card shows at most 32768 bytes, whole. Send a smaller change."
	if rpcErr == nil || rpcErr.Code != CodeInvalidParams || rpcErr.Message != want {
		t.Fatalf("oversize body = %v, want %q", rpcErr, want)
	}
	c.Body = &DailyBody{Kind: DailyBodyDiff, Label: "Diff", Text: strings.Repeat("+\n", DailyBodyMaxLines) + "+"}
	rpcErr = ValidateDailyCard("daily.x", c)
	want = "daily.x: body has 1001 lines; a card shows at most 1000 lines, whole."
	if rpcErr == nil || rpcErr.Code != CodeInvalidParams || rpcErr.Message != want {
		t.Fatalf("body of too many lines = %v, want %q", rpcErr, want)
	}
	c.Body = &DailyBody{Kind: DailyBodyTable, Label: "Rows", Rows: make([][]string, DailyTableMaxRows+1)}
	if rpcErr = ValidateDailyCard("daily.x", c); rpcErr == nil || !strings.Contains(rpcErr.Message, "at most 200 rows") {
		t.Fatalf("table of too many rows = %v", rpcErr)
	}
	c.Body = &DailyBody{Kind: DailyBodyTable, Label: "Rows", Rows: [][]string{make([]string, DailyTableMaxCells+1)}}
	if rpcErr = ValidateDailyCard("daily.x", c); rpcErr == nil || !strings.Contains(rpcErr.Message, "at most 8 cells") {
		t.Fatalf("row of too many cells = %v", rpcErr)
	}
	c.Body = &DailyBody{Kind: "picture", Label: "Rows"}
	if rpcErr = ValidateDailyCard("daily.x", c); rpcErr == nil {
		t.Fatal("a body of an unknown kind passed")
	}
}

func TestDailyCardRefusesAnOversizeLine(t *testing.T) {
	c := validDailyCard()
	c.Lines = []DailyLine{{Label: "Message", Value: strings.Repeat("é", DailyLineMaxRunes+1)}}
	rpcErr := ValidateDailyCard("daily.x", c)
	want := `daily.x: line "Message" is 1001 characters; a card shows at most 1000 characters, whole.`
	if rpcErr == nil || rpcErr.Code != CodeInvalidParams || rpcErr.Message != want {
		t.Fatalf("oversize line = %v, want %q", rpcErr, want)
	}
	c.Lines = make([]DailyLine, DailyMaxLines+1)
	for i := range c.Lines {
		c.Lines[i] = DailyLine{Label: "L", Value: "v"}
	}
	if rpcErr = ValidateDailyCard("daily.x", c); rpcErr == nil || !strings.Contains(rpcErr.Message, "at most 16 lines") {
		t.Fatalf("too many lines = %v", rpcErr)
	}
	c = validDailyCard()
	c.Title = strings.Repeat("t", DailyTitleMaxRunes+1)
	if rpcErr = ValidateDailyCard("daily.x", c); rpcErr == nil || !strings.Contains(rpcErr.Message, "title is 121 characters") {
		t.Fatalf("oversize title = %v", rpcErr)
	}
	c = validDailyCard()
	c.Facts[0].Value = strings.Repeat("v", DailyLineMaxRunes+1)
	if rpcErr = ValidateDailyCard("daily.x", c); rpcErr == nil || !strings.Contains(rpcErr.Message, `fact "Head commit" is 1001 characters`) {
		t.Fatalf("oversize fact = %v", rpcErr)
	}
}

func TestDailyCardKeepsTheBodyByteForByte(t *testing.T) {
	text := "--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n-\tfmt.Println(\"<a & b>\")\n+\tfmt.Println(\"héllo, 世界 \\u0000\")\n"
	c := validDailyCard()
	c.Body = &DailyBody{Kind: DailyBodyDiff, Label: "Diff of main.go", Text: text}
	if rpcErr := ValidateDailyCard("daily.x", c); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	raw, err := json.Marshal(AssistantConfirmation{ID: "card-1", Method: "daily.x", Daily: c})
	if err != nil {
		t.Fatal(err)
	}
	var got AssistantConfirmation
	if err = json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Daily == nil || got.Daily.Body.Text != text || !reflect.DeepEqual(got.Daily, c) {
		t.Fatalf("the card came back as %+v, want %+v", got.Daily, c)
	}
}

func TestDailyCardRefusesControlCharacters(t *testing.T) {
	c := validDailyCard()
	c.Body = &DailyBody{Kind: DailyBodyCommand, Label: "Command", Text: "echo ok\n\x1b[2Jclear"}
	rpcErr := ValidateDailyCard("daily.x", c)
	want := "daily.x: body holds a control character at byte 8; a card shows text as it is sent."
	if rpcErr == nil || rpcErr.Code != CodeInvalidParams || rpcErr.Message != want {
		t.Fatalf("escape in the body = %v, want %q", rpcErr, want)
	}
	c.Body = &DailyBody{Kind: DailyBodyText, Label: "Text", Text: "a\r\nb"}
	if rpcErr = ValidateDailyCard("daily.x", c); rpcErr == nil {
		t.Fatal("a carriage return passed")
	}
	c.Body = &DailyBody{Kind: DailyBodyText, Label: "Text", Text: "bad \xff byte"}
	if rpcErr = ValidateDailyCard("daily.x", c); rpcErr == nil {
		t.Fatal("text that is not UTF-8 passed")
	}
	c = validDailyCard()
	c.Lines[0].Value = "fix\u202elogin"
	if rpcErr = ValidateDailyCard("daily.x", c); rpcErr == nil || !strings.Contains(rpcErr.Message, `line "Branch" holds a control character at byte 3`) {
		t.Fatalf("a bidirectional override in a line = %v", rpcErr)
	}
	c = validDailyCard()
	c.Body = &DailyBody{Kind: DailyBodyText, Label: "Text", Text: "tab\tand\nnewline"}
	if rpcErr = ValidateDailyCard("daily.x", c); rpcErr != nil {
		t.Fatalf("tab and newline = %v, want them kept", rpcErr)
	}
}

func TestDailyCardButtonsAndWarningsAreOneShortLine(t *testing.T) {
	c := validDailyCard()
	c.Confirm, c.Keep, c.Lost, c.Warning = "Remove 3 files", "Keep them", "Uncommitted changes in these files are lost.", "Always allow: the session runs every tool request without asking."
	if rpcErr := ValidateDailyCard("daily.x", c); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	c.Confirm = strings.Repeat("x", DailyLabelMaxRunes+1)
	if rpcErr := ValidateDailyCard("daily.x", c); rpcErr == nil || !strings.Contains(rpcErr.Message, "confirm is 41 characters") {
		t.Fatalf("long confirm = %v", rpcErr)
	}
	c.Confirm, c.Warning = "Remove", "one\ntwo"
	if rpcErr := ValidateDailyCard("daily.x", c); rpcErr == nil || !strings.Contains(rpcErr.Message, "warning holds a line break at byte 3") {
		t.Fatalf("two-line warning = %v", rpcErr)
	}
}

// TestDailyDigestIsOfTheCardAsSent: the digest is SHA-256 over the card's
// JSON as the server sends it, and changes with any field.
func TestDailyDigestIsOfTheCardAsSent(t *testing.T) {
	c := validDailyCard()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if got := DailyDigest(c); got != hex.EncodeToString(sum[:]) {
		t.Fatalf("digest = %s, want %x", got, sum)
	}
	before := DailyDigest(c)
	c.Facts[0].Value = "abc124"
	if DailyDigest(c) == before {
		t.Fatal("the digest did not change with a fact")
	}
}

func TestDailyCardTimeColumnHoldsOnlyTimes(t *testing.T) {
	c := validDailyCard()
	rows := [][]string{{"Capture", "Taken"}, {"a1", "2026-12-16T09:43:33Z"}}
	c.Body = &DailyBody{Kind: DailyBodyTable, Label: "Captures", Rows: rows, Times: []int{1}}
	if rpcErr := ValidateDailyCard("daily.x", c); rpcErr != nil {
		t.Fatalf("a time column of times = %v", rpcErr)
	}
	for _, tc := range []struct {
		body *DailyBody
		want string
	}{
		{&DailyBody{Kind: DailyBodyTable, Label: "Captures", Rows: [][]string{{"Capture", "Taken"}, {"a1", "today"}}, Times: []int{1}},
			"daily.x: body row 2 column 2 is not an RFC 3339 time."},
		{&DailyBody{Kind: DailyBodyTable, Label: "Captures", Rows: rows, Times: []int{2}},
			"daily.x: body row 1 has no column 3 to show as a time."},
		{&DailyBody{Kind: DailyBodyText, Label: "Text", Text: "2026-12-16T09:43:33Z", Times: []int{0}},
			"daily.x: a text body has no rows."},
	} {
		c.Body = tc.body
		if rpcErr := ValidateDailyCard("daily.x", c); rpcErr == nil || rpcErr.Message != tc.want {
			t.Fatalf("%+v = %v, want %q", tc.body, rpcErr, tc.want)
		}
	}
}
