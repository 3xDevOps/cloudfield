# Review and publish

Open the session, the place where your agent worked on its own branch.
If you see **Finished**, choose **Review later** to keep it open.

## Check the change

Open **Changes**. Compare the files with what you asked for. Read the
lines the agent removed as well as the ones it added. In **Files**, open
any file you need to read in full.

Want a revision? Hover over a line, click **+**, write your request and
click **Comment**. Add any other comments, then click **Send to agent**.
Read the updated diff before you publish.

## Open a GitHub pull request

You need a GitHub connection on the server and permission to push a
branch to the destination repository.

1. In **Changes**, click **Publish…**. Check the branch and GitHub account.
2. If there are uncommitted edits, select only the files you reviewed.
   Click **Review selected paths**. Read the diff, enter a **Commit message**
   and click **Commit selected**, then **Continue to push**.
3. Check the repository and branch. If they’re wrong, open
   **Change destination** and choose the right **Push remote**.
   If it’s missing, add the remote with Git in the session terminal,
   then click **Refresh status**. Check the destination again.
4. Check the **PR title** and **PR description**.
   Click **Push and open pull request**.
5. Look for **Pushed: yes** and a pull request link. Open it on GitHub.
   Compare the branch and files with your review.

## Finish or walk away

Keep the session open while the team reviews the change. Once the pull
request merges, open **More** → **Close session…**. Read any warnings
and choose **Close as merged**.

Decided against the edit? Choose **Close as abandoned** instead.
Closing keeps the session branch. It removes the session’s virtual
machine and any files Git ignores, such as `.env`. It doesn’t merge a
GitHub pull request.
[Check what closing saves](../docs/failure-handling.md#before-a-close).
