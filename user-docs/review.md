# Review and publish
If your agent has an edit ready, check it in Cloudfield and open a GitHub pull request.

On your computer, open the **session** where the agent worked on its
branch. When you see **Mark complete**, choose **Review later** to keep
the session open.

## Check the change

1. Open **Changes**. Compare the added and removed lines with your task.
   Open **Files** to read a whole file. Check that every changed file
   belongs in the pull request.
2. To request a correction, hover over a line, choose **+**, write your
   request and choose **Comment**. Check the comment beside the line.
   **Send to agent** sends all your comments together. Wait for the
   revision, then check the diff again.

## Open a GitHub pull request

You need a GitHub connection on the server and permission to push to
the destination repository. A push shares the branch’s commits with
people who can read that repository. Check for secrets first.

1. In **Changes**, choose **Publish…**. Check the branch, commit and
   GitHub login.
2. For uncommitted edits, select only the paths you reviewed. Choose
   **Review selected paths**. Check the diff, enter a **Commit message**
   and choose **Commit selected**. Check the new commit before choosing
   **Continue to push**.
3. Verify the destination repository, your branch and the target branch.
   Read the **PR title** and **PR description**. Choose **Push and open
   pull request**.
4. Look for **Pushed: yes** and a pull request link. Open it on GitHub.
   Compare the branch and files with your review. If a check fails,
   open it in Cloudfield. Read the failure before choosing **Send to agent**.
   Check the next commit and the new test result.

## Close after merging

Check **Changes** against the pull request. Publish any remaining edits
you want reviewed before you merge on GitHub.

Closing stops running processes and removes the virtual machine.
Copy out ignored files such as `.env` and anything you need from `/tmp`
first. Closing can finish even if saving the branch fails. It doesn’t
push to GitHub or merge the pull request.

After the pull request merges on GitHub, choose **More** → **Close session…**.
Read any warnings, then choose **Close as merged**. Check the saved
branch for the expected commit.

## If the destination is wrong

Open **Change destination** and choose the correct **Push remote**.
If it’s missing, add it with Git in the session terminal, then choose
**Refresh status**. Verify the repository and branch before pushing.

To stop without accepting the change, choose **Close as abandoned**.
[Check what closing saves](../docs/failure-handling.md#before-a-close).
