package coordcli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"slices"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// maxQuestionsFileBytes bounds a questions file. The request it becomes
// must still fit protocol.CoordMaxRequestBytes, which the transport
// checks with the real size.
const maxQuestionsFileBytes = 256 << 10

// questionFlags are ask --owner's flags that --question-file replaces.
var questionFlags = []string{"body", "body-file", "option", "pick", "reason", "default", "deadline", "urgency", "in-person"}

// serverPictureFields are the picture fields the server sets.
var serverPictureFields = []string{"digest", "revision", "verified", "width", "height", "expired"}

// fileQuestion is a question as a file may write it: only what a session
// sets, so a field the server sets is refused as unknown.
type fileQuestion struct {
	Text            string                  `json:"text"`
	Options         []fileOption            `json:"options"`
	Pick            string                  `json:"pick"`
	Reason          string                  `json:"reason"`
	Default         string                  `json:"default"`
	DeadlineMinutes int                     `json:"deadline_minutes"`
	Urgency         string                  `json:"urgency"`
	InPerson        bool                    `json:"in_person"`
	Group           *protocol.QuestionGroup `json:"group"`
	Replaces        json.RawMessage         `json:"replaces"`
}

type fileOption struct {
	ID       string        `json:"id"`
	Label    string        `json:"label"`
	Pictures []filePicture `json:"pictures"`
}

type filePicture struct {
	PacketID   string `json:"packet_id"`
	ArtifactID string `json:"artifact_id"`
	Viewport   string `json:"viewport"`
	Caption    string `json:"caption"`
	Alt        string `json:"alt"`
}

func (f fileQuestion) question(what string) (protocol.CoordQuestion, error) {
	if f.Replaces != nil {
		return protocol.CoordQuestion{}, usageError(what + ": replaces is not a question field; use ask --owner --replaces <question-id>")
	}
	q := protocol.CoordQuestion{Text: f.Text, CoordQuestionChoice: protocol.CoordQuestionChoice{Pick: f.Pick, Reason: f.Reason, Default: f.Default,
		DeadlineMinutes: f.DeadlineMinutes, Urgency: f.Urgency, InPerson: f.InPerson, Group: f.Group}}
	for _, o := range f.Options {
		opt := protocol.CoordQuestionOption{ID: o.ID, Label: o.Label}
		for _, p := range o.Pictures {
			opt.Pictures = append(opt.Pictures, protocol.QuestionPicture{PacketID: p.PacketID, ArtifactID: p.ArtifactID, Viewport: p.Viewport, Caption: p.Caption, Alt: p.Alt})
		}
		q.Options = append(q.Options, opt)
	}
	return q, nil
}

// reportQuestions is report --questions-file's list.
func reportQuestions(path string, in io.Reader) ([]protocol.CoordQuestion, error) {
	const what = "report: --questions-file"
	var list []fileQuestion
	if err := readQuestions(what, path, in, &list); err != nil {
		return nil, err
	}
	out := make([]protocol.CoordQuestion, 0, len(list))
	for _, f := range list {
		q, err := f.question(what)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, nil
}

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
		if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok && slices.Contains(serverPictureFields, strings.Trim(field, "\"")) {
			return usageError(what + ": " + field + " is set by the server; leave it out")
		}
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
	var f fileQuestion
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
	if err := readQuestions("ask: --question-file", path, in, &f); err != nil {
		return q, err
	}
	q, err := f.question("ask: --question-file")
	if err != nil {
		return q, err
	}
	if err = protocol.ValidateQuestion(q.Text, q.CoordQuestionChoice); err != nil {
		return q, usageError(err.Error())
	}
	return q, nil
}
