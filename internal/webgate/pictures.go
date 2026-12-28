package webgate

import (
	"encoding/json"
	"net/http"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// handleMemberPicture serves GET /api/v1/member/{member}/picture, the
// member's GitHub picture, to whoever sees the member.
func (g *Gateway) handleMemberPicture(w http.ResponseWriter, r *http.Request) {
	g.servePicture(w, r, protocol.MethodMemberPicture, protocol.MemberPictureParams{MemberID: r.PathValue("member")})
}

// handleWorkspaceIcon serves GET /api/v1/workspace/{workspace}/icon, the
// picture of the workspace's GitHub owner, to whoever reaches the
// workspace.
func (g *Gateway) handleWorkspaceIcon(w http.ResponseWriter, r *http.Request) {
	g.servePicture(w, r, protocol.MethodWorkspaceIcon, protocol.WorkspaceGetParams{WorkspaceID: r.PathValue("workspace")})
}

// servePicture answers with the picture method returns: as the image type
// the server sniffed, which only a PNG, JPEG, GIF or WebP passes, with an
// ETag of its hash, private to the caller, and sandboxed so a browser
// that opens it runs nothing.
func (g *Gateway) servePicture(w http.ResponseWriter, r *http.Request, method string, params any) {
	backend, ok := g.Authorize(w, r, false)
	if !ok {
		return
	}
	raw, err := json.Marshal(params)
	if err != nil {
		WriteError(w, http.StatusBadRequest, &protocol.Error{Code: protocol.CodeInvalidParams, Message: err.Error()})
		return
	}
	result, perr := backend.Call(r.Context(), method, raw)
	if perr != nil {
		WriteError(w, StatusFor(perr.Code), perr)
		return
	}
	var picture protocol.PictureResult
	if err = json.Unmarshal(result, &picture); err != nil {
		WriteError(w, http.StatusBadGateway, &protocol.Error{Code: protocol.CodeInternal, Message: method + ": " + err.Error()})
		return
	}
	switch picture.ContentType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
	default:
		WriteError(w, http.StatusForbidden, &protocol.Error{Code: protocol.CodeDenied, Message: "invalid image content type"})
		return
	}
	etag := `"` + picture.SHA256 + `"`
	h := w.Header()
	h.Set("ETag", etag)
	h.Set("Cache-Control", "private")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", picture.ContentType)
	_, _ = w.Write(picture.Bytes)
}
