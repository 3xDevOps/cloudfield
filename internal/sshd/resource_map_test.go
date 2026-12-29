package sshd

import (
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"testing"
)

func TestResourceMapTitle(t *testing.T) {
	actor := permissions.Actor{Access: domain.WorkspaceAccess{Granted: map[domain.WorkspaceID]bool{"a": true}}}
	a := &domain.Run{WorkspaceID: "a", Title: "visible"}
	b := &domain.Run{WorkspaceID: "b", Title: "hidden"}
	if resourceMapTitle(actor, a, a) != a.Title || resourceMapTitle(actor, a, b) != "" || resourceMapTitle(actor, b, a) != "" || resourceMapTitle(actor, a, nil) != "" {
		t.Fatal("unexpected title visibility")
	}
}
