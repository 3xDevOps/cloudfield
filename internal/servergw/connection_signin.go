package servergw

import (
	"net/http"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
)

func (g *Gateway) connectionReturn(w http.ResponseWriter, r *http.Request) {
	result, ok := protocol.ConnectionCallback(r)
	status := http.StatusBadRequest
	if ok && r.TLS != nil && g.ssh.ConnectionSignInEnabled() {
		if m, err := g.member(r); err == nil {
			ctx := sshd.WithConnectionDashboard(r.Context(), m.ID, r.RemoteAddr, "https://"+r.Host)
			if g.ssh.ConnectionReturn(ctx, m.ID, result) {
				status = http.StatusOK
			}
		}
	}
	protocol.WriteConnectionReturn(w, status)
}
