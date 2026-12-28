package github

import (
	"context"
	"errors"
	"net/http"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// WorkflowPermission is the default permission of GitHub Actions' token in
// fullName, read with member's login: "read", "write", or "unknown" when
// GitHub does not tell this login (403 or 404, which needs admin access).
// Any other failure is returned with "unknown".
func (s *Service) WorkflowPermission(ctx context.Context, member domain.MemberID, fullName string) (string, error) {
	if !ValidFullName(fullName) {
		return "unknown", errors.New("github: repository must be an owner/name on github.com")
	}
	token, _, err := s.Credentials(ctx, member)
	if err != nil {
		return "unknown", err
	}
	var record struct {
		Default string `json:"default_workflow_permissions"`
	}
	if _, err = s.get(ctx, token, "/repos/"+fullName+"/actions/permissions/workflow", &record); err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && (apiErr.Status == http.StatusForbidden || apiErr.Status == http.StatusNotFound) {
			return "unknown", nil
		}
		return "unknown", err
	}
	if record.Default != "read" && record.Default != "write" {
		return "unknown", errors.New("github: API returned an unknown default workflow permission")
	}
	return record.Default, nil
}
