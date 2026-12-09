# Networking and identity

A client (the `cloudfield` CLI or the dashboard) must reach the server's SSH port,
`:2222` by default. Git, the control channel, terminals and `ssh` into a session
([terminal.md](terminal.md#ssh-and-editors)) all travel over that one
connection. The server opens no HTTP port unless you set `web-port`
([The dashboard](#the-dashboard)). Through an edge it opens no port at all.

A person is a GitHub account: they sign in with GitHub through an edge, and
the device they signed in on reaches the server through the edge or, on a
shorter path, at a direct address such as the server's tailnet name. Nobody
new gets in by a tailnet login. Terms such as server, member and edge are
in the [glossary](README.md#concepts).

```mermaid
flowchart LR
    C["Client, signed in with GitHub"] -->|relayed| E[Edge relay]
    C -->|direct| D["Tailscale, LAN, VPN or public IP"]
    E -->|server dials out| S["Cloudfield server :2222"]
    D --> S
```

## Which path to use

| Path | You need | Each person installs | Trade-offs |
| --- | --- | --- | --- |
| [An edge](#through-an-edge) | A GitHub account. No open port | `cloudfield` | Works behind any NAT. A third party relays traffic but cannot read SSH |
| [Tailscale](#tailscale) | The edge sign-in, and the server and the computer on one tailnet | Tailscale and `cloudfield` | The shorter path, found with nothing typed. The dashboard for phones, with push, serves only members who joined by tailnet login before GitHub sign-in |
| [A direct address](#a-direct-address) | The edge sign-in, and a reachable `host:2222` | `cloudfield` | The shorter path on a LAN or VPN, and the way in while the relay is down. Keep the port behind a firewall |

Everyone joins the same way, by a GitHub invitation through the edge
([teams.md](teams.md#join-the-server)); the paths differ only in how a
signed-in device reaches the server. When neither side can reach the other
(a hotel network, a server behind home NAT), the edge carries the traffic.

## Tailscale

[Tailscale](https://tailscale.com) is a private network between your devices.
On a server that is on your tailnet, it is a shorter route for members who
signed in with GitHub and are on the tailnet too. It admits nobody new.

1. On the server box, join the tailnet:

   ```sh
   curl -fsSL https://tailscale.com/install.sh | sh
   sudo tailscale up
   ```

2. Run `sudo cfd-server setup` ([install.md](install.md#first-boot)), or
   `sudo cloudfield-server setup` where `cfd-server` is not found. It turns
   the edge on. A server where no member signs in by a tailnet login, which
   includes every new one, gets `tailnet-sign-in = false` with no question.
   Where some do and tailscaled runs, setup asks `Keep signing in members by
   their Tailscale login`: Enter keeps `tailnet-sign-in` on, no writes
   `false`, and a yes also asks for the [dashboard](#the-dashboard)'s port.
   The route below works either way.

3. On each computer, join the same tailnet, then sign in and link with the
   claim or invite link, exactly as through the edge:

   ```sh
   sudo tailscale up
   cfd login
   cfd link '<invite link>'
   ```

   `server.info` announces `tailnet_addr`, the server's MagicDNS name and SSH
   port, whenever the SSH listener answers on the tailnet. The link records
   it, and on every connection the client gives it two seconds, to connect
   and sign in, before the edge. It signs in there as the SSH user `device`:
   the device key signs in, never the tailnet login of the computer. Off the
   tailnet it does not answer, and the edge carries the connection with
   nothing printed. A computer linked before the server announced it, such
   as one linked before this release, takes the route after `cfd link
   <server-id>` once.

> [!WARNING]
> The server looks for the tailscaled socket once, at startup. Start
> Tailscale before the server, and run `sudo systemctl restart cloudfield-server`
> if you add it later. Until then it announces no tailnet address and serves
> no dashboard; signed-in devices still connect through the edge.

### Who is let in

People are let in by GitHub alone: the claim code from setup makes the first
super admin, and an invitation adds everyone else
([teams.md](teams.md#join-the-server)). The server asks the local Tailscale
daemon who is on the other end of each connection, as Tailscale SSH does, but
a tailnet login signs in only a member who already has it. One no member has
is refused on the SSH port with

```
the tailnet login eve@example.com is not a member of this server, and a tailnet login alone admits nobody: sign in with GitHub, run `cloudfield login`, then `cloudfield link '<invite link>'` with the link an admin sends you
```

and on the server-hosted dashboard with a plain page that says the same.
On a server with no members yet and `edge-url` empty, nobody can be invited,
so the refusal and the server's start-up log name the claim instead:

```
the tailnet login eve@example.com is not a member of this server, which has no members yet and no edge (edge-url is empty): on the server run `sudo cloudfield-server config set edge-url https://edge.cloudfield.ai`, `sudo systemctl restart aether-server` and `sudo cloudfield-server edge claim-code`, then here `cloudfield login` and `cloudfield link --claim <code>`
```

Only members who joined by tailnet login, in a release before GitHub sign-in,
have one; nothing gives a member a new one now. A [member
merge](teams.md#link-or-merge-sign-ins) moves the absorbed member's login to
the survivor when the survivor has none. They keep signing in with it, over
SSH and on the dashboard, while `tailnet-sign-in` is on: the grace path for
teams that set up on a tailnet with the edge off. One who also has a GitHub
account keeps both. The server logs each who has the login
alone at start, `cfd-server edge status` lists them under `sign in by a
tailnet login alone`, and a later release will require a GitHub account. A
super admin links one with `sudo cfd-server member link <member-id> --github
<login>`, or the member runs `cfd member link --github <login>`; signing in
through the link keeps their member and sessions.

A member, or a super admin, removes a member's tailnet login with
`cfd member unlink <member-id> tailnet:<login>` (`cfd member identities
<member-id>` lists it). The connections it signed in close, the
server-hosted dashboard's open terminals and streams included. A member
cannot remove their own only sign-in this way; a super admin can, which locks
the member out until a GitHub account is linked.

Removing someone from the tailnet, or denying them the server in your
Tailscale ACLs, takes this route away. Their GitHub sign-in stays until
`cfd member remove <member-id>`.

### What an attacker can and cannot do

The lookup names the owner of the device, not the person at the keyboard. Any
process or OS user on a tailnet machine whose login a member has connects as
that member. That is fine for a single-user laptop and wrong for a shared
box. Two guards:

- A tagged node (CI runners, shared machines) gets no identity. It is refused
  with ``tagged tailnet node; sign in with GitHub instead: run `cloudfield
  login` ``: run `cfd login` on it once, then link by server id.
- `tailnet-sign-in false` turns sign-in by tailnet login off: no tailnet
  login signs anyone in, and there is no server-hosted dashboard. Signed-in
  devices still connect at every address, the tailnet one included. Use it
  when you cannot guarantee single-user devices.

When the lookup fails, a device signed in with GitHub still connects with its
key. A member with only a tailnet login cannot open new connections while
tailscaled is down.

| Message on the client | What happened |
| --- | --- |
| ``tailnet identity unavailable; sign in with GitHub instead: run `cloudfield login` `` | The connection did not arrive over the tailnet, or tailscaled is down. Routine on LAN connections, where a signed-in device's key signs in |

`tailnet-require-key`, the option that demanded a member SSH key on top of the
tailnet login, is gone with SSH key sign-in. A config that still sets it to
`true` reads as `tailnet-sign-in = false`, so tailnet sign-in stays off after
the upgrade; the next `cfd-server config set`, or Enter through `cfd-server
setup --force`, writes the file that way. With `edge-url` empty as well,
nobody can sign in until you turn on GitHub sign-in through the edge and claim
the server for an existing admin:

```sh
sudo cfd-server config set edge-url https://edge.cloudfield.ai
sudo systemctl restart cloudfield-server
sudo cfd-server edge claim-code --admin <member-id>
```

That admin runs the `cfd link --claim <code>` it prints. Then link each other
member a GitHub account with `sudo cfd-server member link <member-id> --github
<login>`; `sudo cfd-server edge status` lists who still cannot sign in.

A unit whose `ExecStart` still passes `--tailnet-require-key` does not start:
`flag provided but not defined: -tailnet-require-key`. Where it was true,
replace it with `--tailnet-sign-in=false`: deleting it alone turns tailnet
sign-in on, its default. Edit it with `sudo systemctl edit --full
cloudfield-server`, then `sudo systemctl restart cloudfield-server`.

A release from before SSH key sign-in was removed does not know
`tailnet-sign-in` and does not start where it is set: `serversetup: unknown
option "tailnet-sign-in"` from the config file, `flag provided but not
defined: -tailnet-sign-in` from the unit. Before a downgrade to one, edit the
file the unit's `--config` names (`/etc/aether/server.conf` in the shipped
unit) and the unit's `ExecStart`: replace `tailnet-sign-in = false` with
`tailnet-require-key = true` and `--tailnet-sign-in=false` with
`--tailnet-require-key`, and delete `tailnet-sign-in = true` or
`--tailnet-sign-in=true`.

`tailnet-auto-join`, which let an unknown tailnet login join approved instead
of pending, is gone too: a config that sets it starts with it ignored, and a
unit whose `ExecStart` still passes `--tailnet-auto-join` does not start:
`flag provided but not defined: -tailnet-auto-join`. Delete the flag with
`sudo systemctl edit --full cloudfield-server`, then `sudo systemctl restart
cloudfield-server`. The
upgrade deletes the members a tailnet login left pending that own nothing;
one that owns a session, a schedule, a workspace or a grant is kept, logged
at start and listed by `cfd-server edge status`, and a GitHub account linked
to it admits it.

The server's user must be able to read `/var/run/tailscale/tailscaled.sock`.
The shipped unit runs as root. For another user, run `sudo tailscale set
--operator=<user>`.

### Hosts on a tailnet

A [host](machines.md), a machine that runs session VMs for this server,
signs in with its own SSH key, never by its tailnet identity. When the server
can ask tailscaled about a host's connection, the host's node must be
tagged, at the join and at every connection; an untagged one is refused with
`a host on a tailnet must be a tagged node`, so a host cannot be a person's
device. Tag it in your Tailscale ACLs, for example `tag:cloudfield-host`.

The server also gives no tailnet identity to the address a host last
connected from: a person on that machine gets the tagged-node refusal above
and signs in with GitHub. A server that started
without tailscaled checks none of this, as for members.

## Through an edge

An edge is a relay on the public internet. The server and the client both dial
out to it, so neither needs an open port, a tailnet or a copied SSH key, and
people sign in with GitHub. The project runs one at
`https://edge.cloudfield.ai`. `cfd-server setup` and `cfd-server install`
turn it on; `sudo cfd-server config set edge-url ""` turns it off for whoever
insists, and then nobody new can join, and only tailnet logins and devices that
signed in before reach the server, at its address. You can also [run your own](edge.md#running-your-own-edge).

```sh
cfd login                        # sign in with GitHub; --json prints the address and code as JSON
cfd link --claim '<claim link>'  # the owner, with the claim link or code cfd-server setup printed
cfd link '<invite link>'         # anyone an admin invited, with the link the admin sent
cfd status                       # what this computer is linked to, and the next step
```

On Windows, run the two `link` lines with `aether`: `cloudfield.cmd` splits a
link at its `&`.

`cfd link` takes a server id, a claim code or link after `--claim`, or a join
link. A claim link or code given without `--claim`, or any other value with
`://`, fails with the form to use. A bare address such as `my-server`, which
signs in by a tailnet login, only links again a server this computer already
links at that address; a new one is refused before any dial with `cli: a link
by address signs in by a tailnet login, which admits nobody new: sign in with
GitHub, run cloudfield login, then cloudfield link '<invite link>'; a member
links a server by its id: cloudfield link <server id> --addr my-server:2222`.

An invited GitHub account reaches the server from every device it signs in on,
with no device approval. SSH is end to end, so the edge cannot read it, but it
sees who connects to which server and when. The [edge guide](edge.md) covers
what an attacker needs and claiming. Invitations and devices are in
[teams.md](teams.md#through-an-edge).

An edge can also list [regional relays](edge.md#regional-relays), hosts
that carry connections on a shorter path. The server then sends HTTPS
requests to each relay's host to time it
([How a server chooses](edge.md#how-a-server-chooses)), and attaches its
side of a connection at the relay it chose, so it needs outbound TCP 443 to
each relay's host, through `HTTPS_PROXY` when that is set. A relay it cannot
reach is never chosen, and one it cannot attach at is left until its next
measurement.

When an edge names a regional relay for a connection, the client also needs
outbound TCP 443 to that relay's host. If it cannot use the relay, the
connection goes through the edge and the client says why on stderr.

## A direct address

A link by server id can also name the server's address, so the device
reaches it there before trying the edge (on a tailnet the link finds the
server's tailnet name by itself, [above](#tailscale)):

```sh
cfd link <server-id> --addr 192.168.1.50:2222
```

The device key from `cfd login` signs in at the address exactly as through
the edge, and the host key must derive the server id on both paths. This is
the shorter path on a LAN or VPN, and the way in while the relay is down. The
address takes no other sign-in: an SSH key, an invite code, or the first key
to reach a fresh server is refused with

```
this server signs people in with GitHub, not SSH keys or invite codes: run `cloudfield login`, then `cloudfield link '<invite link>'` with the link an admin sends you
```

A client from before GitHub sign-in prints it as the server sent it. A member
who signed in by SSH key keeps their member and sessions once a super admin links
them a GitHub account ([teams.md](teams.md#link-or-merge-sign-ins)).

A member can run code in containers on the host, so keep the port behind a
firewall or a VPN, and do not open it to the whole internet on a cloud box.

## The dashboard

There are two dashboards, and they are independent.

| | `cfd gui` | Server-hosted |
| --- | --- | --- |
| Runs on | Your own machine, on `127.0.0.1` | The server |
| Reaches the server | Over the same SSH link as the CLI | Directly, over HTTPS |
| Works with | Every path above | Tailscale only |
| Good for | Computers: has the directory picker and other local actions ([local-gateway.md](local-gateway.md)) | Phones and borrowed laptops of members who sign in by tailnet login: open a URL, already signed in |

`cfd gui` changes nothing about the server's network shape. The
server-hosted dashboard is the server's only HTTP port, and it listens on the
host's tailnet addresses only. It needs tailscaled running before the server,
MagicDNS and HTTPS certificates enabled for the tailnet (Tailscale admin
console, DNS page), and root or the tailscaled operator to fetch the
certificate. Plain HTTP is never offered. Turn it on:

```sh
sudo cfd-server config set web-port 443
sudo systemctl restart cloudfield-server
```

A device on the tailnet whose login a member has then opens the server's
MagicDNS name, already signed in as that member, with no token or install:
`https://my-server.tailnet-name.ts.net/` (other ports append `:<port>`). Only
members who joined by tailnet login before GitHub sign-in have one
([Who is let in](#who-is-let-in)). Any other login gets a plain page that says
so, and that everyone else signs in with GitHub and uses the Cloudfield app or
`cfd link <server-id>`. Members who sign in with GitHub reach the server from
the [desktop app](install.md#desktop-app), the CLI, and the
[Android app](install.md#android-app) in **Cloudfield Edge** mode. `web-port`
defaults to `0`, SSH only. `cfd-server setup` offers `443` after you answer
yes to its Tailscale login question, and `cfd-server install --web-port 443`
sets it without questions.

Requests are identified by the same tailnet lookup as SSH, on every request
with no session or token. The rules of [Who is let in](#who-is-let-in) apply,
and the same trust boundary: the lookup names the device owner, and tagged
nodes are refused. `tailnet-sign-in false` and `web-port` exclude each other,
because the dashboard identifies each request by its tailnet login. A server
with no tailscaled, including one reached through an edge, has no
server-hosted dashboard. The
[Android app](install.md#android-app) in Tailscale mode wraps this URL, so it
too serves only members who sign in by tailnet login, and cannot receive
[notifications](#notifications). Its Edge mode needs no tailnet
and no `web-port`: it runs the local gateway on the phone and reaches the server
through the [edge](edge.md).

### Add it to your home screen

A phone can keep the dashboard as an app that opens full screen.

- On Android, open the server URL in Chrome and pick **Install app** from the
  ⋮ menu.
- On an iPhone, open the server URL in Safari (Chrome on iOS can add it too)
  and pick **Share → Add to Home Screen**.

On iOS, Web Push works only for the installed app, and has these limits:

- iOS 16.4 or later, and the app opened from the home-screen icon. In a Safari
  tab **Settings → Push notifications** shows install steps instead of the
  switch; **Dismiss** hides them on that browser.
- The permission prompt appears when you turn the switch on, because iOS asks
  only after a tap.
- The icon badge shows the **Needs you** count while the app is open and push
  is on, and clears at 0. The push carries no count, so a closed app keeps
  the badge it last had until you open it.

Install the server URL, not a `cfd gui` one. A `cfd gui` URL carries a
per-process token that the home-screen icon drops, so the app opens
unauthenticated. There is no offline mode: away from the tailnet the app shows
the same connection error as the browser.

### Notifications

The server-hosted dashboard can notify a device when a session of yours needs you.
On that device open **Settings** and turn on **Notify this device when a session
needs me**. The browser asks for permission once. **Send test notification**
tests the whole path and shows the push service's own error when it fails.
To hear about sessions on Slack instead, including on Android, see
[slack.md](slack.md).

A notification goes to a session's owner when the session starts needing them, by the
rule behind **Needs you** ([failure-handling.md](failure-handling.md#session-activity)),
and to every admin when a workspace's spend rises past its
[budget](teams.md#budgets):

| The session | The notification says |
| --- | --- |
| asks for a permission | `Permission: <action>`, or `Permission requested` |
| asks a question | `Question from the agent` |
| reports that it is blocked | `Blocked: <summary>` |
| asks you with `report --outcome needs-input` | the question |
| needs you another way | `Waiting for your reply`, or the usage-limit reason |
| loses its Enhanced session | `Enhanced could not start: <error>` or `Agent disconnected: <cause>` |
| fails a turn or reports failure | `Turn failed: <error>`, `Agent failed` or `Agent reported failure, review the result`; never for an attached subsession |
| reports success | `Finished: review the result`, once and quietly; never for an attached [subsession](teams.md#subsessions), whose outcome is for its parent agent |
| ends `failed` with a result nobody has seen | `Failed, review the result` |
| *(admins, titled with the workspace)* spend reaches the budget's warning or cap | `Budget warning: $8.50 of $10.00 spent` or `Budget reached: $21.00 of $20.00 spent, new sessions are refused` |

A working, waiting or stalled session does not notify. A Background session does not notify for a
question. One notification per
session or workspace budget: a newer one replaces the older, and tapping it opens
the session or the workspace's budget. When a session stops needing you, its
notification is replaced, silently, by `No longer needs you`, or `No longer
awaiting review` for a finished session's; a push must
show something or Safari drops the subscription. While you use a dashboard on any device,
notifications wait until you have left every dashboard alone for a minute and
the session still needs you, or the budget is still where it was.
How often you are notified is your [notification level](watches.md#notification-levels)
in **Settings → Notifications**: by default what needs you is pushed at once
and a finished or failed session waits for a digest every 30 minutes. Pushes
within 2 minutes of another join it as one quiet summary, and
[quiet hours](watches.md#notification-preferences) hold every push for a digest
sent when they end. A session's [question to its owner](coordination.md#where-a-person-sees-a-question)
is pushed, to whoever may answer it, as a need unless it is `fyi` or the session's questions keep
taking their default, which go to the digest. An [assistant card](watches.md#assistant-cards) is pushed with
**Review…**, which opens the card where you approve it, and **Decline**,
where the device shows them. Sessions the
[assistant](assistant.md#notifications) launched for you also notify you when
they finish, through the [watch](watches.md#assistant-watches) it keeps on
them.

It needs:

- The server-hosted dashboard. `cfd gui` does not offer the switch. The
  [desktop app](install.md#desktop-app) shows its own notification while open.
- A browser with Web Push: Chrome, Edge and Firefox on a computer or Android,
  Safari on a Mac. On an iPhone or iPad it works only in the dashboard added to
  the home screen, on iOS 16.4 or later. The
  [Android app](install.md#android-app) needs a UnifiedPush distributor
  ([below](#in-the-android-app)).
- Outbound HTTPS from the server on port 443 to the browser vendors' push
  services: `fcm.googleapis.com` (Chrome), `updates.push.services.mozilla.com`
  (Firefox), `web.push.apple.com` (Safari) and `*.notify.windows.com` (Edge).
  The server connects directly, ignoring `HTTPS_PROXY`, and only to public
  addresses.

The server signs messages with a key it creates on first start,
`<data-dir>/push/vapid_key.pem`. If that file is lost, turn the switch off and
on again on each device. A refused message is logged as `push: notification not
delivered` with the service's answer. What the push service receives is in
[privacy.md](privacy.md#push-notifications).

### In the Android app

The app's WebView has no Web Push, so the app subscribes itself through
[UnifiedPush](https://unifiedpush.org): a distributor app on the phone, such
as [ntfy](https://ntfy.sh) from Google Play or F-Droid, holds one connection
to its push server for every app that uses it. The switch is the same
**Settings → Notify this device when a session needs me**, in either
connection mode, `cfd gui`'s Edge gateway included.

Turning it on asks Android for permission to notify, then asks the
distributor for an address and Web Push keys, picking the default
distributor or showing Android's picker when there are several. The app hands
the address and keys to `push.subscribe` itself, as the dashboard would. The
server encrypts and signs exactly as it does for Chrome; the connector library
in the app decrypts, and the app drops any message not encrypted to its keys.

With no distributor installed the switch row says `The app gets notifications
through a UnifiedPush distributor, and this phone has none.` Install ntfy and
turn the switch on, or, in **Tailscale** mode, open the dashboard in Chrome
and install it there.
A distributor that refuses shows its reason, such as `The push distributor
refused to register Cloudfield: ACTION_REQUIRED` (sign in to it, then try
again).

An assistant card's notification follows the dashboard's rules: **Review…**
opens the card, where you approve it, **Decline** declines it without opening
the app, and a private card or one over 240 characters has no buttons. **Decline** needs
**Tailscale** mode and Android 12 or later: it calls `assistant.confirm` on
the server's dashboard, identified by the phone's tailnet login like any
dashboard request, and Android asks you to unlock the phone before it runs
when you tap it. A card with buttons is not bridged to a watch, but an app
you have given notification access can still press **Decline** for you.
**Decline** refuses a card from a server other than the one chosen under
**Connection** now, with the error `This card is from <old>, and the app now
connects to <new>.`
Older Android cannot require that, so there, and in **Cloudfield Edge** mode,
where the identity is the CLI the app runs only while it is open, a card's
notification only opens it. While it runs the notification reads
`Declining…` with no buttons; then `Declined` with the card's text, or
`Couldn't decline` with the server's own error, which alerts and opens the
card. Tapping a notification while the dashboard is open opens its page in
place, keeping unsent drafts; a card opens over the page you are on, so Back
still returns where it did. When a session stops needing you, its
notification goes away; a card
decided or withdrawn elsewhere is replaced, silently, by how it ended, such as
`Approved: <summary>`.

Sessions, watches and cards that need you, and summaries of them, arrive on
the **Sessions that need you** channel; assistant notices, budgets and test
notifications on **Assistant updates**, which you can quiet separately in
Android's settings for the app.
The notifications are marked private. Whether the lock screen shows their
text is Android's setting for sensitive notifications; with it off, the lock
screen shows only what kind each one is: `A session needs you`, `New update`,
or `Assistant card` for a card with buttons, how a card ended, and the
outcome of declining it.

In **Tailscale** mode, when you choose another server under **Connection**,
the app drops its registration at the distributor, tells the previous server
to forget the phone, and registers a new address for the new server, so
nothing the previous server sends reaches the phone.

Limits:

- The server posts only to public addresses. A self-hosted ntfy reachable
  only on the tailnet or LAN fails with `refusing to connect to <ip>: not a
  public address` in the server's `push: notification not delivered` log
  line. Use ntfy.sh or an ntfy server with a public address.
- In **Cloudfield Edge** mode, switching to another server through the gateway
  keeps the registration on the first one, which goes on notifying the
  phone. Turn notifications off before you switch, and on again after.
- In **Cloudfield Edge** mode the server learns a new address from the
  distributor only while the app is open; until then notifications go to the
  old one, which the server drops once the push service reports it gone.
- ntfy keeps a connection open, which its authors measure at about 0-1% of
  battery over 17 hours. ntfy from Google Play delivers ntfy.sh messages
  through Firebase unless instant delivery is on.

### When it does not start

If the dashboard cannot identify or encrypt, it does not start. The server keeps
serving SSH and the edge, and says why in `journalctl -u aether-server`
(`server: the tailnet dashboard is not serving; the server runs without it`)
and in **Settings → Server** of a dashboard opened another way. The first two
reasons are checked once at startup: fix them, then `sudo systemctl restart
aether-server`. For the others the server retries, up to every 5 minutes, so a
server that starts before tailscaled or before HTTPS certificates are on starts
the dashboard by itself.

| Message | What to do |
| --- | --- |
| `the dashboard identifies members by tailnet WhoIs and tailscaled was not running when the server started (no /var/run/tailscale/tailscaled.sock); start Tailscale before the server, or set web-port to 0` | Start tailscaled, then restart the server |
| `tailnet-sign-in is false and the dashboard identifies members by their tailnet login; set tailnet-sign-in to true, or web-port to 0` | Pick one |
| `tailscaled did not report this node: status has no DNS name` | Enable MagicDNS |
| `servergw: tailscaled reports no tailnet address for <name>` | The node is not up. Run `tailscale status --self` |
| `servergw: HTTPS certificate for <name>: <error>; enable MagicDNS and HTTPS certificates for the tailnet in the Tailscale admin console (DNS page), or set web-port to 0` | Enable HTTPS certificates, or run as root or the tailscaled operator |
| `servergw: listen: no tailnet address could be bound: <errors>` | The port is taken on every tailnet address, or binding needs privileges the server lacks. One address that will not bind (IPv6 on a host with IPv6 off) is only a warning |

Once it serves, a request it cannot identify is refused with a JSON error:
`403` `the tailnet login <login> is not a member of this server, ...` (a page a
browser opens gets that as plain text, with who the dashboard is for), `403`
`tagged tailnet node; the dashboard identifies members by their tailnet login
and a tagged node has none` (a tagged node signs in with GitHub over SSH), or
`503` `tailnet identity unavailable: <error>` (tailscaled is down, or the source
is not on the tailnet).

`web-port` is off by default because it needs tailscaled, MagicDNS and HTTPS
certificates that an existing install may lack. On a fresh config `cfd-server
setup` checks that tailscaled answers, that HTTPS certificates are on, that the
host holds its tailnet addresses (tailscaled with `--tun=userspace-networking`
does not) and that nothing listens on port 443. If a check fails it offers `0`
and prints the fix. Typing `443` anyway still sets it, and the dashboard starts
once the tailnet is ready.

## Limits

- A tailnet login admits nobody new, and names a device owner, not a person.
- A server without tailscaled, or reached through an edge, has no
  server-hosted dashboard.
- Any other tunnel that gets a TCP port to the server carries a signed-in
  device, and only a link by server id with `--addr` finds it.

Next: [Edge](edge.md).
