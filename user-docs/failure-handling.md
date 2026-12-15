# Troubleshooting

Find the message you see below. If you’ve already connected, run this
in a second terminal on your computer to check the server, your role
and the next step.

```sh
"$HOME/.local/bin/cloudfield" status
```

That path matches the Mac and Linux [Quickstart](quickstart.md).
If you installed the desktop app, use `cloudfield status` from your
terminal instead.

## The dashboard won’t connect

**`not linked`** means this computer still needs a server. Use your
[invitation](join.md) or [claim your own server](quickstart.md#2-connect-from-your-computer).

**`pending approval`** means an admin needs to approve your membership.
Send them your account name. Keep invitation links and device codes private.

**`disconnected since`** appears in the relay status on the server.
If you run that server, read the reason on the same line. Check the
service log and try the status check again.

```sh
sudo journalctl -u aether-server -n 50 --no-pager
sudo cloudfield-server edge status
```

Wait for `connected since` before claiming the server. If the claim link
expires, run `sudo cloudfield-server edge claim-code` on the unclaimed server.

## The project is missing

Check the workspace names in the status output. Each workspace holds
one repository and its tasks. If yours is missing, ask the person who
invited you to grant access to that workspace.

## Codex won’t start

**`installed, no login found`** means Cloudfield can see Codex but can’t
find its sign-in. [Sign in on the server](quickstart.md#4-sign-in-to-codex).
Check that device code login is enabled in ChatGPT.

**Launch failed** appears with the server’s error. Keep that exact message.
If it mentions disk space or memory, ask the server owner to check
[available resources](../docs/install.md#server-prerequisites).

## Still stuck?

[Look up the error](../docs/failure-handling.md) or
[ask for help](../docs/failure-handling.md#support). Remove private links,
codes and credentials before sharing logs.

Report security issues privately to both
[hugo@cloudfield.ai](mailto:hugo@cloudfield.ai) and
[team@cloudfield.ai](mailto:team@cloudfield.ai).
