# Answer session requests from Slack
As a Cloudfield member, link Slack to get direct messages when an agent session needs you.

If your admin has installed the bot, [link your account](#link-your-slack-account).

## Set it up

As server admin, install one bot for one Slack workspace. Socket Mode
connects out from `cloudfield-server`. You need no public URL.
The bot reads direct messages (`im:history`, `message.im`) and sends and edits
them (`chat:write`). It neither reads channels nor looks people up.

1. In [Slack apps](https://api.slack.com/apps), choose **Create New App →
   From a manifest**, select the workspace and paste this
   [manifest](https://docs.slack.dev/reference/app-manifest/).
   Choose **Create**. Check that Socket Mode is on.

   ```yaml
   display_information:
     name: Cloudfield
     description: Tells you when a session needs you, and lets you answer it.
   features:
     bot_user:
       display_name: Cloudfield
       always_online: true
     app_home:
       home_tab_enabled: false
       messages_tab_enabled: true
       messages_tab_read_only_enabled: false
   oauth_config:
     scopes:
       bot:
         - chat:write
         - im:history
   settings:
     event_subscriptions:
       bot_events:
         - message.im
     interactivity:
       is_enabled: true
     org_deploy_enabled: false
     socket_mode_enabled: true
     token_rotation_enabled: false
   ```

2. In **Basic Information → App-Level Tokens → Generate Token and Scopes**,
   name the token, add `connections:write` for Socket Mode and choose
   **Generate**. Copy the `xapp-` token.
3. In **Install App**, install to your workspace and choose **Allow**.
   Copy the Bot User OAuth Token (`xoxb-`).
4. On the server, setup stores both tokens under `<data-dir>/slack/`
   (default `/var/lib/cloudfield/slack/`, directory 0700, files `app-token` and
   `bot-token` 0600). Never pass tokens as arguments. Use `cloudfield-server`
   if the `cfd-server` shortcut is missing. If the service uses a custom
   configuration, append `--config <file>` to both setup and removal.

   For the default service, run

   ```sh
   sudo cfd-server slack setup
   ```

   If the service sets `User=`, replace `USER` with that account and run
   this instead so the service can read the files.

   ```sh
   sudo -u USER cfd-server slack setup
   ```

   If you ran setup as root by mistake, restore ownership of the Slack
   directory and both files to the service account before restarting.

   Enter app then bot token at the hidden prompts. Check the validated
   bot and workspace in `Slack bot … in workspace …`.
5. Restarting interrupts connections. On the server, restart and check
   that the unit returns `active`.

   ```sh
   sudo systemctl restart cloudfield-server
   sudo systemctl is-active cloudfield-server
   ```

## Link your Slack account

Slack acts as you through the device you use below. Relinking replaces either
account's previous link. Anyone with your code can claim it.
A tailnet link has no device and can survive losing sign-in access.
Unlink before giving up access. Only you can unlink directly. Your Assistant can [unlink with your approval](assistant-actions.md#your-own-settings). A super admin
can remove your entire membership with `cfd member remove`.

1. On your computer, run the following. Check for `connected`, then a
   one-use code valid for ten minutes. A new code replaces your old one.

   ```sh
   cfd slack
   cfd slack link
   ```

2. In Slack, open **Apps → Cloudfield → Messages**. Send the code alone
   (either case, dash optional). Check for `Linked to <name> on <server>.`
3. Reply in a session's thread. Check for `Sent to the session.` or the
   delivery time after `Queued:`. Top-level messages only link accounts.

## Turn it off

[Slack keeps existing messages](privacy.md#slack). Unlinking also stops
sign-in export and import notices there.

| Who | Action and check |
| --- | --- |
| You, on your computer | Run `cfd slack unlink`, then `cfd slack`. Look for `Your link  none`. |
| Admin, on the server | To disconnect Slack for everyone, run `sudo cfd-server slack remove`. This deletes the two local token files. Revoke the tokens in Slack too if they were exposed or backed up. Check for `removed the Slack tokens`, then restart as above. On your computer, `cfd slack` should show `This server has no Slack bot`. |

## What it sends

Slack skips mentions and requests to [change a session’s size](failure-handling.md#needs-you).
Review size changes in **Needs you** or open the card from a web push
notification.

Quiet hours do not delay session or budget messages. [Connector expiry
and sign-out notices](connectors.md#sign-in-again) wait until quiet hours
end and your dashboards are idle.

| Event | Direct message |
| --- | --- |
| [Session needs you](networking.md#notifications) | After a minute away from all dashboards, you get the title (or first task line), need, available buttons and dashboard link if served (`web-port`). Temporary failures retry each minute while needed. |
| Need changes | One message per session updates in place. New needs also arrive in its thread. Look for `Nothing needs you now.` when clear. After unlink or handoff, stale requests say `This message no longer follows the session.` |
| Budget warning or cap | Separate notice with workspace link when available, to linked super admins and the workspace owner if an admin. |
| Link ends | Before unlink, replacement, device revocation (`cfd device revoke`), loss of its edge account (`cfd member unlink` or edge deletion), member removal or merge into a member with a link, the bot tries to send the reason, time, source and lost notices. |

## What you can do

Your permissions apply. Viewers cannot answer. You cannot launch sessions
or run commands from Slack.

| Request | Where to answer |
| --- | --- |
| Message | A thread reply appears as `<member> via Slack`. It goes directly if you control the session or own it without a controller. Otherwise the controller has 45 seconds to approve or deny before automatic delivery. Read the thread for delays or errors. |
| Enhanced session question or permission | Choose an option once. Permissions only allow or reject once. Check for `Answered:` or `Already answered, or no longer pending.` |
| [Default permission tier sudo](security.md#sudo-in-a-default-session) | **Allow once** or **Deny** in either mode. |
| Standard agent prompt | Answer in its terminal. Thread messages are refused while pending. |
| Form, URL or oversized choice | Use the dashboard. Buttons disappear above 600 request characters, 25 choices, 75 characters per label or 2,000 bytes per encoded choice. |

## Limits

Cloudfield escapes agent text. Titles, needs and requests show up to 120,
240 and 600 characters respectively. Each link allows 30 replies or presses,
then regains one every two seconds. Follow the bot's `retry in` time.

## Troubleshooting

| You see | Recovery |
| --- | --- |
| `slack.link: Slack is not set up on this server` | Ask your admin to [set it up](#set-it-up). For protected stdin, supply the app-level token first, then the bot token, one per line. |
| `not connected: slack: auth.test: invalid_auth` or `apps.connections.open` with `invalid_auth` or `not_authed` | Replace invalid tokens through setup and restart. |
| `not connected:` with a network error | Check server access to slack.com and `HTTPS_PROXY` in `/etc/cloudfield/cloudfield-server.env`. |
| `That code is wrong, expired or already used.`, `your Slack link no longer works` or silence | Check `cfd slack` on your computer. [Link again](#link-your-slack-account) from a valid device. |
| `check your Slack link:` | Retry. Check server logs for storage errors if repeated. |
| `slack last message failed:` | Check the result before retrying. Changes still apply. Even `cfd member remove` and `cfd member merge accept` can fail afterward. Relinks report this in Slack and edge deletion in server logs. |

For dashboard linking, use **Settings → Notifications → Slack → Link Slack**
or **Unlink**.
