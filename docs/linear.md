# Link an agent session to a Linear issue
If you launch work in Cloudfield, you can put the issue ID in the session header without an API key.

## Link a session to an issue

On your computer, list your coding agents.

```sh
cloudfield agent list
```

Choose your agent from the **AGENT** column. Check for `yes` under
**INSTALLED**. If **LOGIN** says `signed out`, follow the sign-in command
below the table. For `not found`, [sign in to the agent](agents.md)
unless a configured API key already gives it access.

The link is fixed at launch. On the same computer, replace `AGENT` with
the name you chose, `web` with the name shown in Cloudfield for your
repository and the example URL with your issue URL.

```sh
cloudfield session "fix the flaky retry" --workspace web --agent AGENT \
  --linear-issue https://linear.app/acme/issue/ENG-123
```

Open the session in the dashboard. Your issue ID in the header and **Details →
Linear** should open the issue, even before you have a pull request.

## Save your API key

Only do this to read issues in Cloudfield. Your server administrator can read
the key. Cloudfield uses your own key and never creates or updates issues.

1. In Linear, open **Settings → Account → Security & access**. Create a
   [personal API key](https://linear.app/docs/api-and-webhooks) with read
   access to the teams you need. Copy the `lin_api_` key while it's visible.
2. In the dashboard, paste it into **Settings → Connections → Linear**.
   Choose **Save**. Cloudfield checks Linear's `viewer` query first.
   Look for **Connected as** with your name and **View issues**. If you lose
   the reply, check here before trying again. A saved key stays saved.

## Start a session from an issue

1. Choose **View issues**. Look for your open issues. Filter by team and
   title. If nothing matches, choose **Clear filters**. **Open in Linear** checks the original.
2. Choose **Start session**. An existing live session offers **Open session**
   instead. Check **New session** for the task `<ID> <title>` and
   `<ID> will be linked`. Drafts retain their own links.
3. Check the ID before launching. **Unlink** removes the explicit link
   (`linear_issue_url`). Remove issue URLs from the task too. Without an
   explicit link, Cloudfield takes the first valid one there. After launch,
   check the header. **Details** adds status or shows the lookup error on hover.

## Where the key is stored

| Access | What happens |
| --- | --- |
| Server | `<data-dir>/linear/<member-id>.key` (0600, directory 0700, default base `/var/lib/cloudfield`), outside `cloudfield.db`. No workspace secret, container mount, agent environment variable or session socket access. |
| Removal | **Disconnect**, member removal and merging away a member delete that member's copy. Revoke in Linear too if exposed or backed up. |
| Transfer | [Encrypted sign-in exports](privacy.md#sign-ins) include the key. On your computer, [`cfd import --logins`](privacy.md#import-sign-ins) saves it without validation only if absent. If you saved one after preview, preview again. |

## RPC methods

Your dashboard control connection can call all six. Sessions and remote
connectors cannot call them. With `assistant-access`, your Assistant can
read. Adding `assistant-actions` permits [disconnect by approval
card](assistant-actions.md#your-own-settings). No method returns the key.

| Method | Input → result |
| --- | --- |
| `linear.status` | No input → `{"connected":false}` if disconnected. When connected, check `connected`, `name`, `organization` and `url_key`. |
| `linear.connect` | `api_key` → status |
| `linear.disconnect` | No input → empty |
| `linear.teams` | No input → teams with `key`, `name` |
| `linear.issue` | `identifier` → `identifier`, `title`, `url`, `state` (name, type, color) |
| `linear.issues` | Optional `team` key and `query` title substring → up to 50 assigned to you, latest update first, excluding completed and canceled. Same fields plus `team`, `assignee`, `updated_at`. |

## Recovery

| You see | What to do |
| --- | --- |
| `Your unfinished … draft was kept.` | **Use &lt;ID&gt; instead** replaces the task and link. Keep the draft if you need either. |
| `Linear is not connected: save a personal API key in Settings → Connections → Linear` | Choose **Open Linear settings** from the issue list. The last three methods require a key. |
| `Linear refused your saved key` | Read Linear's error. Choose **Replace key** or **Disconnect**. |
| `Could not reach Linear` | Your key stays saved. **Retry** after a timeout or server error. |
| `Cloudfield could not check the connection. Your key is unchanged.` | A dropped connection, proxy error or `linear service not configured` hides navigation and **Disconnect**. Restore service and choose **Retry**. |

## Connect Linear's GitHub integration

For automatic status changes on open and merge, configure
[Linear's GitHub integration](https://linear.app/docs/github). Check the pull
request description for `Fixes ENG-123` with your ID. Cloudfield includes
this instruction in the agent's session instructions. For agents without
those instructions, use [publish](agents.md#6-launch-the-first-session).

For a dashboard launch without a key, paste the issue URL into the task.
See [accepted links and URL errors](agents.md#6-launch-the-first-session).
