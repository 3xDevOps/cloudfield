//go:build !linux

package assistant

import (
	"context"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// EnvironmentInstalls requires the Linux draft worker.
type EnvironmentInstalls struct{}

func (*Service) bindInstallTool(*member, *tools.Server, string) {}

func (*EnvironmentInstalls) Cards(context.Context, domain.MemberID) ([]protocol.AssistantConfirmation, error) {
	return nil, ErrInstallDenied
}

func (*Service) confirmInstall(context.Context, *member, string, bool) error {
	return ErrNoConfirmation
}

func (*EnvironmentInstalls) clearRecent(context.Context, domain.MemberID) error { return nil }
