package github

import (
	"encoding/base64"
	"io"
	"net/url"
	"slices"
	"strings"
)

const redacted = "[redacted]"

// Redact replaces each secret in text with "[redacted]"; empty secrets are
// skipped.
func Redact(text string, secrets ...string) string {
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, redacted)
		}
	}
	return text
}

// TokenForms are the forms a forge token takes in git and HTTP output: the
// token, base64 of "x-access-token:<token>" (git's basic auth), and the
// token URL-escaped (URL userinfo).
func TokenForms(token string) []string {
	if token == "" {
		return nil
	}
	forms := []string{base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token)), token}
	for _, escaped := range []string{url.QueryEscape(token), url.PathEscape(token)} {
		if !slices.Contains(forms, escaped) {
			forms = append(forms, escaped)
		}
	}
	return forms
}

// NewRedactWriter writes to w with each secret replaced, also when a secret
// spans two writes; Close writes what it held back.
func NewRedactWriter(w io.Writer, secrets ...string) io.WriteCloser {
	longest := 0
	for _, s := range secrets {
		longest = max(longest, len(s))
	}
	return &redactWriter{w: w, secrets: secrets, hold: max(longest-1, 0)}
}

type redactWriter struct {
	w       io.Writer
	secrets []string
	// hold is how many trailing bytes may begin a secret that the next
	// write completes.
	hold    int
	pending string
}

func (r *redactWriter) Write(p []byte) (int, error) {
	text := Redact(r.pending+string(p), r.secrets...)
	cut := max(len(text)-r.hold, 0)
	r.pending = text[cut:]
	if _, err := io.WriteString(r.w, text[:cut]); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (r *redactWriter) Close() error {
	rest := r.pending
	r.pending = ""
	_, err := io.WriteString(r.w, rest)
	return err
}
