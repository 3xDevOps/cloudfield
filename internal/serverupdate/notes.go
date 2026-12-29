package serverupdate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
)

const (
	// notesRetry is the least time between two fetches of a tag's notes
	// after one failed.
	notesRetry = time.Hour
	// notesTimeout bounds one fetch, notesReplyMax the reply it reads.
	notesTimeout  = 15 * time.Second
	notesReplyMax = 1 << 20
)

var notesClient = &http.Client{Timeout: notesTimeout, CheckRedirect: selfupdate.HTTPSOnly}

// releaseNotes is the notes of tag's release, fetched once per tag: the
// cache holds the last tag asked for, and a failure is fetched again after
// notesRetry. A server that runs no release check never fetches.
func (s *Service) releaseNotes(ctx context.Context, tag string) *protocol.ReleaseNotes {
	if !s.checks() {
		return nil
	}
	s.notesMu.Lock()
	defer s.notesMu.Unlock()
	now := s.cfg.Now()
	if n := s.notes; n != nil && n.Tag == tag && (n.Error == "" || now.Sub(s.notesTried) < notesRetry) {
		out := *n
		return &out
	}
	n := &protocol.ReleaseNotes{Tag: tag}
	if text, err := fetchNotes(ctx, s.cfg.Checker.BaseURL(), tag); err != nil {
		n.Error = err.Error()
	} else {
		n.Text, n.Cut = cutNotes(text)
		n.FetchedAt = now.UTC().Format(time.RFC3339)
	}
	s.notes, s.notesTried = n, now
	out := *n
	return &out
}

// notesURL is the REST release of tag for the repository at base: GitHub's
// API for a github.com repository, and a stand-in release host's own root
// for any other base, as internal/selfupdate/releasetest serves it.
func notesURL(base, tag string) string {
	rest := "/releases/tags/" + url.PathEscape(tag)
	if u, err := url.Parse(base); err == nil && u.Host == "github.com" {
		return "https://api.github.com/repos" + u.Path + rest
	}
	return base + "/repos/" + selfupdate.Repo + rest
}

// fetchNotes reads the body of tag's GitHub release, unauthenticated.
func fetchNotes(ctx context.Context, base, tag string) (string, error) {
	target := notesURL(base, tag)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", fmt.Errorf("release notes of %s: %w", tag, err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := notesClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("release notes of %s: %w", tag, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("release notes of %s: GET %s: %s", tag, target, resp.Status)
	}
	var release struct {
		Body string `json:"body"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, notesReplyMax)).Decode(&release); err != nil {
		return "", fmt.Errorf("release notes of %s: decode %s: %w", tag, target, err)
	}
	return release.Body, nil
}

// cutNotes is text cut to protocol.ReleaseNotesMax bytes on a rune, and
// whether it was cut.
func cutNotes(text string) (string, bool) {
	if len(text) <= protocol.ReleaseNotesMax {
		return text, false
	}
	end := protocol.ReleaseNotesMax
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end], true
}
