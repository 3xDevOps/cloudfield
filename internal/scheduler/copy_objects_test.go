package scheduler

import (
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func TestCreateCheckoutsCopiesObjectsByTier(t *testing.T) {
	for _, tc := range []struct {
		permission domain.Permission
		spare      bool
		want       bool
	}{
		{domain.PermissionRoot, false, true},
		{domain.PermissionDefault, false, true},
		{domain.PermissionIsolated, false, false},
		{domain.PermissionRoot, true, true},
		{domain.PermissionIsolated, true, false},
	} {
		git := newFakeGit(t.TempDir())
		s := &Scheduler{cfg: Config{Git: git}}
		run := &domain.Run{ID: "run-tier", Permission: tc.permission, Spare: tc.spare}
		if _, _, err := s.createCheckouts(t.Context(), run, &domain.Workspace{ID: "ws"}); err != nil {
			t.Fatalf("%s spare %v: %v", tc.permission, tc.spare, err)
		}
		if got := git.copied[run.ID]; got != tc.want {
			t.Errorf("%s spare %v: copyObjects = %v, want %v", tc.permission, tc.spare, got, tc.want)
		}
	}
}
