package sshd

import (
	"fmt"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
	"github.com/pmezard/go-difflib/difflib"
)

// cannotShow is method's one answer to every change the Assistant cannot
// show on a card or make, whatever about the file is the reason, so the
// answer tells nothing of what the file holds.
func cannotShow(method string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": the Assistant cannot show or make this change. " +
		"Each edit's old text must be found exactly once in a text file with LF line endings, and the change must alter the file, keep it within 1 MiB, " +
		"fit a card of 32 KiB or 600 lines, change no sign-in setting and show no control character and nothing shaped like a secret. Make this change yourself."}
}

// editedText applies content, for a new file, or edits, each old text
// found exactly once, to old, the text of the file name, and returns the
// new text and the unified diff a card shows. Whatever about the file stops
// the change from being shown or made gets cannotShow.
func editedText(method, name, old string, exists bool, content *string, edits []protocol.DailyEdit) (next, diff string, perr *protocol.Error) {
	switch {
	case content != nil && len(edits) > 0, content == nil && len(edits) == 0:
		return "", "", invalidParams(method + ": a write takes edits for an existing file or content for a new one")
	case !exists && content == nil:
		return "", "", &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: %s does not exist; send content to create it", method, name)}
	}
	for i, e := range edits {
		if e.Old == "" {
			return "", "", invalidParams(fmt.Sprintf("%s: edit %d has no old text; name the text it replaces", method, i+1))
		}
	}
	if !textFile([]byte(old)) {
		return "", "", cannotShow(method)
	}
	next = old
	if content != nil {
		next = *content
	}
	for _, e := range edits {
		if strings.Count(next, e.Old) != 1 {
			return "", "", cannotShow(method)
		}
		next = strings.Replace(next, e.Old, e.New, 1)
	}
	if !textFile([]byte(next)) || strings.Contains(next, "\r") || len(next) > protocol.DailyEditMaxFileBytes {
		return "", "", cannotShow(method)
	}
	from := "a/" + name
	if !exists {
		from = "/dev/null"
	}
	diff, err := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{A: diffLines(old), B: diffLines(next), FromFile: from, ToFile: "b/" + name, Context: 3})
	if err != nil {
		return "", "", &protocol.Error{Code: protocol.CodeInternal, Message: method + ": diff " + name + ": " + err.Error()}
	}
	switch {
	case diff == "" && !exists:
	case diff == "", len(diff) > protocol.DailyEditMaxDiffBytes, strings.Count(diff, "\n") > protocol.DailyEditMaxDiffLines, secretscreen.Text(diff) != diff,
		protocol.ValidateDailyCard(method, &protocol.DailyCard{Body: &protocol.DailyBody{Kind: protocol.DailyBodyDiff, Text: diff}}) != nil:
		return "", "", cannotShow(method)
	}
	return next, diff, nil
}

// screenedCard refuses a card that shows or pins text the secret screen
// would replace, such as a token beside the line a diff changes.
func screenedCard(method string, card *protocol.DailyCard) *protocol.Error {
	texts := []string{card.Title, card.Target.Label, card.Warning, card.Lost}
	for _, l := range card.Lines {
		texts = append(texts, l.Value)
	}
	for _, f := range card.Facts {
		texts = append(texts, f.Label, f.Value)
	}
	if card.Body != nil {
		texts = append(texts, card.Body.Text)
		for _, row := range card.Body.Rows {
			texts = append(texts, row...)
		}
	}
	for _, text := range texts {
		if secretscreen.Text(text) != text {
			return cannotShow(method)
		}
	}
	return nil
}
