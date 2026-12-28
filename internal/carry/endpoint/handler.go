// Package endpoint is the git endpoint a confined sandbox reaches its
// repositories by: fetches pass through to the forge, and a push is received
// into a repository the server holds, checked, and forwarded by the server.
package endpoint

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/github"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Carry is what the endpoint asks of the carry service.
type Carry interface {
	Sandbox(ctx context.Context, run domain.RunID) (carry.Confinement, bool, error)
	ForcePushAllowed(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, repository, ref, old, new string) (bool, error)
	ForcePushed(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, repository, ref, old, new string) error
	Accepted(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, ref string) error
	Raise(ctx context.Context, r carry.Request) (string, error)
	RequestLogin(ctx context.Context, run domain.Run, cause error) (string, error)
	Refuse(ctx context.Context, r carry.Refusal) (carry.Refusal, error)
	LoginWorked(ctx context.Context, member domain.MemberID) error
	// Owner is the owner of run's session tree, whose login every forge
	// call of the run uses.
	Owner(ctx context.Context, run domain.RunID) (domain.MemberID, error)
}

type Store interface {
	GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error)
	GetWorkspace(ctx context.Context, id domain.WorkspaceID) (*domain.Workspace, error)
	GetMember(ctx context.Context, id domain.MemberID) (*domain.Member, error)
	PutCarryForward(ctx context.Context, f store.CarryForward) error
	GetCarryForward(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, branch string) (store.CarryForward, error)
}

type Repos interface {
	CarryRepo(ctx context.Context, ws domain.WorkspaceID) (gitengine.CarryRepo, error)
}

// Credentials reads a member's forge login on the server.
type Credentials interface {
	Credentials(ctx context.Context, member domain.MemberID) (string, github.Account, error)
}

type Publisher interface {
	Publish(ctx context.Context, e events.Event) (events.Event, error)
}

// Forge is where the forge is reached. The zero value is github.com; a test
// points it at a fake forge.
type Forge struct {
	// GitURL is the base of repository URLs, https://github.com.
	GitURL string
	// APIURL is the REST API base, https://api.github.com.
	APIURL string
	// CAFile, when set, is the only certificate authority the forge's
	// certificate is checked against.
	CAFile string
	// Resolve maps a host:port to the ip:port it is dialled at.
	Resolve map[string]string
}

type Config struct {
	Carry       Carry
	Store       Store
	Repos       Repos
	Credentials Credentials
	Bus         Publisher
	// StateDir holds the session repositories, in a directory only the
	// server enters and no sandbox mounts.
	StateDir string
	// HookCommand is the server binary the pre-receive hook runs.
	HookCommand string
	GitPath     string
	Forge       Forge
}

type Handler struct {
	cfg      Config
	dir      string
	home     string
	repos    string
	lockWait time.Duration
	client   *http.Client
	// exec runs a git child that talks to the forge.
	exec func(*exec.Cmd) error

	// startMu guards base, socket and sweeping: the endpoint prepares its
	// directories and hook socket when a carried session first reaches it.
	startMu  sync.Mutex
	base     context.Context
	socket   string
	sweeping bool

	// openMu serializes opening a session repository, which may build it
	// and writes its config, by a stripe of its path.
	openMu [32]sync.Mutex

	mu     sync.Mutex
	slots  map[string]chan struct{}
	pushes map[string]*push
	noted  map[string]bool
}

func New(cfg Config) (*Handler, error) {
	cfg.GitPath = cmp.Or(cfg.GitPath, "git")
	cfg.Forge.GitURL = strings.TrimSuffix(cmp.Or(cfg.Forge.GitURL, "https://github.com"), "/")
	cfg.Forge.APIURL = strings.TrimSuffix(cmp.Or(cfg.Forge.APIURL, "https://api.github.com"), "/")
	dir := filepath.Join(cfg.StateDir, "carry")
	client, err := forgeClient(cfg.Forge)
	if err != nil {
		return nil, err
	}
	return &Handler{
		cfg: cfg, dir: dir, home: filepath.Join(dir, "home"), repos: filepath.Join(dir, "repos"), lockWait: lockWait, client: client, exec: (*exec.Cmd).Run,
		slots: map[string]chan struct{}{}, pushes: map[string]*push{}, noted: map[string]bool{},
	}, nil
}

