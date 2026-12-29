// Package pictures fetches members' and repository owners' GitHub pictures
// on the server, keeps them in the store, and draws each member's colors
// from their picture. It asks GitHub's avatar host for a picture only by a
// numeric account id, and GitHub's API only for the id of a repository
// owner's login; it sends no credential and follows no redirect.
package pictures

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif" // the picture formats GitHub serves
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "golang.org/x/image/webp"

	"github.com/cloudfield-ai/cloudfield/internal/attribution"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const (
	// avatarURL is the picture of a GitHub account id, 96 pixels square:
	// an account's avatar_url in GitHub's REST API, with the size GitHub's
	// own redirect to it adds.
	avatarURL = "https://avatars.githubusercontent.com/u/%d?s=96&v=4"
	// profileURL is a GitHub account's public profile, which holds its id.
	profileURL = "https://api.github.com/users/%s"

	timeout  = 5 * time.Second
	maxBytes = 1 << 20
	maxSide  = 4096

	// stale is how old GitHub's last answer about a picture may be before
	// a sweep asks again.
	stale        = 24 * time.Hour
	sweepEvery   = time.Hour
	refreshEvery = time.Minute
	firstWait    = time.Minute
	maxWait      = time.Hour
)

// login is a GitHub login, lowercase.
var login = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,38}$`)

// Store is what the service keeps pictures in.
type Store interface {
	MemberGitHubIDs(ctx context.Context) (map[domain.MemberID]int64, error)
	MemberPicture(ctx context.Context, member domain.MemberID) (*store.Picture, error)
	StoreMemberPicture(ctx context.Context, member domain.MemberID, p *store.Picture) (*domain.Member, error)
	OwnerPicture(ctx context.Context, owner string) (*store.Picture, error)
	StoreOwnerPicture(ctx context.Context, owner string, p *store.Picture) ([]*domain.Workspace, error)
	DeleteUnusedOwnerPictures(ctx context.Context) error
	ListWorkspaces(ctx context.Context) ([]*domain.Workspace, error)
	GetWorkspace(ctx context.Context, id domain.WorkspaceID) (*domain.Workspace, error)
	GetWorkspaceMirror(ctx context.Context, id domain.WorkspaceID) (*domain.WorkspaceMirror, error)
	SetWorkspaceIconOwner(ctx context.Context, id domain.WorkspaceID, owner string) (*domain.Workspace, error)
}

// Service fetches pictures: in the background when asked, every hour for
// those GitHub last answered about a day ago or more, and on a member's
// refresh, at most once a minute.
type Service struct {
	store  Store
	bus    events.Bus
	client *http.Client

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	// fetching is held over each picture's read, requests and write, so no
	// answer is stored over a later one and no request is under way while
	// another may yet tell the server to wait.
	fetching sync.Mutex

	mu sync.Mutex
	// until is when GitHub may be asked again after it answered busy or
	// not at all, wait how long the next such answer waits.
	until     time.Time
	wait      time.Duration
	refreshed map[domain.MemberID]time.Time
}

// New sends its requests through transport.
func New(st Store, bus events.Bus, transport http.RoundTripper) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{store: st, bus: bus, ctx: ctx, cancel: cancel, refreshed: map[domain.MemberID]time.Time{},
		client: &http.Client{Transport: transport, Timeout: timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (s *Service) Start(context.Context) error {
	s.background(func(ctx context.Context) {
		tick := time.NewTicker(sweepEvery)
		defer tick.Stop()
		for {
			s.sweep(ctx)
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	})
	return nil
}

func (s *Service) Close() error {
	s.mu.Lock()
	s.cancel()
	s.mu.Unlock()
	s.wg.Wait()
	return nil
}

func (s *Service) background(fn func(context.Context)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		fn(s.ctx)
	}()
}

// Member asks GitHub for member's picture in the background.
func (s *Service) Member(member domain.MemberID) {
	s.background(func(ctx context.Context) {
		if _, err := s.member(ctx, member); err != nil {
			slog.Warn("pictures: fetch a member's picture", "member", member, "error", err)
		}
	})
}

// Workspace makes the picture of workspace id's GitHub owner its icon. A
// workspace with no GitHub owner loses its icon at once. Otherwise GitHub
// is asked about the owner first, in the background, even when the server
// has the owner's picture for another workspace, so neither the caller's
// answer nor when the icon changes tells them what other workspaces use.
func (s *Service) Workspace(ctx context.Context, id domain.WorkspaceID) error {
	ownerNow := func(ctx context.Context) (string, error) {
		w, err := s.store.GetWorkspace(ctx, id)
		if err != nil {
			return "", err
		}
		return s.ownerOf(ctx, w)
	}
	owner, err := ownerNow(ctx)
	if err != nil {
		return err
	}
	if owner == "" {
		return s.setIconOwner(ctx, id, "")
	}
	s.background(func(ctx context.Context) {
		ferr := s.owner(ctx, owner, true)
		var now string
		if ferr == nil {
			now, ferr = ownerNow(ctx)
		}
		// A later change of the workspace's repository sets its own icon.
		if ferr == nil && now == owner {
			ferr = s.setIconOwner(ctx, id, owner)
		}
		if ferr != nil {
			slog.Warn("pictures: set a workspace's icon", "workspace", id, "error", ferr)
		}
	})
	return nil
}

// Refresh asks GitHub for member's picture now, at most once a minute per
// member, and returns what went wrong.
func (s *Service) Refresh(ctx context.Context, member domain.MemberID) error {
	s.mu.Lock()
	if last := s.refreshed[member]; time.Since(last) < refreshEvery {
		s.mu.Unlock()
		return fmt.Errorf("the picture was refreshed at %s; refresh it again after %s",
			last.UTC().Format(time.TimeOnly), last.Add(refreshEvery).UTC().Format(time.TimeOnly))
	}
	s.refreshed[member] = time.Now()
	s.mu.Unlock()
	failed, err := s.member(ctx, member)
	return cmp.Or(err, failed)
}

// sweep asks GitHub for every picture it last answered about a day ago or
// more, or never, sets every workspace's icon, and deletes the pictures of
// owners no workspace's icon comes from.
func (s *Service) sweep(ctx context.Context) {
	ids, err := s.store.MemberGitHubIDs(ctx)
	if err != nil {
		slog.Warn("pictures: list members' GitHub accounts", "error", err)
		return
	}
	for _, member := range slices.Sorted(maps.Keys(ids)) {
		if fresh(s.store.MemberPicture(ctx, member)) {
			continue
		}
		if _, err = s.member(ctx, member); err != nil {
			slog.Warn("pictures: fetch a member's picture", "member", member, "error", err)
		}
	}
	workspaces, err := s.store.ListWorkspaces(ctx)
	if err == nil {
		err = s.workspaces(ctx, workspaces)
	}
	if err == nil {
		err = s.store.DeleteUnusedOwnerPictures(ctx)
	}
	if err != nil {
		slog.Warn("pictures: fetch workspaces' icons", "error", err)
	}
}

func fresh(p *store.Picture, err error) bool { return err == nil && time.Since(p.CheckedAt) < stale }

// workspaces sets each workspace's icon owner and asks GitHub for each
// owner's picture.
func (s *Service) workspaces(ctx context.Context, list []*domain.Workspace) error {
	owners := map[string]bool{}
	for _, w := range list {
		owner, err := s.ownerOf(ctx, w)
		if err == nil {
			err = s.setIconOwner(ctx, w.ID, owner)
		}
		if err != nil {
			return err
		}
		if owner != "" {
			owners[owner] = true
		}
	}
	for _, owner := range slices.Sorted(maps.Keys(owners)) {
		if err := s.owner(ctx, owner, false); err != nil {
			return err
		}
	}
	return nil
}

// setIconOwner makes the picture of owner workspace id's icon.
func (s *Service) setIconOwner(ctx context.Context, id domain.WorkspaceID, owner string) error {
	changed, err := s.store.SetWorkspaceIconOwner(ctx, id, owner)
	if changed != nil {
		s.publishIcon(ctx, changed)
	}
	return err
}

// publishIcon tells every member who reaches w its new icon. The icon is
// stored, so a failed publish is logged, not returned.
func (s *Service) publishIcon(ctx context.Context, w *domain.Workspace) {
	if _, err := s.bus.Publish(ctx, events.Event{WorkspaceID: w.ID, Payload: events.WorkspaceIconChangedPayload{Icon: w.Icon}}); err != nil {
		slog.Warn("pictures: publish workspace.icon.changed", "workspace", w.ID, "error", err)
	}
}

// ownerOf is the lowercase login of the GitHub account that owns w's
// repository, by its origin or else its mirror's source; "" when neither
// is on github.com.
func (s *Service) ownerOf(ctx context.Context, w *domain.Workspace) (string, error) {
	source := ""
	m, err := s.store.GetWorkspaceMirror(ctx, w.ID)
	switch {
	case err == nil:
		source = m.SourceURL
	case !errors.Is(err, store.ErrNotFound):
		return "", err
	}
	repo := cmp.Or(protocol.GitHubRemoteRepository(w.Origin), protocol.GitHubRemoteRepository(source))
	owner, _, _ := strings.Cut(strings.ToLower(repo), "/")
	if !login.MatchString(owner) {
		return "", nil
	}
	return owner, nil
}

// member asks GitHub for member's picture, stores the answer and tells
// every member who sees them when their picture or colors changed. It
// returns why there is no new answer, recorded with the picture, and the
// server's own failure.
func (s *Service) member(ctx context.Context, member domain.MemberID) (failed, err error) {
	s.fetching.Lock()
	defer s.fetching.Unlock()
	ids, err := s.store.MemberGitHubIDs(ctx)
	if err != nil {
		return nil, err
	}
	id, ok := ids[member]
	if !ok {
		return fmt.Errorf("member %s signs in with no GitHub account", member), nil
	}
	p, err := s.store.MemberPicture(ctx, member)
	if errors.Is(err, store.ErrNotFound) {
		p, err = &store.Picture{}, nil
	}
	if err != nil {
		return nil, err
	}
	got, failed := s.picture(ctx, p, id)
	if got != nil {
		p.Hues = attribution.Hues(got)
	}
	changed, err := s.store.StoreMemberPicture(ctx, member, p)
	if err != nil {
		return nil, err
	}
	if changed != nil {
		// The picture is stored, so a failed publish is logged, not returned.
		if _, perr := s.bus.Publish(ctx, events.Event{WorkspaceID: events.ServerScope, Payload: events.MemberChanged(changed)}); perr != nil {
			slog.Warn("pictures: publish member.changed", "member", member, "error", perr)
		}
	}
	return failed, nil
}

// owner asks GitHub for the picture of the account login, unless ask is
// false and GitHub answered about it in the last day, stores the answer
// and tells every member who reaches a workspace whose icon changed.
// GitHub's failure is recorded with it, not returned.
func (s *Service) owner(ctx context.Context, login string, ask bool) error {
	s.fetching.Lock()
	defer s.fetching.Unlock()
	p, err := s.store.OwnerPicture(ctx, login)
	if !ask && fresh(p, err) {
		return nil
	}
	if errors.Is(err, store.ErrNotFound) {
		p, err = &store.Picture{}, nil
	}
	if err != nil {
		return err
	}
	if id, ierr := s.accountID(ctx, login); ierr != nil {
		s.record(p, ierr)
	} else {
		_, _ = s.picture(ctx, p, id)
	}
	changed, err := s.store.StoreOwnerPicture(ctx, login, p)
	for _, w := range changed {
		s.publishIcon(ctx, w)
	}
	return err
}

// picture asks GitHub for account id's picture, conditionally on p's
// ETag when p is id's, and records the answer in p. It returns the
// picture when GitHub sent a new one, and GitHub's failure.
func (s *Service) picture(ctx context.Context, p *store.Picture, id int64) (image.Image, error) {
	etag := p.ETag
	if p.GitHubID != id {
		etag = ""
	}
	p.GitHubID = id
	body, err := s.get(ctx, fmt.Sprintf(avatarURL, id), etag)
	var img image.Image
	var kind string
	if err == nil && body != nil {
		img, kind, err = decode(body.bytes)
	}
	if err != nil {
		s.record(p, err)
		return nil, err
	}
	p.CheckedAt, p.LastError = time.Now(), ""
	if body == nil {
		return nil, nil
	}
	sum := sha256.Sum256(body.bytes)
	p.SHA256, p.ContentType, p.Bytes, p.ETag, p.FetchedAt = hex.EncodeToString(sum[:]), kind, body.bytes, body.etag, p.CheckedAt
	return img, nil
}

// record records err in p. GitHub's definite answers wait a day for the
// next sweep; a busy answer or none waits only for GitHub.
func (s *Service) record(p *store.Picture, err error) {
	p.LastError = err.Error()
	if !errors.As(err, new(*busyError)) {
		p.CheckedAt = time.Now()
	}
}

// accountID is the numeric id of the GitHub account login.
func (s *Service) accountID(ctx context.Context, login string) (int64, error) {
	body, err := s.get(ctx, fmt.Sprintf(profileURL, login), "")
	if err != nil {
		return 0, err
	}
	var account struct {
		ID int64 `json:"id"`
	}
	if err = json.Unmarshal(body.bytes, &account); err != nil {
		return 0, fmt.Errorf("read GitHub account %s: %w", login, err)
	}
	if account.ID <= 0 {
		return 0, fmt.Errorf("GitHub account %s has no id", login)
	}
	return account.ID, nil
}

// busyError is a request GitHub answered busy or not at all, or one the
// server did not send because GitHub asked it to wait.
type busyError struct {
	until time.Time
	cause error
}

func (e *busyError) Error() string {
	return fmt.Sprintf("%v; asking GitHub again after %s", e.cause, e.until.UTC().Format(time.DateTime+" UTC"))
}

func (e *busyError) Unwrap() error { return e.cause }

type response struct {
	bytes []byte
	etag  string
}

// get asks GitHub for url, conditionally on etag when set: the body of a
// 200, at most 1 MiB, or nil for a 304. While GitHub asked to wait it asks
// nothing. A 429, a 403 with no request left, a 5xx or no full answer
// makes every request wait: until the answer's Retry-After or
// X-RateLimit-Reset, or for a wait that doubles from a minute up to an
// hour.
func (s *Service) get(ctx context.Context, url, etag string) (*response, error) {
	s.mu.Lock()
	until := s.until
	s.mu.Unlock()
	if time.Now().Before(until) {
		return nil, &busyError{until, errors.New("GitHub asked the server to wait")}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := s.client.Do(req)
	var body []byte
	if err == nil {
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 ||
			resp.StatusCode == http.StatusForbidden && resp.Header.Get("X-RateLimit-Remaining") == "0" {
			return nil, s.busy(resp.Header, fmt.Errorf("GitHub answered %s", resp.Status))
		}
		body, err = io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		return nil, s.busy(nil, fmt.Errorf("ask GitHub: %w", err))
	}
	s.mu.Lock()
	s.wait = 0
	s.mu.Unlock()
	switch {
	case resp.StatusCode == http.StatusNotModified && etag != "":
		return nil, nil
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("GitHub answered %s", resp.Status)
	case len(body) > maxBytes:
		return nil, errors.New("GitHub's answer is larger than 1 MiB")
	}
	return &response{body, resp.Header.Get("ETag")}, nil
}

func (s *Service) busy(header http.Header, cause error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wait = min(max(2*s.wait, firstWait), maxWait)
	s.until = time.Now().Add(s.wait)
	if at, ok := retryAfter(header); ok {
		s.until = at
	}
	return &busyError{s.until, cause}
}

// retryAfter is when header asks to be asked again: its Retry-After,
// seconds or an HTTP date, or else, with no request left, its
// X-RateLimit-Reset; held to a day from now.
func retryAfter(header http.Header) (time.Time, bool) {
	now := time.Now()
	value := header.Get("Retry-After")
	at, err := http.ParseTime(value)
	if seconds, serr := strconv.Atoi(value); serr == nil && seconds >= 0 {
		at, err = now.Add(time.Duration(seconds)*time.Second), nil
	}
	reset, rerr := strconv.ParseInt(header.Get("X-RateLimit-Reset"), 10, 64)
	if err != nil && rerr == nil && header.Get("X-RateLimit-Remaining") == "0" {
		at, err = time.Unix(reset, 0), nil
	}
	if err != nil {
		return time.Time{}, false
	}
	if limit := now.Add(stale); at.After(limit) {
		return limit, true
	}
	return at, true
}

// decode reads a PNG, JPEG, GIF or WebP picture, by its content, of at most
// 4096x4096 pixels, refusing a bigger one before it decodes it.
func decode(body []byte) (image.Image, string, error) {
	kind := http.DetectContentType(body)
	switch kind {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
	default:
		return nil, "", fmt.Errorf("the picture is %s, not PNG, JPEG, GIF or WebP", kind)
	}
	size, _, err := image.DecodeConfig(bytes.NewReader(body))
	if err != nil {
		return nil, "", fmt.Errorf("read the picture's size: %w", err)
	}
	if size.Width > maxSide || size.Height > maxSide {
		return nil, "", fmt.Errorf("the picture is %dx%d pixels, more than %dx%d", size.Width, size.Height, maxSide, maxSide)
	}
	img, _, err := image.Decode(bytes.NewReader(body))
	if err != nil {
		return nil, "", fmt.Errorf("decode the picture: %w", err)
	}
	return img, kind, nil
}
