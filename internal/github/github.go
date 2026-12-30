// Package github reads native gh credentials only for fixed, read-only GitHub API requests.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"gopkg.in/yaml.v3"
)

const (
	credentialPath  = ".config/gh/hosts.yml"
	credentialLimit = 128 * 1024
	responseLimit   = 8 * 1024 * 1024
	requestTimeout  = 15 * time.Second
)

type Account struct {
	ID    int64
	Login string
}

type Repository struct {
	ID                      int64
	FullName, Name          string
	Private                 bool
	DefaultBranch, CloneURL string
	CanPush                 bool
}

type RepositoryPage struct {
	Account      Account
	Repositories []Repository
	NextPage     int
}

type Service struct {
	homes  *memberhome.Manager
	client *http.Client
}

func New(homes *memberhome.Manager) *Service {
	return &Service{
		homes: homes,
		client: &http.Client{
			Timeout:       requestTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// Credentials is server-only: callers must never persist or expose its token.
// Each call verifies the active native account, rather than trusting a cached login.
func (s *Service) Credentials(ctx context.Context, member domain.MemberID) (string, Account, error) {
	c, err := s.credentials(ctx, member, s.homes.ReadCredential)
	return c.token, c.account, err
}

// existingCredentials is Credentials that makes no home for a member who
// has none.
func (s *Service) existingCredentials(ctx context.Context, member domain.MemberID) (string, Account, error) {
	c, err := s.credentials(ctx, member, s.homes.ReadExistingCredential)
	return c.token, c.account, err
}

// ExistingLogin verifies the saved active account and returns its OAuth scopes
// from the same /user response, without creating a home or returning the token.
func (s *Service) ExistingLogin(ctx context.Context, member domain.MemberID) (Account, string, error) {
	c, err := s.credentials(ctx, member, s.homes.ReadExistingCredential)
	return c.account, c.header.Get("X-OAuth-Scopes"), err
}

type verifiedCredential struct {
	token   string
	account Account
	header  http.Header
}

func (s *Service) credentials(ctx context.Context, member domain.MemberID, read func(domain.MemberID, string, int64) ([]byte, error)) (verifiedCredential, error) {
	if s.homes == nil {
		return verifiedCredential{}, errors.New("github: member homes unavailable")
	}
	data, err := read(member, credentialPath, credentialLimit)
	if err != nil {
		// Native file errors can contain attacker-controlled symlink destinations.
		return verifiedCredential{}, unusableLoginError("github: cannot read native gh credentials safely")
	}
	token, login, err := parseCredential(data)
	if err != nil {
		return verifiedCredential{}, err
	}
	var account Account
	header, err := s.get(ctx, token, "/user", &account)
	if err != nil {
		return verifiedCredential{}, err
	}
	if account.ID <= 0 || !ValidLogin(account.Login) {
		return verifiedCredential{}, errors.New("github: API returned an invalid account identity")
	}
	if !strings.EqualFold(login, account.Login) {
		return verifiedCredential{}, unusableLoginError("github: native gh active account differs from the authenticated account; reconnect GitHub")
	}
	return verifiedCredential{token: token, account: account, header: header}, nil
}

func (s *Service) Repositories(ctx context.Context, member domain.MemberID, page int) (RepositoryPage, error) {
	if page == 0 {
		page = 1
	}
	if page < 1 {
		return RepositoryPage{}, errors.New("github: repository page must be positive")
	}
	token, account, err := s.Credentials(ctx, member)
	if err != nil {
		return RepositoryPage{}, err
	}
	query := url.Values{
		"affiliation": {"owner,collaborator,organization_member"},
		"visibility":  {"all"},
		"sort":        {"full_name"},
		"direction":   {"asc"},
		"per_page":    {"100"},
		"page":        {strconv.Itoa(page)},
	}
	var records []repositoryResponse
	header, err := s.get(ctx, token, "/user/repos?"+query.Encode(), &records)
	if err != nil {
		return RepositoryPage{}, err
	}
	if len(records) > 100 {
		return RepositoryPage{}, errors.New("github: API returned too many repositories in one page")
	}
	next, err := nextPage(header.Values("Link"), page)
	if err != nil {
		return RepositoryPage{}, err
	}
	result := RepositoryPage{Account: account, Repositories: make([]Repository, 0, len(records)), NextPage: next}
	for _, record := range records {
		repo, err := record.repository()
		if err != nil {
			return RepositoryPage{}, err
		}
		result.Repositories = append(result.Repositories, repo)
	}
	return result, nil
}

func (s *Service) Repository(ctx context.Context, member domain.MemberID, fullName string) (Account, Repository, error) {
	if !ValidFullName(fullName) {
		return Account{}, Repository{}, errors.New("github: repository must be an owner/name on github.com")
	}
	token, account, err := s.Credentials(ctx, member)
	if err != nil {
		return Account{}, Repository{}, err
	}
	var record repositoryResponse
	if _, err = s.get(ctx, token, "/repos/"+fullName, &record); err != nil {
		return Account{}, Repository{}, err
	}
	repo, err := record.repository()
	if err != nil {
		return Account{}, Repository{}, err
	}
	if !strings.EqualFold(repo.FullName, fullName) {
		return Account{}, Repository{}, errors.New("github: API returned a different repository")
	}
	return account, repo, nil
}

// PullRequest is a pull request's state as GitHub reports it: open, closed
// or merged. MergedAt is nil while it is not merged.
type PullRequest struct {
	URL, State, Title string
	Draft             bool
	HeadRef, BaseRef  string
	HeadSHA           string
	MergedAt          *time.Time
}

// MemberPullRequestSnapshot is PullRequestSnapshot read with member's native
// gh login, calling check before reading the login and before every request,
// so access revoked mid-read stops it with check's error.
func (s *Service) MemberPullRequestSnapshot(ctx context.Context, member domain.MemberID, fullName string, number int, check func(context.Context) error) (Account, Snapshot, error) {
	if err := check(ctx); err != nil {
		return Account{}, Snapshot{}, err
	}
	token, account, err := s.Credentials(ctx, member)
	if err != nil {
		return Account{}, Snapshot{}, err
	}
	snap, err := s.pullRequestSnapshot(ctx, token, fullName, number, nil, check)
	return account, snap, err
}

func (s *Service) PullRequest(ctx context.Context, member domain.MemberID, fullName string, number int) (Account, PullRequest, error) {
	if !ValidFullName(fullName) || number <= 0 {
		return Account{}, PullRequest{}, errors.New("github: pull request must be an owner/name on github.com and a positive number")
	}
	token, account, err := s.Credentials(ctx, member)
	if err != nil {
		return Account{}, PullRequest{}, err
	}
	var record struct {
		Number   int        `json:"number"`
		State    string     `json:"state"`
		Title    string     `json:"title"`
		Draft    bool       `json:"draft"`
		MergedAt *time.Time `json:"merged_at"`
		Head     struct {
			SHA string `json:"sha"`
			Ref string `json:"ref"`
		} `json:"head"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
	}
	if _, err = s.get(ctx, token, "/repos/"+fullName+"/pulls/"+strconv.Itoa(number), &record); err != nil {
		return Account{}, PullRequest{}, err
	}
	if record.Number != number || record.State != "open" && record.State != "closed" {
		return Account{}, PullRequest{}, errors.New("github: API returned invalid pull request metadata")
	}
	pr := PullRequest{URL: PullRequestLink(fullName, number), State: record.State, Title: record.Title, Draft: record.Draft, HeadSHA: record.Head.SHA, HeadRef: record.Head.Ref, BaseRef: record.Base.Ref, MergedAt: record.MergedAt}
	if pr.MergedAt != nil {
		pr.State = "merged"
	}
	return account, pr, nil
}

// SessionPullRequest is a pull request of Repository, an owner/name in
// lower case, opened at CreatedAt.
type SessionPullRequest struct {
	Repository string
	Number     int
	CreatedAt  time.Time
	PullRequest
}

// SessionPullRequests lists, oldest first, the pull requests member's
// GitHub login opened whose description has the line agents of run end it
// with. It is one search; search matches words, so each result is kept
// only when that login opened it and the line is whole.
func (s *Service) SessionPullRequests(ctx context.Context, member domain.MemberID, run domain.RunID) ([]SessionPullRequest, error) {
	token, account, err := s.Credentials(ctx, member)
	if err != nil {
		return nil, err
	}
	marker := "Opened from Cloudfield session " + string(run)
	query := url.Values{
		"q":        {"is:pr author:" + account.Login + ` in:body "` + marker + `"`},
		"sort":     {"created"},
		"order":    {"asc"},
		"per_page": {strconv.Itoa(pageSize)},
	}
	var found struct {
		Items []struct {
			Number        int       `json:"number"`
			State         string    `json:"state"`
			Title         string    `json:"title"`
			RepositoryURL string    `json:"repository_url"`
			Body          string    `json:"body"`
			CreatedAt     time.Time `json:"created_at"`
			User          struct {
				Login string `json:"login"`
			} `json:"user"`
			PullRequest *struct {
				MergedAt *time.Time `json:"merged_at"`
			} `json:"pull_request"`
		} `json:"items"`
	}
	if _, err = s.get(ctx, token, "/search/issues?"+query.Encode(), &found); err != nil {
		return nil, err
	}
	var out []SessionPullRequest
	for _, item := range found.Items {
		repository := strings.ToLower(strings.TrimPrefix(item.RepositoryURL, "https://api.github.com/repos/"))
		marked := slices.ContainsFunc(strings.Split(item.Body, "\n"), func(line string) bool { return strings.TrimSpace(line) == marker })
		if item.PullRequest == nil || item.Number <= 0 || item.State != "open" && item.State != "closed" || !ValidFullName(repository) ||
			!strings.EqualFold(item.User.Login, account.Login) || !marked {
			continue
		}
		pr := SessionPullRequest{Repository: repository, Number: item.Number, CreatedAt: item.CreatedAt,
			PullRequest: PullRequest{URL: PullRequestLink(repository, item.Number), State: item.State, Title: item.Title, MergedAt: item.PullRequest.MergedAt}}
		if pr.MergedAt != nil {
			pr.State = "merged"
		}
		out = append(out, pr)
	}
	return out, nil
}

func parseCredential(data []byte) (string, string, error) {
	if len(data) == 0 {
		return "", "", fmt.Errorf("%w; run cloudfield github connect", ErrNoLogin)
	}
	type user struct {
		Token string `yaml:"oauth_token"`
	}
	type host struct {
		Token string          `yaml:"oauth_token"`
		User  string          `yaml:"user"`
		Users map[string]user `yaml:"users"`
	}
	var hosts map[string]host
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&hosts); err != nil {
		return "", "", unusableLoginError("github: malformed native gh credentials; reconnect GitHub")
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return "", "", unusableLoginError("github: malformed native gh credentials; reconnect GitHub")
	}
	active, ok := hosts["github.com"]
	if !ok || !ValidLogin(active.User) {
		return "", "", fmt.Errorf("%w: no active github.com account in native gh credentials; run cloudfield github connect", ErrNoLogin)
	}
	// gh keeps the active token at the host root. Some multi-account stores
	// keep it only under users; never choose an arbitrary saved account.
	token := active.Token
	if token == "" {
		token = active.Users[active.User].Token
	}
	if token == "" || len(token) > 16384 {
		return "", "", unusableLoginError("github: active native gh account has no usable token; reconnect GitHub")
	}
	for _, c := range token {
		if c < 33 || c > 126 {
			return "", "", unusableLoginError("github: invalid native gh token; reconnect GitHub")
		}
	}
	return token, active.User, nil
}

// get never forwards redirects or returns transport error strings. API
// failures carry the status and GitHub's own message with the token redacted.
func (s *Service) get(ctx context.Context, token, path string, dst any) (http.Header, error) {
	header, _, err := s.fetch(ctx, token, path, "", dst)
	return header, err
}

// fetch sends If-None-Match when etag is set; on 304 it reports notModified
// and leaves dst untouched.
func (s *Service) fetch(ctx context.Context, token, path, etag string, dst any) (header http.Header, notModified bool, err error) {
	return s.request(ctx, token, http.MethodGet, path, nil, etag, dst)
}

func (s *Service) request(ctx context.Context, token, method, path string, payload []byte, etag string, dst any) (header http.Header, notModified bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := apiRequest(ctx, token, method, path, payload)
	if err != nil {
		return nil, false, err
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	response, err := s.client.Do(req)
	if err != nil {
		return nil, false, transportError(ctx, err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusNotModified && etag != "" {
		return response.Header, true, nil
	}
	if response.StatusCode != http.StatusOK {
		return nil, false, responseError(response, token, time.Now())
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, responseLimit+1))
	if err != nil {
		return nil, false, errors.New("github: cannot read API response")
	}
	if len(body) > responseLimit {
		return nil, false, errors.New("github: API response exceeds size limit")
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return nil, false, errors.New("github: invalid API response")
	}
	return response.Header, false, nil
}

// apiRequest is a request for path on GitHub's API host with token.
func apiRequest(ctx context.Context, token, method, path string, payload []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, "https://api.github.com"+path, bytes.NewReader(payload))
	if err != nil || req.URL.Scheme != "https" || req.URL.Host != "api.github.com" || req.URL.User != nil {
		return nil, errors.New("github: invalid API request")
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "Cloudfield")
	return req, nil
}

type repositoryResponse struct {
	ID            int64  `json:"id"`
	FullName      string `json:"full_name"`
	Name          string `json:"name"`
	Private       bool   `json:"private"`
	DefaultBranch string `json:"default_branch"`
	Permissions   struct {
		Push bool `json:"push"`
	} `json:"permissions"`
}

func (r repositoryResponse) repository() (Repository, error) {
	_, name, _ := strings.Cut(r.FullName, "/")
	if r.ID <= 0 || !ValidFullName(r.FullName) || r.Name != name {
		return Repository{}, errors.New("github: API returned invalid repository metadata")
	}
	return Repository{
		ID: r.ID, FullName: r.FullName, Name: r.Name, Private: r.Private,
		DefaultBranch: r.DefaultBranch, CloneURL: "https://github.com/" + r.FullName + ".git", CanPush: r.Permissions.Push,
	}, nil
}

// ValidLogin accepts github.com identities, including Enterprise Managed Users
// whose usernames append an underscore and a 3–8 character enterprise shortcode.
// It is not repository-owner validation: credential-bearing paths remain stricter.
func ValidLogin(login string) bool {
	if len(login) > 39 {
		return false
	}
	name, shortcode, managed := strings.Cut(login, "_")
	if !managed {
		return validOwner(login)
	}
	if !validOwner(name) || len(shortcode) < 3 || len(shortcode) > 8 {
		return false
	}
	for _, c := range shortcode {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		default:
			return false
		}
	}
	return true
}

func validOwner(owner string) bool {
	if len(owner) < 1 || len(owner) > 39 || owner[0] == '-' || owner[len(owner)-1] == '-' {
		return false
	}
	for _, c := range owner {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-':
		default:
			return false
		}
	}
	return true
}

// ValidFullName reports whether fullName is a GitHub owner/repository name.
func ValidFullName(fullName string) bool {
	owner, name, ok := strings.Cut(fullName, "/")
	if !ok || !validOwner(owner) || len(name) < 1 || len(name) > 100 || name == "." || name == ".." {
		return false
	}
	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.':
		default:
			return false
		}
	}
	return true
}

func nextPage(headers []string, current int) (int, error) {
	location, ok := nextLink(headers)
	if !ok {
		return 0, nil
	}
	if !strings.HasPrefix(location, "<") || !strings.HasSuffix(location, ">") {
		return 0, errors.New("github: invalid API pagination link")
	}
	u, err := url.Parse(location[1 : len(location)-1])
	if err != nil || u.Scheme != "https" || u.Host != "api.github.com" || u.User != nil || u.Path != "/user/repos" || u.Fragment != "" {
		return 0, errors.New("github: invalid API pagination link")
	}
	page, err := strconv.Atoi(u.Query().Get("page"))
	if err != nil || page <= current || u.Query().Get("per_page") != "100" {
		return 0, errors.New("github: invalid API pagination page")
	}
	return page, nil
}

// nextLink returns the raw target of the first rel="next" Link entry.
func nextLink(headers []string) (string, bool) {
	for _, header := range headers {
		for _, link := range strings.Split(header, ",") {
			parts := strings.Split(strings.TrimSpace(link), ";")
			for _, parameter := range parts[1:] {
				key, value, ok := strings.Cut(strings.TrimSpace(parameter), "=")
				if ok && key == "rel" && slices.Contains(strings.Fields(strings.Trim(value, "\"")), "next") {
					return strings.TrimSpace(parts[0]), true
				}
			}
		}
	}
	return "", false
}
