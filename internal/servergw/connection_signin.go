package servergw

import (
	"net/http"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/sshd"
)

func (g *Gateway) connectionReturn(w http.ResponseWriter, r *http.Request) {
	result, ok := protocol.ConnectionCallback(r)
	accepted := false
	if ok && r.TLS != nil {
		if m, err := g.member(r); err == nil {
			ctx := sshd.WithConnectionDashboard(r.Context(), m.ID, r.RemoteAddr, "https://"+r.Host)
			accepted = g.ssh.ConnectionReturn(ctx, m.ID, result)
		}
	}
	protocol.WriteConnectionReturn(w, accepted)
}
