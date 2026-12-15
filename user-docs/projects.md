# Add a project

A workspace groups a repository, the branch you start from and the tasks
your team runs there. You need an admin role to create one.

## Choose the source

Open **Settings** → **GitHub** → **Add repository**. If you’re setting up
Cloudfield for the first time, click **Add GitHub repository** instead.

If prompted, click **Connect GitHub**, then **Copy code and open GitHub**.
Enter the code and authorize GitHub CLI. This connection lets the server
fetch your code and lets your sessions use your GitHub account.

Find the repository by name. Choose one with at least one commit.
If it’s missing, check which account you connected and try **Load more**
if available.

## Check where edits will go

Imagine you’re contributing to a project through your fork. You want
to start from the original project’s main branch and send your edits to
your own fork.

1. Select the original project. Check **Workspace** and **Branch**.
2. Open **Advanced**. Under **Publish destination (Origin)**, pick your
   writable fork. Choose **None** to leave publishing unconfigured.
3. Click **Review repository**. Cloudfield fetches the branch.
4. Compare **Revision** with the commit you want on GitHub. Check
   **Publish changes to**. If both look right, click **Use repository**.

That commit is now the starting point for new tasks. Importing the
repository doesn’t push any changes.

## If the fetch fails

The workspace may already exist. Check **Source settings** and use
**Retry fetch**. Verify the revision again before accepting it.

[Connect your agent](harnesses.md) or
[read about other repository sources](../docs/teams.md#workspaces).
