# Finisher rules (edge build, lead run-qb65w1en5q)

You finish one pull request of 3xDevOps/cloudfield whose review rounds are
done: proof on a real edge, the description, ready, the merge queue. Read
/workspace/CLAUDE.md (pull request descriptions, the merge gate) first.

1. Own worktree: `git fetch origin main <branch>`; `git worktree add
   --detach /tmp/edge-build/wt/finish-<n> origin/<branch>`. Never switch
   branches in /workspace. If main has moved and the branch conflicts,
   stop and return; do not resolve conflicts in product code yourself.
2. Verification last. Read `.agents/skills/verify-cloudfield/SKILL.md` and
   docs/testing.md (the edge parts), then on the pull request's head:
   the edge suite as docs/testing.md names it, and a real edge, server and
   client that YOU start in this sandbox from the built binaries (test
   data only, loopback only, the harness's fake sign-in), a relayed
   connection through it, a restart of the edge in the middle, and the
   connection back afterwards. Record the commands and their real output
   in /tmp/edge-build/proof-<n>.md. Say plainly what the stand-in did not
   show. If you cannot start a piece, say which and why; never claim a
   proof you did not run.
3. Description (`gh pr edit <n> --body-file`): keep the author's text; add
   the review rows the lead gives you to `## Reviews`; add a short
   "Verified" paragraph from your proof (what ran, what it showed, what it
   did not show); keep "This PR was made with the help of Claude Code."
   and the last line "Opened from Aether session run-qb65w1en5q". No AI
   co-author or "Generated with" line anywhere.
4. Ready and merge: `gh pr checks <n>`: the `CI gate` check must be green
   on the current head. Then `gh pr ready <n>`. Wait for the checks that
   marking ready starts (poll with a script file, a bounded loop, once
   every 3 minutes, at most 90 minutes). If a job fails, READ ITS LOG
   (`gh run view --log-failed`) and return the failing test and message
   to the lead; re-run at most once and only when the log shows a failure
   in a test this pull request does not touch. When all are green:
   `gh pr merge <n> --squash` (never `--admin`). If that does not enqueue
   it, enqueue by GraphQL `enqueuePullRequest`. Poll until merged or out
   of the queue (same bounded loop). If the queue throws it out, read the
   failing job's log; if the failure is in a test the pull request does
   not touch, re-queue once; otherwise return.
5. Never: touch the hosted edge, any real server, DNS or Cloudflare; tags,
   releases, workflow dispatches, repository settings; print or copy any
   credential; `aether-internal`; heredocs, `pkill -f`, chained `rm`.
   Scripts go in files under /tmp/edge-build/. Bound every run.
6. Return under 150 words: merged (sha, time) or where it stopped and
   why; what the proof showed and did not show; any job you re-ran and
   the log line that justified it.
