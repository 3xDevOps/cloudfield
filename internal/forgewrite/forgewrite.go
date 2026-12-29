// Package forgewrite makes the GitHub writes for a confined session on the
// server, with the home member's login read on the host: open, find and
// merge the pull request of the session's own branch. It has no method that
// acts on a review.
package forgewrite

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/github"
)

const (
	requestTimeout = 15 * time.Second
	responseLimit  = 1 << 20
	messageMax     = 300
)

var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Logins reads a member's GitHub token on the host; *github.Service is the
// one the server uses.
type Logins interface {
	Credentials(ctx context.Context, member domain.MemberID) (string, github.Account, error)
}

// Target is a session's own branch in its repository, and whose login acts.
// A Login that is set must be the member's active GitHub login. Head is the
// commit a pull request opens at.
type Target struct {
	Repository             string
	HeadBranch, BaseBranch string
	Head                   string
	Member                 domain.MemberID
	Run                    domain.RunID
	Login                  string
}

// ErrShownChanged is a merge refused because the pull request's head, base
// or the login no longer is what the caller expected.
var ErrShownChanged = reason.ErrShownChanged

// ErrHeadNotPushed is a pull request refused before any write because the
// branch on the forge is not at the target's head.
var ErrHeadNotPushed = errors.New("the branch on github.com is not at the pushed head")

// ErrOtherHead is a pull request that exists, open before or opened by the
// call, at a head other than the target's. CreatePR returns it with this
// error.
var ErrOtherHead = errors.New("the pull request is at another head than the pushed one")

type PR struct {
	Number                 int
	URL, State, Title      string
	Draft                  bool
	HeadOID                string
	HeadBranch, BaseBranch string
	Created                bool
}

// Error is a status GitHub answered other than success, with GitHub's own
// message and the token redacted.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string {
	return "github.com answered " + strconv.Itoa(e.Status) + ": " + e.Message
}

// LoginError is a member's GitHub login that cannot be used: missing, not
// the active account, or rejected.
type LoginError struct{ Err error }

func (e *LoginError) Error() string { return e.Err.Error() }
func (e *LoginError) Unwrap() error { return e.Err }

type Service struct {
	logins Logins
	base   string
	client *http.Client
}

// Option changes where a Service sends its requests.
type Option func(*Service)

// WithAPI sends requests to base through transport instead of to
// api.github.com. It is for tests against a fake forge; the server never
// sets it.
func WithAPI(base string, transport http.RoundTripper) Option {
	return func(s *Service) { s.base, s.client.Transport = strings.TrimSuffix(base, "/"), transport }
}