func (h *Handler) Sandbox(ctx context.Context, run domain.RunID) (carry.Confinement, bool, error) {
	return h.cfg.Carry.Sandbox(ctx, run)
}

// ServeGit serves a request the proxy took for the reserved host from run,
// whose workspace is ws.
func (h *Handler) ServeGit(w http.ResponseWriter, r *http.Request, run *domain.Run, ws *domain.Workspace) {
	ctx := r.Context()
	_, confined, err := h.cfg.Carry.Sandbox(ctx, run.ID)
	if err != nil {
		http.Error(w, "cloudfield: read whether the session is carried: "+err.Error(), http.StatusBadGateway)
		return
	}
	if !confined {
		http.Error(w, msgNotCarried, http.StatusForbidden)
		return
	}
	if _, err = h.ready(); err != nil {
		http.Error(w, "cloudfield: "+err.Error(), http.StatusBadGateway)
		return
	}
	target, rest, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), ".git/")
	if !ok {
		http.Error(w, msgOnlyGit, http.StatusForbidden)
		return
	}
	service := gitService(r, rest)
	if service == "" {
		http.Error(w, msgOnlyGit, http.StatusForbidden)
		return
	}
	if public, ok := strings.CutPrefix(target, "github.com/"); ok {
		h.servePublic(w, r, run, ws, public, rest, service)
		return
	}
	id := domain.WorkspaceID(target)
	if !ownRepo(run, id) {
		http.Error(w, fmt.Sprintf(msgNotOwnRepo, target), http.StatusForbidden)
		return
	}
	repoWS := ws
	if id != ws.ID {
		if repoWS, err = h.cfg.Store.GetWorkspace(ctx, id); err != nil {
			http.Error(w, fmt.Sprintf("cloudfield: look up workspace %s: %v", id, err), http.StatusBadGateway)
			return
		}
	}
	if service == "git-upload-pack" {
		h.serveFetch(w, r, run, repoWS, rest)
		return
	}
	h.serveReceive(w, r, run, repoWS, rest)
}

// gitService names the smart HTTP service of a request for rest, the path
// after "<repo>.git/", or "" for anything else.
func gitService(r *http.Request, rest string) string {
	switch {
	case rest == "info/refs" && r.Method == http.MethodGet:
		if s := r.URL.Query().Get("service"); s == "git-upload-pack" || s == "git-receive-pack" {
			return s
		}
	case (rest == "git-upload-pack" || rest == "git-receive-pack") && r.Method == http.MethodPost:
		return rest
	}
	return ""
}

func ownRepo(run *domain.Run, ws domain.WorkspaceID) bool {
	return ws == run.WorkspaceID || slices.ContainsFunc(run.Extras, func(e domain.RunRepo) bool { return e.WorkspaceID == ws })
}

// branchOf is the branch run pushes in ws, read now so a rename counts.
func branchOf(run *domain.Run, ws domain.WorkspaceID) (branch, base, baseCommit string) {
	if ws == run.WorkspaceID {
		return run.Branch, run.BaseBranch, run.BaseCommit
	}
	for _, e := range run.Extras {
		if e.WorkspaceID == ws {
			return e.Branch, e.BaseBranch, e.BaseCommit
		}
	}
	return "", "", ""
}

// note writes text on run's timeline once per sandbox and kind.
func (h *Handler) note(ctx context.Context, run *domain.Run, kind, text string) {
	c, _, err := h.cfg.Carry.Sandbox(ctx, run.ID)
	if err != nil {
		return
	}
	key := string(run.ID) + "\x00" + string(c.Sandbox) + "\x00" + kind
	h.mu.Lock()
	seen := h.noted[key]
	if !seen && len(h.noted) >= maxNoted {
		clear(h.noted)
	}
	h.noted[key] = true
	h.mu.Unlock()
	if seen {
		return
	}
	if _, err = h.cfg.Bus.Publish(context.WithoutCancel(ctx), events.Event{
		WorkspaceID: run.WorkspaceID, RunID: run.ID,
		Payload: events.TimelinePayload{Kind: events.TimelineNote, Message: text, AgentNamed: true},
	}); err != nil {
		slog.Warn("endpoint: note a push on the session timeline", "run", run.ID, "error", err)
	}
}

// maxNoted bounds the notes remembered; past it a sandbox may note a kind twice.
const maxNoted = 4096
