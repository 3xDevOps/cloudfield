# Slack

A Slack bot inside `cloudfield-server` sends you a direct message when a session needs
you and lets you answer from Slack, for example on your phone. It connects out
to Slack over Socket Mode, so it works on a tailnet-only server with no edge
and no public URL.

## Set it up

An admin does this once, on the server.

1. Open <https://api.slack.com/apps>, choose **Create New App**, **From a
   manifest**, pick the Slack workspace, paste this YAML and choose **Create**:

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

2. **Basic Information**, **App-Level Tokens**, **Generate Token and Scopes**:
   any name, add the scope `connections:write`, **Generate**. Copy the
   `xapp-...` token.
3. **Install App**, **Install to \<workspace\>**, **Allow**. Copy the Bot User
   OAuth Token, `xoxb-...`.
4. On the server:

   ```sh
   sudo cfd-server slack setup
   ```

   Where `cfd-server` is not found, type `cloudfield-server`, the same
   command ([Command names](install.md#command-names)). It asks for the app-level
   token, then the bot token, on standard input. Typing at a terminal hides
   them; never pass tokens as arguments. Piped
   input is one token per line: `sudo cfd-server slack setup < tokens.txt`.
   It checks both tokens with Slack, writes them to
   `<data-dir>/slack/app-token` and `<data-dir>/slack/bot-token` (mode 0600,
   directory 0700; the data directory defaults to `/var/lib/cloudfield`), and
   prints the bot name and Slack workspace. Apply it with
   `sudo systemctl restart cloudfield-server`. A server that runs as its own
   user (a `User=` line in the unit) must be able to read the files, so run
   the setup as that user: `sudo -u <user> cfd-server slack setup`.

The app asks for three scopes and nothing else:

| Scope | Why |
| --- | --- |
| `chat:write` | Sends and edits the bot's messages |
| `im:history` | Delivers what you write to the bot (the `message.im` event) |
| `connections:write` (app-level token) | Opens the Socket Mode connection |

The bot reads no channel, posts only in its direct messages, and looks up no
one.

## Link your Slack account

Each member links their own account.

```sh
cfd slack link
```

It prints a one-use code like `ABCD-EFGH` that expires in 10 minutes. In
Slack, open the bot under **Apps** and send the code in its **Messages** tab,
in any case, dash optional. The bot answers `Linked to <your Cloudfield name> on
<server>.` A new code replaces your unspent one. A Slack account links to one
member at a time; linking it again moves it.

**Settings → Notifications → Slack** in the dashboard does the same with
**Link Slack** and **Unlink**. `cfd slack` shows whether the server is
connected to Slack, and your link.

A link acts as you, judged by the device you ran `cfd slack link` on, like a
[connector](connectors.md). It stops working when you unlink, that device is
revoked, or your member is removed. A link made over a tailnet connection has
no device, and keeps acting as its member after that member can no longer sign
in. A super admin ends it by removing the member (`cfd member remove`); no command
unlinks another member's Slack.

Whatever ends or replaces a link first sends its Slack user a last message:
the link ended, how, when, from which `cloudfield` client, the dashboard,
Slack or the edge, and that notices of sign-in exports and imports no longer
arrive there. That is `cfd slack unlink`; revoking the device the link
was made from (`cfd device revoke`); removing the edge account that
device signed in with (`cfd member unlink`, or deleting the account at
the edge); `cfd member remove`; a member merge whose kept member has
its own link; and linking the member to another Slack user, or this Slack
user to another member. When Slack refuses the message, the change still
happens: the CLI prints `slack last message failed: <error>`,
`cfd member remove` and `cfd member merge accept` fail with it
after the change, a relink's reply in Slack names it, and an edge deletion
logs it on the server.

## What it sends

Slack sends [session notifications](networking.md#notifications) to the
same member as web push. It skips mentions and requests to
[change a session's size](failure-handling.md#needs-you). Review a size
change in **Needs you** or open the card from its web push notification.

Budget warnings and cap notifications go to the workspace owner and super
admins who linked Slack.
While you use a dashboard, nothing is sent until you have left every dashboard
alone for a minute. A budget notice is a new direct message with a link to the
workspace's budget.

Each session gets one direct message with:

- the session's title and the need line;
- a link to the session in the dashboard, when the server serves one (`web-port`);
- buttons, when the need can be answered there.

The message is edited in place as the need changes and says
`Nothing needs you now.` once it stops. Slack does not notify for an edit, so
each new need also arrives as a reply in that message's thread. When Slack does not take a message, the server tries again
every minute while the session still needs you. After you unlink, or when a session
changes hands, a message still showing a need is edited to say only that it
no longer follows the session.

## What you can do

**Reply in a session's thread.** The reply goes to the session as a message from you,
shown as `<member> via Slack` in the dashboard. The usual rules apply: to your
own session that no one controls, or to a session you control, it reaches the agent at
once; otherwise it waits about 45 seconds for the member in control to approve
it.
The bot answers in the thread with what happened, or the server's error.

**Press a button.** Each answers once:

- an Enhanced session's permission request: its allow-once and reject-once
  options. There is no "always" option, so Slack cannot change what the agent
  may do next time;
- an Enhanced session's question with options: one button per option;
- a Default session's `sudo` command, in either mode: **Allow once** and **Deny**
  ([security.md](security.md#sudo-in-a-default-session)).

The bot answers in the thread, for example `Answered: Reject.` or
`Already answered, or no longer pending.`

The message links to the dashboard instead of showing buttons for:

- a request longer than 600 characters (Slack would show it cut, and you would
  decide text you did not see);
- a question that is a form or asks you to open a link;
- more than 25 options, or an option label longer than 75 characters;
- a Standard session's own request, which is answered in its terminal. Its
  message says so, and a reply in the thread is refused while it is open.

Your role still decides: a viewer cannot answer. You cannot launch sessions or run
other commands, and the bot posts in no channel. A top-level direct message
to the bot, outside a thread, only links.

## Limits

- 30 actions (replies and buttons) at once, then one more every 2 seconds.
  Past that the bot answers `your Slack link <Slack user id> used its 30
  actions and gets one more every 2s; retry in <seconds>`.
- Agent text is cut: session title 120 characters, need line 240, request text
  600. It is escaped, so an agent cannot mention people (`@channel`) or
  disguise links.
- One Slack workspace per server: the one the app is installed in.

## Turn it off

- A member: `cfd slack unlink`, or **Unlink** in **Settings**.
- An admin: `sudo cfd-server slack remove` deletes both token files, then
  `sudo systemctl restart cloudfield-server`.

Messages already sent stay in Slack ([privacy.md](privacy.md#slack)).

## Troubleshooting

| You see | Fix |
| --- | --- |
| `cfd slack link` fails with `slack.link: Slack is not set up on this server; an admin sets it up with: sudo cloudfield-server slack setup (docs/slack.md)` | Ask an admin to set it up |
| `cfd slack` shows `not connected: slack: auth.test: invalid_auth`, or `apps.connections.open` with `invalid_auth` or `not_authed` | A token was revoked or mistyped. Run `sudo cfd-server slack setup` again |
| `cfd slack` shows `not connected:` with a network error | The server cannot reach slack.com. It honours `HTTPS_PROXY` from `/etc/cloudfield/cloudfield-server.env` |
| The bot answers `your Slack link no longer works (...); run cloudfield slack link again` | The device or member behind the link is gone; link again |
| The bot answers `check your Slack link: ...` | The server could not read its own store to check the link; try again, and read the server log if it repeats |
| The bot answers `That code is wrong, expired or already used. Run cloudfield slack link for a new one.` | Run `cfd slack link` again |
| Messages stop arriving | Run `cfd slack` and check your link; see the list of what stops a link in [Link your Slack account](#link-your-slack-account) |