func New(logins Logins, options ...Option) *Service {
	s := &Service{logins: logins, base: "https://api.github.com", client: &http.Client{
		Timeout:       requestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	for _, option := range options {
		option(s)
	}
	return s
}

// CreatePR opens a pull request from t's head branch into its base in the
// same repository, or returns the one already open for that head, only while
// the branch on the forge is at t.Head. The body ends with the session's
// marker line.
func (s *Service) CreatePR(ctx context.Context, t Target, title, body string, draft bool) (PR, error) {
	if !fullSHA.MatchString(t.Head) {
		return PR{}, errors.New("a pull request needs the full head commit")
	}
	token, err := s.token(ctx, t)
	if err != nil {
		return PR{}, err
	}
	pr, err := s.create(ctx, token, t, title, body, draft)
	return scrubPR(pr, token), scrub(err, token)
}

func (s *Service) create(ctx context.Context, token string, t Target, title, body string, draft bool) (PR, error) {
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	refPath := repoPath(t) + "/git/ref/heads/" + escapeBranch(t.HeadBranch)
	if err := s.call(ctx, token, http.MethodGet, refPath, nil, http.StatusOK, &ref); err != nil {
		var forge *Error
		if errors.As(err, &forge) && forge.Status == http.StatusNotFound {
			return PR{}, fmt.Errorf("%s is not on github.com: %w", t.HeadBranch, ErrHeadNotPushed)
		}
		return PR{}, err
	}
	if ref.Object.SHA != t.Head {
		return PR{}, fmt.Errorf("%s is at %s on github.com, not %s: %w", t.HeadBranch, ref.Object.SHA, t.Head, ErrHeadNotPushed)
	}
	open, err := s.findOpen(ctx, token, t)
	if err != nil {
		return PR{}, err
	}
	if open != nil {
		if open.HeadOID != t.Head {
			return *open, fmt.Errorf("#%d is open at %s, not %s: %w", open.Number, open.HeadOID, t.Head, ErrOtherHead)
		}
		return *open, nil
	}
	if strings.TrimSpace(title) == "" {
		return PR{}, errors.New("a pull request needs a title")
	}
	marker := "Opened from Cloudfield session " + string(t.Run)
	if !slices.ContainsFunc(strings.Split(body, "\n"), func(line string) bool { return strings.TrimSpace(line) == marker }) {
		body = strings.TrimRight(body, "\n") + "\n\n" + marker
	}
	owner, _, _ := strings.Cut(t.Repository, "/")
	payload := map[string]any{"title": title, "body": body, "head": owner + ":" + t.HeadBranch, "base": t.BaseBranch, "draft": draft}
	var record pullRecord
	if err = s.call(ctx, token, http.MethodPost, repoPath(t)+"/pulls", payload, http.StatusCreated, &record); err != nil {
		return PR{}, err
	}
	pr, err := record.pr(t.Repository)
	if err != nil {
		return PR{}, err
	}
	pr.Created = true
	if pr.HeadOID != t.Head {
		return pr, fmt.Errorf("github.com opened #%d at %s, not %s: %w", pr.Number, pr.HeadOID, t.Head, ErrOtherHead)
	}
	return pr, nil
}

// FindOpenPR is the open pull request of t's head branch, nil when none.
func (s *Service) FindOpenPR(ctx context.Context, t Target) (*PR, error) {
	token, err := s.token(ctx, t)
	if err != nil {
		return nil, err
	}
	pr, err := s.findOpen(ctx, token, t)
	if pr != nil {
		*pr = scrubPR(*pr, token)
	}
	return pr, scrub(err, token)
}

// MergePR merges pull request number only when it is open, from t's head
// branch in t's repository, and its head is still expectedHead. It runs
// only for a person: their tap on a merge request, their own run.pr.merge,
// or a session whose tree they let merge.
func (s *Service) MergePR(ctx context.Context, t Target, number int, method, expectedHead string) (PR, error) {
	if method == "" {
		method = "squash"
	}
	if method != "squash" && method != "merge" && method != "rebase" {
		return PR{}, errors.New("merge method must be squash, merge or rebase")
	}
	if !fullSHA.MatchString(expectedHead) || number <= 0 {
		return PR{}, errors.New("a merge needs the pull request number and its full head commit")
	}
	token, err := s.token(ctx, t)
	if err != nil {
		return PR{}, err
	}
	pr, err := s.merge(ctx, token, t, number, method, expectedHead)
	return scrubPR(pr, token), scrub(err, token)
}

func (s *Service) merge(ctx context.Context, token string, t Target, number int, method, expectedHead string) (PR, error) {
	var record pullRecord
	if err := s.call(ctx, token, http.MethodGet, repoPath(t)+"/pulls/"+strconv.Itoa(number), nil, http.StatusOK, &record); err != nil {
		return PR{}, err
	}
	pr, err := record.pr(t.Repository)
	if err != nil {
		return PR{}, err
	}
	switch {
	case pr.Number != number:
		return PR{}, errors.New("github.com returned a different pull request")
	case pr.HeadBranch != t.HeadBranch || !strings.EqualFold(record.Head.Repo.FullName, t.Repository):
		return PR{}, fmt.Errorf("#%d is not this session's branch %s", number, t.HeadBranch)
	case pr.State != "open":
		return PR{}, fmt.Errorf("#%d is %s", number, pr.State)
	case pr.BaseBranch != t.BaseBranch:
		return PR{}, fmt.Errorf("#%d now merges into %s, not %s: %w", number, pr.BaseBranch, t.BaseBranch, ErrShownChanged)
	case pr.HeadOID != expectedHead:
		return PR{}, fmt.Errorf("#%d head moved to %s: %w", number, pr.HeadOID, ErrShownChanged)
	}
	var merged struct {
		Merged bool `json:"merged"`
	}
	payload := map[string]any{"sha": expectedHead, "merge_method": method}
	if err := s.call(ctx, token, http.MethodPut, repoPath(t)+"/pulls/"+strconv.Itoa(number)+"/merge", payload, http.StatusOK, &merged); err != nil {
		var forge *Error
		if errors.As(err, &forge) && forge.Status == http.StatusConflict {
			return PR{}, fmt.Errorf("#%d changed before the merge: %w: %w", number, err, ErrShownChanged)
		}
		return PR{}, err
	}
	if !merged.Merged {
		return PR{}, fmt.Errorf("github.com did not merge #%d", number)
	}
	pr.State = "merged"
	return pr, nil
}

func (s *Service) token(ctx context.Context, t Target) (string, error) {
	if !github.ValidFullName(t.Repository) {
		return "", errors.New("repository must be an owner/name on github.com")
	}
	if t.HeadBranch == "" || t.BaseBranch == "" || t.Member == "" || t.Run == "" {
		return "", errors.New("a forge write needs the session, its member and its head and base branches")
	}
	token, account, err := s.logins.Credentials(ctx, t.Member)
	if err != nil {
		err = scrub(err, token)
		var limited *github.RateLimitError
		if errors.Is(err, github.ErrUnreachable) || errors.As(err, &limited) || ctx.Err() != nil {
			return "", err
		}
		return "", &LoginError{Err: err}
	}
	if t.Login != "" && !strings.EqualFold(t.Login, account.Login) {
		return "", fmt.Errorf("the GitHub login is now %s, not %s: %w", account.Login, t.Login, ErrShownChanged)
	}
	return token, nil
}

func (s *Service) findOpen(ctx context.Context, token string, t Target) (*PR, error) {
	owner, _, _ := strings.Cut(t.Repository, "/")
	query := url.Values{"head": {owner + ":" + t.HeadBranch}, "state": {"open"}, "per_page": {"10"}}
	var records []pullRecord
	if err := s.call(ctx, token, http.MethodGet, repoPath(t)+"/pulls?"+query.Encode(), nil, http.StatusOK, &records); err != nil {
		return nil, err
	}
	for _, record := range records {
		pr, err := record.pr(t.Repository)
		if err == nil && pr.HeadBranch == t.HeadBranch && pr.State == "open" && strings.EqualFold(record.Head.Repo.FullName, t.Repository) {
			return &pr, nil
		}
	}
	return nil, nil
}

func escapeBranch(branch string) string {
	parts := strings.Split(branch, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

func repoPath(t Target) string {
	owner, name, _ := strings.Cut(t.Repository, "/")
	return "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name)
}

func (s *Service) call(ctx context.Context, token, method, path string, payload any, want int, dst any) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, body)
	if err != nil {
		return errors.New("invalid GitHub request")
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "Cloudfield")
	response, err := s.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("github.com did not answer: %w", ctx.Err())
		}
		return errors.New("github.com did not answer")
	}
	defer func() { _ = response.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(response.Body, responseLimit+1))
	if err != nil || len(data) > responseLimit {
		return errors.New("cannot read the answer from github.com")
	}
	if response.StatusCode != want {
		return &Error{Status: response.StatusCode, Message: forgeMessage(data, token)}
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return errors.New("github.com sent an answer that is not valid")
	}
	return nil
}

