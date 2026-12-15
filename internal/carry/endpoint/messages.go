package endpoint

import (
	"fmt"
	"strings"
)

const (
	msgOnlyGit      = "cloudfield: the carried endpoint serves only git fetch and push"
	msgNotCarried   = "cloudfield: this session is not carried; push with git as usual"
	msgNotCurrent   = "cloudfield: this push is no longer current"
	msgPushBusy     = "cloudfield: another push of this session is being forwarded; push again"
	msgTagRefused   = "cloudfield: a carried session does not push tags; a person tags and releases. Say in your report that the tag is due."
	msgPushOption   = "cloudfield: push options are not passed on from a carried session; push without -o, and open the pull request with cloudfield-internal pr create"
	msgRulesUnread  = "cloudfield: the rules GitHub applies to %s could not be read: %v; nothing changed; push again"
	msgKeptAsked    = "cloudfield: %s has been asked to publish it."
	msgNoOrigin     = "cloudfield: %s has no origin to fetch from"
	msgNotOwnRepo   = "cloudfield: %s is not one of this session's repositories"
	msgOwnByPublic  = "cloudfield: %s is this session's own repository; fetch it from %s"
	msgEndpointNote = "cloudfield: %s pushed %s through Cloudfield"
)

func msgRefOnly(branch, ref string) string {
	return fmt.Sprintf("cloudfield: a carried session pushes only refs/heads/%s, not %s", branch, ref)
}

func msgHowToPush(branch string) string {
	return fmt.Sprintf("cloudfield: push your work with git push origin HEAD:%s, then open a pull request with cloudfield-internal pr create", branch)
}

func msgDelete(branch string) string {
	return fmt.Sprintf("cloudfield: a carried session does not delete %s", branch)
}

func msgRewrite(branch, member, old, new string) string {
	return fmt.Sprintf("cloudfield: a carried session does not rewrite %s; %s has been asked to allow this force push (%s..%s). You get a message when they decide. To go on now, add commits on top instead (git merge or git revert).", branch, member, short(old), short(new))
}

func msgWorkflow(paths []string, base string) string {
	return fmt.Sprintf("cloudfield: a carried session does not change .github/workflows (changed: %s). Keep them as they are on %s, and say in your report what should change.", strings.Join(paths, ", "), base)
}

func msgDefaultBranch(branch, repo string) string {
	return fmt.Sprintf("cloudfield: %s is the default branch of %s; work on your own branch: cloudfield-internal branch <short-name>", branch, repo)
}

func msgStale(branch string) string {
	return fmt.Sprintf("cloudfield: %s moved since this push began; nothing changed. Fetch it, put your commits on top, and push again: git pull --rebase origin %s", branch, branch)
}

func msgExistsUnfetched(branch, repo string) string {
	return fmt.Sprintf("cloudfield: %s exists on github.com/%s; nothing changed. Fetch it and push again: git fetch origin %s", branch, repo, branch)
}

func msgForeign(branch, repo string) string {
	return fmt.Sprintf("cloudfield: %s already exists on github.com/%s and is not this session's; name your own: cloudfield-internal branch <short-name>", branch, repo)
}

func msgProtected(branch, repo, member, id string) string {
	return fmt.Sprintf("cloudfield: %s is protected on github.com/%s; %s has been asked to publish it (%s). You get a message when they decide.", branch, repo, member, id)
}

func msgForgeRefused(forge string) string {
	return "cloudfield: github.com refused the push: " + forge
}

func msgUnreachable(err error) string {
	return fmt.Sprintf("cloudfield: GitHub did not answer: %v; nothing changed; push again", err)
}

func msgNoLogin(member string, err error) string {
	return fmt.Sprintf("cloudfield: %s has no working GitHub login on this server (%v); they have been asked to connect GitHub. Push again after you get a message that it is connected.", member, err)
}

func msgForwarded(branch, repo, old, new string) string {
	return fmt.Sprintf("cloudfield: forwarded %s to github.com/%s (%s..%s)", branch, repo, short(old), short(new))
}

func msgKept(host string) string {
	return fmt.Sprintf("cloudfield: kept in Cloudfield; %s takes no pushes from Cloudfield, so a person publishes this branch", host)
}

func short(id string) string {
	if id == "" || strings.Trim(id, "0") == "" {
		return "new"
	}
	return id[:min(len(id), 12)]
}
