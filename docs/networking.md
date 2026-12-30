# Networking and identity
As a team member or server admin, choose how to reach Cloudfield and check which account gets access.

## Which path to use

Join with GitHub through an **edge**, a public relay that both machines
dial out to. A **device** is one signed-in client installation with its own
key. Your link saves the server ID derived from its SSH host key. Cloudfield
checks that key on every route.

| You have | Use | Network access |
| --- | --- | --- |
| An invitation | [Edge](#through-an-edge) | Outbound HTTPS from both machines. No inbound port. |
| Both machines on one private Tailscale network (tailnet) | [Tailscale](#tailscale) | Allow SSH to the server on the tailnet. |
| A reachable LAN, VPN or TCP tunnel | [A direct address](#a-direct-address) | Allow SSH from trusted clients only. |

SSH carries Git, agent sessions and [terminals](terminal.md#ssh-and-editors).
Members can run code on the host in sandboxes. Keep the SSH port
(default TCP 2222) off the public internet.

## Through an edge

The edge sees who connects, where and when. SSH stays encrypted between
your computer and the server. Anyone controlling your GitHub account or
the edge can sign in with your permissions from another device.

1. On your computer, run `cfd login`. Sign in with GitHub at the printed
   address. Confirm only your own device and code. Check `Signed in as`.
2. Replace the example with the whole invitation, including the fragment.
   Linking changes your default server. On Windows use `cloudfield` to preserve `&` and `%`.

   ```sh
   cfd link '<invite link>'
   ```

   Check `Connected to server` for your name and role. Then
   [check your workspace](teams.md#check-your-workspace).

If you run the server, [enable the edge](edge.md#turning-it-on) and
[claim it](edge.md#server-id-and-claiming) first. The claim makes you
the first super admin. Cloudfield uses `https://edge.cloudfield.ai` on
new setups. Allow outbound TCP 443 to the relay and sign-in hosts and
any [regional relays](edge.md#regional-relays). Clients and servers can
use `HTTPS_PROXY`. If a regional relay fails, the client reports the
error and retries through the edge.

If you use a different edge, add `--edge '<edge-url>'` to the link commands
below. Use the saved `edge_url` in `config.json` and check the printed host.

## Tailscale

1. Join both machines to the same [tailnet](https://tailscale.com).
   On the server, check `test -S /var/run/tailscale/tailscaled.sock`
   succeeds before you [start Cloudfield](quickstart.md#1-install-the-server).
   If Tailscale starts later, restart Cloudfield. This interrupts connections.

   ```sh
   sudo systemctl restart cloudfield-server && systemctl is-active cloudfield-server
   ```

   Expect `active`.
2. On your computer, [join through the edge](#through-an-edge). For an
   existing link, run `cfd link '<server-id>'` once to refresh it. In your
   [client config](client-install.md#client-files-and-variables), check
   `config.json` for `tailnet_addr` with the server's MagicDNS name and
   SSH port. The server advertises it only when its listener covers the tailnet.

On subsequent connections without a saved direct address, the client gives this address
two seconds to connect and authenticate as SSH user `device`, then silently
tries the edge. This works with `tailnet-sign-in` off.

## A direct address

On your linked computer, replace the server ID and private address.

```sh
cfd link '<server-id>' --addr 192.168.1.50:2222
```

Check for `Connected to server` and your role. The output lists both
routes whichever succeeds. The client tries your address first (three
seconds to connect) and reports fallback to the edge. A bare address
only relinks an existing address-only link using a tailnet login.

## Limits

Your device key works directly or over the tailnet for 24 hours after
the last connection through the edge. Only another relayed connection
renews this [lease](edge.md#device-lease). Turning off the edge stops
new joins and renewals. Keep console access. Existing tailnet logins
still work. [Revoke access](edge.md#revoking-access) on the server
to end device access immediately.

### Who is let in

Tailnet login requires a stored identity. New members do not receive
one. A [member merge](teams.md#link-or-merge-sign-ins) can transfer a
tailnet login to a member without one.

| Task | Action and check |
| --- | --- |
| Preserve access before disabling tailnet login | If the edge is off or the server is unclaimed, [enable and claim it](teams.md#recover-access-from-the-server) first. On the server, run `sudo cfd-server edge status`. Link only members listed under `sign in by a tailnet login alone`. Review who still needs access under `cannot sign in`. Linking someone listed under `never admitted` grants access. |
| Link a tailnet member | Verify the GitHub login with the member. On the server, run `sudo cfd-server member link '<member-id>' --github '<login>'`. Have them join with that link. Check they leave the tailnet-only list and keep their sessions. Members can also run `cfd member link --github '<login>'` themselves. |
| Remove a login | On a linked computer check `cfd member identities '<member-id>'`. Unlinking closes its connections, terminals and dashboard streams. Unlinking GitHub also revokes the devices that signed in with it. Only a super admin can unlink someone else's login. Confirm another way in first. Cloudfield only stops you from unlinking your own tailnet login when no GitHub account is linked. Unlinking your only GitHub account can lock you out, and a super admin can lock someone else out. Run `cfd member unlink '<member-id>' '<identity>'` with `tailnet:<login>` or `github:<user-id>` from the list and check identities again. |
| Remove a person | Tailnet removal or ACL changes leave GitHub access intact. As a super admin, run `cfd member remove '<member-id>'` and check `cfd member list`. |

### What an attacker can and cannot do

Tailscale identifies the device owner. Any user or process on that
computer can act as that member. Tag shared nodes or disable login by
tailnet identity. Tagged nodes get no personal identity. If the lookup
fails, only device keys still work over that route.

| Setting or message | Action |
| --- | --- |
| `Keep signing in members by their Tailscale login` | In `sudo cfd-server setup`, Enter keeps the configured choice (default on). Setup writes `tailnet-sign-in = false` on new servers. To disable later, set `web-port` to 0 and `tailnet-sign-in` to `false` with `sudo cfd-server config set`, then restart. |
| `tagged tailnet node`, `tailnet identity unavailable` or `a tailnet login alone admits nobody` | Run `cfd login`, then link by ID or invitation. With no members and no edge, enable the edge and claim first. |

### Joined machines on a tailnet

A [joined machine](machines.md) authenticates with its own SSH key.
Tag its node before joining and keep the tag for reconnects. The main
server denies personal identity to its last address. Without a Tailscale
resolver it skips tag checks unless tailscaled starts later. For
`a host on a tailnet must be a tagged node`, check the tag and lookup.
If tailscaled started late, restart Cloudfield.

## The dashboard

On your computer run `cfd gui`. Open the printed loopback URL and check
your server name. This [local dashboard](local-gateway.md) uses your
SSH link and can access local directories. Its token lasts for that
process. On Android use **Cloudfield Edge** without a tailnet or web port.

For existing tailnet logins only, you can serve a dashboard over HTTPS
on the server's tailnet addresses. Every request uses the device owner's
identity. Use only personal devices. Tagged nodes and the server itself
get HTTP 403.

1. On the server, check `tailnet-sign-in` is enabled. Enable MagicDNS and
   HTTPS certificates on the tailnet's DNS page. The service needs access
   to tailscaled as root or its operator (`sudo tailscale set --operator='<user>'`).
2. The restart interrupts connections. On the server run

   ```sh
   sudo cfd-server config set web-port 443 &&
     sudo systemctl restart cloudfield-server
   ```

   On another device, open `https://my-server.tailnet-name.ts.net/` with
   your server's MagicDNS name. Check your member name. Append `:<port>`
   for another port. Set `web-port` back to `0` and restart to disable it.

### Add it to your home screen

Install the server URL. A local dashboard shortcut loses its token.
On iPhone or iPad use Safari's **Share → Add to Home Screen** and
open the icon. Push requires iOS 16.4 or later. On Android use
Chrome's **Install app**. Check the dashboard opens on the tailnet.
There is no offline access. The **Needs you** badge updates while open
with push enabled and can stay stale while closed.

### Notifications

In the server-hosted dashboard, open **Settings → Notifications**.
Turn on **Notify this device when a session needs me** and grant permission.
Select **Send test notification**. Check for `Sent. It appears in a few seconds.`
and the notification itself. Desktop sends its own notices while open.

| Notice | When to expect it |
| --- | --- |
| Your session | **Needs you** can say `Permission requested`, `Question from the agent`, `Blocked: <summary>`, `Agent disconnected` or `Agent failed`. Background questions and ordinary waiting stay quiet. [Owner questions](coordination.md#where-a-person-sees-a-question) go to their recipient when a decision is needed. Set a [watch](watches.md) for completion. |
| Session or workspace budget | New notices replace earlier ones. A resolved session clears or shows `No longer needs you`. Workspace admins get budget warnings and caps. Tap to open the session or budget. |
| [Size change](failure-handling.md#needs-you) | Each person asked to approve the restart gets a **Needs you** card. Web push shows only its title. Open the card to review what will stop and answer. Slack skips these requests. |
| Mention | Each message can show its opening text even before delivery to the agent. Tap to open it. Reading anywhere, withdrawal, closing or deleting the note, or losing access clears it. |
| Timing | Leave all dashboards idle for a minute. Needs, mentions and assistant cards normally arrive promptly. Bursts within two minutes can combine. Other notices default to half-hour digests. [Quiet hours](watches.md#notification-preferences) defer delivery. Budget notices skip digests and quiet hours but still wait for inactivity. |

### In the Android app

In either mode install a UnifiedPush distributor such as [ntfy](https://ntfy.sh).
Use the same switch, choose a distributor if prompted and send a test.
The app drops messages it cannot decrypt. If registration fails, check
the distributor’s error, sign in there if required and try again.

| Before you act | Consequence |
| --- | --- |
| Switch servers in **Cloudfield Edge** | Turn notifications off first, then on again afterwards. Otherwise the old server can keep notifying you. Reopen the app to register changed addresses. In **Tailscale**, switching URLs replaces the registration and attempts to unsubscribe the previous server. |
| Allow sensitive lock-screen text or notification access | Android can show private text. Apps with notification access can press **Decline**. Adjust **Sessions that need you** and **Assistant updates** separately. |
| Decide an [assistant card](watches.md#assistant-cards) | Approve in the app. On Android 12+ in Tailscale mode, **Decline** requires unlocking and checks the selected server. Private cards and cards over 240 characters have no buttons. Cards with actions stay off watches. For `Couldn't decline`, open the card and check the error. |

### When it does not start

Check **Settings → Server** or `sudo journalctl -u cloudfield-server -n 50`
on the server. SSH continues. Restart after fixing socket or sign-in
settings. Other dashboard startup failures retry at intervals up to five minutes.

| Error or symptom | Recovery |
| --- | --- |
| `tailscaled was not running when the server started` or `tailnet-sign-in is false` | Start tailscaled first and allow login only on trusted devices, or disable the dashboard. |
| `status has no DNS name`, `servergw: HTTPS certificate for` | Check MagicDNS, HTTPS and service permissions. |
| `no tailnet address` | Check the host has a tailnet interface, outside userspace networking, and the port is free and permitted. One successful bind suffices. Setup can suggest 0 if checks fail. |
| HTTP 503 `tailnet identity unavailable` | Restore tailscaled and connect over the tailnet. |
| `push: notification not delivered`, `not a public address` | Allow direct outbound HTTPS on TCP 443 to your distributor or your browser's push service: `fcm.googleapis.com` (Chrome), `updates.push.services.mozilla.com` (Firefox), `web.push.apple.com` (Safari) or `*.notify.windows.com` (Edge). Push bypasses `HTTPS_PROXY` and refuses LAN and tailnet destinations. Use a public endpoint. |
| Lost `<data-dir>/push/vapid_key.pem` | Turn notifications off and on again on each device. Check site or Android permissions and repeat the test. |

Where `cfd` or `cfd-server` is missing, use `cloudfield` or `cloudfield-server`.
See [push privacy](privacy.md#push-notifications), [Slack](slack.md) and
[running your own edge](edge.md#running-your-own-edge).
