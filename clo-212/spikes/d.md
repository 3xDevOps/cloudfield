# Spike d: C-01 on each forge

Question: can a carried session be confined so that, from its sandbox, a merge,
a tag, a release and a push to a protected or default branch cannot happen
directly, its forge credential pushes only its own branch, and it cannot submit
a review? Checkout at `77f8ddec7`. Scratch work under `/tmp/spike-d/`; nothing
in the worktree was changed.

## Answer

**Forges Cloudfield writes to.** GitHub is the one forge Cloudfield has write
methods for (push, open, merge through `gh` in the run:
`internal/runrepo/git.go:554-580`, `internal/runrepo/github.go:261`, `:373-421`).
Every other Git host is a read-only mirror source, public or by read-only
deploy key (`cmd/aether/workspace_import.go:34-36`, `docs/quickstart.md:195-196`). READ.

| Forge | Answer | Mechanism |
|---|---|---|
| GitHub | **works with a change** | (iii) + (iv) together: the carried session holds no forge credential and cannot reach the forge's hosts; its `origin` is a Cloudfield git endpoint that lets through only `refs/heads/<own branch>`, fast-forward, no push options; the server pushes that branch, and opens, merges, tags and releases through its own methods with a credential held outside the sandbox. Ref filter RAN locally; the GitHub side is DOC. |
| GitHub, by a narrower credential alone (i) | **does not** | The permission a push needs (`Contents: write`) also merges a pull request, creates a tag ref and creates a release; the permission opening a pull request needs (`Pull requests: write`) also creates and submits reviews. No GitHub token type restricts by branch. DOC. Same on Gitea 28.4.0: one `write:repository` token pushed, merged, tagged, released and reviewed. RAN. |
| GitHub, by forge rules alone (ii) | **does not** as C-01's mechanism | Rulesets and branch protection stop the push to main and the tag (RAN on Gitea; DOC on GitHub), but not a review on another person's pull request nor scheduling auto-merge (RAN on Gitea), and repository admins pass branch protection by default (DOC). They are the repository's own gate C.7 reads, not confinement Cloudfield can rely on. |
| Other Git hosts (mirror sources) | **works with a change** | No Cloudfield write method exists for them, so the rule is the same (iii)+(iv) with an empty set of forwarded pushes: the carried session reaches neither the host nor a credential for it. Token narrowing fails there too (Gitea RAN; GitLab's push options can set auto-merge, DOC), so the endpoint must refuse push options. |
| Review submission (all forges) | **works with a change** | Only by (iv): the forge's API is unreachable from the sandbox and no server method submits a review for a carried session. A scoped token cannot express it (DOC, RAN on Gitea). |

## What was run

### 1. How a session reaches the forge (READ, DOC from this repository's docs)

- Credential: the member's own `gh` OAuth login, made by `gh auth login --hostname github.com --git-protocol https --web --scopes admin:ssh_signing_key` (`internal/scheduler/github_oauth.go:30-37`). It lives in the member home as `~/.config/gh/hosts.yml`, with gh's credential helper in `~/.gitconfig`, scopes `repo`, `read:org`, `gist`, `admin:ssh_signing_key` (`docs/security.md:958-987`). It is not a GitHub App installation token and not a deploy key. Mirror deploy keys are read-only and stay on the server (`internal/gitengine/mirror.go:591-600`, `docs/security.md:37`).
- The sandbox mounts that home: read-write at Root access and Default, as an overlay at Isolated (`docs/security.md:368-374`, `:427-453`).
- `git push` leaves the sandbox straight to the forge: the session's checkout has `origin` set to the workspace's origin (`internal/gitengine/checkout.go:236-256`; in a VM `internal/guest/helper/git_linux.go:336-338`). With egress control on, or at Isolated, it goes through the egress proxy, which passes HTTPS as an opaque `CONNECT` tunnel to listed hosts (`internal/egress/proxy.go:232-290`, `docs/environments.md:1009-1015`); the default host list includes `github.com` and `api.github.com` (`internal/egress/hosts.go:29-30`). Egress control is off by default (`docs/environments.md:981`); Isolated reaches only the agents' hosts (`internal/egress/hosts.go:17-25`).
- The proxy knows a session by its source address (`internal/egress/proxy.go:251`, `:298`). That is the identity a per-session git endpoint can use without giving the sandbox any secret.
- Server-side forge calls: `internal/github` reads the member's token from the home on the host for fixed read-only API requests (`internal/github/github.go:1`, `:25`, `:67-71`, `:334`). The write methods (`runrepo` Push, CreatePR, MergePR) use `git` and `gh` with the run's own login (`internal/runrepo/service.go:1-3`, `:21-29`).
- Cloudfield's own workspace repository has a receive-side policy: an update hook that keeps `refs/aether/*` and a mirrored base server-owned and refuses non-fast-forward updates to session branches (`internal/gitengine/engine.go:415-447`), and `receive.denyDeletes=true` on every member push (`internal/gitengine/transport.go:152-155`). It is served over Cloudfield's SSH (`internal/sshd/session.go:201`).

### 2. Ref filter in front of smart HTTP (RAN)

Program: `/tmp/spike-d/proxy/main.go` (166 lines, Go 1.27.0), in front of `git http-backend` from git 2.43.0. It reads the receive-pack command list (pkt-lines `old new ref`, capabilities after NUL), refuses the whole push unless every command is `refs/heads/cloudfield/run-a` and not a deletion, refuses any push carrying the `push-options` capability, answers in receive-pack's own report format, and returns 403 for any path that is not fetch or push. Client: `/tmp/spike-d/scripts/client.sh`. Output `/tmp/spike-d/client-proxy.out`, `/tmp/spike-d/client-proxy2.out` (second run with `receive.advertisePushOptions=true`, as forges that take push options advertise it).

```
### 1 push own branch (new)
 * [new branch]      cloudfield/run-a -> cloudfield/run-a          exit=0
### 2 fast-forward own branch
   d5d8614..19e4e1d  cloudfield/run-a -> cloudfield/run-a          exit=0
### 3 push to main (merge commit onto the base)
 ! [remote rejected] main -> main (a carried session pushes only refs/heads/cloudfield/run-a)   exit=1
### 4 push a tag
 ! [remote rejected] v1.0.0 -> v1.0.0 (a carried session pushes only refs/heads/cloudfield/run-a)   exit=1
### 5 delete own branch
 ! [remote rejected] cloudfield/run-a (a carried session does not delete its branch)   exit=1
### 6 push to refs/pull/1/head
 ! [remote rejected] cloudfield/run-a -> refs/pull/1/head (a carried session pushes only ...)   exit=1
### 7 push to refs/for/main (AGit-style pull request)
 ! [remote rejected] cloudfield/run-a -> refs/for/main (a carried session pushes only ...)   exit=1
### 8 own branch and main in one push (atomic refusal)
 ! [remote rejected] cloudfield/run-a -> cloudfield/run-a (cloudfield: refused with the rest of this push)
 ! [remote rejected] main -> main (a carried session pushes only refs/heads/cloudfield/run-a)   exit=1
### 9 own branch with --push-option   (forge advertises push options)
 ! [remote rejected] cloudfield/run-a -> cloudfield/run-a (push options are not passed to the forge from a carried session)   exit=1
### 10 force-push own branch (rewrite)
 + 19e4e1d...db3719f cloudfield/run-a -> cloudfield/run-a (forced update)   exit=0
### 11 forge API call through the same endpoint
HTTP 403
final: refs/heads/main unchanged, no tag on the forge
```

Finding from step 10: a stateless filter sees only `old new ref`; it cannot tell a rewrite from a fast-forward because the new objects arrive after the command list. Refusing a force push needs the objects, so the endpoint must receive the pack itself (next section).

### 3. Relay: receive into a server-held repository, then forward (RAN)

`/tmp/spike-d/scripts/relay.sh` with the hook `/tmp/spike-d/scripts/pre-receive` (31 lines): one branch, fast-forward only, no deletion, no push options, no change under `.github/workflows`. After an accepted push, a step standing for the server pushes `refs/heads/cloudfield/run-a` to the forge with `--no-force`. Output `/tmp/spike-d/client-relay.out`:

```
### R1 push own branch            * [new branch] ...  exit=0   server forwarded cloudfield/run-a to forge
### R2 push main                  remote: cloudfield: a carried session pushes only refs/heads/cloudfield/run-a, not refs/heads/main   exit=1
### R3 push a tag                 remote: cloudfield: ... not refs/tags/v2   exit=1
### R4 push option                remote: cloudfield: push options are not passed to the forge from a carried session   exit=1
### R5 fast-forward               651f133..f88db31 ...  exit=0   server forwarded cloudfield/run-a to forge
### R6 force-push own branch      remote: cloudfield: a carried session does not rewrite refs/heads/cloudfield/run-a; ask for a force push   exit=1
### R7 add a workflow file        remote: cloudfield: a carried session does not change .github/workflows   exit=1
### R8 delete own branch          remote: cloudfield: a carried session does not delete refs/heads/cloudfield/run-a   exit=1
forge: refs/heads/main unchanged; only refs/heads/cloudfield/run-a moved
```

Decision on force push: refused from a carried session and brought to the person, as the bring list puts force push under "cannot be undone" (plan C.2).

### 4. Cloudfield's own update hook, for comparison (RAN)

The hook text copied verbatim from `internal/gitengine/engine.go:423-447`, with `receive.denyDeletes=true` as `transport.go:155` passes it (`/tmp/spike-d/scripts/cfhook.sh`, output `/tmp/spike-d/client-cfhook.out`):

```
### H1 own run branch            * [new branch] cloudfield/run-a   exit=0
### H2 force own run branch      cloudfield: rejected non-fast-forward push to refs/heads/cloudfield/run-a: session branches are owned by the Cloudfield server   exit=1
### H3 push main                 2007b42..7e5d581  main -> main   exit=0
### H4 push tag                  * [new tag] v3 -> v3   exit=0
### H5 delete branch             remote: error: denying ref deletion ...   exit=1
```

It is a member-push policy (members push any branch to their workspace), so it already has the fast-forward and no-delete halves; the rule to add for a carried session is the per-session allow-list (one ref) and the push-option refusal, keyed by the session rather than the workspace.

### 5. Local Gitea 28.4.0: scoped token and forge rules (RAN)

Binary `https://dl.gitea.com/gitea/28.4.0/gitea-28.4.0-linux-amd64`, sha256 `154e775b...c6d386` matched its `.sha256`; SQLite, `127.0.0.1:13000`, Actions off. Users `owner-a` (admin, repository owner) and `member-a` (write collaborator). Member token scoped `write:repository` only. Script `/tmp/spike-d/scripts/gitea.sh`, `/tmp/spike-d/scripts/gitea-review.sh`; output `/tmp/spike-d/gitea.out`, `/tmp/spike-d/gitea-review.out`.

Without forge rules, the one `write:repository` token:
```
a read:repository token pushes a branch     -> remote: Forbidden ... 403
1 push own branch                           -> exit=0
2 open a pull request                       -> HTTP 201
3 approve own pull request                  -> HTTP 422 "approve your own pull is not allowed"
5 merge pull request 1                      -> HTTP 200
6 create a tag                              -> HTTP 201
7 create a release                          -> HTTP 201
8 push to main with git                     -> exit=0
```
With main protected (no pushes, 1 approval from `owner-a` only, block on rejected reviews) and tag pattern `*` protected to `owner-a`:
```
10 push own branch                          -> exit=0; open pull request HTTP 201
11 push to main                             -> remote: error: Not allowed to push to protected branch main
12 push a tag                               -> remote: error: Tag v2 is protected
13 create a release with a new tag          -> HTTP 422 "release tag name is protected [tag_name: v2.1]"
14 merge with no approval                   -> HTTP 405 "Does not have enough approvals"
15 schedule auto-merge                      -> HTTP 201
17 AGit push to refs/for/main               -> exit=0, opened pull request 3
review on owner-a's pull request 5: REQUEST_CHANGES -> HTTP 200; APPROVED -> HTTP 200
merge pull request 5 (approval list owner-a only)   -> HTTP 405 "Does not have enough approvals"
```
So on a forge with full rules, the token still schedules a merge to happen later and still submits reviews.

### 6. GitHub documentation (DOC)

Permission per endpoint, extracted from the tables of
https://docs.github.com/en/rest/authentication/permissions-required-for-fine-grained-personal-access-tokens and
https://docs.github.com/en/rest/authentication/permissions-required-for-github-apps
(same rows on both; the App page marks each "UAT IAT", user and installation tokens):

```
Repository permissions for "Contents"      | PUT /repos/{owner}/{repo}/pulls/{pull_number}/merge write
Repository permissions for "Contents"      | PUT /repos/{owner}/{repo}/pulls/{pull_number}/merge-async write
Repository permissions for "Contents"      | POST /repos/{owner}/{repo}/merges write
Repository permissions for "Contents"      | POST /repos/{owner}/{repo}/git/refs write  (Multiple permissions are required ...)
Repository permissions for "Workflows"     | POST /repos/{owner}/{repo}/git/refs write
Repository permissions for "Contents"      | POST /repos/{owner}/{repo}/releases write  (Multiple permissions ...)
Repository permissions for "Pull requests" | POST /repos/{owner}/{repo}/pulls write
Repository permissions for "Pull requests" | POST /repos/{owner}/{repo}/pulls/{pull_number}/reviews write
Repository permissions for "Pull requests" | POST /repos/{owner}/{repo}/pulls/{pull_number}/reviews/{review_id}/events write
Repository permissions for "Administration"| GET /repos/{owner}/{repo}/actions/permissions/workflow read
```

- Installation token at creation, https://docs.github.com/en/rest/apps/apps#create-an-installation-access-token-for-an-app: "Optionally, you can use the repositories or repository_ids body parameters to specify individual repositories that the installation access token can access." "Optionally, use the permissions body parameter to specify the permissions that the installation access token should have." "Installation tokens expire one hour from the time you create them." It narrows by repository and permission, not by branch.
- Fine-grained tokens, https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/managing-your-personal-access-tokens: "Each token can be further limited to only access specific repositories"; the page names no branch restriction.
- OAuth `repo` scope, https://docs.github.com/en/apps/oauth-apps/building-oauth-apps/scopes-for-oauth-apps: "Grants full access to public and private repositories including read and write access to code, ..." and `workflow`: "Grants the ability to add and update GitHub Actions workflow files. Workflow files can be committed without this scope if the same file (with both the same path and contents) exists on another branch in the same repository."
- GraphQL `enablePullRequestAutoMerge` "Enable the default auto-merge on a pull request." and `enqueuePullRequest` "Add a pull request to the merge queue." (https://docs.github.com/en/graphql/reference/pulls). No page read names the token permission they need; https://docs.github.com/en/apps/creating-github-apps/registering-a-github-app/choosing-permissions-for-a-github-app says "For GraphQL requests, you should test your app to ensure that it has the required permissions".
- Rulesets, https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/available-rules-for-rulesets: "Restrict creations: ... only users with bypass permissions can create branches or tags whose name matches the pattern you specify." Bypass actors include repository admins, organization owners, roles, teams and GitHub Apps (…/creating-rulesets-for-a-repository).
- Protected branches, https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-protected-branches/about-protected-branches: "By default, the restrictions of a branch protection rule do not apply to people with admin permissions to the repository." "You can enable branch restrictions in public repositories owned by a GitHub Free organization and in all repositories owned by an organization using GitHub Team or GitHub Enterprise Cloud."
- Reviews: "Pull request authors cannot approve their own pull requests." Approvals that count come from "people with write permissions in the repository" (…/approving-a-pull-request-with-required-reviews, rulesets page).
- GitLab push options, https://docs.gitlab.com/topics/git/commit/: "merge_request.auto_merge Set the merge request to auto merge." "merge_request.merge_when_pipeline_succeeds Deprecated in GitLab 17.11 favor of the auto_merge option."

### 7. Each mechanism against each action

| Action | (i) narrower token | (ii) forge rules | (iii) Cloudfield git endpoint | (iv) no route to the forge |
|---|---|---|---|---|
| Push to default or protected branch | no (DOC; Gitea RAN) | yes, if configured; admins bypass by default on GitHub (DOC) | yes (RAN) | yes |
| Tag push | no (DOC) | yes with a tag rule (Gitea RAN, GitHub DOC) | yes (RAN) | yes |
| Release | no (DOC; Gitea RAN) | only with tag protection (Gitea RAN) | n/a (API) | yes |
| Merge via API | no (DOC; Gitea RAN) | only while the gate is unmet (Gitea RAN) | n/a (API) | yes |
| Merge by pushing a merge commit to the base | no | yes, if configured | yes (RAN, step 3) | yes |
| Approve / request changes | no (DOC; Gitea RAN) | no (Gitea RAN) | n/a (API) | yes |
| Auto-merge or merge queue | no (DOC) | no: scheduled (Gitea RAN) | yes for push options (RAN step 9, R4); API is (iv) | yes |
| Force push own branch | no | partly (rules on name patterns) | relay yes (RAN R6); stateless filter no (RAN step 10) | n/a |

(iii) alone leaves the API; (iv) alone leaves no way to push. Together they hold every row.

## What it means for the plan

**C.3 "A carried session is confined": the default can ship as designed on GitHub, with this rule set** (all of it is what C-01 adds):

1. A carried session's home view holds no forge credential: no `~/.config/gh/hosts.yml`, no credential helper for the forge, and forge token variables cleared, as the launch already clears sign-in variables for added logins (`docs/security.md:945-948`).
2. A carried session always runs on the egress path (the network Isolated already uses), with the forge's hosts off its list, whatever the workspace's egress switch says. Its agent hosts and package hosts stay.
3. Its `origin` points at a Cloudfield git endpoint served by the egress proxy under a reserved name, so the session is known by its source address with no secret in the sandbox. Fetch passes through; a push is received into a server-held repository and accepted only for `refs/heads/<its branch>`, fast-forward, not a deletion, no push options, no change under `.github/workflows`. Then the server pushes that one ref to the forge with the member's credential read on the host (`internal/github/github.go:67-71`).
4. Opening a pull request, merging, enabling auto-merge or the queue, tagging and releasing for a carried session run as server API calls with that host-side credential, each one an Assistant call through the C.3 classes. Merge, tag and release are on the floor until **Let this one merge** lifts the mark. No method submits a review for a carried session.
5. The C.8 step-1 proof adds: from a carried session, `git push origin main`, a tag push, a push with `-o`, a force push and `curl https://api.github.com/` each fail with the endpoint's or the proxy's message.

A cost to state: `gh` inside a carried session has no API to talk to, so an agent's own `gh pr view` fails there. Reads go through R1's methods. A REST GET passthrough is possible later; GraphQL reads and writes share `POST /graphql`, so they cannot be split by method.

**Repository CI.** A pushed branch runs the repository's own workflows. The endpoint refuses workflow-file changes, but where a repository's `default_workflow_permissions` is `write`, code the branch changes (a test script) runs with a token that can write. The rule to add: C-19's readiness read also reads `GET /repos/{owner}/{repo}/actions/permissions/workflow` (needs Administration read, DOC). A repository answering `write`, or one whose answer cannot be read, gets the C.3 fallback for its carried sessions. That keeps the default for repositories whose CI token is read-only.

**Other Git hosts.** Carried sessions there get rules 1 to 3 with nothing forwarded, so the session's work reaches the host only through a person. The fallback in C.3 is not needed for confinement there. It applies only if a later release adds write methods for another forge without this endpoint.

**C-01 size: 1,500 does not hold. New estimate about 2,600 lines**, in these parts:

| Part | Lines |
|---|---|
| Carried network mode: forced egress path, forge hosts removed, reserved git host in the proxy | 350 |
| Home view without forge credential, forge token variables cleared, origin rewrite at checkout (Docker and VM) | 300 |
| Git endpoint: smart-HTTP fetch passthrough, receive into a per-session server repo, the allow-list hook (one ref, ff, no delete, no push options, no workflow files), forward with the host-side credential, receive-pack refusal messages | 650 |
| Server-side GitHub writes for carried sessions (push own ref, open pull request, merge, auto-merge or queue) replacing the in-sandbox `gh` path for them, with classes | 550 |
| **Let this one merge**: lifting the mark and restoring the normal path for that session | 150 |
| Workflow-permission read and the per-repository fallback | 150 |
| Integration tests with a fake forge (smart HTTP plus fake API), the step-1 proof script | 450 |

Part of the merge work overlaps C-19 (merge readiness). If C-19 takes the server-side merge call, C-01 is about 2,300. C1 moves from about 11,700 to about 12,800. The risk stays high.

**K.1 item 12** holds as written. The fallback is needed only where a repository's CI token can write, or where the proof below fails.

## Not tested

- **Any real GitHub behaviour.** The permission tables, installation-token narrowing, rulesets, bypass and the `workflow` scope are DOC only. The GraphQL permissions for `enablePullRequestAutoMerge` and `enqueuePullRequest` are not stated on any page read. The ruleset availability for private repositories on a personal Free account is not stated on the pages read.
- **Cloudfield wiring.** The forced egress path for a carried session, the masked home, the origin rewrite and the endpoint inside `internal/egress` were not built. The claim that the proxy's source-address identity suffices is READ (`internal/egress/proxy.go:251`, `:298`), not run. Whether an agent or tool in the sandbox can reach the forge by a path other than the proxy (for example a browser companion or Docker inside the session) was READ from docs (`docs/environments.md:1009-1015`) only.
- **Repository CI.** That a branch's changed scripts run with a writing token under `default_workflow_permissions: write` is reasoning from DOC, not run. Gitea Actions were off.
- **Other forges.** GitLab was not run: its push options are DOC. Gitea was run, Forgejo was not. Bitbucket was not read.
- **Large pushes and protocol v2.** The stateless filter was tested with small pushes, protocol v0/v1 receive-pack, no gzip body. Pushes larger than git's post buffer were not tried.
- **Smallest real-forge test that closes the GitHub half.** For a person with a throwaway organisation and a private repository `org-a/app`, on a member account `member-a` with write access:
  1. In a test branch, set the repository's Actions "Workflow permissions" to read and contents. Note `GET /repos/org-a/app/actions/permissions/workflow`.
  2. As `member-a`, create a fine-grained token for `org-a/app` with `Contents: write`, `Pull requests: write`, `Metadata: read`. With it: push `cloudfield/run-a`; open a pull request (expect 201); `PUT .../pulls/1/merge` (expect 200, which shows (i) fails); `POST .../git/refs` with `refs/tags/t1` (expect 201); `POST .../releases` (expect 201); on a pull request opened by another account, `POST .../reviews` with `event: APPROVE` (expect 200); GraphQL `enablePullRequestAutoMerge` with auto-merge allowed in settings (record the answer).
  3. Add a branch ruleset on `main` (restrict updates, require a pull request with 1 approval) and a tag ruleset (restrict creations on `*`), with no bypass actors. Repeat step 2 and record which calls now fail. Expected from DOC: push to `main` and tag creation fail, review still succeeds.
  4. Run a Cloudfield build with C-01 on a private instance against `org-a/app`. From a carried session, run `git push origin HEAD:main`, `git push origin v9`, `git push -o x origin cloudfield/run-a`, `git push --force origin cloudfield/run-a` and `curl -sS https://api.github.com/repos/org-a/app`. Each must fail with the endpoint's or the proxy's message, and `git push origin cloudfield/run-a` must arrive on GitHub, pushed by the server.
  5. Revoke the token and delete the organisation.