func forgeMessage(data []byte, token string) string {
	var record struct {
		Message string `json:"message"`
	}
	message := ""
	if json.Unmarshal(data, &record) == nil {
		message = record.Message
	}
	message = redact(message, token)
	message = strings.Join(strings.Fields(message), " ")
	if runes := []rune(message); len(runes) > messageMax {
		message = string(runes[:messageMax]) + "…"
	}
	return message
}

// redact removes token from text in github.TokenForms and also in base64
// alone or as Basic credentials with x-oauth-basic, padded or not.
func redact(text, token string) string {
	if token == "" {
		return text
	}
	forms := github.TokenForms(token)
	for _, raw := range []string{token, token + ":x-oauth-basic", "x-access-token:" + token} {
		encoded := base64.StdEncoding.EncodeToString([]byte(raw))
		forms = append(forms, encoded, strings.TrimRight(encoded, "="))
	}
	return github.Redact(text, forms...)
}

// scrub is err with token removed from its text; errors.Is still sees
// what it wraps.
func scrub(err error, token string) error {
	if err == nil {
		return nil
	}
	if text := redact(err.Error(), token); text != err.Error() {
		return &scrubbed{text: text, err: err}
	}
	return err
}

type scrubbed struct {
	text string
	err  error
}

func (e *scrubbed) Error() string { return e.text }

func (e *scrubbed) Is(target error) bool { return errors.Is(e.err, target) }

func scrubPR(pr PR, token string) PR {
	for _, field := range []*string{&pr.URL, &pr.State, &pr.Title, &pr.HeadOID, &pr.HeadBranch, &pr.BaseBranch} {
		*field = redact(*field, token)
	}
	return pr
}

type pullRecord struct {
	Number int    `json:"number"`
	State  string `json:"state"`
	Title  string `json:"title"`
	Draft  bool   `json:"draft"`
	Merged bool   `json:"merged"`
	Head   struct {
		Ref  string `json:"ref"`
		SHA  string `json:"sha"`
		Repo struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

func (r pullRecord) pr(repository string) (PR, error) {
	if r.Number <= 0 || r.State != "open" && r.State != "closed" {
		return PR{}, errors.New("github.com returned invalid pull request metadata")
	}
	state := r.State
	if r.Merged {
		state = "merged"
	}
	return PR{Number: r.Number, URL: github.PullRequestLink(repository, r.Number), State: state, Title: r.Title, Draft: r.Draft, HeadOID: r.Head.SHA, HeadBranch: r.Head.Ref, BaseBranch: r.Base.Ref}, nil
}
