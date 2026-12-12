package gitengine

import (
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// maxSlugLen caps the task slug embedded in run branch names.
const maxSlugLen = 40

// legacyShortIDLen is how much of a legacy run ID the branch name carries.
// Those IDs are 26-character ULIDs whose trailing characters are the random
// half; six base32 characters (30 bits) make a collision rare, not
// impossible, which is why branchNames ends with the full ID.
const legacyShortIDLen = 6

// Slugify turns a task prompt or title into a branch-safe slug: lowercased, runs of
// [^a-z0-9] collapsed to "-", trimmed of leading/trailing "-", capped at
// maxSlugLen. Returns "" when nothing usable remains.
func Slugify(task string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(task) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		default:
			dash = true
		}
	}
	s := b.String()
	if len(s) > maxSlugLen {
		s = strings.TrimRight(s[:maxSlugLen], "-")
	}
	return s
}

// shortID returns the random part of a run ID (run-<random>), or the
// trailing legacyShortIDLen characters of a legacy ID, or the whole ID when
// it is already that short (test fixtures use short IDs).
func shortID(run domain.RunID) string {
	if _, random, typed := strings.Cut(string(run), "-"); typed && random != "" {
		return random
	}
	if len(run) <= legacyShortIDLen {
		return string(run)
	}
	return string(run)[len(run)-legacyShortIDLen:]
}

// New sessions' branches start with SessionBranchPrefix. Sessions created
// before the rename keep legacyRunBranchPrefix, and a workspace whose
// repository has a branch named cloudfield still gets it for new sessions.
// Sessions created before names dropped the session id keep
// cloudfield/run-; the update hook still protects that pattern.
const (
	SessionBranchPrefix   = "cloudfield/"
	idRunBranchPrefix     = "cloudfield/run-"
	legacyRunBranchPrefix = "aether/run-"
)

// branchNames are the names a session branch may take, in order: the slug
// of task alone, then with the session's short id, then with its full id,
// which is unique by construction. A task with no usable slug gives the
// two id forms. An extra repository's branch always carries its key, so
// it differs from the name of its session's own branch.
func branchNames(prefix, task string, run domain.RunID) []string {
	slug := Slugify(task)
	if slug == "" {
		return []string{prefix + shortID(run), prefix + string(run)}
	}
	names := []string{prefix + slug, prefix + slug + "-" + shortID(run), prefix + slug + "-" + string(run)}
	if _, extra := domain.ParentRun(run); extra {
		return names[1:]
	}
	return names
}
