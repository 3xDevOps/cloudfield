package github

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// PullRequestLink is pull request number's address in repository.
func PullRequestLink(repository string, number int) string {
	return "https://github.com/" + repository + "/pull/" + strconv.Itoa(number)
}

// CheckLink passes a check run's link on only as its page in repository,
// /runs/<id> or /actions/runs/<id>/job/<id>, and otherwise gives no link.
func CheckLink(repository, link string) string {
	return sameForm(repository, `(?:runs/[0-9]+|actions/runs/[0-9]+/job/[0-9]+)`, link)
}

// CommentLink passes a comment or review link on only as its anchor on pull
// request number in repository, and otherwise gives no link.
func CommentLink(repository string, number int, link string) string {
	return sameForm(repository, `pull/`+strconv.Itoa(number)+`#(?:issuecomment-|pullrequestreview-|discussion_r)[0-9]+`, link)
}

// HTTPSLink passes a link on only as an https address with a host and no
// user part.
func HTTPSLink(link string) string {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return ""
	}
	return link
}

// LinkForms gives s's links in the forms of pull request number in repo: its
// own link built from them, check-run links as CheckLink passes them and
// status links as HTTPSLink does.
func (s *Snapshot) LinkForms(repo string, number int) {
	s.URL = PullRequestLink(repo, number)
	for i := range s.CheckRuns {
		s.CheckRuns[i].URL = CheckLink(repo, s.CheckRuns[i].URL)
	}
	for i := range s.Statuses {
		s.Statuses[i].TargetURL = HTTPSLink(s.Statuses[i].TargetURL)
	}
}

// SameRepository compares owner/name the way GitHub does: A-Z and a-z are
// the same letter, and every other character is itself.
func SameRepository(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		if asciiLower(a[i]) != asciiLower(b[i]) {
			return false
		}
	}
	return true
}

func asciiLower(c byte) byte {
	if 'A' <= c && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

// sameForm passes link on only as a github.com link inside repository whose
// path after it matches rest. Owner and name match as SameRepository does;
// regexp's (?i) would also fold letters outside A-Z.
func sameForm(repository, rest, link string) string {
	var name strings.Builder
	for i := range len(repository) {
		c := repository[i]
		if lower := asciiLower(c); lower >= 'a' && lower <= 'z' {
			name.WriteString("[" + string(lower) + string(lower-'a'+'A') + "]")
		} else {
			name.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	if regexp.MustCompile(`^https://github\.com/` + name.String() + `/` + rest + `$`).MatchString(link) {
		return link
	}
	return ""
}
