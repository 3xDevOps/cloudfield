package scheduler

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestCreateCheckoutsCopiesObjectsByTier(t *testing.T) {
	for _, tc := range []struct {
		permission   domain.Permission
		spare        bool
		unprivileged bool
		want         bool
	}{
		{domain.PermissionRoot, false, false, true},
		{domain.PermissionDefault, false, false, true},
		{domain.PermissionIsolated, false, false, false},
		{domain.PermissionRoot, true, false, true},
		{domain.PermissionIsolated, true, false, false},
		{domain.PermissionRoot, false, true, true},
		{domain.PermissionDefault, false, true, true},
		{domain.PermissionIsolated, false, true, true},
		{domain.PermissionIsolated, true, true, true},
	} {
		saved := serverUnprivileged
		serverUnprivileged = tc.unprivileged
		git := newFakeGit(t.TempDir())
		s := &Scheduler{cfg: Config{Git: git}}
		run := &domain.Run{ID: "run-tier", Permission: tc.permission, Spare: tc.spare}
		_, _, err := s.createCheckouts(t.Context(), run, &domain.Workspace{ID: "ws"}, "")
		serverUnprivileged = saved
		if err != nil {
			t.Fatalf("%s spare %v unprivileged %v: %v", tc.permission, tc.spare, tc.unprivileged, err)
		}
		if got := git.copied[run.ID]; got != tc.want {
			t.Errorf("%s spare %v unprivileged %v: copyObjects = %v, want %v", tc.permission, tc.spare, tc.unprivileged, got, tc.want)
		}
	}
}
