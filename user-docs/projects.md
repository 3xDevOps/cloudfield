# Add a project
As an admin, start tasks from a GitHub repository and send changes to your fork.

A **workspace** groups a repository, its starting branch and your team's tasks.
You need read access to the original project and a fork you can push to.
Cloudfield stores your GitHub connection on the server. Agents you start
can use it. Members of this workspace can read the imported code.

## Choose the source

1. In the dashboard, open **Settings → Connections → GitHub**.
   Click **Add repository**. Look for **Add GitHub repository**.
2. If prompted, click **Connect GitHub**, then **Copy code and open GitHub**.
   Enter the code and authorize GitHub CLI. Check that your repositories appear.
3. Select the original project. Check **Workspace** and **Branch** against
   the project name and the branch you want to start from.

## Check where edits will go

1. Open **Advanced**. Under **Publish destination (Origin)**, choose your
   writable fork. Check its address under **Publish changes to**.
2. Click **Review repository**. This creates the workspace and fetches the
   branch without pushing anything. Check **Source** and compare **Revision**
   with the commit on GitHub. Confirm that **Publish changes to** still
   points to your fork.
3. **Use repository** makes that commit the starting point for new tasks.
   Click it only after the checks match. Cloudfield opens **Workspace settings**
   for your project.

## If the fetch fails

| What you see | What to do |
| --- | --- |
| `No loaded repositories match.` | Check the connected account and click **Load more** if available. |
| `No default branch available` | Add an initial commit on GitHub and reload the repositories. |
| `No revision fetched yet` | Keep the workspace. Check **Source settings**, reconnect the original account if needed, then click **Retry fetch**. Review the revision again. |
| `The response did not establish whether a workspace was created.` | Close the dialog. Check **Manage workspaces** for the project before you import again. |

To leave publishing unconfigured, choose **None: do not publish** in **Advanced**.

[Add a repository during setup](../docs/quickstart.md) ·
[Other sources](../docs/teams.md#workspaces) · [Connect your agent](harnesses.md)
