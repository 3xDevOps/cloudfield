# Check contributions

## Review the history

Start at the root of a full clone and record the exact commit. Check author and committer
aliases against assignment records. A fork, account name or email domain
alone cannot establish who owns the work. Keep the results out of Git.

```sh
git rev-parse HEAD
git log --max-parents=0 --format='%H %aI %cI'
git log --follow --format='%H %aI %an' -- LICENSE
git shortlog -sne HEAD
git shortlog -sne --committer HEAD
git shortlog -sne --group=trailer:co-authored-by HEAD
gh api graphql --paginate -f query='
  query($endCursor:String) {
    repository(owner:"3xDevOps", name:"cloudfield") {
      pullRequests(states:MERGED,first:100,after:$endCursor) {
        pageInfo { hasNextPage endCursor }
        nodes { number isCrossRepository author { login } mergeCommit { oid } }
      }
    }
  }' --jq '.data.repository.pullRequests.nodes[] | select(.isCrossRepository) |
           [.number,.author.login,.mergeCommit.oid] | @tsv'
```

Compare the root date with the incorporation date. Check assignments for
earlier work and classify each identity as founder, employee, contractor,
bot, outside contributor or unresolved. Review co-authors separately.

On Linux, count surviving Go lines for server packages, excluding packages
the client also uses. Review protocol sources separately.

```sh
python3 scripts/contribution-lines.py
```

Each row records the group, file, originating commit, author and line count.
Check renames, copies, generated sources and joint work by hand before
drawing conclusions. Git attributes each line to one commit.

## Prepare the agreement check

The [agreement](agreement.md) and [form](metadata) are inactive templates
for [CLA Assistant](https://github.com/cla-assistant/cla-assistant).
A maintainer needs approval of the final text, recipient identity, data
handling and repository access before enabling the app.

1. Replace `[approved legal entity]` with the recipient's full legal name
   in the agreement. Replace the draft warning with the approved version and effective date. Put that text
   and the file named `metadata` together in one GitHub Gist. Save its revision.
2. Test the Gist in CLA Assistant on a separate test repository. Check all pull
   requests. Exempt only accounts with verified, applicable assignments.
3. Verify that an unsigned contributor blocks merging,
   signing changes the status, adding an unsigned author blocks again and
   a new agreement revision requires fresh acceptance. Verify the check on
   the merge queue before making it required.
4. Review the signature export against the exact text, account, date and
   signing capacity. Retain the signed text with the export. Confirm employer authority and covered accounts
   separately. Check co-authors and contributors whose identities GitHub
   cannot resolve. A green check alone cannot establish authority.
5. Link the approved Gist to this repository alone and require the observed
   check on the default branch. Hold outside merges
   if a signature, assignment or check is missing. If the app fails, pause
   outside merges, preserve the records and have a maintainer restore the
   last approved configuration.
