package carry_test

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
)

// TestGitHubRepositoryNamesEveryGitHubForm walks the origin forms a
// workspace may have: each form of a github.com origin names the same
// repository, which the decision, the CI check, the endpoint's forward and
// the pull request calls all read, and another host names none.
func TestGitHubRepositoryNamesEveryGitHubForm(t *testing.T) {
	for _, c := range []struct {
		origin, want string
		ok           bool
	}{
		{"https://github.com/acme/app.git", "acme/app", true},
		{"https://github.com/acme/app", "acme/app", true},
		{"https://github.com:443/acme/app.git", "acme/app", true},
		{"git@github.com:acme/app.git", "acme/app", true},
		{"ssh://git@github.com/acme/app.git", "acme/app", true},
		{"ssh://git@github.com:22/acme/app.git", "acme/app", true},
		{"https://git.example.test/acme/app.git", "", false},
		{"git@git.example.test:acme/app.git", "", false},
		{"ssh://git@git.example.test/acme/app.git", "", false},
	} {
		if got, ok := carry.GitHubRepository(c.origin); got != c.want || ok != c.ok {
			t.Errorf("GitHubRepository(%q) = %q, %v; want %q, %v", c.origin, got, ok, c.want, c.ok)
		}
	}
}
