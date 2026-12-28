package endpoint

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/github"
)

// passHeaders are the request headers a fetch passes on to the forge.
var passHeaders = []string{"Content-Type", "Content-Encoding", "Accept", "Accept-Encoding", "Git-Protocol"}

// serveFetch passes a fetch of ws through to the forge with the home
// member's login. A workspace whose origin is not on the forge is served
// from its repository on this server.
func (h *Handler) serveFetch(w http.ResponseWriter, r *http.Request, run *domain.Run, ws *domain.Workspace, rest string) {
	ctx := r.Context()
	repo, err := h.cfg.Repos.CarryRepo(ctx, ws.ID)
	if err != nil {
		http.Error(w, "cloudfield: read the workspace repository: "+err.Error(), http.StatusBadGateway)
		return
	}
	fullName, onForge := carry.GitHubRepository(ws.Origin)
	if !onForge {
		if ws.Origin == "" {
			http.Error(w, fmt.Sprintf(msgNoOrigin, ws.ID), http.StatusForbidden)
			return
		}
		local := []string{"-c", "uploadpack.hideRefs=refs/cloudfield", "-c", "uploadpack.hideRefs=refs/cloudfield"}
		if rest == "info/refs" {
			h.advertise(w, r, repo.Path, "git-upload-pack", local)
			return
		}
		h.rpc(w, r, repo.Path, "upload-pack", nil, local...)
		return
	}
	// A fetch without a working login still reaches a public repository.
	owner, err := h.cfg.Carry.Owner(ctx, run.ID)
	token := ""
	if err == nil {
		token, _, err = h.cfg.Credentials.Credentials(ctx, owner)
	}
	if err != nil {
		slog.Info("endpoint: fetch without a GitHub login", "run", run.ID, "error", err)
		token = ""
	}
	h.pass(w, r, fullName, rest, token, repo.Bound)
}

// servePublic passes a fetch of a public forge repository through with no
// login. The session's own repositories are fetched by their own route.
func (h *Handler) servePublic(w http.ResponseWriter, r *http.Request, run *domain.Run, ws *domain.Workspace, fullName, rest, service string) {
	ctx := r.Context()
	if service != "git-upload-pack" || !github.ValidFullName(fullName) {
		http.Error(w, msgOnlyGit, http.StatusForbidden)
		return
	}
	for _, id := range append([]domain.WorkspaceID{run.WorkspaceID}, extraIDs(run)...) {
		own := ws
		if id != ws.ID {
			var err error
			if own, err = h.cfg.Store.GetWorkspace(ctx, id); err != nil {
				http.Error(w, fmt.Sprintf("cloudfield: look up workspace %s: %v", id, err), http.StatusBadGateway)
				return
			}
		}
		if name, ok := carry.GitHubRepository(own.Origin); ok && strings.EqualFold(name, fullName) {
			http.Error(w, fmt.Sprintf(msgOwnByPublic, fullName, carry.OriginURL(id)), http.StatusForbidden)
			return
		}
	}
	repo, err := h.cfg.Repos.CarryRepo(ctx, ws.ID)
	if err != nil {
		http.Error(w, "cloudfield: read the workspace repository: "+err.Error(), http.StatusBadGateway)
		return
	}
	h.pass(w, r, fullName, rest, "", repo.Bound)
}

// pass streams r to the forge's fullName repository, at most bound bytes
// back, with token's authorization when token is set. A forge error is
// passed back with its body, the token redacted.
func (h *Handler) pass(w http.ResponseWriter, r *http.Request, fullName, rest, token string, bound int64) {
	target := h.repoURL(fullName) + "/" + rest
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, target, r.Body)
	if err != nil {
		http.Error(w, "cloudfield: "+err.Error(), http.StatusBadGateway)
		return
	}
	req.ContentLength = r.ContentLength
	for _, name := range passHeaders {
		if v := r.Header.Get(name); v != "" {
			req.Header.Set(name, v)
		}
	}
	req.Header.Set("User-Agent", "git/cloudfield")
	if token != "" {
		req.Header.Set("Authorization", basicAuth(token))
	}
	resp, err := h.client.Do(req)
	if err != nil {
		http.Error(w, msgUnreachable(fmt.Errorf("%s", github.Redact(err.Error(), github.TokenForms(token)...))), http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	for _, name := range []string{"Content-Type", "Content-Encoding", "Cache-Control"} {
		if v := resp.Header.Get(name); v != "" {
			w.Header().Set(name, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	out := io.Writer(w)
	if resp.StatusCode >= 300 {
		redact := github.NewRedactWriter(w, github.TokenForms(token)...)
		defer func() { _ = redact.Close() }()
		out = redact
	}
	n, err := io.Copy(out, io.LimitReader(resp.Body, bound))
	if err == nil && n == bound {
		slog.Warn("endpoint: a fetch reached the workspace's push bound and was cut", "repository", fullName, "bound", bound)
	}
}

func extraIDs(run *domain.Run) []domain.WorkspaceID {
	ids := make([]domain.WorkspaceID, len(run.Extras))
	for i, e := range run.Extras {
		ids[i] = e.WorkspaceID
	}
	return ids
}
