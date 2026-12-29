package sshd

import (
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
)

func resourceMapTitle(actor permissions.Actor, vm, group *domain.Run) string {
	if vm == nil || group == nil || !reachesRun(actor, vm) || !reachesRun(actor, group) {
		return ""
	}
	return group.Title
}
