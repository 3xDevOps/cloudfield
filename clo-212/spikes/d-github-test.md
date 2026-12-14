# Spike d: the test on real GitHub

Closes the part of [d.md](d.md) that was read from GitHub's documentation and
not run. It takes one person 30 to 45 minutes. Use a throwaway organisation
only. The script was run against a local mock, not against GitHub.

1. With your own account (the owner), create a free organisation and in it a repository with a README. If step 8 finds rulesets unavailable on a private repository, make it public.
2. In the repository's settings, allow auto-merge, and set Actions → General → Workflow permissions to read-only.
3. Add a second GitHub account (the member) to the repository with the Write role.
4. As the owner, open one pull request from a new branch and leave it open. Note its number.
5. As the member, create a fine-grained personal access token limited to this repository with Contents: read and write, Pull requests: read and write, Metadata: read. If the organisation asks, approve the token as the owner.
6. On the member's machine, with `curl` and `jq` installed: `GH_TOKEN=<token> OWNER=<organisation> REPO=<repository> OTHER_PR=<number> ./d-github-test.sh run1`. Keep the output.
7. As the owner, add two rulesets with no bypass actors: on the default branch, "Restrict updates" and "Require a pull request before merging" with 1 approval; on all tags, "Restrict creations".
8. Run the script again with the label `run2`. Keep the output.
9. Send both outputs. They hold HTTP status codes and GitHub's short messages, and no token.
10. Revoke the token and delete the organisation.

What the outputs decide: which of merge, tag, release, review, auto-merge and a
commit to the default branch a repository-scoped token performs without rules
(run 1) and with them (run 2). d.md expects merge, tag and release to pass in
run 1, the default-branch commit and the tag to fail in run 2, and the review
to pass in both.
