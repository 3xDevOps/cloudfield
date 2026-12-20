package github

import (
	"errors"
	"net/http"
	"testing"
)

func TestWorkflowPermissionRead(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		want    string
		wantErr bool
	}{
		{"read", http.StatusOK, `{"default_workflow_permissions":"read","can_approve_pull_request_reviews":false}`, "read", false},
		{"write", http.StatusOK, `{"default_workflow_permissions":"write"}`, "write", false},
		{"not an admin", http.StatusForbidden, `{"message":"Must have admin rights to Repository."}`, "unknown", false},
		{"not found", http.StatusNotFound, `{"message":"Not Found"}`, "unknown", false},
		{"server error", http.StatusBadGateway, `{"message":"Bad Gateway"}`, "unknown", true},
		{"strange value", http.StatusOK, `{"default_workflow_permissions":"admin"}`, "unknown", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var paths []string
			s, _ := newTestService(t, nativeCredentials(), func(r *http.Request) (*http.Response, error) {
				paths = append(paths, r.URL.Path)
				if r.Header.Get("Authorization") != "Bearer "+testToken {
					t.Fatalf("authorization = %q", r.Header.Get("Authorization"))
				}
				if r.URL.Path == "/user" {
					return accountResponse(), nil
				}
				return jsonResponse(tc.status, tc.body), nil
			})
			got, err := s.WorkflowPermission(t.Context(), "member-1", "acme/app")
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Fatalf("WorkflowPermission = %q, %v; want %q, error %v", got, err, tc.want, tc.wantErr)
			}
			if len(paths) != 2 || paths[1] != "/repos/acme/app/actions/permissions/workflow" {
				t.Fatalf("paths = %v", paths)
			}
		})
	}

	s, _ := newTestService(t, "", func(*http.Request) (*http.Response, error) {
		t.Fatal("a read without a login reached GitHub")
		return nil, nil
	})
	if got, err := s.WorkflowPermission(t.Context(), "member-1", "acme/app"); got != "unknown" || !errors.Is(err, ErrNoLogin) {
		t.Fatalf("no login: %q, %v", got, err)
	}
	if got, err := s.WorkflowPermission(t.Context(), "member-1", "acme/../app"); got != "unknown" || err == nil {
		t.Fatalf("bad name: %q, %v", got, err)
	}
}
