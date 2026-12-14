package coordcli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"slices"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// maxQuestionsFileBytes bounds a questions file. The request it becomes
// must still fit protocol.CoordMaxRequestBytes, which the transport
// checks with the real size.
const maxQuestionsFileBytes = 256 << 10

// questionFlags are ask --owner's flags that --question-file replaces.
var questionFlags = []string{"body", "body-file", "option", "pick", "reason", "default", "deadline", "urgency", "in-person"}

// readQuestions decodes path into v, refusing fields v does not have and
// anything after the value; what names the file in errors.
func readQuestions(what, path string, in io.Reader, v any) error {
	if path == "-" {
		return usageError(what + ": questions are read from a file, not from standard input")
	}
	raw, err := resolveText("", path, in, maxQuestionsFileBytes)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.DisallowUnknownFields()
	if err = dec.Decode(v); err != nil {
		return usageError(what + ": " + err.Error())
	}
	var rest json.RawMessage
	if err = dec.Decode(&rest); !errors.Is(err, io.EOF) {
		return usageError(what + ": unexpected data after the list or object")
	}
	return nil
}

// questionFromFile is ask --owner --question-file's question; it refuses
// the question flags and a positional body beside the file.
func questionFromFile(fs *flag.FlagSet, path string, in io.Reader) (protocol.CoordQuestion, error) {
	var q protocol.CoordQuestion
	var clash string
	fs.Visit(func(f *flag.Flag) {
		if clash == "" && slices.Contains(questionFlags, f.Name) {
			clash = f.Name
		}
	})
	switch {
	case clash != "":
		return q, usageError("--question-file replaces --" + clash + "; put it in the file")
	case fs.NArg() > 0:
		return q, usageError("--question-file replaces the message body; put the question's text in the file")
	}
	if err := readQuestions("ask: --question-file", path, in, &q); err != nil {
		return q, err
	}
	if err := protocol.ValidateQuestion(q.Text, q.CoordQuestionChoice); err != nil {
		return q, usageError(err.Error())
	}
	return q, nil
}
