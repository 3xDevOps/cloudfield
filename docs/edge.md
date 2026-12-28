# Edge remote access

An **edge** is a relay with GitHub sign-in: members sign in through it, and
the server and the client both dial out to it, so a laptop reaches a server
with no Tailscale and no open router port. The project runs one at
`https://edge.cloudfield.ai`, and `cloudfield-edge` runs your own. A server still
enrolled at its former address,
`https://edge.cloudfield.ai`, keeps working there (as of 2026-11-26)
([Moving to another address of the edge](#moving-to-another-address-of-the-edge)).

- [Using an edge](#using-an-edge) is for members and server administrators.
- [Running your own edge](#running-your-own-edge) is for operators.

Other ways to reach a server are in [networking.md](networking.md).

## Using an edge

### How it works

```mermaid
flowchart LR
    C[Client] -->|dials out| E[Edge]
    S[Server] -->|dials out| E
    C -.-|"SSH, end to end"| S
    G[GitHub] -->|who signed in| E
```

The edge splices the two outbound connections. SSH runs end to end between
client and server, so the edge cannot read it. The edge says who signed in; the
server alone decides what that person may do. A device's link to the
server's own address or tailnet name, within the device's
[lease](#device-lease), the tailnet logins of members from a
release that let tailnet logins join, and `cfd gui` keep working beside the
edge; nobody joins any other way.

An edge can list [regional relays](#regional-relays): hosts that carry a
connection in place of the edge when its server chose one. The edge still
signs people in, admits each connection and revokes it, and SSH still runs
end to end.

| Term | Meaning |
| --- | --- |
| Account | A person signed in to the edge with GitHub, identified by GitHub's numeric user id, never by login or email |
| Device | One client install, with its own device key (not your `~/.ssh` key) and a device token from the edge |
| Server id | 26 characters derived from the server's SSH host key. Clients check the host key against it on every connection |
| Owner | The account that claimed the server at the edge |
| Invitation | A GitHub login or verified email that may join with a role, by signing in or with its join link. The link carries a secret the server checks and the edge never sees |

On the project's edge, `https://auth.cloudfield.ai` serves sign-in and the
Devices, Servers and Account pages, and `https://edge.cloudfield.ai` is the relay,
the name you configure clients and servers with. It serves the same accounts
and servers at its first pair, `https://auth.cloudfield.ai` and
`https://edge.cloudfield.ai`. A path asked for on the wrong host gets
`421 Misdirected Request`.

### Turning it on

`cloudfield-server setup` and `cloudfield-server install` turn on the
project edge on a new server: skip to [Checking the connection](#checking-the-connection).

On a server with the edge off, run these commands on the host to enable
the project edge. Restarting interrupts connections.

```sh
sudo cloudfield-server config set edge-url https://edge.cloudfield.ai &&
  sudo systemctl restart cloudfield-server
```

Check for a connected server before [signing in](#signing-in-and-linking).

```sh
sudo cloudfield-server edge status
```

Keep the server console
available if you decide to disable the relay. To turn it off, run
`sudo cloudfield-server config set edge-url ""`, then
`sudo systemctl restart cloudfield-server`.

Before it empties a set `edge-url`, `config set` prints what ends and how to
come back:

```
without an edge nothing vouches for this server's devices, so their direct and tailnet access ends within 24 hours of each one's last connection through the edge; tailnet logins and the server's console keep working
to come back, run:
  sudo cfd-server config set edge-url https://edge.cloudfield.ai
  sudo systemctl restart cloudfield-server
```

`edge leave` prints the same before it asks the edge, with a third line,
`sudo cfd-server edge claim-code --admin <member id>`, because leaving
forgets the server's owner. Both add `--config <file>` when you named a
config file other than the default.

Where `cfd-server` is not found, type `cloudfield-server`, the same command
([Old names](install.md#old-names)). The server honours `HTTPS_PROXY` from
`/etc/cloudfield/cloudfield-server.env`.

Every member signs in with GitHub through the edge, and an invited account
reaches the server from every device it signs in on ([Access
policy](#access-policy)). A config file that still sets the retired
`edge-access` key starts the server, which names the key as ignored.

The server pins the edge's signing key on first connection, so a new host name
for the same edge keeps the pin and the owner. An edge with another key is
refused with `edge key changed` until you run `sudo cfd-server edge trust`.
To move to another edge:

1. Confirm that you have the new edge's address and published key before
   leaving the old one. On the server, `sudo cloudfield-server edge leave`
   drops the old enrollment and owner.
2. Set the replacement address with
   `sudo cloudfield-server config set edge-url https://<edge-host>`.
   Replace `<edge-host>` with the new relay host.
3. Run `sudo cloudfield-server edge trust`. Answer yes only if the key
   matches the one the new operator publishes.
4. Run `sudo systemctl restart cloudfield-server`. A super admin can then
   run `cloudfield edge connect` from a linked computer. From the server,
   use `sudo cloudfield-server edge claim-code --admin <member id>` with
   that admin's member ID.

Leaving an edge, or trusting a new key, after the edge or its key was
compromised does not undo what it admitted: every device it registered keeps
working on the direct and tailnet port until its [lease](#device-lease) runs
out. Review them with `sudo cfd-server
device review`, which shows when each was first seen, and revoke those first
seen since the compromise could have begun.

### Moving to another address of the edge

The project's edge answers at `https://edge.cloudfield.ai`, which new setups
use, and at `https://edge.cloudfield.ai`. Updates never change `edge-url` in
`/etc/cloudfield/server.conf`, and `cfd-server setup` keeps it, so a server set
up at `https://edge.cloudfield.ai` stays there, with its links, connectors and
join links. To move it, at a quiet time:

1. Check where the server reads its edge from. `edge-url` comes only from
   the config file or a flag on `ExecStart`:

   ```sh
   systemctl cat cloudfield-server | grep ExecStart
   grep edge-url /etc/cloudfield/server.conf
   sudo cfd-server edge status
   ```

   Expect `ExecStart=/usr/local/bin/cloudfield-server serve --config
   /etc/cloudfield/server.conf` with no `--edge-url`, `edge-url =
   https://edge.cloudfield.ai`, and a status that exits 0 with
   `edge        https://edge.cloudfield.ai`, `connection  connected since
   <time>; the edge last answered <n>s ago` and `edge key    SHA256:<fingerprint>`.
   `curl -fsS -H 'Cloudfield-Edge-Version: 6' https://edge.cloudfield.ai/v1/edge`
   shows the same fingerprint.
2. Move. The server keeps running:

   ```sh
   sudo cfd-server edge move https://edge.cloudfield.ai
   ```

   ```
   enrolled at https://edge.cloudfield.ai, an address of the same edge (edge key SHA256:<fingerprint>, still pinned); the edge announces https://edge.cloudfield.ai too, so links and connectors made there keep working
   /etc/cloudfield/server.conf: edge-url = https://edge.cloudfield.ai (was https://edge.cloudfield.ai)
   apply it with:
     sudo systemctl restart cloudfield-server
   to move back:
     sudo cloudfield-server edge move https://edge.cloudfield.ai
   ```

   A server names the unit `cloudfield-server` in its restart lines where
   systemd resolves that name, and `cloudfield-server` where it does not and in
   an older release, such as v0.10.0; both restart the same unit.

   A refusal prints one line from the table below, exits 1 and writes
   nothing. Each of the two enrollments replaces the running server's
   control connection at the edge; the server dials again within 1 to 3
   seconds. Relayed connections already open stay open; a new one in that
   gap can fail with `server is not connected to the edge`. A status run in
   those seconds can say `disconnected since <time>: the edge closed the
   control connection (status 1000): replaced by a newer connection of this
   server`. For a claimed server the edge records
   as signing ([Checking the connection](#checking-the-connection)), each
   enrollment instead closes at the `ready`, before the edge counts it: the
   running server's connection stays, and new relayed connections fail only
   during the restart in step 3.
3. Apply it. The restart ends every relayed connection, and new ones fail
   until the server is back:

   ```sh
   sudo systemctl restart cloudfield-server
   ```

4. Check with `sudo cfd-server edge status`: it exits 0, prints
   `edge        https://edge.cloudfield.ai`, the connector URLs under
   `https://edge.cloudfield.ai/mcp`, the same `edge key` and `owner`, and
   `connection  connected since <time>; ...`, with no `running` line.

To move back, run the `to move back` line, then restart.

What each person redoes afterwards:

- Owner: nothing.
- Member with a CLI link: nothing.
- Member on the Android app: nothing.
- Member on the desktop app: nothing.
- Someone holding an unused join link: nothing; it works until it expires.
- Remote MCP connector user: nothing. A connector registered at the
  old address keeps working (as of 2026-11-26), and new ones are added at the
  new address ([connectors.md](connectors.md#prerequisites)).

Grants name the address the server is enrolled at and are checked whichever
address the client used, and connector tokens are checked against the address
the request came in on, which the edge still announces. Device tokens are
stored per address, though, and join links, claim codes and connector URLs
the server issues after the move name the new address. A member whose
machine holds a token only for the old address gets `not signed in to
edge.cloudfield.ai; run: cloudfield login --edge https://edge.cloudfield.ai` from
such a link, and runs that once.

`edge move <address>` works for any edge that serves
[more than one address pair](#more-than-one-address-pair). It enrolls at the
current address, then at the new one, and writes `edge-url` only when every
check passes; otherwise it prints the refusal and leaves `edge-url` unchanged.
An enrollment that proves the edge key can still record the first such proof,
`signs.json` ([Checking the connection](#checking-the-connection)). Each enrollment replaces the running server's control connection at
the edge, which the server dials again within seconds, and states the
server's access policy, so the edge's record of the server stays as it was.
For a claimed server the edge records as signing, an enrollment closes at the
`ready` and the edge does not count it, so the running server's connection
stays. Either way, only the restart that applies the move ends relayed
connections.

| Check | Refusal |
| --- | --- |
| The address is another one | `edge-url already is <url>` |
| The server has pinned its edge's key | `no edge key is pinned for <url> yet, so nothing shows that <address> is the same edge; start the server, let it connect once, and run edge move again` |
| The edge speaks edge protocol 6 or later | `<url> speaks edge protocol <n>; a server moved to <address> would accept connector tokens only for that address, so connectors registered at <url> would stop working. Moving needs edge protocol 6 or later: the edge's operator upgrades it` |
| The edge announces both addresses | `the edge at <url> announces the relay addresses <list>; moving needs both <url> and <address> among them: the edge's operator adds the address first` |
| The new address presents the pinned key | `<address> presents edge key <fingerprint>, but this server pinned <fingerprint> for its edge at <url>, which announced it: another edge answers there. edge move only changes the address of one edge; changing edges is in docs/edge.md#turning-it-on` |
| Neither enrollment's notices name the new address retiring or retired | `the edge says, signed with the pinned key, that <address> is retiring on <date>; move there instead: sudo cloudfield-server edge move <replacement>`, or `... that <address> is retired; ...`, or, when the replacement is `<url>`, `the edge says, signed with the pinned key, that <address> is retiring on <date> and names <url>, where this server already is; edge-url was not changed` |
| The pinned key stays the same while it runs | `the pinned edge key changed from <fingerprint> while this ran; edge-url was not changed, run it again` |
| After a `410` at `<url>`: the new address signs that `<url>` is retired | `dial <url>/v1/server/control: 410 Gone: <text>; the edge at <address> sends no notice signed with the pinned key that <url> is retired, and a refusal alone does not show it, so edge-url was not changed. If <url> no longer answers for this edge: ...` and the manual steps below |
| After a `410`: the notice names the new address | `the edge at <address> says, signed with the pinned key, that <url> is retired in favour of <replacement>; move there instead: sudo cloudfield-server edge move <replacement>` |
| After a `410`: the new address speaks edge protocol 6 or later | `<address> speaks edge protocol <n>; moving needs edge protocol 6 or later: the edge's operator upgrades it` |
| After a `410`: the new address announces itself | `the edge at <address> announces the relay addresses <list>; moving needs <address> among them: the edge's operator adds the address first` |

No flag skips a check: below protocol 6, or without the old address announced,
a moved server accepts connector tokens only for its new address, and every
connector registered at the old one stops working.

An edge key is public, so the key check catches a wrong address, not an
impostor that copies the key. The new address's TLS certificate is what
authenticates it, as for the address the server first enrolled at. After the
move the pin still refuses any other key there until an operator runs
`edge trust`.

After the move:

- The edge key stays pinned and the owner stays: the server keeps both per edge
  key, not per address.
- `cfd-server edge status` names the new address and the connector URLs at
  it. Until the restart it also prints `running     the running server is at
  <old address>; restart to apply edge-url: sudo systemctl restart cloudfield-server`.
- Connectors registered at the old address keep working while the edge
  announces it. New ones are added at the new address
  ([connectors.md](connectors.md#prerequisites)).
- CLI and device links, join links and claim codes made at the old address keep
  working: the edge relays a client at either address to a server enrolled at
  either.
- A server binary put back to a release below edge protocol 6 enrolls at the
  new address, but accepts connector tokens only for it, so connectors
  registered at the old address fail until the server is updated or moved back.

A client keeps the address it already uses, before and after a server moves.
Without `--edge`, `cfd login`, `logout`, `servers`, `link --claim` and the
dashboard's edge verbs use the one edge the machine is signed in to; with
several, the project's edge at an address it holds a token for, the new one
first; with none, the project's edge at an address a saved link names, the new
one first; else `https://edge.cloudfield.ai`. So a client set up at
`https://edge.cloudfield.ai` signs in there again after updating, and its links
keep finding their token.

#### From a retiring or a retired address

When the edge's operator marks the server's address
[retiring](#retiring-an-address-pair), the server reads it from the notice the
pinned edge key signs in each `ready`, and:

- logs at each connection `edge: <old> is retiring on <date>; move this server
  with: sudo cloudfield-server edge move <new> (with the service's --config
  <file>, if it has one) if edge-url there still names <old>`;
- `edge status` prints `retiring    <old> is retiring on <date>; move this
  server with: sudo cloudfield-server edge move <new>`, with `--config <file>`
  when it read another config file, unless a `running` row says the server runs,
  or last dialed, at another address. A stored notice that would not pass in a
  `ready` is no notice. A notice that came with the connection
  that pinned the edge key ends with `(the edge sent this with the connection
  that pinned its key, so it is trusted on first use and shown only)`. A
  notices file it cannot read prints `notices     unreadable, so none is
  shown: <error>` instead, and the dashboard shows no notice;
- Settings › Remote access and Needs you show super admins the same with the
  commands to run on the server's host; other members see the notice without
  them.

Without a date, `on <date>` is left out. Move with the steps above. A move off
a retiring address prints no `to move back` line: `edge move` refuses the way
back.

A retired address answers the control path with `410 Gone`. The server keeps
retrying, and `edge status` exits 3 with `connection  disconnected since
<time>: dial <old>/v1/server/control: 410 Gone: <text>`, each control or
line-separator character shown as `?`, and still prints the `retiring` row from
the notice stored before. `sudo cfd-server edge move <new>` then skips the
old address. It moves only when the new address's own `ready` in this run,
verified against the pinned key and the nonce of that enrollment, carries a
`retired` notice for the old address that names `<new>`. A `410`, its text or a
stored notice moves nothing: whoever holds the old host name can answer `410`.
It prints no way back, since nothing made at the old address works any more:

```
enrolled at <new>, an address of the same edge (edge key SHA256:<fingerprint>, still pinned); the edge says <old> is retired
/etc/cloudfield/server.conf: edge-url = <new> (was <old>)
apply it with:
  sudo systemctl restart cloudfield-server
```

Until the restart `edge status` prints `running     the server last dialed
<old>; restart to apply edge-url: sudo systemctl restart cloudfield-server`. Settings
› Remote access and Needs you read the config file's `edge-url` again and, while
it names another address than the running one, show super admins only the
restart command and other members that a restart is pending. When the
stored notices say the address `edge-url` now names is itself retiring or
retired, whatever they say of the running address, a restart would land on a
leaving address: `edge status` prints
`running     the running server is at <old>; edge-url names <new>, but <new>
is retired; move this server with: sudo cloudfield-server edge move <next>,
then sudo systemctl restart cloudfield-server` (with the first-use note when the
notice came on first use), Settings and Needs you give super
admins the same two commands, and other members read that the configured
address is itself leaving.

All of this assumes `edge-url` comes from the config file, not a flag on
`ExecStart`; check that first, as in step 1 of
[Moving to another address of the edge](#moving-to-another-address-of-the-edge).

`edge move` holds the pin file open from its start. Each enrollment, and the
write of `edge-url`, needs that same pin file still in place, so a key pinned
meanwhile refuses the move even when it is the same key again. Before the
first enrollment it refuses when `--edge-url` or `--data-dir` overrode the
config file, so a refused move never touches the running server's connection.
Right before the write it reads the file again and refuses when its `edge-url`
or `data-dir` changed since the start; another process that rewrites the file
in the instant between that read and the write is not detected, as for `config
set`. It prints `enrolled at ...` only after the write. An older binary's `edge trust`
writes the pin without the state lock, so a pin it writes between that check
and the write is outside this guarantee.

With no key pinned, after a `410` without a signed `retired` notice, or when
no connection to the old address could be made (an unknown host name, a host
that cannot be reached, a refused connection, or no handshake within 10
seconds), it leaves `edge-url` unchanged and its refusal ends with the manual
steps. After a `410` the new address's enrollment can still record the first
key proof, as above. The steps: `If
<old> no longer answers for this edge: confirm <new> and the edge key's
fingerprint with whoever runs the edge, then run sudo cloudfield-server config
set edge-url <new> and sudo systemctl restart cloudfield-server`, with `--config
<file>` when it read another config file. With no key pinned, `sudo
cloudfield-server edge trust` comes before the restart, so the key pinned is
the one whose fingerprint was confirmed. A refusal whose status arrived counts
as an answer, and a TLS or protocol failure at the old address gets no manual
steps. Setting `edge-url` keeps a pinned key, so the server still refuses
another key at `<new>`.

### Server id and claiming

The server id comes from `<data-dir>/ssh/host_ed25519_key`. Back that file up: a
new host key is a new server that must be claimed and linked again.

Until an account claims it, the edge relays nothing for a server except claim
connections. Setup ends with a claim link,
`cloudfield://claim?edge=...&server=<server id>#<secret>`, and the claim code
`<server id>-<secret>`, valid for 30 minutes and 5 attempts. `sudo cfd-server
edge claim-code` prints a new one, with its expiry as `valid for 30 min, until
2026-10-25 15:04 UTC`, and says when it replaces an earlier code that still
worked, which then stops working. It is refused while the server has an owner,
and without `--admin` while it has members.

1. Start the server: `sudo systemctl daemon-reload && sudo systemctl enable
   --now cloudfield-server`.
2. On your computer, open the claim link (the desktop app's sign-in screen
   also takes it pasted into **Have a link to a server?**), or run `cfd link --claim '<claim link>'` (`cloudfield`
   on Windows, where `cloudfield.cmd` splits a link at its `&`). The claim
   link names its edge, so `--edge` is not needed; `cfd link --claim <code>`
   takes the bare code and claims through `--edge`, else the one edge you are
   signed in to.

The claiming account becomes the owner and the super admin. A claim from a
device signed in as another account is refused with `this device claims
as github account <subject>, but the edge signed the connection in as github
account <login>; the claim was not attempted`.

The edge takes a claim only while the server's control connection signs its
messages (`sign_frames`, [Checking the connection](#checking-the-connection)).
It waits for that connection's first message until the 10 seconds it gives an
enrollment run out, then refuses a connection whose messages are not signed
before the claim code reaches the server, so no attempt is spent:

```
claim server <server id>: <edge> refused: this server does not sign its control messages to the edge (sign_frames), which a claim through the edge needs; update the server to a release that has it, then claim again (HTTP 403)
```

A connection that sent no message by then is refused with `the server sent no
control message within 10 seconds of connecting to the edge; claim again` (HTTP
503). When the server reconnects during the wait, or before the claim reaches
it, the edge waits for the new connection's first message the same way.

A server whose host key is DSA, which signs nothing, is refused with `this
server's host key is DSA, which never signs control messages to the edge
(sign_frames), which a claim through the edge needs; the server needs a host key
of another type`. A server claimed before keeps working on such a connection:
members connect and its directory is stored. The edge records no ownership
report from it: a claim report closes the control connection with `ownership
report refused: control messages not signed (sign_frames); update the server`
(`ownership report refused: DSA host key signs no control messages
(sign_frames); use another key type` for a DSA key); a claim the server asks
the edge to confirm, and an admin transfer, are answered with `ownership report
refused: <text above>` and the owner kept; and a report that it has no owner
keeps the owner and logs a warning, `relay: kept the owner of a server that
reported itself ownerless: the edge records an ownership change only from
signed control messages`, with the server id and the text above.

The edge removes a claimed server at its request (`cfd-server edge
leave`) only over a connection whose control messages are signed. On any other
connection it keeps the server and its owner, logs `relay: kept a server that
asked to leave: the edge removes a server at its request only on a connection
whose control messages are signed` with the server id and the reason, and
closes the connection with status 1008 and `leave refused: control messages
not signed (sign_frames)` (`leave refused: DSA host key signs no control
messages (sign_frames)` for a DSA key). `edge leave` waits up to 15 seconds
for that answer. On a refusal it prints the edge's reason and the ways to
remove the server, and changes neither `edge-url` nor the owner:

```
edgeagent: leave https://<edge-host>: the edge kept this server: the edge closed the control connection (status 1008): leave refused: DSA host key signs no control messages (sign_frames)
edge-url is unchanged: the edge removes a server at its request only over a connection whose control messages are signed (sign_frames). To remove it, its owner presses Remove on the edge's Servers page, or the edge's operator runs `cloudfield-edge servers remove <server id>`
to stop using the edge without telling it, run:
  cloudfield-server config set edge-url ""
```

The owner's **Remove** on the Servers page
(`https://auth.cloudfield.ai/servers` on the project's edge) works while the
server is offline; `servers remove` is in [Operator
commands](#operator-commands).

`edge leave` reads the edge's answer from how it closes the connection. It
counts the server as removed when the edge closes with status 1000 and any
reason except `replaced by a newer connection of this server` (the server
connected again while the leave waited) or one that starts `relay: forget
server` (the edge could not delete its record). An edge that shuts down while
the leave waits also closes with 1000 (`edge is shutting down`) and may keep
the server; the edge's Servers page shows whether it is still listed. The edge
had already removed the server when it closes
with status 1008 and `server is no longer enrolled at this edge`. In both cases
`edge leave` forgets the owner, empties `edge-url` and prints `left <url>`
after its warning ([Turning it on](#turning-it-on)), followed in the
second by `the edge no longer lists this server`. Any other close kept the server: `edge leave`
prints the edge's reason followed by `edge-url is unchanged`, and changes
neither `edge-url` nor the owner. An edge that does not answer within 15
seconds gets the leave as before: `edge leave` forgets the owner, empties
`edge-url` and prints, after the `left <url>` line:

```
the edge did not answer within 15s, so it may still list this server; its owner can remove it with Remove on the edge's Servers page
```

On a server that already has members (its first super admin joined over the
tailnet, or by SSH key, in a release that allowed it), a super admin claims it under **Settings → Remote access → Connect
my GitHub account**, or from a linked terminal:

```sh
cfd login --edge <edge url>   # if this machine is not signed in there
cfd edge connect
```

This binds your GitHub account to your own member, changes no role, and adds the
edge to the current link. If the server already has an owner it prints `this
server is already connected to <edge url> as github <login>` and changes
nothing. Any other claim on a server with members is refused with `server is
already claimed`. `cfd link --claim` adds `; link it with: cloudfield link
<server id>`, which is also the answer when you run a claim again after it
succeeded. Until the edge has recorded the server, `cfd invite
--github|--email`, the Invite dialog and `cfd member link` are refused with
`the edge has not recorded this server yet ... connect your GitHub account
first`. If the edge cannot record a claim, `sudo cfd-server edge status`
shows `ownership report refused: <reason>`. A claim while the server is not
connected to the edge is refused by the edge with `server is not connected to
the edge` and spends no attempt. A claim already open is served by the control
connection enrolled when the server admits the account, which may have
replaced the one the claim arrived on. If none is enrolled then, the claim is
refused before anyone is admitted, with ``the claim failed on the server: the
server is not connected to <edge url>; retry once `cloudfield-server edge
status` shows it connected``. When the server finds no connection before it
removes an `--admin` code, or for any other code, the claim spends one of the
code's attempts and a retry uses the same code. When it finds none only after
removing an `--admin` code, the error adds ``this code is used, so get a new
one with `sudo cloudfield-server edge claim-code --admin <member id>` `` with
the member the code named, and a retry needs that new code. The
server destroys the code before it records the owner, so a server stopped in
between keeps neither. The claiming account is then already an admin, except
with a code from `claim-code --admin` (below), where a stop before the bind
leaves it unbound. If `edge status` then shows no owner, run `sudo
cfd-server edge claim-code --admin <member id>` with the id of the
existing admin member: the one the claiming account became, or the one the
`--admin` code named. Without `--admin` the command refuses and lists the
admins.

When the claim's connection ends before the server answers (EOF, a reset, an
edge that stops and closes it with `server is not connected to the edge`, or
no answer within the client's 20 second handshake limit), `cfd link
--claim` (and the dashboard's claim form) prints that error, then `The claim
was not confirmed. Claim again with the same code; if the claim code is
refused, get a new one with sudo cloudfield-server edge claim-code.` The server spends the code when it reports
the claim to the edge, before the edge has stored it, so the next run shows
which case you are in:

- It succeeds: the server never stored an owner, and the code still had
  attempts left.
- `server is not connected to the edge`: the server has not reconnected to the
  edge yet. Wait a few seconds and run it again.
- `server is already claimed; link it with: cloudfield link <server id>`: the
  claim was stored. Run `cfd link <server id>`.
- `claim code is wrong`, `claim code expired` or `claim code has no attempts
  left`: the code is spent, or the edge never stored the claim and the server
  dropped the owner when it reconnected. Run `sudo cfd-server edge
  claim-code` and claim with the new code; once the failed claim made you a
  member, it refuses without `--admin <member id>` and lists the admins.
- `cfd link <server id>` is then refused with `server is connected to
  the edge but not claimed`: the edge and the server disagree about the owner.
  Run `sudo systemctl restart cloudfield-server`, which reconnects the server and
  leaves it without an owner on both sides, then claim with a code from `sudo
  cfd-server edge claim-code --admin <member id>`.

### A server a program made

A program that creates servers for people, such as an operator's
provisioning tool, cannot read a claim code off a console. Such a server
takes its first owner from two things that must agree:

- the edge's record of the server, written before the server first connects
  and naming the owner's account ([`servers provision`](#operator-commands));
- an owner statement, a document the operator's identity key signed, in the
  server's provisioning file.

Either one alone makes nobody an owner. They agree when they name the same
server id and account: the edge's record keeps those two and nothing else of
the order it was made from. A record an ordinary claim made is not such a
record, and a claim never becomes the owner of one.

The server has no claim codes: `sudo cfd-server edge claim-code` answers `this
server takes its owner from the owner statement in <file>`, and a claim that
reaches it is refused with `this server takes its owner from its provisioning
file, not from a claim code`.

A statement is good once. The server records the statement it uses before it
makes the account its first member, and takes no first owner again once that
owner is recorded, also after the owner gives the server to someone else or
removes it at the edge. `edge status` then shows `owner  none; the server took
its first owner from owner statement <id>, and a statement is good once`, and
the server tells the edge it has no owner.

The keys for assigning the first owner use Ed25519. The anchor is the root key's
public half; the root key signs only key certificates. A key certificate names
the identity key. The identity key signs owner statements. The edge and the
server hold public keys only.

The steps, in this order, inside the statement's 10 minutes:

1. The account that will own the server signs in at the edge once
   (`cfd login --edge <edge url>`, or the sign-in page).
2. On the new server, before it starts, read its id. With `edge-url` set this
   creates the host key if there is none, and exits 3 because the server is
   not connected yet:

   ```sh
   sudo cfd-server edge status | grep 'server id'
   ```

3. Sign an owner statement for that server id and account, and write the
   provisioning file (format below) on the server, owned by root or the
   server's user, mode 0600. Point the server at it:

   ```sh
   sudo cfd-server config set provisioning-file /etc/cloudfield/provision.json
   ```

4. Copy the file to the edge's host, owned by the edge's user (`cloudfield-edge`),
   mode 0600, and record the server from it as that user:

   ```sh
   sudo -u cloudfield-edge cloudfield-edge servers provision --anchor <anchor> provision.json
   ```

   It prints `server <server id> is recorded as claimed by github:<user id>
   (owner statement <id>)`. The owner's Servers page at the edge shows a
   server recorded this way as `runs on Cloudfield's hardware`, whoever
   operates the edge.
5. Start the server: `sudo systemctl enable --now cloudfield-server`.

Check it on the server:

```sh
sudo cfd-server edge status
```

`owner` names the account. That account is the server's first member and its
super admin, and reaches it from any device signed in at that edge: `cfd link
<server id> --edge <edge url>`.

Before the server first connects, and while it is disconnected, `owner` reads
`none; the server takes it from the owner statement in provisioning-file when
it connects to the edge`.

When the statement is not taken, the server has no owner, the edge keeps its
record, and `edge status` shows the reason on the `owner` line. Except in the
row that says so, the server has no member either:

| `edge status` shows `owner  none; the owner statement in provisioning-file was not taken:` and | Cause | Fix |
| --- | --- | --- |
| `owner statement <id> names github account <a>, but the edge records github account <b> as this server's owner` | The statement and the edge's record name different accounts | Find which is wrong. A wrong record: `cloudfield-edge servers remove <server id>`, then provision it again |
| `<edge> has no claimed record of server <server id>` | The server connected before step 4, or the record was removed | Run step 4 |
| `outside its validity window: owner statement <id> expired at ...` | More than 10 minutes passed since the statement was signed | Sign a new statement and write the file again |
| `sshd: owner statement <id>: store: first owner claim outside the statement interval` | With `operator-first-owner` enabled, the server tried to record the claim before `issued_at` or at or after `not_after` | Synchronize the server and issuer clocks. If early, wait until `issued_at`. If expired, repeat step 3 for the same server and account. Then restart the server |
| `issued for another scope: owner statement is for server <x>, this server is <y>` | The statement was signed for another server id | Sign it for the id step 2 printed |
| `signature is not from the expected key: ...` | The statement or a certificate was not signed by the key the file's anchor leads to | Write the file with the operator's own certificates |
| `the server already has members; an owner statement sets only a first owner` | The server had members before it used a statement | Nothing: a statement never adds a second owner |
| `<edge> named no owner for server <server id>` | The record came from a claim, has no owner, or names a blocked account. Older edges also omit the owner | Check `cloudfield-edge accounts list` first. If the block is intentional, leave it in place. Otherwise lift it with `cloudfield-edge accounts unblock github:<user id>`. For a claim or an ownerless record, remove the record and repeat step 4. Update an older edge |
| `owner statement <id> made github account <a> this server's first member, but the edge now records github account <b> as its owner` | The server stopped after it made `<a>` its first member, a super admin, and before it recorded the owner; the edge's record was replaced since | Remove the record and run step 4 with a new order for `<a>`. The server reads no statement to finish |

A server that stops after it made the first member and before it recorded the
owner finishes at its next connection, for that account only and with no new
statement. If recording the owner fails, the connection ends and `edge status`
shows the error on the `connection` line, not as a refused statement; the
account is already a member and a super admin.

After a fix, restart the server (`sudo systemctl restart cloudfield-server`): it
reads the file again each time it connects to the edge. A restart after the
owner was taken changes nothing.

The provisioning file is JSON. A reader ignores members it does not know.

```json
{
  "version": 1,
  "operator": "example-operator",
  "cell_id": "cell-1",
  "team_id": "tabcdefghijkl",
  "anchor": "<root public key, unpadded base64url>",
  "key_certificates": ["<signed key certificate>"],
  "owner_statement": "<signed owner statement>"
}
```

A signed document is `base64url(JSON) "." base64url(signature)`, unpadded, at
most 8192 bytes for a certificate or owner statement. The signature is
Ed25519 over the bytes `cloudfield-<kind>-v1`,
one zero byte, then the JSON exactly as sent. The JSON has its members in the
order below and no others, no white space, and times in UTC to the second
(`2026-12-18T06:00:00Z`). A document in any other form is refused: one with a
line break in its base64url, or a time written with another offset, such as
`+01:00`, among them. Clocks may differ by 30 seconds. With
[`operator-first-owner`](install.md#confirm-the-first-owner) enabled,
the server must record the first member at or after `issued_at` and before
`not_after` on its own clock. The 30-second tolerance does not apply to
that write.

| Kind | Signed by | Members, in order | Life |
| --- | --- | --- | --- |
| `key-certificate` | The root key | `version` (1), `operator`, `purpose` (`identity` or `limits`), `cell_id`, `seq` (from 1), `public_key`, `issued_at`, `not_after` | At most 90 days |
| `owner-statement` | The identity key | `version` (1), `operator`, `cell_id`, `team_id`, `server_id`, `owner` (`{"type":"account","provider":"github","subject":"<user id>"}`), `statement_id` (26 characters of a-z and 2-7), `issued_at`, `not_after` | At most 10 minutes |

Every certificate in the file must verify under the anchor. The identity
certificate with the highest `seq` gives the key the statement is checked
under. `operator` and `cell_id` must be the same in the file, the identity
certificate and the statement, and `team_id` in the file and the statement.
The first-owner check passes over a certificate of purpose `limits`, the key
that signs limits documents. Such a certificate may leave `cell_id` empty and
then holds in every cell of its operator. The file may carry a
`limits_document` member; the first-owner check does not read it.

#### Signed team limits

To set [team limits](install.md#operator-managed-servers) in the same
file, add a `limits_document` string and a root-signed certificate with
purpose `limits` and an empty `cell_id`. This key applies across cells.
Keep the identity certificate for the owner statement.

Sign the document as kind `limits` with the limits key. Its encoded size
can be up to 64 KiB. The document replaces the operator file's `limits`
for the same team. Local session settings and boot ceilings still apply.
Use this field order and omit quantities you do not limit.

```json
{"version":1,"min_reader":1,"operator":"example-operator","team_id":"tabcdefghijkl","seq":1,"issued_at":"2026-12-18T06:00:00Z","not_after":"2026-12-19T06:00:00Z","limits":{"awake_sessions":2,"vcpus":4,"memory_bytes":8589934592,"disk_bytes":68719476736}}
```

Use current UTC times at most 24 hours apart. To pause compute, append
`"hold":{"reason_code":"maintenance"}` after `limits`. To resume, issue
a higher `seq` without the hold. A local compute pause still applies.

Include the first document before starting the server. If the configured
file exists but the server cannot read or parse it, startup stops. Correct
the reported error and run `sudo systemctl restart cloudfield-server`. After
the server accepts limits, keep the file and its anchor in place.

To replace the document, increase `seq` and replace the file. The server
checks every 10 seconds.
To rotate the limits key, replace its certificate and sign the document
with the new key. Keep the same `seq` only for an identical payload.
The server checks the previous document with its original certificate
under the configured anchor, even if it was stopped during rotation.
Check `signed_seq` on the [operator socket](install.md#operator-managed-servers).
The server keeps the last accepted limits across restarts and reports
`stale` after expiry. If `unsupported` is true, upgrade the server to read
the new document. Existing sessions continue. New starts report
`operator limits require a newer server`.

### Checking the connection

`sudo cfd-server edge status` prints the edge, server id, the
[connector](#mcp-connectors) URL (the universal one while the server is connected
at edge protocol 3), the pinned edge key, whether its edge has proved it holds that key, the
owner and the connection. `connection` reads `connected since <time>`, `stale: ...` when the
server process is gone or the edge has not answered for 40 seconds, or `never
connected: ...` when the service has not started since `edge-url` was set. Then
run `sudo systemctl status cloudfield-server` and `sudo journalctl -u cloudfield-server -n
50 --no-pager`. A connected server can still be unreachable for a client: only a
connection opened through the edge tests the whole path.

Below the table it lists the members without a GitHub account, each with the
command that links them one. Those who can no longer sign in come first, such
as one who signed in by SSH key before GitHub sign-in, or by a tailnet login
while tailnet sign-in is off. Then, while tailnet sign-in is on, those who
sign in by a tailnet login alone, which a later release stops accepting. Last,
under `never admitted`, members a tailnet login left pending in an older
release that the upgrade kept because they own something; the link admits
them:

```
cannot sign in, with no GitHub account linked; link each one, which keeps their sessions:
  Kay (mem-rbekp4h6fx): sudo cloudfield-server member link mem-rbekp4h6fx --github <login>

sign in by a tailnet login alone, which a later release stops accepting; link each a GitHub account, or they run cloudfield member link --github <login> themselves:
  Tia (mem-3cb44b7t2k): sudo cloudfield-server member link mem-3cb44b7t2k --github <login>
```

`--show-server-public-key` adds the server's Ed25519 public key as the third
row, after `server id`. The value is the raw 32-byte key in base64url without
padding, 43 characters:

```sh
sudo cfd-server edge status --show-server-public-key
```

```
server public key  <43 characters>
```

The exit codes below stay the same. With a host key of another type the
command prints no table and exits 1:

```
--show-server-public-key needs an Ed25519 host key; this server's host key is ssh-dss
```

`edge status` exits 0 when `connection` reads `connected since <time>`, and 3
when the edge is on but the server is not connected (never connected, stale or
disconnected), so a script can wait on it:

```sh
timeout 300 sh -c 'until sudo cfd-server edge status >/dev/null; do sleep 5; done'
```

It exits 1 on any other error, such as the edge being off or the state being
unreadable because it ran without `sudo`:

```
the edge is off: edge-url is empty in /etc/cloudfield/server.conf; turn it on with:
  sudo cloudfield-server config set edge-url https://edge.cloudfield.ai
```

When the edge's key changed, the server keeps retrying and logs this. Run `edge
trust` only after the edge's operator confirms the new fingerprint:

```
edge key changed: pinned SHA256:<old>, edge presents SHA256:<new>; if the edge's operator rotated its key, or edge-url now names another edge, run `cloudfield-server edge trust`
```

The server has no owner under a key it was not claimed with, so it reports itself
ownerless as it reconnects. A super admin's **Connect my GitHub account**, or `edge
claim-code --admin <member id>`, gives it an owner again.

On each connection the edge proves it holds the pinned key: its `ready`, which
answers the server's `hello` after the edge's `challenge`, carries [notices](#retiring-an-address-pair) signed with that key for
this server, the address the server dialed and a fresh nonce the server drew.
The signature covers the notices and those three values. The server records the
first connection with that proof per pinned key in
`<data-dir>/edge/keys/sha256-<fingerprint>/signs.json`, and from then on refuses
a connection from that key without it, before it applies anything in the
`ready`: owner, state, relay addresses, notices. The same applies to `edge move`
and `edge leave`. `edge status` shows it on the `key proof` line:

```
key proof   first on 2026-11-30; a connection without it is refused
key proof   none recorded; a connection without it is accepted
key proof   unreadable: <error>; the server refuses every connection until edge trust removes it
```

An edge release that does not sign notices keeps working with servers it never
proved its key to. When an edge that has proved it stops, the server keeps
retrying, logs this, and `edge status` prints it after `disconnected since
<time>:`

```
the edge at https://<edge-host> presented the pinned key SHA256:<key> but did not prove on this connection that it holds it (edgeproto: the notices are not signed); it first proved it on <date>, and since then this server refuses a connection without the proof. Ask the edge's operator; if they rolled the edge back to a release that does not prove it, accept it with `sudo cloudfield-server edge trust` (with the service's --config <file>, if it has one)
```

A signature that does not verify reads `(edgeproto: the notices are not signed by
the edge key for this server, address and nonce)` instead. Run `edge trust` only
after the edge's operator confirms the rollback. For the key already pinned it
shows the date, or the error when `signs.json` cannot be read, asks for `yes`,
and removes `signs.json`. Pinning a key with `edge trust` removes that key's
record too, and the prompt says so when there is one. When the pin or the
record changes while it waits for `yes`, as when the running server pins the key
first, it refuses with `the pinned edge key or the record of its proof changed
since edge trust showed them; nothing changed, run it again`. A `signs.json`
without a time counts as unreadable. The next connection with the proof records
it again.

A backup of the data directory taken after the key was pinned but before the
first connection with the proof holds no `signs.json`. After restoring it, the
server accepts connections without the proof until the next one with it; check
the `key proof` line of `edge status`.

The server's `hello` also asks the edge to sign its control messages
(`sign_frames`). An edge that does sends its `ready` and every later message in
a signed envelope, numbered from 0, signed with its key for this server, the
address the server dialed, the nonce and the protocol of this connection. The
server verifies the `ready` under the key it names before it accepts or pins
that key, refuses one that does not verify, and records the first connection
with a signed `ready` in `signs.json` too. From then on it refuses a `ready`
from that key that is not signed, on the running connection, `edge move` and
`edge leave`, before it applies anything in it, and the `key proof` line reads:

```
key proof   first on 2026-11-30; control messages signed since 2026-12-04; a connection with unsigned ones is refused
```

The refusal, in the log and after `disconnected since <time>:`, names both ways
back:

```
the edge at https://<edge-host> presented the pinned key SHA256:<key> but did not sign its control messages on this connection (the ready is not signed); it has signed them since <date>, and since then this server refuses a connection without them. Ask the edge's operator; if they rolled the edge back, update it again or accept it with `sudo cloudfield-server edge trust` (with the service's --config <file>, if it has one)
```

A later message that is not signed, does not verify, or is not the next number
closes the control connection without applying it, and the server reconnects:
`closed the control connection: frame <n>: <reason>`. An edge that never signs
its control messages keeps working as before, and `edge trust` removes this
record with the rest of `signs.json`.

In the other direction, the edge's `ready` asks the server to sign its own
control messages (`sign_frames`). This release does: it signs every message
after the `ready` with its host key, the key its SSH server presents, numbered
from 0, for the address it dialed, the `challenge`'s nonce, the protocol and a
hash of the `challenge`, `hello` and `ready` of this connection. Its first
message goes right after the `ready`: `signing` once the server's start has
committed (below), else a `ping`. To an edge that does not ask, it sends every
message plain, as before. A server whose host key is DSA never signs: an
ssh-dss signature hashes with SHA-1, and the edge refuses a message signed with
one with `frame <n>: edgeproto: server messages are not signed with DSA host
keys ...`. Such a server sends every message plain, the edge never records it,
and `edge status` says so in one line; Cloudfield does not replace the key:

```
signing     this server's host key is DSA, so its messages to the edge are not signed; signing them needs an Ed25519, ECDSA or RSA host key, and Cloudfield does not change <data-dir>/ssh/host_ed25519_key
```

Once a connection's first message comes signed, a later message that
is not signed, does not verify, or is not the next number closes the control
connection without applying it, with status 1008 (policy violation) and the
close reason `frame <n>: <reason>`. A connection whose first message is plain
stays plain, as before.

The edge records the first signed `signing` message from a claimed server, by
which the server states that the start of its release has committed, as
`servers.signs_since` in `edge.db`; `servers list` shows `since <time>` or `no`
in its `SIGNS` column. A server that sends it while unclaimed is recorded with
its claim, and so is one that finds the server removed at the edge while the
connection lives, when it is claimed again on that connection. Each `signing`
checks the record as stored, so one that arrives after `servers
accept-unsigned` on a connection enrolled before it records again. A record
the edge cannot write, alone or with the claim, closes the control connection
with the close reason `<cause> (signing not recorded)`, where the cause is the
store's error without the context that names the server; the edge logs the
whole error. A claim the edge cannot write without a record closes it with
`ownership report refused: <cause>`. The server sends `signing` again on its
next connection. A claim writes the record only for a `signing` not recorded
yet on that connection.

From then on a connection from that server counts only once its first message
verifies, within the 10 seconds the edge gives an enrollment. Until then the edge
records nothing from its `hello` (name, access policy, address, release), keeps
the server's current connection, and sends nothing after the `ready`. A
connection whose first message is not signed is refused, and none of its
messages is applied: owner, ownerless, directory, claim or leave. The edge
logs:

```
relay: refused server <server id>: it has signed its control messages since <date> and sent them unsigned on this connection; if its operator rolled it back, it is accepted again once it is updated again, or after `cloudfield-edge servers accept-unsigned <server id>`
```

and the server, in its log and after `disconnected since <time>:`, from a
release below the one that signs:

```
control connection: failed to get reader: received close frame: status = StatusPolicyViolation and reason = "unsigned; signed since <date>: update the server again, or edge operator: accept-unsigned"
```

This release signs, so it is not refused this way; it shows any close reason
the edge gives as:

```
the edge closed the control connection (status 1008): unsigned; signed since <date>: update the server again, or edge operator: accept-unsigned
```

Two ways back, for a server rolled back below the release that signs:

1. Update the server again.
2. The edge's operator runs `cloudfield-edge servers accept-unsigned <server id>` (`cloudfield-edge` in the container image)
   ([Operator commands](#operator-commands)); the next connection is accepted.

Removing the server at the edge and claiming it again is no way back: the edge
takes a claim only from a server that signs ([Server id and
claiming](#server-id-and-claiming)).

On the project's edge at `https://edge.cloudfield.ai` a server's operator
cannot clear the record: only the edge's operator can. Without them, update the
server again. `sudo cfd-server edge
leave` on a refused server reports success, and the server forgets its owner,
but the edge refuses the leave and keeps the server; remove it at the edge too.

The edge holds no record until the `signing` message arrives, so that a server
whose update rolls back is not locked out. The server sends it once its start
has committed: at once on a start that is not an update's trial, and for a
trial when the new release has bound its SSH listener and recovered its runs,
the moment it would no longer roll back. It goes out as the first message of
every connection after that, and on the connection already open with the next
ping, at most 20 seconds after the commit. A trial that fails rolls back
without having sent it; the trial, up to three starts and the rollback, takes
at most 8 minutes, not counting time spent migrating the database. A start
whose swap record cannot be read is treated as a possible trial and sends no
`signing`. Until the record exists, and for a server that never sends
`signing`, the edge accepts a connection whose messages are not signed, as
before.

The server's update checks do not cover this: `cfd server update
--allow-downgrade` checks the release and the database schema, not whether the
release signs, so it installs a release below this one without a warning, and
the edge then refuses the server as above.

### Signing in and linking

On your computer, run the command below. Open the address it prints,
sign in with GitHub and enter the code. After sign-in, the second
command lists the servers you can reach.

```sh
cloudfield login && cloudfield servers
```

On the Cloudfield-operated edge, selecting **Sign in with GitHub** above the
notice means you agree to the [Terms of Service](https://cloudfield.ai/terms)
and [Acceptable Use Policy](https://cloudfield.ai/acceptable-use). The edge
records the agreement only after a successful GitHub sign-in. If you skipped
the notice or the version changed, review the terms separately when prompted.
You can still sign out or [delete your account](#deleting-an-account) without
agreeing. This does not affect independently operated edges or grant device
or connector access.

Stay signed in to link a server. To sign out later, `cloudfield logout`
revokes this device's token at the edge and deletes it here.

The address is the edge's **Enter a code** page. After you enter the code it
shows the same code, the device's name and key, and the address the sign-in
came from, marked **Not this browser's address** when it differs from yours;
choose **Confirm sign-in**, or **Deny** for a code you did not start.
`--edge <url>` takes the relay origin; without it commands use the one edge
this machine is signed in to, else the project's edge at the address this
machine already uses, else `https://edge.cloudfield.ai`
([Moving to another address of the edge](#moving-to-another-address-of-the-edge)). The device key `edge-device-key` and the token file
`edge-tokens.json` live in the client's config directory with mode 0600.
`cfd servers` shows the access policy each server announced to the edge:
`account` for every server of this release, `approved-devices` for an older one
that still has a person approve each device. The edge's server list
(`GET /v1/servers`) sets `"invited": true` on a server the account has not
joined where an open invitation that adds a new member names it: the account
joins that one by signing in. A server marks those invitations in the directory
it pushes (`join_by_sign_in`). `cfd servers` shows the mark as `yes` under
`INVITED` and prints the command that joins the server. An invitation that
links an account to an existing member, one whose login or email the server
has recorded on a GitHub account, or one from a server older than this
release, gets no mark, and joining by it needs the invitation's link. (The one
account the server recorded that login or email on still joins by signing in.)
An edge
older than this release marks no server: the app shows **Open** instead of
**Join**, and linking the server by its id still joins a server of this
release, which accepts the invitation itself. No order of edge, server and
client updates breaks a flow that works now; **Join** appears once the edge and
the server both run this release. An invitation matches only within 24 hours of
the account's last GitHub sign-in at the edge. When an older sign-in hides a
server an invitation would list, the list sets `"identity_stale": true`:
`cfd servers` and `cfd link --from-edge` then say to sign in again with
`cfd login`, and the app offers **Sign in again**.

`cfd login --json` is for a script or a coding agent that relays the code to
you: it opens no browser, prints one JSON line, then waits for you to confirm
and prints a second:

```
{"state":"pending","edge":"https://edge.cloudfield.ai","signin_origin":"https://auth.cloudfield.ai","user_code":"<code>","verification_uri":"https://auth.cloudfield.ai/device","expires_at":"<RFC 3339 time>"}
{"state":"signed_in",...,"account":{...},"device":{"id":"<device id>","label":"<label>","key":"<public key>"}}
```

The second line has `"state":"failed"` and `"error"` instead when the code is
refused or expires, and the command exits 1. The token is never printed.

Only a 26-character server id goes through the edge. Any other argument, such as
`my-server`, is an SSH address, which only links again a server this computer
already links there ([networking.md](networking.md#through-an-edge)). A link
pins the server id: every later connection, direct or through the edge, must
present a host key that derives it. Ways to link, safest first:

| Command | Where the id comes from | Who you trust |
| --- | --- | --- |
| `cfd link <join link>` | The invitation link an admin sent | The admin and the channel they used |
| `cfd link --claim <code>` | The claim link printed on the server's console | Whoever handed it to you |
| `cfd link <server id>` | The admin, from Settings → Remote access or `sudo cfd-server edge status` | The admin and the channel. The edge cannot substitute another server |
| `cfd link --from-edge <server id>` | `cfd servers`, which the edge supplies | The edge. One that lists a false id can send your first link to another server |

On a server `cfd servers` marks invited, `cfd link <server id>` and
`--from-edge` join it ([teams.md](teams.md#join-the-server)).

`--from-edge` shows the server's name, id, host key and policy, then asks `link
and pin this server? [y/N]`. Compare the host key with `sudo ssh-keygen -lf
/var/lib/cloudfield/ssh/host_ed25519_key` on the server. Without a terminal it needs
`--yes`. `--addr host:2222` tries a direct address first (3-second timeout) and
falls back to the edge. The direct path admits the device key within its
[lease](#device-lease).

`cfd link` points the repository's `cloudfield` remote at
`<server id>.edge.cloudfield.invalid` and sets `core.sshCommand` to `cloudfield
edge-ssh`, so `git push cloudfield` goes through the edge. It names the binary by
the same path as `cfd ssh-config` ([terminal.md](terminal.md)). A
value an earlier `cloudfield` or `cloudfield` binary wrote is replaced. If the
repository already sets a different `core.sshCommand`, it prints the line to
add instead.

A server older than this release may still hold a new device until a person
approves it. The client then fails with:

```
device "dana-laptop", signed in as github account dana, is waiting for approval: this server is older and still approves each device. Its admin updates it, or approves the device on the server with:
  sudo cloudfield-server device review
```

When the old server sent an approval code for `sudo cloudfield-server device
approve <code>`, the last line names that command instead.

#### Device lease

A device key the server registered when its account signed in through the
edge also works on the direct address and on the address the server
announces on its tailnet, for 24 hours after the edge last vouched for it:
its lease. Every connection of the device through the edge renews the lease,
the client's own fallback to the edge included, and so does a claim. A device
registered before an upgrade to a release with the lease has a full lease
from the upgrade. Past the lease the direct path refuses the device:

```
the edge has not vouched for device "laptop" in the last 24 hours (last at 2026-12-10T09:00:00Z), so this server admits it only through the edge until it connects through the edge again; to do that now, run: cloudfield link <server id>
```

The server checks the lease only after the client proves it holds the device
key, so a client offering only the public key learns nothing about it. A
server with no edge (`edge-url` empty when it started) refuses the device
the same way, with this text:

```
this server has no edge, so nothing can renew the lease of device "laptop", which the edge last vouched for at 2026-12-10T09:00:00Z, and the server refuses it on direct and tailnet connections; a member with a tailnet login still signs in by it, and the server's admin can turn the edge back on with: sudo cloudfield-server config set edge-url <url> && sudo systemctl restart cloudfield-server (after edge leave, also claim the server again with: sudo cloudfield-server edge claim-code --admin <member id>)
```

A link with `--addr` and an edge shows that refusal on stderr, after
`cloudfield: <address> refused this device's lease for direct connections:`,
then `cloudfield: reached server <server id> through <edge> instead, which
renews the lease`. Through the tailnet address the fallback is silent. A link
with an address and no edge fails with the refusal. An open direct or tailnet
connection closes within 3 seconds after its lease runs out, or later while
it is answering a request of its own that ends its sign-in
([Revoking access](#revoking-access)); connections
through the edge are not held to it. A sign-out or revocation at the edge
therefore ends a device's direct and tailnet access within 24 hours, and
`cfd device revoke <id>` on the server ends it at once.

#### When the address you signed in at is retiring

When an edge's operator marks the pair this machine signed in at retiring
([Retiring an address pair](#retiring-an-address-pair)), every answer from it
says so, and the CLI prints the notice once per command, on stderr, after the
command's own output and exit status:

```
cloudfield: https://<old relay host> says it is retiring on 2027-03-01 and that its new address is https://<new relay host>.
Sign in there with: cloudfield login --edge https://<new relay host>
The default link (server <server id>) still names https://<old relay host>.
The link "work" (server <server id>) still names https://<old relay host>.
The sync daemon's unit names https://<old relay host>.
Moving links and the sync daemon, and signing out of https://<old relay host>: https://github.com/3xDevOps/cloudfield/blob/main/docs/edge-retire.md#moving-a-device
```

The notice is the old address's own word; nothing authenticates it. The
`login` line appears only when this machine already knows the new address (it
holds a token there or a saved link names it; the built-in default edge counts
only when the old address is one of the project's hosted addresses) and holds no
token for exactly that address. For an address it does not know, the second
line is `Confirm that address with whoever runs the edge before you sign in
there.` The lines after it name each saved link and the sync daemon that still
use the old address. The CLI runs nothing, changes no configuration and leaves
stdout, `--json` output included, unchanged.

Once the pair is retired, every command there fails with the edge's text:
`<command>: <host> refused: <text> (HTTP 410)`, where `<host>` is the host the
request went to, the sign-in host for `cfd servers` and `cfd
logout`. `cfd logout --edge https://<old relay host>` then deletes the
token here, since the retired address never confirms a sign-out, and prints:

```
deleted the device token for <old relay host> here, but the edge did not confirm the sign-out: it answered that this address is retired and that its new address is https://<new relay host>.
Device <device id> may still be signed in; revoke it on https://<new sign-in host>/devices.
```

The second line names the Devices page of the sign-in origin this machine
recorded at the new address, or of the new address when it is known otherwise.
For an address it does not know, it says to ask whoever runs the edge for the
address of its Devices page. A `410` that names no replacement, or that comes
without the edge's protocol version header, keeps the token, as any other
refusal does.

In the desktop and Android apps, the sign-in screen shows the notice above
the server list as text, `<old relay host> says it is retiring[ on <date>] and
that its new address is <new>.`, followed by `You are already signed in at
<new>.` when this computer is, or else the line asking you to confirm the
address. The app fills in no address and starts no sign-in because of a notice;
sign in there yourself, with `cfd login --edge <new address>`. When a linked server is behind a retired
address, the connection error is titled `<old relay host> says it is retired`,
gives the `cloudfield login --edge <new address>` command and shows the edge's
refusal text.

`cfd login` sends the relay origin it signs in for with the device start
(`relay_origin`), so the edge can check that the request reached that origin's
own pair; an edge that does not know the field ignores it.

### Members, invitations and devices

Invitations, devices and removing access are in
[teams.md](teams.md#join-the-server). `cfd member identities <id>` lists the
GitHub accounts bound to a member.

#### Join page

An invitation's link is `https://<relay host>/join/<server id>/<invitation
id>#<secret>`. Opening it shows a page that opens the desktop app (**Open in
Cloudfield**, a `cloudfield://join` link) and offers the link to **Copy**,
for the app's **Have a link to a server?** field, or to run `cloudfield link <link>`. The secret is the link's fragment, which a browser
never sends, so no request to the edge carries it. There is no claim page, so
no claim secret passes through the edge. Until you join, the edge's Servers
page marks that server **Invited**, and, for an invitation the account joins by
signing in, says to open the app, sign in with GitHub and select **Join**. A
link whose server id or invitation id is
malformed gets a 404 page that says so.

### Access policy

A server admits a member's device when the member's GitHub account signs in
through the edge: an invited account from the first time it joins, then on
every device it signs in on, with its role. No person approves a device.
Every device is listed and revocable, and a member who loses every device
signs in on a new one.

The trade: whoever controls a member's GitHub account reaches the server as
that member, with that member's role, from a device of their own. So does
whoever controls the edge (its host, database or signing key), for every
member of every server on it.

Each server announces its policy to the edge in its `hello`: `account`. A
server older than this release may announce `approved-devices` and hold each
new device until a person approves it on that server; the edge only reports
the policy. The tailnet logins of members do not depend on the edge, and
`edge-url ""` leaves them working, though nobody new can join;
`sudo cfd-server device review` lists them.

Upgrading a server from a release that held each new device for approval
admits every device a member's account left waiting, including one an admin
left waiting on purpose: revoke those with `sudo cfd-server device review`. A
device that waited on an invitation is forgotten, and its account registers it
again when it joins. An open invitation whose device an admin denied is
revoked, so that account needs a new invitation.

#### What an attacker can do

| An attacker with | What they reach |
| --- | --- |
| A member's GitHub account | Signs in and lists the member's servers. Reaches every workspace the member reaches, with the member's role, from any device. If the member is a super admin, can invite accounts, change roles and transfer ownership. An admin's account can invite only into the workspaces that admin owns |
| The GitHub account an open invitation names, by login or verified email | Joins with the invited role by signing in, until the invitation is used, revoked or expires after 7 days. Whoever holds that login then joins: someone who took it over after a rename, or the stranger a mistyped login names. The server asks for the join link instead only when a member identity or device on it still records that login or email under another GitHub account; removing that member, or deleting their account at the edge, forgets the record. It also asks for the link from an account the server let go (its member removed, the account unlinked, or deleted at the edge) until that account joins by a link |
| An account an invitation links to an existing member | Refused without the join link: `<account> is invited to this server; open the invitation link the admin sent, or run: cloudfield link <link>` |
| A compromised edge or its signing key | Forges a grant for any member's account and reaches every server on the edge as that member. Joins through any open invitation that adds a member, with its role and workspaces |
| A stolen device key | Reaches the direct address until the device is revoked on the server or its [lease](#device-lease) runs out, 24 hours after it last connected through the edge. Through the edge it also needs the token or the edge |
| A stolen device token | Nothing: the server also requires the device key |

A compromised edge cannot read SSH, impersonate a server to a linked
client (the host key must derive the linked id), or take a claim (the code
travels inside SSH). It can learn who connects to which server and deny service,
and send a first `--from-edge` link to another server ([Signing in and
linking](#signing-in-and-linking)). It can accept any open invitation that adds
a member, at any time before it is used, revoked or expires, by signing a grant
for the account it names with a fresh confirmation and a GitHub user id of its
choice. On a server where a super admin signs in through the edge this adds
nothing, since a grant for that super admin already lets it invite and join
whoever it likes. Otherwise, for example when the super admin signs in by
tailnet and only a plain admin signs in through the edge, it gains the
role and workspaces of any open invitation, admin and super admin included.
The real invitee is then refused as not a member, and the device key the edge
registered also works on the direct port until it is revoked on the server.
It can serve a join page whose script reads an invitation's secret, then
accept that one invitation, a link to an existing member included. The
regional relay list
in `ready` is unsigned, so a compromised edge can have every server send
`GET /v1/relay`, without credentials, to up to 16 hosts of its choice every 10
minutes and after each enrollment, which the edge can force by closing the
control connection ([How a server chooses](#how-a-server-chooses)). A forged
account deletion removes access and gains none. [MCP connector](#mcp-connectors)
traffic is the exception to end to end encryption.

### Revoking access

| Action | Relayed connections | Direct connections with the device key |
| --- | --- | --- |
| `cfd member remove <id>`, `cfd device revoke <id>` | Closed at once | Closed at once |
| `cfd member unlink <member-id> github:<user id>` | Closed at once: the account's devices are revoked | Closed at once |
| Revoking in `sudo cfd-server device review` | Closed within 3 seconds, or as below while the connection's own request ends its sign-in | The same |
| `cfd logout`, or revoking on the edge's Devices page | Closed at once | Closed, and new ones refused, once the device's [lease](#device-lease) runs out: within 24 hours. Revoke it on the server to end them at once |
| Deleting the account ([Deleting an account](#deleting-an-account)) | Closed at once | Closed: each server removes the account's edge devices (when it next connects to the edge, if it is offline) |
| `cloudfield-edge accounts block` or `delete` by the edge's operator | Stay open until they end or the edge restarts | Closed within 24 hours, once the lease runs out; `delete` reaches each server sooner, at its next enrollment |

When you revoke the device, unlink the account or tailnet login, or remove
the member your own connection signed in with, or accept a merge that absorbs
that member, that connection closes right after the server writes its reply,
so the command still prints its result. If the reply is not written within 5
seconds of the server starting to record the change, the connection closes
then without it; a recorded change and its clean-up still finish. Until then
the server's periodic sign-in check does not close the connection; any other
close, such as revoking the device on the edge's Devices page, still closes it
at once.

A connection that a [regional relay](#regional-relays) carries is closed by
its server, on the edge's word, so the edge's rows above hold while the
server's control connection to the edge is up. A server cut off from the
edge and not from the relay closes those connections itself, at most about
90 seconds after the cut: up to 60 to notice a silent control connection and
30 more without the edge's list of the connections it holds. When the server
reconnects sooner, it closes at once the ones the edge no longer lists.

A revocation made on a server works without the edge. To end a device
completely, revoke it on both the edge and the server. A device token never
expires. A sign-in code lasts 10 minutes, an edge session 30 days after last use,
an invitation 7 days and a claim code 30 minutes. If the edge cannot be reached,
`cfd logout` keeps the token so you can retry. It never deletes the device key
or a link. With the token revoked, a link fails through the edge with `device
token revoked`, and its `--addr` path still works with the registered device key
until its [lease](#device-lease) runs out. Tailnet identities are unaffected.

### During an edge outage

- Servers keep running and reconnect on their own. Running work is untouched.
- Relayed connections drop: those the edge carries at once, and those a
  [regional relay](#regional-relays) carries when their server next reaches
  the edge, which then holds none of them, or about 90 seconds into an
  outage at the latest. A regional relay keeps no connection up without the
  edge. Links with `--addr`, tailnet members, `cfd gui` and the tailnet
  dashboard work as before. Nobody can sign in for the first time.
- A device keeps its direct and tailnet access until its
  [lease](#device-lease) runs out, 24 hours after its last connection
  through the edge. An outage longer than that locks out of those paths
  every device that has not connected through the edge since the outage
  began, until it does. Tailnet logins and the server's console are
  unaffected.
- Every revocation made on a server works.
- `cfd login`, `cfd servers`, `cfd logout` and account deletion fail with
  the edge's error.

A server reinstalled with a new data directory has a new host key and so a new
id. When the edge has no live registration for the linked id but sees other
servers of your account online, it lists them, and `cfd link --from-edge <id>`
links the new one.

### Recovering a GitHub account

Recovering a GitHub account ends the attacker's use of it for new sign-ins and
nothing else. Devices the attacker signed in keep their tokens, which do not
expire, and stay on every server until revoked.

1. Sign in on the edge's Devices page (`https://auth.cloudfield.ai/devices` on the
   project's edge) and revoke every device you do not recognize.
2. On each server, run `cfd device list` and `cfd device revoke
   <device-id>` for each unknown device. On the machine, `sudo cfd-server
   device review` shows each device with its account and first-seen time.
   Revoking a device also ends a claim code made on it.
3. Whatever the role, a sign-in alone lets the attacker link their own GitHub
   account to your member and add connectors that act as you. On each server,
   `cfd member identities <member-id>` (your id is in `cfd member list`) lists
   the accounts linked to you: run `cfd member unlink <member-id> github:<user
   id>` for each you did not link. `cfd invite list` also shows a link you did
   not make that nobody has opened yet: end it with `cfd invite revoke <id>`.
   `cfd mcp` lists your connectors: run `cfd mcp revoke <id>` for each you did
   not add.
4. If the account was an admin's or super admin's, check what they could have
   done: `cfd member list`, `cfd invite list`, and the tailnet logins
   `device review` lists. Revoke with `cfd invite revoke <id>` and `cfd member
   remove <id>`. A super admin's account could also have linked another
   GitHub account to any member with `cfd member link --member`; the audit
   history records each link. Invite codes from before GitHub sign-in admit
   nobody; delete the files they left with `sudo rm -rf /var/lib/cloudfield/invites`
   (put your `data-dir` in place of `/var/lib/cloudfield` if you set another).
5. If the account was linked to a member while someone else held it, remove the
   account without removing the member. Its devices are revoked, the
   connectors its sign-in authorized are deleted, and the member, role and
   tailnet identity stay:

   ```sh
   cfd member identities <member-id>
   cfd member unlink <member-id> github:<user id>
   ```

### Console recovery

An admin or super admin who reached the server only through the edge and lost that
account is restored on the machine. The server must have no owner, as after the owner
deletes their account:

```sh
sudo cfd-server edge claim-code --admin <member id>
```

This prints a claim link bound to that member. They open it signed in with
the account they now use, or runs `cfd link --claim <code>`. The server binds
the account to that member, admits the device and becomes owned by that
account. It creates no member and raises no role: a member who is not an admin is
refused (`is collaborator, not an admin; the claim was refused`), as is an account
bound to another member. Find the member id with `cfd member list`. The
code is used up right before the server binds the account, so a claim that is
refused or stops after that point needs a new code, and the claiming account
may not be bound to the member yet. Run `claim-code --admin` again with the
same member id; the person then claims with the new code as before.

On a server that has an owner, or for a member who is not an admin, such as
one who signed in by SSH key before GitHub sign-in, link the account to the
member instead: `sudo cfd-server member link <member id> --github <login>`
prints a join link that binds that login's account to the member when it
signs in through it ([teams.md](teams.md#link-or-merge-sign-ins)).

### Ownership and deleting an account

`cfd member transfer <member-id>` hands ownership at the edge to an admin or super
admin with a linked GitHub account. Only a super admin can run it. It fails with `ownership report refused: <reason>`
when the edge refuses or does not answer within 10 seconds, and the server keeps
its previous owner. It is refused while the server is not connected to the edge
or has no owner, or when the target has two linked accounts (remove one with
`cfd member unlink`). A transfer never creates a super admin or changes a role.

When the owner's identity leaves the server (the member was removed or the account
deleted), the server is **ownerless**. It stays enrolled and keeps relaying for
its members. Give it an owner with **Connect my GitHub account**, `cfd edge
connect` or [Console recovery](#console-recovery).

#### Deleting an account

Only the Account page deletes an account (`https://auth.cloudfield.ai/account` on
the project's edge). It lists the servers the account owns and belongs to, and
needs a GitHub sign-in in this browser from the last 5 minutes plus the account's
login typed back. Otherwise it is refused with `deleting an account needs a
sign-in in this browser from the last 5m0s: sign in again at <url>, then delete it
within 5m0s`. `cfd logout --delete-account` lists the same servers and where to
delete.

Transfer ownership of each server the account owns first. Deleting ends the
account's sign-ins and device tokens, and each server (when it next connects,
if it is offline) unlinks that GitHub account from its member, revokes the
devices it signed in and the connectors it authorized, and deletes the open
invitations that would add it as a new member. No server loses a member, role
or data, and a tailnet login or other GitHub account linked to the member
keeps working. Signing in again creates a new account at the edge, and each
of those servers lets it in again only through a link: the one `cfd member
link` prints, which keeps the member, or a new invitation's link, which
creates a new member.
Before deleting the only way a super admin reaches a server, make sure another super admin
exists or that they still have a tailnet login there from before GitHub sign-in.
Otherwise only the machine's administrator can restore them
([Console recovery](#console-recovery)).

### The dashboard

The edge serves no dashboard. A dashboard that reaches a server through an edge
is `cfd gui` on a computer, or the [Android app](install.md#android-app) in
Edge mode ([local-gateway.md](local-gateway.md)). The dashboard a server hosts
on its tailnet serves only members who joined by Tailscale login before GitHub
sign-in ([networking.md](networking.md#the-dashboard)).

### MCP connectors

A [supported MCP client](connectors.md#client-compatibility) can list,
launch, message or stop sessions as a member, subject to the permissions
they grant. The edge relays remote calls at two URLs. Both require the same
client checks, and the server authenticates every request:

- `https://<relay host>/mcp`, the universal URL every server on the edge
  shares. `cfd mcp` and `sudo cfd-server edge status` print it once the
  server and the edge both speak edge protocol 3 or later.
- `https://<relay host>/mcp/<server id>`, the server's own URL. Connectors
  added there keep working.

On the universal URL, each server prefixes the authorization codes and tokens
it mints with `<server id>.`. The edge forwards `/mcp` by the bearer token's
prefix and `/mcp/token` by the code's or refresh token's. It mints and stores
no token, and serves the OAuth metadata itself: issuer, resource and
authorization server are all `https://<relay host>/mcp`. `/mcp/authorize` sends
the browser to `https://<sign-in host>/connectors/choose`. That page lists the
signed-in account's servers, each that can take the connection with its own
form and **Continue** button, even when only one can. The form posts the
authorization request to `https://<relay host>/mcp/authorize` with an assertion
the edge signs with the key servers pin: the GitHub account, the server, the
client, its PKCE challenge and redirect URI, valid 5 minutes. No URL carries
the assertion, so no log, history or `Referer` does. The assertion replaces
the pairing code ([connectors.md](connectors.md#the-universal-url)).

The edge sets the cookie `__Host-cloudfield_edge_browser` on the relay host and
sends each `/mcp/authorize` request to the server with `Cloudfield-Edge-Browser`, a
hash of that cookie and the server id; it replaces any such header a client
sends and drops it on every other path. The server binds an assertion's nonce
to the first browser that brings it and refuses it from any other. The consent
form's POST carries the binding in its own `Cloudfield-Edge-Browser` header, so
only the same browser can post it, and posting it spends the nonce. Behind an
edge older than protocol 4, which passes a client's header through, the server
ignores the header. The server keeps nonces in memory, so it refuses an
assertion issued before it last started or in the 30 seconds after, the clock
skew it allows the edge; start the connection again. The cookie is `SameSite=None` because the consent page's
form posts from the opaque origin its sandbox gives it.

The server, not the edge, renders the consent page: only the server knows its
members, its policy and its pairing codes, and it signs the consent form, so
the edge never decides a grant. Every server shares the relay host, so on the
universal paths the edge forwards a server's `Location`, every value of it, only
to `https://<relay host>/mcp/authorize`, `chatgpt.com`, `claude.ai`, or Claude
Code's loopback callback (`http://localhost` or `http://127.0.0.1`, any port,
path `/callback`), never to a server's own `/mcp/<server id>` pages, which
have no form limit. Anything else becomes `502 the server sent the browser to
"<url>"; on https://<relay host>/mcp the edge sends it only to ...`. The edge
also adds `form-action https://<relay host> https://chatgpt.com
https://claude.ai http://localhost:*/callback http://127.0.0.1:*/callback` to
the sandbox policy, so no server's page can post a form elsewhere.

Edge protocol 4 brings the binding. Mixed versions behave as follows:

| Edge | Server | Universal sign-in |
| --- | --- | --- |
| 4 | 4 | Bound to the browser, as above |
| 3 | 4 | The edge hands off with the assertion in the URL, as protocol 3 did. The server accepts it while its edge speaks 3 and refuses it once the edge speaks 4 |
| 4 | 3 | **Choose a server** lists it as too old: `its cloudfield-server is too old for this URL; an admin runs sudo cloudfield-server update`. Connectors added before keep working, and `/mcp/<server id>` with a code works |

Update servers before their edge where one operator runs both. On a shared
edge, update the edge once its servers can follow; servers still at protocol
3 cannot take new universal connections until they update. Neither direction
needs a manual step, and `MinVersion` stays 1.

#### Reviewer account

An app directory's reviewer cannot sign in with GitHub, which emails a
password-only account a code on each new browser. With
`--reviewer-account-file`, the sign-in page a connector sign-in reaches
offers **Sign in with the reviewer account**, at
`https://<sign-in host>/connectors/reviewer`; without it that path answers
404. The file, which `cloudfield-edge reviewer` writes, holds one login, its
bcrypt password hash and one server id:

```json
{"login": "<random-login>", "password_hash": "$2a$10$...", "server_id": "<server id>"}
```

The right login and password show **Choose a server** with that server
alone. Its assertion names the account `reviewer:<login>`, a provider no
GitHub account has; no grant, directory entry or control message can carry
it. The edge starts no session for it: it reaches no other page, so it
cannot sign in a device, claim a server or open an invitation. The sign-in
rate limit per address applies, and 10 wrong passwords in a row for its
login, from any address, lock it for 15 minutes:
`429 the reviewer sign-in is locked after 10 wrong passwords in a row; try
again after <time>`. Attempts at once count before their check ends, so
parallel guesses cannot pass 10. A wrong login does not count, so a `429`
tells a guesser the login was right: pick a login nobody would guess and
share it only with the review. The lock lives in memory, so a restart lifts
it. The edge checks at most 4 reviewer passwords at once, from any address,
and answers `429 4 reviewer sign-ins are being checked already` beyond
that. Each attempt logs `edge: reviewer signed in` or `edge: reviewer
sign-in refused: <reason>`, with `client_ip`, including rate-limited and
malformed ones.

The server decides the rest. It takes the assertion only with
`edge-reviewer` on (off by default; set it on
the server's host with `sudo cfd-server config set edge-reviewer true`
and restart), and once an admin bound the login to a member who is no admin
with `cfd member link --reviewer <login> <member-id>`. Otherwise the
consent page refuses with the reason. A connector the reviewer authorized acts as that
member, and every call checks again: `cfd member unlink <member-id>
reviewer:<login>` deletes the connectors it authorized, so binding the
login again does not revive them; turning `edge-reviewer` off or making the
member an admin cuts them off at their next call. A new password, written
by `cloudfield-edge reviewer` and read at the edge's next start, only stops new
sign-ins; unlink the login too to cut off connectors already authorized.

Edge protocol 5 brings the reviewer account. A server before protocol 5
refuses its assertion as malformed, so **Choose a server** lists such a
server as too old and signs it none.

TLS for remote MCP ends at the edge, unlike the end-to-end SSH connection.
A compromised edge, while it runs, can read and alter every
connector request and answer, including tokens and the pairing code typed on the
consent page, and act as that connector's member. Its key can also sign an
assertion for any member, as it can sign a grant.

The edge answers `404 unknown server`, `503 server is not connected to the edge`,
`409 server is connected to the edge but not claimed` (retry), `501 server <name>
(<id>) runs cloudfield-server <version>, which has no MCP endpoint; upgrade it: sudo
cloudfield-server update`, `403 this server does not serve MCP connectors`, `503 this
server already has 8 MCP connector requests in progress through the edge; retry
shortly` for a request that waited 15 seconds for one of them to finish or found
16 others already waiting, with `Retry-After: 5`, and
`413 request body is over the edge's limit of 1048576 bytes`. A request to a
server whose control channel ended in the last 30 seconds, as a restarting
server's does, waits for it to enroll again and goes to it then. So does a
request still waiting for a connection when the server drops off; a request the
server received is never sent twice. `503 server is not connected to the edge`
comes only once the 30 seconds pass, or at once for a request that finds 16
others waiting. A host that drops off the network without closing the channel
is noticed only after 60 seconds of silence. On the
universal URL it also answers `401` with `WWW-Authenticate` naming the metadata
for a request without a token or whose token names no server, `400
invalid_grant` for a code or refresh token that names none, and `501 server
<name> (<id>) runs cloudfield-server <version>, which does not serve the connector
at https://<relay host>/mcp; upgrade it ...` for a server at protocol 2.

### Limits

- 48 concurrent SSH connections and 8 MCP connector requests per server, and 16
  connections per device. A connection that a regional relay carries counts
  toward its device's 16 only at its own server. A connector request past the 8 waits up to 15 seconds
  for one to finish; at most 16 wait per server, counting those whose connection
  is being opened and those waiting up to 30 seconds for the server to return.
- 4 connector tool calls per server running longer than 5 seconds, so calls
  that wait leave the other 4 requests to short calls. The server, not the
  edge, enforces it. When a call reaches 5 seconds with 4 others already past
  it, the server ends one early: that call if it is `cloudfield_launch_session` or
  `cloudfield_ask_assistant`, which wait by design and are safe to call again,
  else the oldest of those two in progress, else that call. An ended launch
  keeps starting and is answered as a launch still starting is, within 5 more
  seconds, and an ended ask with its `turn_id` to poll. Any other ended call
  fails with a message that starts `ended early: this server runs at most 4
  connector calls longer than 5s at once`, followed by `call again shortly`
  for a read and `check whether it took effect before calling again` for a
  write ([connectors.md](connectors.md)). The count is of calls, not
  connections: an ended call holds its connection until it returns. The
  server answers an MCP
  `subscriptions/listen` request at once instead of holding it open: its tool
  list never changes while a client listens.
- Universal connector URL: 20 server choices and consent pages at once, then 1
  every 3 seconds per address; 60 token requests at once, then 1 a second per
  address and server.
- 3 unclaimed servers per client address, each dropped after 30 minutes. Claim
  connections: 5 at once, then 1 a minute per address and per account.
- 1000 members and open invitations per server.
- Login and email invitations match only within 24 hours of the account's last
  GitHub sign-in.
- `edge.db` syncs to disk only the writes that take access away or change who
  owns or may reach a server: sign-outs and device revocations, blocks and
  unblocks, account and server removal, claims and owner changes, a change of a
  server's access policy, retired sign-ins, the servers an account reached and
  the account deletions owed to them, a sign-in, which can take a GitHub login
  from another account, a device sign-in code's denial and its use, and the month's egress count,
  so a spent budget stays spent. A
  killed edge loses no committed write. A power loss or kernel crash can roll
  back every other write since the last sync to disk, at one of those or at a
  checkpoint of the write-ahead log, never one of them, and the database stays
  consistent: a browser signs in again, a device sign-in code confirmed just
  before is pending again until it is confirmed again or expires (if its
  creation rolled back too, the CLI reports it expired and
  `cfd login` starts again), and a
  server's directory goes back to the one it pushed before until it
  reconnects and pushes again; the server refuses a removed member itself.

## Running your own edge

`cloudfield-edge serve` is one static Linux binary (amd64 or arm64) with an embedded
SQLite database. Run it with a systemd unit ([Installing](#installing)) or as the
image `ghcr.io/3xdevops/cloudfield-edge` ([In a container](#in-a-container)). It
answers on two host names, written `<signin-host>` and `<relay-host>` below (such
as `auth.example.com` and `edge.example.com`), and on two more for each extra
[address pair](#more-than-one-address-pair). Either a reverse proxy terminates
TLS and passes plain HTTP to a loopback port (`--proxy-listen`; the packaged unit
expects nginx), or the edge listens on `:443` itself with Let's Encrypt
certificates for its names (`--listen`, the default).

### Requirements

- A Linux host with systemd 248 or newer, or a container runtime, and a public
  IPv4 address. The edge limits requests by client address, so no other proxy or
  load balancer may sit between clients and the edge's own proxy.
- Outbound HTTPS to `github.com`, `api.github.com`, Let's Encrypt and each
  origin in `--regional-relays` ([Checking the relays](#checking-the-relays)).
- Two DNS names and a GitHub OAuth app per address pair, and egress bandwidth ([Egress
  budget](#egress-budget)).

### GitHub OAuth app

In the account or organization that should own it, open **Settings → Developer
settings → OAuth Apps → New OAuth App**. The edge asks for the scope `user:email`.

| Field | Value |
| --- | --- |
| Application name | `Cloudfield` |
| Homepage URL | `https://<signin-host>` |
| Authorization callback URL | `https://<signin-host>/signin/github/callback` (must match exactly) |
| Enable Device Flow | Off: the edge runs its own device flow |

Generate a client secret and keep it for [Installing](#installing).

### DNS

Point `<signin-host>` and `<relay-host>` at the edge with A records (and AAAA for
IPv6), and add a CAA record `0 issue "letsencrypt.org"` to each, without
`accounturi`. Use no wildcard record. Never proxy these names through a CDN: it
would see sign-in cookies, device tokens and OAuth codes in plain text, hide the
client address the edge limits by, and cut the relay's long-lived WebSockets.

### Behind a reverse proxy

With `--proxy-listen 127.0.0.1:8443` (`CLOUDFIELD_EDGE_PROXY_LISTEN`) the edge serves
plain HTTP and obtains no certificate. The origins stay `https://`.
[`packaging/nginx/cloudfield-edge.conf.example`](../packaging/nginx/cloudfield-edge.conf.example)
has one `server` block per host name passing requests to `127.0.0.1:8443`. It
sets `Host $host`, `X-Forwarded-For $remote_addr` (never the client's own
header, or a client could choose its address), the WebSocket `Upgrade` and
`Connection` headers, 7-day read and send timeouts, and no buffering on the relay
host. Its `cloudfield_edge` log format writes `/mcp/authorize`, `/connectors/choose`
and `/signin` paths without their query, which carries the OAuth request's
state and PKCE challenge and GitHub's code. [Setting up nginx](#setting-up-nginx)
installs it.

A request from the proxy without the header is refused with `400`, as is a local
`curl http://127.0.0.1:8443/healthz`:

```
the proxy in front of this edge sent no X-Forwarded-For header; configure the proxy with `proxy_set_header X-Forwarded-For $remote_addr`
```

A proxy on another host or in another container reaches the edge from its own
address. Name it with `--trusted-proxies` (`CLOUDFIELD_EDGE_TRUSTED_PROXIES`), such as
`10.0.0.5/32`; `--proxy-listen` may then be any address. A request from any other
peer, loopback included, is refused with `403`:

```
this edge serves requests only through its reverse proxy, and 198.51.100.7 is not in the edge's --trusted-proxies
```

Every listed peer can set the client address the edge rate-limits by. List only
the proxies' own addresses, let nothing else reach `--proxy-listen`, and do not
publish it from a container. `0.0.0.0/0` and `::/0` are refused.

### Without a reverse proxy

Delete `CLOUDFIELD_EDGE_PROXY_LISTEN` and `CLOUDFIELD_EDGE_PROXY_LISTEN`, whichever
the environment file sets, and set
`CLOUDFIELD_EDGE_ACME_EMAIL`. The edge obtains a certificate for each name with
TLS-ALPN-01 on `:443` and caches them in `<data>/acme/`. Leave port 80 closed.
Give the unit the capability to bind `:443` with `sudo systemctl edit
cloudfield-edge`:

```ini
[Service]
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
```

A failed renewal is reported nowhere. Probe the expiry from outside
([Monitoring](#monitoring)).

### Installing

Download the binary for the host's architecture from a release, check it, and
install it with the unit and the environment file (`<arch>` is `amd64` or
`arm64`):

```sh
base=https://github.com/3xDevOps/cloudfield/releases/download/<release-tag>
curl -fLO "$base/cloudfield-edge-linux-<arch>"
curl -fLO "$base/checksums.txt"
sha256sum --check --ignore-missing checksums.txt
sudo install -m 0755 cloudfield-edge-linux-<arch> /usr/local/bin/cloudfield-edge

src=https://raw.githubusercontent.com/3xDevOps/cloudfield/<release-tag>/packaging
sudo curl -fsSL -o /etc/systemd/system/cloudfield-edge.service "$src/systemd/cloudfield-edge.service"
sudo useradd --system --home-dir /var/lib/cloudfield-edge --no-create-home --shell /usr/sbin/nologin cloudfield-edge
sudo install -d -m 0700 /etc/cloudfield-edge
sudo curl -fsSL -o /etc/cloudfield-edge/cloudfield-edge.env "$src/edge/cloudfield-edge.env.example"
sudo chmod 0600 /etc/cloudfield-edge/cloudfield-edge.env
```

Edit `/etc/cloudfield-edge/cloudfield-edge.env` and replace every `<...>`. Put the GitHub
client secret in a root-only file (paste it, then press Ctrl-D, so it lands in no
shell history):

```sh
sudo sh -c 'umask 077 && cat > /etc/cloudfield-edge/github-client-secret'
```

The unit runs the edge as the `cloudfield-edge` user with no capabilities and passes
the secret in as a systemd credential. If the file is missing the start fails with
`cloudfield-edge: --github-client-id is set but ... holds no secret`.

### In a container

The release publishes `ghcr.io/3xdevops/cloudfield-edge` for linux/amd64 and
linux/arm64, running as uid and gid 65532. `<release-tag>` never moves. The
other tags are release channels, the same three Cloudfield servers follow
([install.md](install.md#release-channel)), and each moves only when a
workflow promotes a release onto it ([Promoting an edge
release](#promoting-an-edge-release-to-stable)). `stable` is the one to run:
an admin moves it to a release that qualified and soaked 24 hours. `beta`
and `nightly` carry builds that have soaked less. `latest` follows GitHub's
Latest release with no promotion attestation, and can migrate the database
on an unattended restart, so keep it out of production. In production pin `stable`
by digest (`ghcr.io/3xdevops/cloudfield-edge:stable@sha256:<digest>`, from `docker
buildx imagetools inspect ghcr.io/3xdevops/cloudfield-edge:stable`) and change it
deliberately.

Put the edge and the proxy on one container network, publish only the proxy's
ports, give the proxy a fixed address and trust that address alone, never the
network's subnet. The proxy passes every host name of every pair to `http://cloudfield-edge:8443`:

```sh
docker volume create cloudfield-edge-data
docker run -d --name cloudfield-edge --network <network> \
  --restart unless-stopped --stop-timeout 30 --read-only \
  -v cloudfield-edge-data:/var/lib/cloudfield-edge \
  -v <secret-file>:/run/secrets/github-client-secret:ro \
  -e CLOUDFIELD_EDGE_SIGNIN_ORIGIN=https://auth.example.com \
  -e CLOUDFIELD_EDGE_RELAY_ORIGIN=https://edge.example.com \
  -e CLOUDFIELD_EDGE_PROXY_LISTEN=:8443 \
  -e CLOUDFIELD_EDGE_TRUSTED_PROXIES=<proxy-address>/32 \
  -e CLOUDFIELD_EDGE_GITHUB_CLIENT_ID=<github-client-id> \
  -e CLOUDFIELD_EDGE_GITHUB_CLIENT_SECRET_FILE=/run/secrets/github-client-secret \
  ghcr.io/3xdevops/cloudfield-edge:<release-tag>@sha256:<digest>
```

With the edge's own certificates, replace the proxy variables with `-e
CLOUDFIELD_EDGE_LISTEN=:8443 -e CLOUDFIELD_EDGE_ACME_EMAIL=<email> -p 443:8443`. The
published port must keep the client's source address: a userland port forwarder
(some rootless runtimes) replaces it, and every client then shares one address's
limits.

- The data directory `/var/lib/cloudfield-edge` is a volume that must outlive every
  container: a named volume, or a directory owned by uid 65532 (`chown -R
  65532:65532 <dir> && chmod 0700 <dir>`). A container started without it makes
  a new signing key, which every server refuses with `edge key changed`, and
  every client must run `cfd login` again.
- The client secret is a file mounted read-only, readable by uid 65532. Never
  put it in an image layer or a committed file. `CLOUDFIELD_EDGE_GITHUB_CLIENT_SECRET`
  works, but `docker inspect` shows it.
- Docker's 10-second stop grace period is too short: keep `--stop-timeout 30`.
- The image's `HEALTHCHECK` runs `cloudfield-edge healthcheck`. Keep `--ready` out of
  it. Metrics listen on loopback inside the container (scrape with `--network
  container:cloudfield-edge`). Operator commands run as `docker exec <container>
  cloudfield-edge servers list`.

The edge refuses a data directory it cannot use, with the fix in the message:

```
cloudfield-edge: data directory /var/lib/cloudfield-edge (uid 0, gid 0, mode 0755) is not writable by uid 65532, the user cloudfield-edge runs as: permission denied; give that user write access as the directory's owner or through its group, or name another with --data or CLOUDFIELD_EDGE_DATA
```

The edge names itself after the command it was started as, except in
`release-check`. A container whose image has the entrypoint
`/usr/local/bin/cloudfield-edge` (`docker image inspect --format
'{{json .Config.Entrypoint}}' <image>`) logs and refuses with
`cloudfield-edge` where this guide shows `cloudfield-edge`, as in
`cloudfield-edge: serving`.

#### Verifying an image

Before you run a new digest, ask the edge you already run whether a release signed
it ([Verified releases](install.md#verified-releases)) and whether the upgrade
needs manual steps. `--from-digest` is the index digest the edge runs: the build
number of the running release comes from `--from`'s signed manifest, which must
name that digest. `--from-manifest <file>` reads a saved copy of that manifest,
with its signature in `<file>.sig`, instead of downloading it, and
`--keep-manifests <dir>` saves each manifest it downloads and verifies there as
`<tag>.json` and `<tag>.json.sig`. `--channel` is the
channel the host follows. It exits 1 when either manifest cannot be fetched and
verified, when the release is not newer by build number, or when the channel
does not take it (`stable` takes
stable releases, `beta` beta and stable, `nightly` all three, `latest` all but nightly),
0 to go ahead, or 3 with each `cloudfield-edge: hold: ...` reason on stderr:

```sh
docker exec <container> cloudfield-edge release-check \
  --tag <release-tag> --digest sha256:<digest> --from <running-tag> \
  --from-digest sha256:<running-digest> --channel stable
```

A digest that `nightly`, `beta` or `stable` names also carries a promotion
attestation from `promote-edge.yml` on `main`, signed in the repository under
its old name or its current one. A host that follows one of them requires it.
The printed predicate must name that channel, the digest and the tag
`release-check` verified:

```sh
cosign verify-attestation --new-bundle-format \
  --type https://github.com/3xDevOps/cloudfield/edge-promotion/v1 \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity-regexp '^https://github\.com/3xDevOps/(cloudfield|cloudfield)/\.github/workflows/promote-edge\.yml@refs/heads/main$' \
  ghcr.io/3xdevops/cloudfield-edge@sha256:<digest>
```

Each architecture's image of a release also carries an SPDX SBOM of what it
contains, attested by `release-build.yml`. Releases built before
`release-build.yml` attested it have none. Take a `linux/amd64` or
`linux/arm64` digest from `docker buildx imagetools inspect
ghcr.io/3xdevops/cloudfield-edge:<release-tag>`; this verifies the SBOM and
prints it:

```sh
gh attestation verify oci://ghcr.io/3xdevops/cloudfield-edge@sha256:<platform-digest> \
  --repo 3xDevOps/cloudfield --predicate-type https://spdx.dev/Document/v2.3 \
  --format json --jq '.[0].verificationResult.statement.predicate'
```

### Configuration

Every option is a flag whose default comes from the environment variable beside
it. The unit starts `cloudfield-edge serve` with no flags, so the environment file
([`packaging/edge/cloudfield-edge.env.example`](../packaging/edge/cloudfield-edge.env.example))
is the whole configuration. The `CLOUDFIELD_EDGE_*` spelling of every variable in
this guide, `CLOUDFIELD_EDGE_UPDATE_*` ones included, still works: when both are set
and not empty, the `CLOUDFIELD_EDGE_*` one wins, without a warning. An edge image
or updater older than v0.8.7 reads only the `CLOUDFIELD_EDGE_*` spelling, so keep it
in an environment file until no rollback to such a release is possible. To remove
or change a setting, edit it under each spelling that is set. The same holds
across Compose files: a `CLOUDFIELD_EDGE_*` key in a newer packaged
`compose.yaml` wins over the `CLOUDFIELD_EDGE_*` key an override file sets, so rename
the override's keys in the same edit that takes the newer file. The edge checks its options before it binds anything
and names the problem, such as `no GitHub OAuth app is configured; set
--github-client-id and its client secret`.

| Flag | Environment | Default |
| --- | --- | --- |
| `--signin-origin` | `CLOUDFIELD_EDGE_SIGNIN_ORIGIN` | Required: `https://<signin-host>` |
| `--relay-origin` | `CLOUDFIELD_EDGE_RELAY_ORIGIN` | Required: `https://<relay-host>`, another host than the sign-in origin's |
| `--proxy-listen` | `CLOUDFIELD_EDGE_PROXY_LISTEN` | None; `127.0.0.1:8443` in the environment file |
| `--trusted-proxies` | `CLOUDFIELD_EDGE_TRUSTED_PROXIES` | None: the proxy is on loopback |
| `--listen` | `CLOUDFIELD_EDGE_LISTEN` | `:443`, with the edge's own certificates. Unused with `--proxy-listen` |
| `--data` | `CLOUDFIELD_EDGE_DATA` | `/var/lib/cloudfield-edge` |
| `--metrics-listen` | `CLOUDFIELD_EDGE_METRICS_LISTEN` | `127.0.0.1:9464`, loopback only |
| `--acme-email` | `CLOUDFIELD_EDGE_ACME_EMAIL` | None |
| `--acme-directory` | `CLOUDFIELD_EDGE_ACME_DIRECTORY` | `https://acme-v02.api.letsencrypt.org/directory` |
| `--egress-budget` | `CLOUDFIELD_EDGE_EGRESS_BUDGET` | `0`: bytes per UTC month, a plain integer. 0 means none |
| `--github-client-id` | `CLOUDFIELD_EDGE_GITHUB_CLIENT_ID` | Required |
| `--github-client-secret-file` | `CLOUDFIELD_EDGE_GITHUB_CLIENT_SECRET_FILE` | None; the unit sets it |
| `--reviewer-account-file` | `CLOUDFIELD_EDGE_REVIEWER_ACCOUNT_FILE` | None. The [reviewer account](#reviewer-account) file; unset answers 404 at `/connectors/reviewer` |
| `--openai-challenge` | `CLOUDFIELD_EDGE_OPENAI_CHALLENGE` | None. OpenAI's domain verification token, served as `text/plain` at `https://<relay host>/.well-known/openai-apps-challenge`; unset answers 404 |
| `--dev-listen` | `CLOUDFIELD_EDGE_DEV_LISTEN` | None. Plain HTTP on a loopback address for local testing |
| none | `CLOUDFIELD_EDGE_GITHUB_CLIENT_SECRET` | None. The secret itself, instead of a file; setting both is refused |
| `--origin-pairs` | `CLOUDFIELD_EDGE_ORIGIN_PAIRS` | None. More origin pairs, each with its own GitHub OAuth app ([More than one address pair](#more-than-one-address-pair)) |
| `--retiring-pairs` | `CLOUDFIELD_EDGE_RETIRING_PAIRS` | None. Pairs that are retiring, each with its replacement and an optional date ([Retiring an address pair](#retiring-an-address-pair)) |
| `--retired-pairs` | `CLOUDFIELD_EDGE_RETIRED_PAIRS` | None. Pairs taken out of service, at most 16, each with its replacement; their hosts answer 410 ([Retired](#retired)) |
| `--regional-relays` | `CLOUDFIELD_EDGE_REGIONAL_RELAYS` | None. Origins of the [regional relays](#regional-relays) servers may choose, comma-separated, at most 16 |
| `--wake-socket` | `CLOUDFIELD_EDGE_WAKE_SOCKET` | None. Unix socket of a program that starts servers ([Starting a server for a connection](#starting-a-server-for-a-connection)) |

### More than one address pair

An edge can serve more than one pair of a sign-in origin and a relay origin, as
when it moves to new host names and servers enrolled at the old ones must keep
working. `--signin-origin` and `--relay-origin` stay the first pair, so an older
edge image, which ignores `CLOUDFIELD_EDGE_ORIGIN_PAIRS`, still serves it after a
rollback. `CLOUDFIELD_EDGE_ORIGIN_PAIRS` lists the others, comma-separated, each as
four fields separated by spaces:

```sh
CLOUDFIELD_EDGE_ORIGIN_PAIRS=https://<signin-host-2> https://<relay-host-2> <github-client-id-2> /run/credentials/cloudfield-edge.service/github-client-secret-2
```

The fields are the sign-in origin, the relay origin, the client id of a GitHub
OAuth app whose callback URL is `https://<signin-host-2>/signin/github/callback`,
and a file holding that app's client secret. An OAuth app has one callback URL, so
each sign-in origin needs its own app. Accounts are keyed by GitHub user id, so
both apps sign a person in to the same account. Every host name of every pair
must differ, and each needs [DNS](#dns) and, behind a proxy, its own `server`
block. Under systemd, load the secret with a drop-in (`sudo systemctl edit
cloudfield-edge`):

```ini
[Service]
LoadCredential=github-client-secret-2:/etc/cloudfield-edge/github-client-secret-2
```

A request is served by the pair its host name belongs to: the sign-in pages,
cookies, connector metadata, join links and the `421 Misdirected Request` answer
to a wrong host all stay on that pair, and no pair is preferred. Sign-in cookies
are per host, so a browser signs in on each sign-in origin separately. Device
tokens work through every relay origin.

Without a reverse proxy the edge obtains certificates for every host name of
every pair itself. Behind one, add each pair's two host names to the proxy: a
`server` block and a certificate each under nginx, or `|| Host(...)` terms in the
router rule under Traefik ([`compose.yaml`](../packaging/edge/compose.yaml)).
Probe `/healthz` and the certificate expiry on each of them
([Monitoring](#monitoring)).

A server enrolls at the relay origin it dialed. Every grant and connector
assertion for it names that origin as issuer, whichever relay origin the client
came in on, because the server refuses any other. Moving a server to another
address means enrolling it there. With more than one pair, the edge's `ready`
message lists every relay origin in `relay_origins`; a server that does not know
the field ignores it.

From edge protocol 6 the edge sends every connector request to the server with
`Cloudfield-Edge-Relay-Origin`, the relay origin the client sent it to, replacing
any such header a client sends. A server at protocol 6 serves its connector at
each relay origin its edge announced and at the one it enrolled at: metadata,
issuer and the `resource` it requires name the origin the client used, and each
token is bound to the URL it was issued for, so a token issued at
`https://<relay host 1>/mcp` is refused at `https://<relay host 2>/mcp`
(`the access token is for <url>, not <url>`), and a `resource` at any other
origin gets `invalid_target`. An origin the edge did not announce in the
current control connection gets `421 the edge relayed this request from
"<origin>", which is not one of the relay origins it announced: ...`.

| Edge | Server | Connector at another relay origin of the edge |
| --- | --- | --- |
| 6 | 6 | Works, bound to that origin |
| 5 or below | 6 | Only the server's own relay origin, as before. The server ignores the header, which an older edge passes through from the client |
| 6 | 5 or below | Only the server's own relay origin; `resource` at another gets `invalid_target`. The server ignores the header |

Update the edge to protocol 6 before adding a pair. `MinVersion` stays 1, so
no version refuses another. Tokens are stored with the URL they were issued
for, so they survive a server restart, an edge restart and a reconnect. While
the edge stops serving an origin, its tokens reach nothing; they work again,
within their lifetimes, once the edge serves it again. A server that enrolls at
another relay origin of the same edge keeps accepting tokens issued at the one
it left while the edge speaks protocol 6 and announces it; below 6 it accepts
only the origin it enrolled at.

`/metrics` counts per address: `cloudfield_edge_servers_by_origin{origin}` (servers
holding a control channel by the relay origin they enrolled at),
`cloudfield_edge_device_logins_total{origin}` (device sign-ins by sign-in origin)
and `cloudfield_edge_connector_requests_total{origin,protocol}` (connector requests
by the relay origin they came in on and the protocol version of the server they
were for, `0` when it was not connected).

### Retiring an address pair

Before an edge stops serving one of its pairs, mark the pair retiring so that
whoever still uses it is told where to go. `--retiring-pairs`
(`CLOUDFIELD_EDGE_RETIRING_PAIRS`) lists the retiring pairs, comma-separated, each
as its relay origin, the relay origin of the pair that replaces it, and an
optional date:

```sh
CLOUDFIELD_EDGE_RETIRING_PAIRS=https://<relay-host-1> https://<relay-host-2> 2027-03-01
```

Set it in the environment file, not as a flag: an older edge image ignores an
unknown variable and refuses an unknown flag. A retiring pair keeps working in
full. The date is text for people; the edge never acts on it. At start the edge
logs `cloudfield-edge: retiring relay=<relay origin> replacement=<relay origin>
date=<date>` for each entry, and it refuses to start, naming the entry and the
fix, when:

- it serves one pair only;
- an entry does not have two or three fields, or an origin does not parse;
- an origin is not a relay origin of a served pair; a sign-in origin is refused
  with the relay origin of its pair;
- the replacement is the entry's own pair, or is itself retiring;
- a host name is named in two entries, whatever its port, or with another
  port than the served origin's; a replacement may repeat;
- the date is not a real date written `YYYY-MM-DD`;
- an origin of an entry is longer than 267 bytes or spells its port with a
  leading zero, such as `:0443`.

Origins are compared in canonical form: case and a default `:443` do not
matter. Remove the entry and restart the edge to undo it. An older edge image
ignores the option and loses only the notices below; an image too old to sign
them is refused by every server it has proved its key to, until `edge trust`
there ([Checking the connection](#checking-the-connection)).

Notices reach servers whether or not a pair is retiring, and this is the one
addition to the wire with the option unset. A server's `hello` carries
`notice_nonce`, 32 random bytes it draws for each enrollment. To a server that
sent one, every `ready`, at any pair, carries a notice for each retiring relay
origin, none when nothing is retiring, and one signature over the whole list,
an empty list included, so that a missing or unsigned list can never stand for
"no notices":

```json
"notices": [{"state": "retiring", "origin": "https://<relay-host-1>", "replacement": "https://<relay-host-2>", "date": "2027-03-01"}],
"notices_signature": "<base64>"
```

The edge key signs `cloudfield-edge-notices-v1`, the server id, the relay origin the
server dialed, its nonce and every entry's state, origins and date, so the list
is good for one server and one connection and never verifies as a grant or a
connector assertion. The server checks the signature over the list as sent,
entries it does not know included, against the edge key it pinned, and keeps
the entries it knows only when it verifies. A `notices` member that is not an
array or appears more than once, a list of more than 16 entries, or an entry
that is not a notice object never verifies. Until one list has verified under that key, it
otherwise keeps none and still accepts the `ready`; after that it refuses a
`ready` whose list does not verify and keeps the stored notices
([Checking the connection](#checking-the-connection)). It stores the list with
the time it came beside the owner, in
`<data dir>/edge/keys/sha256-<fingerprint>/notices.json`, and each accepted
`ready` replaces it, so a notice the edge stops sending is gone at the next
connection. A signed empty list clears the stored notices, and so, before the
first verified list, does a missing or bad signature: whoever answers for a
relay host can then suppress a warning until the next real connection, but
cannot add a notice or change a replacement.
Pinning a key, by the first connection or `edge trust`, deletes the
`notices.json` of the key it replaces and of the key it pins, and the first
connection pins only where no pin file is. Stored notices are bound to the pin
file: every pin, by this build or an older one, puts a new `edge_key.json` in
place. Beside `notices.json` the server keeps `notices.pin`, a hard link to the
pin file the notices were verified under, made last and only while that file is
still `edge_key.json`, and reads the notices only while the link is the current
`edge_key.json`. A pin by an older binary therefore shows no notices until the
next connection, and nothing in this build rewrites the pin file except a pin.
The first connection puts its pin in place by a rename that replaces nothing,
or else a hard link. Where the file system offers neither, as on vfat or many
FUSE file systems, it pins by a plain rename, as builds before notices did,
which can replace a pin another process wrote in the same instant: pin with
`sudo cloudfield-server edge trust` before the first start there. Without hard
links the server stores no notices, and a symbolic link at `edge_key.json`
stores none either. To restore the data directory, stop the server, restore it
into a new, empty directory and swap that in: copying a backup over an existing
tree can keep that tree's `notices.pin` and so bring back its notices, or its
pin. A restore that does not keep hard links drops the stored notices until the
next connection. A backup taken after the pin but before the first verified list
restores the pin without `signs.json`
([Checking the connection](#checking-the-connection)). Stored notices also name the server id that verified them and count
for no other. A list that arrived with the `ready` that pinned the key is
trusted as that pin is, and only shown. An edge or a server that does not know
the fields ignores them, and a server that sends no nonce gets the `ready` it
got before.

While a pair is retiring:

- Every answer on both host names of the pair, API answers and WebSocket
  handshakes included, carries `Cloudfield-Edge-Retiring: https://<relay-host-2>;
  date=2027-03-01`, without the `; date=` part when no date is set, and `GET
  /v1/edge` carries `"retiring": "https://<relay-host-2>"` and
  `"retiring_date": "2027-03-01"`. `/healthz` carries no header. A client
  uses the value only when it is a canonical origin and a real date, and only
  shows it. A connector answer the relay passes on from a server carries the
  edge's value, never the server's.
- Every edge page of the pair shows `This address of the edge is retiring on
  2027-03-01. Its new address is https://<signin-host-2>: sign in there.` on the
  sign-in host, the device pages included, and the replacement's relay origin
  on the join page. The address is text, not a link, and no request is
  redirected: sign-in, token and join paths carry codes and tokens that must
  not reach another origin.

#### Retired

When the pair should serve nobody any more, take it out of the served pairs and
name it in `--retired-pairs` (`CLOUDFIELD_EDGE_RETIRED_PAIRS`) in the same edit:
comma-separated, at most 16 entries, each the pair's sign-in origin, its relay
origin and the relay origin of a served pair that replaces it:

```sh
CLOUDFIELD_EDGE_RETIRED_PAIRS=https://<signin-host-1> https://<relay-host-1> https://<relay-host-2>
```

Set it in the environment file, not as a flag: an older image ignores an
unknown variable and refuses an unknown flag. An older image does not serve the
pair either: behind a reverse proxy that still holds the certificates it
answers `421 Misdirected Request` on those hosts, and with its own certificates
it refuses the TLS handshake for them. A retired pair needs no GitHub OAuth
app. The edge turns on recording of origins
([Monitoring](#monitoring)) while either option is set.

The first pair (`--signin-origin`, `--relay-origin`, `--github-client-id`)
cannot be taken out. To retire it, swap first: make its replacement the first
pair, move the old one into `--origin-pairs`, and restart. No pair is
preferred, so the swap changes only the order of the relay origins a server is
sent. Then retire it.

At start the edge logs `cloudfield-edge: retired signin=<origin> relay=<origin>
replacement=<relay origin>` for each entry. It refuses to start, naming the
entry and the fix, when:

- an entry does not have three fields, or an origin does not parse;
- an origin cannot stand in a signed notice: a port with a leading zero, or
  a host name longer than 253 bytes;
- a retired origin is an IPv6 address. Such a pair cannot be retired: mark
  it retiring to move people, then take it out of the served pairs with no
  retired entry. Behind a reverse proxy its addresses then answer `421
  Misdirected Request` without naming a replacement, and with the edge's own
  certificates their TLS handshake fails. Its sign-ins are not deleted:
  people sign those devices out on the Devices page (`/devices`) of a served
  sign-in origin;
- a retired origin has the host name of a served origin, whatever the port:
  remove its pair from `--origin-pairs`, or swap first for the first pair;
- a host name is named in two entries;
- the replacement is not a relay origin of a served pair, or is retiring;
- there are more than 16 entries, or more than 16 with `--retiring-pairs`;
- `CLOUDFIELD_EDGE_SIGNIN_ORIGIN`, `CLOUDFIELD_EDGE_RELAY_ORIGIN` or
  `CLOUDFIELD_EDGE_ORIGIN_PAIRS` names a retired host while a `CLOUDFIELD_EDGE_`
  name overrides it here: an edge image older than v0.8.7 reads only the
  `CLOUDFIELD_EDGE_` names and would serve the pair after a rollback;
- `CLOUDFIELD_EDGE_DATA` names another data directory than
  `CLOUDFIELD_EDGE_DATA` (or, with that unset, `/var/lib/cloudfield-edge`) and
  `--data` is not a flag: an image older than v0.8.7 would open the other
  directory's database, which keeps the deleted sign-ins, after a rollback.
  Set `CLOUDFIELD_EDGE_DATA` to the directory in use, or pass `--data` on the
  command line; two paths of one existing directory pass;
- the edge last recorded the pair's origins in the other roles, or recorded its
  relay origin only with other sign-in origins;
- rows without a recorded origin exist and the edge has never recorded
  origins: serve the pair again, run the edge with `--retiring-pairs` naming
  it for as long as you give people to move, then retire it.

The edge answers both host names before it looks for a served pair. With its
own certificates it answers a retired host's TLS handshake only with a
certificate already in its ACME cache that is unexpired and of a key type the
client supports, and neither orders nor renews one: once that certificate
expires, or for a client that supports none of those cached, the handshake
fails. It reads each such certificate once and keeps it in memory, and looks
for a missing or expired one again at most every five minutes. Behind a reverse proxy the proxy's certificates apply. Every request to
either host that net/http admits, except `GET /healthz`, gets `410 Gone` with `Cache-Control: no-store` and no `Location` or
`WWW-Authenticate` header. Nothing is relayed, signed in or issued, and no such
request reads the database or reaches a server. API, WebSocket and connector
requests, the server control path included, get, before any handshake:

```json
{"error": "https://<relay-host-1> is retired; this edge is at https://<relay-host-2>. Move a server with: cloudfield-server edge move https://<relay-host-2>. Sign a device in with: cloudfield login --edge https://<relay-host-2>", "retired": {"replacement": "https://<relay-host-2>"}}
```

The error names the origin of the host asked, the sign-in origin on the sign-in
host. A WebSocket upgrade, and any request under `/v1/server/` or
`/v1/connect/`, gets the error without the two commands, `<old> is retired;
this edge is at <new>`, since a client reads only the first 1024 bytes of a
refused upgrade. A browser page request (a `GET` outside `/v1/` whose
`Accept` names `text/html` with a nonzero quality) gets a static page with the same commands, naming the replacement's sign-in
origin on the sign-in host and its relay origin on the relay host; on a join
link it says to ask whoever sent the link for a new one. The page loads nothing
(its logo is inline, and its stylesheet, inline and admitted by hash, carries
the edge's fonts as `data:` URLs), shows nothing of the request, and clears the edge's `__Host-` cookies on that
host with `Max-Age=0`. Behind a reverse proxy, keep both hosts' `server` blocks
and certificates until the pair is removed. The edge's own refusals of a
connection come before the 410: too many open connections from one address
(`429`), a request from the proxy without a client address (`400`), and with
`--trusted-proxies` a request from another peer (`403`).

Every `ready` carries, beside the retiring notices,
`{"state": "retired", "origin": "https://<relay-host-1>", "replacement":
"https://<relay-host-2>"}`, signed with the rest of the list. A retired relay
origin is not in `relay_origins`, so a server refuses connector requests said
to come from it. A server still enrolled there shows `dial
https://<relay-host-1>/v1/server/control: 410 Gone: https://<relay-host-1> is
retired; this edge is at https://<relay-host-2>` in `edge status`.

Once its listeners are bound and before it serves, an edge with
`--retired-pairs` set deletes, in one transaction, the device tokens, browser sessions and pending device sign-ins
issued at a retired sign-in origin, or at any sign-in origin the edge recorded
beside the retired relay origin earlier, matched by host name whatever the
port, and those with no recorded origin, which were not used while the pair
was retiring. A start that fails earlier, on a refused option or a listener
that cannot bind, deletes nothing. A host that a served pair still signs in at
keeps its rows, even when the edge once recorded it beside the retired relay
origin; a host now used only as a served relay origin does not. The edge
cannot tell the tokens and sessions issued there while it was paired with the
retired relay from later ones, so they stay valid. At every such start it
warns `edge: keeping the sign-ins of a served sign-in origin once recorded
beside a retired relay origin` naming both origins. To end those sign-ins,
each person revokes those device tokens on the Devices page (`/devices`) of
that sign-in origin, which does not end browser sessions; a browser session
ends when that browser signs out or after 30 days unused. It logs
`edge: deleted the sign-ins of retired pairs and those with no recorded origin
devices=<n> sessions=<n> authorizations=<n>`. A server keeps its record of each device,
as after a sign-out; the person signs the device in again at the replacement.
Deleted tokens and sessions stay deleted when the option is removed. An image
rollback, or any run without either option, issues rows without a recorded
origin, and the next start with `--retired-pairs` deletes those on the kept
pairs too.

Keep the entry after the pair's DNS records are gone: a database restored from
a backup taken before the retirement holds the deleted tokens again, and the
deletion at start removes them. Across a retirement, roll back the image only,
never the database: an image older than this option accepts restored tokens at
every served pair. Keep the host names under your control after the pair is
removed: a server or client that never moved still dials them, and a server
checks only that an edge presents the edge key it pinned.

A device sign-in from a client that names its relay origin (`relay_origin` in
the start request) is refused unless that is the relay origin of the pair the
request arrived at, whatever the options. While either option is set, a new
pending sign-in records the sign-in origin and relay origin of its pair, and
it is confirmed, polled and redeemed only where both are the same, whatever
the spelling of a default port; after a restart that pairs its sign-in origin
with another relay origin it is refused there. With neither option set, only
a pending sign-in that records no origin is confirmed and redeemed on any
pair, as before; one started while the edge recorded origins still completes
only where the origins it records match. A start with either option deletes
the pending sign-ins that record no relay origin, from a run without the
options or an older image; the person runs `cfd login` again. Device
tokens and sessions are not touched by this.

[edge-retire.md](edge-retire.md) is the guide for moving off a retiring pair, and the operator's order of steps.

### Regional relays

A **regional relay** is `cloudfield-edge relay` on a host of its own, which
carries connections on a shorter path than through the edge's host. It is
not the edge's relay origin, which the edge itself serves. The edge lists
its regional relays to servers and checks them, each server measures which
of them, or the edge, answers it fastest, and the edge hands a connection to
the relay its server chose.

The edge hands a connection to a regional relay when all of these hold, and
carries it itself otherwise:

- It is a member's SSH connection. Claim connections and
  [MCP connector](#mcp-connectors) requests always go through the edge.
- The client asked for a relay, with the request header
  `Cloudfield-Edge-Regional-Relay: accept`.
- The server's control connection is at edge protocol 7 or later.
- The relay the server chose last is `up`
  ([Checking the relays](#checking-the-relays)).
- The [egress budget](#egress-budget) is not spent.

The edge authenticates and admits the client as for any connection. It then
answers `200` with the relay's origin in `Cloudfield-Edge-Regional-Relay` and a
pass in `Cloudfield-Edge-Regional-Pass` instead of upgrading the connection, and
sends the server an `open` that names the relay with a pass of its own. The
server dials the relay only after that pass verifies under the edge key it
pinned. The edge keeps the connection in its own list until the server
reports its end (`conn_closed`). When the edge closes it
([Revoking access](#revoking-access)) while the server's control connection
is up, it sends the server a `close_conn` message, or `unenroll` when the
owner removed the server. After each `ready` the edge sends the server the connections it
holds for it (`carried`): the server closes those it has that the list
lacks, and all of them when no list arrives within 30 seconds of its control
connection ending, or when it enrolls at an edge below protocol 7. So a
control connection that drops and returns within those 30 seconds ends no
connection, and neither does the enrollment `cloudfield-server edge move`
makes from its own process to check an address, when the running server
dials again in that time. While a server waits for that list it waits at
most 15 seconds before it dials the edge again, however far its reconnect
backoff has grown.
An enrollment below protocol 7, such as `edge move` run from an
older binary beside a running server, has the edge drop that server's
connections at relays.

Whoever controls a regional relay's host can drop, delay or corrupt the
connections it carries, which SSH detects; see the addresses of their
clients and servers, their connection ids and byte counts; connect a client
to the server side of another connection, where SSH fails on the host key
or the device key; hold the server side of a connection open after its
client left, which keeps it counted toward its server's 48 connections and
its device's 16 there ([Limits](#limits)), so that server can run out of
connections through the edge too, until the relay is removed or the server
restarts; and report a false byte count to the edge, which with an
[egress budget](#egress-budget) set can spend it: the edge then paces its
connections until the month ends, also once the relay is removed. They cannot
open a connection, read SSH, learn an account, a device or a token, use a
pass at another relay or for another connection, or stop a revocation,
which travels from the edge to the server. To cut a relay off, remove it
from `--regional-relays` and restart the edge. There is no key to rotate.

Against an edge without regional relays, these differ:

- The addresses, connection ids and byte counts of the connections a relay
  carries are visible on that relay's host as well as the edge's.
- A revocation made while a server cannot reach the edge takes up to about
  90 seconds to close that server's connections at a relay
  ([Revoking access](#revoking-access)).
- A client and a server that both kept their passes can connect again at
  the relay while the passes are valid, 60 seconds, without the edge knowing,
  and only stopping the relay ends that connection. It takes the server's
  cooperation, and a server already decides whom it admits.
- The relay list a server gets and the relay a client is sent to are not
  signed. A compromised edge can have servers and clients send HTTPS
  requests to an origin it names, with a pass and no device token or key.

It holds the edge's public key, or two of them
([Two edge keys](#two-edge-keys)), and its own TLS certificate: no database, no
signing key and no device token, and it connects to nothing but Let's
Encrypt. It takes the two sides of a connection at
`GET /v1/relay/conn/<conn id>`, the client's socket and the server's, each
with a pass the edge signs for that relay, connection and side, valid 60
seconds and naming no account or device. It pairs them and copies bytes
without decrypting them; SSH runs end to end. Each side waits up to 10
seconds for the other: a client side alone gets `504 server did not
attach`, and a server side alone is closed. A refused pass gets `403`, a
second socket for one side `429`, and any host but its own `421`.
`GET /v1/relay` answers its release, origin, the fingerprints of the edge
keys it holds (`fingerprints`, and the first of them in `fingerprint`), its
clock, whether it is draining, and the bytes it copied since it started.

When an edge answers a client's connection with a regional relay instead
of carrying it, the client connects there with the pass the edge sent,
never its device token. It needs outbound TCP 443 to the relay's host,
through `HTTPS_PROXY` when that is set, and allows 3 seconds each for the
TCP connect and the TLS handshake and 12 seconds until the server's first
byte. When the relay fails, the client connects through the edge once more,
asking for no relay, and prints:

```
cloudfield: connect to server <server id> through a regional relay: <the relay's error, naming its host>
cloudfield: reached server <server id> through <edge host> instead
```

For the next 10 minutes it asks that edge for no relay; the time of the
failure is `regional_relay_failed` in the edge's entry of
`edge-tokens.json`. When the edge fails too, the error is the edge's, after
the relay's. Claim connections never go through a regional relay.

On the relay's host, point `<regional-relay-host>` at it with A and AAAA
records and the CAA record of [DNS](#dns), allow inbound TCP 443, and run
[`packaging/edge/compose.relay.yaml`](../packaging/edge/compose.relay.yaml),
which serves its own Let's Encrypt certificate on `:8443` published as 443,
as in [In a container](#in-a-container). Nothing may sit in front of it: it
limits open connections by client address. Its network has IPv6 on, so
Docker forwards IPv6 clients with their own address instead of handing them to
a proxy process, which would make every one of them the network's gateway;
that needs Docker Engine 27 or later with `ip6tables` left on in
`/etc/docker/daemon.json`. `CLOUDFIELD_EDGE_PUBLIC_KEY` is the `key` field the
edge prints at `https://<relay-host>/v1/edge`:

```sh
curl -sS -H 'Cloudfield-Edge-Version: 1' https://<relay-host>/v1/edge   # on any machine: copy "key"
sudo install -d -m 0755 /opt/cloudfield-edge && cd /opt/cloudfield-edge
sudo curl -fsSL -o compose.yaml https://raw.githubusercontent.com/3xDevOps/cloudfield/<release-tag>/packaging/edge/compose.relay.yaml
sudoedit compose.yaml   # set CLOUDFIELD_EDGE_REGIONAL_ORIGIN, CLOUDFIELD_EDGE_PUBLIC_KEY and CLOUDFIELD_EDGE_ACME_EMAIL
sudo install -d -m 0700 -o 65532 -g 65532 data
echo 'CLOUDFIELD_EDGE_DIGEST=sha256:<digest>' | sudo tee .env
sudo docker pull ghcr.io/3xdevops/cloudfield-edge@sha256:<digest>
sudo docker compose up -d --wait
curl -fsS https://<regional-relay-host>/v1/relay   # "fingerprint" matches the edge's
```

To check that it sees client addresses, run `curl -6
http://<regional-relay-host>:443/` on another machine, then `sudo docker logs
cloudfield-edge`: its last line names that machine's address, as in `TLS handshake
error from [<address>]:<port>: client sent an HTTP request to an HTTPS
server`. The network's gateway in its place means every client shares one
address's limits. Do the same with `curl -4`.

| Flag | Environment | Default |
| --- | --- | --- |
| `--regional-origin` | `CLOUDFIELD_EDGE_REGIONAL_ORIGIN` | Required: `https://<regional-relay-host>`, the origin every pass must name |
| `--public-key` | `CLOUDFIELD_EDGE_PUBLIC_KEY` | Required: the edge's public key in base64, or two separated by a comma ([Two edge keys](#two-edge-keys)) |
| `--listen` | `CLOUDFIELD_EDGE_LISTEN` | `:443`; `:8443` in the compose file |
| `--data` | `CLOUDFIELD_EDGE_DATA` | `/var/lib/cloudfield-edge`: the ACME cache |
| `--acme-email`, `--acme-directory`, `--metrics-listen`, `--dev-listen` | as for `serve` | as for `serve` |

It refuses to start beside the edge's secrets: with `edge.db` or `edge_key` in
its data directory, or with `CLOUDFIELD_EDGE_SIGNIN_ORIGIN`,
`CLOUDFIELD_EDGE_RELAY_ORIGIN`, `CLOUDFIELD_EDGE_ORIGIN_PAIRS`,
`CLOUDFIELD_EDGE_REVIEWER_ACCOUNT_FILE`, `CLOUDFIELD_EDGE_REGIONAL_RELAYS` or a
GitHub client setting in its environment. It also refuses `CLOUDFIELD_EDGE_PROXY_LISTEN` and
`CLOUDFIELD_EDGE_TRUSTED_PROXIES`, since it ends TLS itself, and
`CLOUDFIELD_EDGE_EGRESS_BUDGET`, since it has no egress budget of its own. The
error names the variable under its `CLOUDFIELD_EDGE_` or `CLOUDFIELD_EDGE_` name,
as in:

```
cloudfield-edge: CLOUDFIELD_EDGE_RELAY_ORIGIN is set: it configures the edge's sign-in service, cloudfield-edge serve, and a regional relay holds none of its settings or secrets; remove it from this host's environment
```

On `SIGTERM` it answers new sockets and waiting client sides with `503`,
closes waiting server sides, gives copies 2 seconds and closes the rest. Its
`/readyz` checks the listener and draining, with no database, so
`cloudfield-edge healthcheck --ready` and the image's `HEALTHCHECK` work as for
the edge. `/metrics` exports `cloudfield_edge_splices`,
`cloudfield_edge_regional_waiting` (sides waiting for the other),
`cloudfield_edge_relayed_bytes_total`, `cloudfield_edge_draining` and
`cloudfield_edge_refusals_total{reason}`. The edge reads the relay's byte count
at each probe and adds it to its own [egress budget](#egress-budget).

`cloudfield-edge-update` keeps a relay on a release channel as it does the edge
([Updating a regional relay](#updating-a-regional-relay)).

#### Two edge keys

So that an edge can change its signing key without a moment in which its
relays refuse every pass, a relay takes two keys, comma-separated with no
space, and accepts a pass that verifies under either:

```sh
CLOUDFIELD_EDGE_PUBLIC_KEY=<key the edge's /v1/edge answers now>,<the other key>
```

Each pass is still bound to this relay's origin, one connection and one
side, under whichever key verifies it. `GET /v1/relay` lists both
fingerprints, and the log line `cloudfield-edge: serving` names both in
`edge_key`. The edge and servers of this release accept a relay that holds
their key in either place. Edges and servers of earlier releases read only
`fingerprint`, the first key: put the key the edge's `/v1/edge` answers in
`key` first. Otherwise an earlier edge finds the relay `down` with `other
edge key: the relay holds "<first fingerprint>", this edge's is
<fingerprint>`, and an earlier server leaves it out when it picks the
fastest of the edge and its relays, so it may pick another relay rather
than the edge.

A second key is for the time of a key change only. While a key is listed,
whoever holds its private key can sign passes this relay accepts for any
connection: they can relay their own traffic through it, counted against
the edge's [egress budget](#egress-budget) where one is set, and take one
side of a connection whose id they know. Once the edge's `/v1/edge` answers
the new key in `key`, wait 90 seconds (a pass lives at most 60 seconds, and
the relay allows 30 seconds of clock skew), then set
`CLOUDFIELD_EDGE_PUBLIC_KEY` in `compose.yaml` to the new key alone and run
`sudo docker compose up -d --wait` in `/opt/cloudfield-edge`. If the old key
leaked, remove it at once; connections being set up at that moment fail.
`curl -fsS https://<regional-relay-host>/v1/relay` then lists one entry in
`fingerprints`, equal to `fingerprint` and to the edge's.

The relay refuses to start on a value that is not one or two keys, each a
point of large order, with an error such as:

```
cloudfield-edge: --public-key holds 3 keys; set it or CLOUDFIELD_EDGE_PUBLIC_KEY to one key, or two separated by a comma
cloudfield-edge: --public-key names the key SHA256:<fingerprint> twice; set it or CLOUDFIELD_EDGE_PUBLIC_KEY to one key, or two different keys
cloudfield-edge: --public-key " <key>" is not an Ed25519 public key in base64; set it or CLOUDFIELD_EDGE_PUBLIC_KEY to the key field that GET https://<edge relay host>/v1/edge answers
```

The two keys sit on one line: a line break anywhere in a two-key value is
refused with `--public-key "<value>" holds a line break`. A single key may
still carry line breaks, which base64 decoding skips.

A release before two keys reads the whole value as one key and refuses to
start the same way, naming both keys. The relay reads `--public-key` over
`CLOUDFIELD_EDGE_PUBLIC_KEY` over `CLOUDFIELD_EDGE_PUBLIC_KEY`. Before
`cloudfield-edge-update --rollback` to such a release, set each of them that
`compose.yaml` sets to the one key the edge's `/v1/edge` answers in `key`
now. The updater does not check this first: it starts the older release,
whose relay exits, so `docker compose up --wait` fails, at the latest after
180 seconds. It then switches back to the current release, checks it with
`cloudfield-edge healthcheck --ready`, adds the older digest to
`/var/lib/cloudfield-edge-update/failed` and exits 1 with:

```
edge-update: rolled back to <current release> after <older release> failed; sha256:<older digest> is in /var/lib/cloudfield-edge-update/failed
```

The relay is down from the switch until the current release is ready again.
Fix the setting and run `cloudfield-edge-update --rollback` once more.

#### Adding a relay to the edge

List each relay's origin in `CLOUDFIELD_EDGE_REGIONAL_RELAYS`
(`--regional-relays`), comma-separated, at most 16, and restart the edge:

```sh
CLOUDFIELD_EDGE_REGIONAL_RELAYS=https://<regional-relay-host-1>,https://<regional-relay-host-2>
```

The edge refuses to start on an origin that is not `https://host[:port]`
(`http://` on a loopback host with `--dev-listen`), one named twice
(`https://<host>:443` and `https://<host>` are one relay), or one on a host
name of its own address pairs, served, retiring or retired:

```
cloudfield-edge: --regional-relays: https://edge.example.com is on edge.example.com, a host of this edge's address pairs; a regional relay runs on a host of its own
```

The edge lists the relays in `regional_relays` of every `ready` it sends a
server; a server that does not know the field ignores it. To remove a relay,
remove its origin and restart the edge, then stop the relay. Adding or
removing a relay restarts the edge, which ends every connection once.

#### Checking the relays

The edge probes each relay at `GET /v1/relay` when it starts and every 20
seconds, waiting at most 5 seconds. A relay is `up` when it answers 200, is
not draining, holds this edge's key, alone or beside another
([Two edge keys](#two-edge-keys)), serves the origin as listed and has a
clock within 30 seconds of the edge's. One failed probe marks it `down` and
one good probe `up`; the edge logs each change once, as `relay: regional
relay down` with the reason or `relay: regional relay up`. A down relay never
makes the edge unready, and gets no connection: the edge carries the
connections of the servers that chose it.

Connections a relay carries end when it stops. Until the next probe, a
client the edge still sends there gets the relay's refusal, or no answer
within 3 seconds, connects through the edge instead and says so
([Regional relays](#regional-relays)). A server that cannot attach a
connection at the relay the edge named tells the edge at once that it has no
relay, so the edge carries its connections until that server's next
measurement ([How a server chooses](#how-a-server-chooses)); the edge
counts each such failure in `cloudfield_edge_refusals_total{reason="server did
not attach at the regional relay"}` and logs it with the server's error.

`cloudfield-edge relays list` reads the edge's `/readyz` on its metrics listener,
as `healthcheck` does (`--metrics-listen`, `CLOUDFIELD_EDGE_METRICS_LISTEN`), and
prints each relay's state, the reason when it is down, how many servers
holding a control channel chose it last, and how many connections it carries:

```sh
sudo -u cloudfield-edge cloudfield-edge relays list    # in a container: sudo docker exec cloudfield-edge cloudfield-edge relays list
```

```
REGIONAL RELAY                STATE  SERVERS  CONNECTIONS  REASON
https://relay-eu.example.com  up     3        7            -
https://relay-us.example.com  down   0        0            other edge key: the relay holds "SHA256:<fingerprint>", this edge's is SHA256:<fingerprint>; set the relay's CLOUDFIELD_EDGE_PUBLIC_KEY to the key field of https://edge.example.com/v1/edge
```

The reason is the probe's own error, its first 512 bytes and `...` when
longer, such as `Get
"https://<host>/v1/relay": dial tcp ...: connection refused`, `GET
https://<host>/v1/relay answered 503 Service Unavailable`, `draining`,
`other origin: the relay serves "<origin>"` or `clock off by <duration>,
more than 30s: set the clocks of the relay and the edge`. `--json` prints
the `relays` list of `/readyz`: `[{"origin", "state", "reason",
"servers", "connections"}]`. While the edge lists a relay, `/metrics` exports
`cloudfield_edge_regional_relay_up{relay}` (1 when up),
`cloudfield_edge_servers_by_regional_relay{relay}`, with `relay="edge"` for
servers that chose none, `cloudfield_edge_carried_connections{relay}` (the
connections the relay carries now) and `cloudfield_edge_handoffs_total{relay}`
(the connections handed to it since the edge started). `cloudfield_edge_splices`
and `cloudfield_edge_relayed_bytes_total` count only what the edge carries
itself.

#### How a server chooses

After each `ready` that lists regional relays, and every 10 minutes while
that control connection lasts, a server measures the edge (`GET /v1/edge`)
and each relay (`GET /v1/relay`) at once. It sends two requests to each on
one new connection and times the second, so DNS, TCP and TLS setup do not
count, within 5 seconds and through `HTTPS_PROXY` when it is set. A relay
answers only when it is not draining, holds the edge key the server pinned
and serves the origin as listed, which the edge's probe also checks. The
fastest to answer wins; the edge wins a tie, and when no relay answers. The
server reports its choice in a `home` message after every measurement, and
the edge counts a relay it does not list, and any choice sent on a control
connection below protocol 7, as none. A server whose edge is at
an `https://` origin never measures an `http://` relay. Servers from before
regional relays ignore the list, send nothing, and count as `edge`.

The choice decides who carries the server's next connections; connections
already open stay where they are. A server that could not attach a
connection at a relay reports no relay at once, and leaves that relay out
until its next measurement, which measures it like any other. On a network
that passes the server's `GET /v1/relay` but not its connection to the
relay, that relay can win every measurement: the first connection after
each fails there, and its client connects through the edge instead
([Regional relays](#regional-relays)), about once every 10 minutes.

`sudo cloudfield-server edge status` shows the latest measurement while the
server is connected. The server writes it to `edge/status.json` in its data
directory, and logs `edge: regional relay chosen` after its first
measurement on each control connection and when its choice changes:

```
regional    https://relay-eu.example.com answered fastest (edge 85ms, https://relay-eu.example.com 12.3ms, https://relay-us.example.com: GET https://relay-us.example.com/v1/relay answered 503 Service Unavailable), measured 4m12s ago
```

When the edge answered fastest the line starts `none: the edge answered
fastest`. A relay the server could not attach a connection at shows as
`<relay origin>: no connection could be attached there: <the error>`.

### Firewall

Allow inbound TCP 443 (IPv4 and IPv6), TCP 80 for certbot behind nginx, and SSH
on TCP 22, and refuse everything else (`sudo ufw default deny incoming`, `sudo ufw
allow` each port, `sudo ufw enable`). Without a reverse proxy, leave port 80
closed. A [regional relay](#regional-relays)'s host takes inbound TCP 443 and
SSH only, and clients and servers must reach it on 443.

> [!WARNING]
> Never limit port 22 to a source address in `ufw`. When your address changes,
> SSH times out and the way back in is a rebuild from a snapshot. Limit port 22
> in the provider's firewall instead. With port 22 open, SSH must refuse
> passwords: `sudo sshd -T | grep -E '^(password|kbdinteractive)authentication'`
> must print `no` on both lines. Open a second SSH connection before you close the
> session that ran `ufw enable`.

### Setting up nginx

Behind a reverse proxy, set up nginx before the first start. The commands are for
Debian or Ubuntu. Replace `auth.example.com` and `edge.example.com` with your
`<signin-host>` and `<relay-host>`, and `<email>` with the contact for the Let's
Encrypt account.

1. Install nginx and certbot:

   ```sh
   sudo apt-get update
   sudo apt-get install nginx certbot python3-certbot-nginx
   ```

2. Get a certificate for each host name, those of extra pairs too. Port 80 must be open. The deploy hook
   reloads nginx after each renewal:

   ```sh
   sudo certbot certonly --nginx --email <email> --agree-tos -d auth.example.com --deploy-hook "systemctl reload nginx"
   sudo certbot certonly --nginx --email <email> --agree-tos -d edge.example.com --deploy-hook "systemctl reload nginx"
   sudo certbot renew --dry-run
   ```

3. Check that nothing else listens on port 8443. The command prints only its
   header line when the port is free:

   ```sh
   sudo ss -ltnp 'sport = :8443'
   ```

   To use another port, change `proxy_pass` in both `server` blocks and
   `CLOUDFIELD_EDGE_PROXY_LISTEN` in `/etc/cloudfield-edge/cloudfield-edge.env`.

4. Install the two `server` blocks with your host names, then check and reload
   nginx. `nginx -t` prints `syntax is ok` and `test is successful`:

   ```sh
   src=https://raw.githubusercontent.com/3xDevOps/cloudfield/<release-tag>/packaging
   curl -fsSL "$src/nginx/cloudfield-edge.conf.example" |
     sed -e 's/<signin-host>/auth.example.com/g' -e 's/<relay-host>/edge.example.com/g' |
     sudo tee /etc/nginx/conf.d/cloudfield-edge.conf >/dev/null
   sudo nginx -t
   sudo systemctl reload nginx
   ```

5. When the edge will serve more than a few hundred connections, raise
   `worker_connections` in the `events` block of `/etc/nginx/nginx.conf` above
   the 768 Debian and Ubuntu ship with, then run `sudo nginx -t` and `sudo
   systemctl reload nginx` again.

### First start and checks

```sh
sudo systemd-analyze verify /etc/systemd/system/cloudfield-edge.service   # prints nothing when the unit is valid
sudo systemctl daemon-reload
sudo systemctl enable --now cloudfield-edge
journalctl -u cloudfield-edge -f
```

Check from another machine:

1. `curl -fsS https://<signin-host>/healthz` and `curl -fsS
   https://<relay-host>/healthz` each print `ok`.
2. `curl -sS -H 'Cloudfield-Edge-Version: 1' https://<relay-host>/v1/edge` prints the
   signing key and its fingerprint. `sudo ssh-keygen -lf
   /var/lib/cloudfield-edge/edge_key` on the edge prints the same one. Publish it
   where server operators compare it during `cloudfield-server edge trust`, and back
   the key up now.
3. On a laptop, `cfd login --edge https://<relay-host>`, confirm the code,
   then `cfd servers --edge https://<relay-host>`.
4. Enroll a canary server on another machine and keep it running:

   ```sh
   sudo cfd-server install --edge-url https://<relay-host>
   sudo systemctl daemon-reload && sudo systemctl enable --now cloudfield-server
   sudo cfd-server edge status        # edge key matches step 2; connection: connected since ...
   sudo cfd-server edge claim-code
   ```

   Then `cfd link --claim <code> --edge https://<relay-host>` and `cfd
   sessions` on the laptop.

### Monitoring

The metrics listener serves Prometheus text at `/metrics` on loopback; scrape it
on the edge host or over an SSH tunnel. Alert on `cloudfield_edge_throttled` equal to
1 (the egress budget is spent), on `cloudfield_edge_servers{state="claimed"}` falling
to near zero, and on a sustained rise in one
`cloudfield_edge_refusals_total{reason="..."}`; `reason="MCP connection limit"`
counts the `503 this server already has 8 MCP connector requests in progress`
answers. `cloudfield_edge_egress_month_bytes`,
`cloudfield_edge_github_errors_total` and `cloudfield_edge_mcp_waiting` (connector
requests waiting for a connection or for their server to return) are also
exported, and the series of each regional relay
([Checking the relays](#checking-the-relays)).

The edge writes to `edge.db` through one connection and a write waits at most
5 seconds for it. When that wait runs out for an enrollment's write, the edge
closes the server's control connection with status 1008 and `the edge is busy
and could not record this in time; try again shortly` (a `503` refusal), counts it in
`cloudfield_edge_refusals_total{reason="edge busy"}`, and logs `relay:
enrollments refused in the last second` with the `refused` count, at most once
a second and once more when the edge shuts down. The server treats it like
any failed connection: it logs the reason, waits 1 second plus a random part
of a window that doubles from 1 second up to 59 seconds, or up to 14 seconds
while it holds connections at a regional relay, and enrolls again. Every other write that
waits out the 5 seconds still fails as before.

`cloudfield-edge retiring` reads `edge.db` through a read-only connection, so it
never migrates or writes, and prints who the edge last saw on each origin pair,
or on the pair of `--origin <relay origin>`. On a database below schema 2 it
prints that nothing is recorded yet. The edge records only while an option that
retires a pair is set, then for every pair: each claimed server's relay origin
and build at each enrollment or claim, and its time; each pending sign-in's, device
token's and session's sign-in origin when it is issued; for a device token or
session issued earlier, the origin it is next used at, on the API or through the
relay, and for a device sign-in started earlier and completed while recording,
the origin it completes at, each marked as first seen there; a connector request
at most once an hour per server and relay origin, when the edge sends it on to
a connected, claimed server. Connector counts are those requests, which the
server may still have refused, for example for carrying no valid token;
requests the edge refused itself are not counted. `--json` prints `"status": "not_recorded"` with the schema below
schema 2, and `"status": "recorded"` with the report otherwise.

The report starts with the last known recording period: when it began, when the
edge last started recording, and its last clean stop, if any since. A recording
start more than 10 minutes after the last clean stop, or after an unclean stop,
begins a new period. A shorter run without the option in between writes
nothing, so the period does not show it, and neither does an image rolled back
in that time; what such a run issued has no origin. Per pair the report lists the servers
last enrolled or claimed at its relay origin (id, name, owner login, build,
when; a name or build that holds a non-printing character is printed quoted),
and counts by last use within 1, 7 and 30 days and in all: device tokens issued
at its sign-in origin, those first seen there, accounts with an unexpired
session there, accounts with device tokens there and none recorded at another
origin, and claimed servers that got connector requests through its relay
origin. A sign-in origin that two pairs name is counted under the one the edge
started with last. Tokens and sessions of a sign-in origin no recorded pair
names any more are listed apart, then what has no origin yet. An empty list is
not proof that nobody is left: an unclaimed server has no row
(`cloudfield_edge_servers_by_origin` counts the connected ones), and anything not
used since recording began has no origin.

A server's time is written at once with an enrollment that changes its
relay origin, build, name or access policy. An enrollment that changes none
of them refreshes the stored time only when that time is over an hour old,
and the edge writes such refreshes together every 10 seconds, so one shows in
the report within about 10 seconds. A write that fails is retried with the
next; a crash loses the refreshes not yet written, and a stop whose last write
of them fails is an unclean stop. Only this report reads the time: which pair
serves a server and what retiring a pair deletes do not depend on it.

`--json` prints the same as
`{"at", "status", "recording_since", "recording_started", "recording_stopped",
"origins": [{"relay_origin", "signin_origin", "signin_counted_under", "servers": [{"id", "name", "owner_login", "build",
"last_seen_at"}], "device_tokens", "device_tokens_seen", "session_accounts",
"device_only_accounts", "connector_servers"}], "unpaired": [{"signin_origin",
"device_tokens", "device_tokens_seen", "session_accounts",
"device_only_accounts"}], "unknown": {"device_tokens", "session_accounts",
"servers"}}`, each count as `{"1d", "7d", "30d", "total"}`, with non-printing
characters escaped as `\uXXXX`.

`cloudfield_edge_retired_requests_total{origin,kind}` counts the requests that
reach a host of a retired pair since the edge started, by that host's origin and
the kind of path: `server` (`/v1/server/`), `client` (the rest of `/v1/`),
`connector` (`/mcp`, `/.well-known/` and `/connectors/choose`) or `browser`
(everything else). It is exported only while `--retired-pairs` is set.

`/healthz` (`cloudfield-edge healthcheck`) is liveness. `/readyz` (`cloudfield-edge
healthcheck --ready`) answers 200 when the database answers within a second, the
public listener serves and the edge is not stopping, and 503 otherwise. From
outside the edge's network, probe `/healthz` on every host name and each one's certificate
expiry (`openssl x509 -noout -checkend 1814400`).

The edge logs to the journal (`journalctl -u cloudfield-edge`), including client
addresses for refused enrollments and failed TLS handshakes. When it refuses a
connector request for the 8-request limit it logs `relay: refusing MCP connector
requests for the connection limit` with the server id and how many of the
server's requests are in progress and waiting, once until a minute passes
without such a refusal for that server. Those are personal
data: set `MaxRetentionSec=` in `/etc/systemd/journald.conf.d/retention.conf`,
restart `systemd-journald`, and state the period in your privacy notice
([privacy.md](privacy.md#what-an-edge-stores)). nginx keeps its own access log in
`/var/log/nginx/access.log`.

When the edge cannot store the directory (members and invitations) a server
pushed, for example because the database is busy, it logs `relay: directory not
stored; retrying` with the server id, the `delay` before the next attempt (5 s,
doubling up to 60 s) and the error, and keeps the server connected. Until a store
succeeds the edge admits accounts and lists the server by the directory it
stored before. An account that directory names neither as a member nor by a live
invitation, and that does not own the server, is refused with `not a member of
this server` and does not see the server in its list. An account removed since
is still admitted by the edge and still sees the server listed; the server
refuses it itself. A newer push on the same connection replaces the one waiting
and keeps its delay. When the control connection ends the edge drops the waiting
push without trying it again; the server pushes its directory again when it
reconnects, and the edge stores that push at its usual pace of one store per
server every 5 s. Should that store fail too, its delay starts again at 5 s,
not at the old connection's delay.

A push whose store failed is dropped, not tried again, when an account deletion
owed to that server was recorded after the server pushed it, as `cloudfield-edge
accounts delete` records one: storing it would bring back the deleted account's
memberships. The check and the store are one database transaction, so a
deletion recorded while the store waits for the database is seen too. The edge
logs `relay: directory not stored; closing the control channel` with the server
id and an error ending `relay: an account deletion owed to the server came after
this push`, and closes the control connection. The server connects again, receives
the deletion, and pushes its whole directory, which the edge stores. The edge
stores no member entry from a server's directory for an account while that
server has a deletion pending for the account. The edge retains the request
until the server confirms removal or the server itself is removed or blocked.
If an older edge already discarded a request, ask the server administrator to
check the link and revoke access directly. Upgrading cannot recreate lost requests.
A legacy Google identity must also be unlinked by the administrator. Pending
GitHub removals do not wait on identities from that retired provider.

A directory that is wrong, rather than unstorable, shows in one of five ways:

- The server finds its own directory over 1000 entries or holding an invalid
  entry: it sends nothing and logs `edge: push directory` with the error to
  `journalctl -u cloudfield-server`. The edge keeps the connection and the directory
  it stored before.
- The frame is not JSON: it logs `relay: control channel closed` with an
  `edgeproto: decode control message` error and closes the control connection.
- The frame is JSON, but a field has the wrong type, for example an invitation
  whose `expires_at` is not a time: it logs `relay: control channel closed`
  with an `edgeproto: decode directory` error and closes the control connection.
- The frame decodes, but has more than 1000 entries or an invalid entry: it
  logs `relay: control channel closed` with an `edgeproto: invalid directory`
  error and closes the control connection.
- The edge refuses to store it, because it no longer has the server claimed,
  for example after `cloudfield-edge servers remove`: it logs `relay: directory not
  stored; closing the control channel` and closes the control connection.

### Starting a server for a connection

By default a connection to a server that is not connected is refused at once
with `503 server is not connected to the edge`. With `--wake-socket <path>`
the edge first asks a program on its own machine to start the server. That
program is yours: the edge only calls it. It pairs with a server that
[stops itself when idle](server-sleep.md).

The edge sends one request over the unix socket at `<path>`:

```
POST /v1/wake
Content-Type: application/json

{"server_id":"<server id>"}
```

Any `2xx` answer means the start was accepted. The edge then holds the
connection until the server enrolls, for at most 10 seconds from when the
request was sent, and opens it once. The request is sent once: a redirect
is not followed. Any other answer, a socket that
cannot be dialed, or no answer within 10 seconds ends the hold with the same
`503`, and the edge logs `relay: server not started for a connection` with
the error. If your program does not manage a server id, return a non-`2xx`
status for it immediately.

- Only an SSH connection whose device token is valid and whose account the
  server's directory admits starts a server. A bad token, a non-member, an
  unknown server and a claim connection never reach the socket.
- Connections to one server share one request and its hold, and a request
  names one server id. The hold ends when the server enrolls, when the
  request is refused or fails, or after the 10 seconds. If the server is
  still disconnected after the hold ends, the next admitted SSH connection
  can request another start.
- At most 64 servers are being started at once, and at most 4 of them for
  the connections of one account: a start counts for the account whose
  connection began it until its hold ends, also after that connection
  leaves. A connection that would begin a start past either limit is
  refused at once with the same `503`. A connection to a server already
  being started joins that start whoever began it, and at most 48
  connections wait on one server; one past that is refused the same way.
- A client that gives up leaves the hold. The request to the socket is not
  cancelled by it.
- An [MCP connector](#mcp-connectors) request starts no server, because the
  edge does not authenticate it. It waits only while an SSH connection is
  already starting its server, within the limit of 16 waiting requests.

### Egress budget

`--egress-budget` counts the bytes the relay copies, in both directions, per UTC
month. Once the count reaches the budget, all relayed connections together are
paced to 256 KiB/s (at most about 650 GiB more in a 31-day month) until the next
month. Nothing is cut off. It does not count TLS framing, so a provider meters
more than `cloudfield_edge_egress_month_bytes` shows. For a provider ceiling of C bytes
a month, set the budget below C minus 700 GiB (751619276800 bytes).

The count includes what the edge's [regional relays](#regional-relays)
copied: at each probe that finds a relay up, the edge adds the bytes the
relay reports since the probe before, so the one budget covers the edge and
its relays together and none has a ceiling of its own. The first probe after
the edge starts only records the relay's total: what a relay copied between
the last probe before a restart of the edge and that one is not counted.
Once it is spent the edge hands off no more connections and carries new
ones itself, paced. Connections already at a relay stay unpaced until they
end. The edge takes a relay's count as reported and saves it in `edge.db`,
so a count that spends the budget lasts until the next month. A relay's
bytes leave the relay's host, not the edge's: with no budget set, or a
budget above what a relay's provider allows, run relays where egress is
flat-rate or capped by the provider.

### Backup and recovery

`/var/lib/cloudfield-edge` holds `edge.db` (accounts, devices, claimed servers and
owners, owed deletions and blocks; secrets only as SHA-256 hashes), `edge_key`
(the Ed25519 signing key, mode 0600), `backups/`, lock files and, with the
edge's own certificates, `acme/`. Keep it on a local filesystem: `flock` does not
lock across NFS. What a power loss can roll back in `edge.db` is under
[Limits](#limits).

Copy `edge_key` once, offline, right after the first start. It never changes,
and whoever holds a copy can act as the edge, so encrypt it. If it is lost while
`edge.db` holds accounts or servers, the edge does not start (`signing key ... is
missing, and edge.db holds accounts or servers that pin it`): put it back with
`cloudfield-edge restore --key <key file> <database backup>`. With no copy, start over
with a new data directory, and every server refuses the new key with `edge key
changed` until `sudo cloudfield-server edge trust`.

Back `edge.db` up daily. `cloudfield-edge backup` copies a consistent snapshot while
the edge runs, to a directory, a new file, or `-` for standard output;
`--with-key` copies `edge_key` too:

```sh
sudo install -d -o cloudfield-edge -m 0700 /var/backups/cloudfield-edge
sudo -u cloudfield-edge cloudfield-edge backup /var/backups/cloudfield-edge/
docker exec cloudfield-edge cloudfield-edge backup - > edge-$(date -u +%Y%m%d).db
```

`backup` never removes old copies, and a full volume stops the next upgrade, so
rotate them and copy them off the machine. A lost `edge.db` forgets every
account, device token and owner: each client runs `cfd login` again, and each
server drops its owner and logs ``edge: the edge does not know this server's
owner; claim it again with a code from `cloudfield-server edge claim-code` ``.
Members, roles and devices live on the servers and survive. Restoring an older
backup brings back device tokens revoked since; a device revoked on a server
stays revoked there.

Also keep `/etc/cloudfield-edge/` and, behind nginx, `/etc/letsencrypt/` and
`/etc/nginx/conf.d/cloudfield-edge.conf`, or the steps to recreate them.

To restore, stop the edge and run `cloudfield-edge restore` as its user. It checks
the copy, saves the current database to `backups/edge-before-restore-<UTC
time>.db` and puts the copy in place. `--key <file>` restores `edge_key` too. With
the edge running it is refused: `another cloudfield-edge process holds the lock: ...
stop it first`.

```sh
sudo systemctl stop cloudfield-edge
sudo -u cloudfield-edge cloudfield-edge restore /var/lib/cloudfield-edge/backups/<backup>.db
sudo systemctl start cloudfield-edge
```

### Upgrades

```sh
sudo -u cloudfield-edge cloudfield-edge backup /var/lib/cloudfield-edge/backups/
# download and check the new binary as in Installing, then:
sudo install -m 0755 cloudfield-edge-linux-<arch> /usr/local/bin/cloudfield-edge
sudo systemctl restart cloudfield-edge
```

In a container, back up with `docker exec <container> cloudfield-edge backup
/var/lib/cloudfield-edge/backups/` and start the new tag's container with the same
volume. Fetch the new release's unit and environment example too, and compare them
with yours. Relayed connections drop for a few seconds and sessions are unaffected.
Upgrade the edge before its servers: an older server or client is refused with
`upgrade required: <minimum>`.

The database migrates forward on start, after the edge copies `edge.db` to
`backups/edge-v<from>-v<to>-<UTC time>.db`. Without a good copy (usually a full
disk or an unwritable `backups/`) it does not migrate and exits with `the edge
does not migrate without a verified backup`. An older binary can refuse a migrated
database, and the error names the backup to restore. To roll back, stop the edge,
restore that backup with the new binary or image (older releases have no
`restore`), then start the older one. Writes made since the upgrade are lost. To
check first, run `docker run --rm -v <data>:/var/lib/cloudfield-edge <old image> schema
--json` and restore the backup when `supported` is below `compat_floor`.

Schema 7 adds the Cloudfield edge's account agreement record. It retains
schema 6 as its compatibility floor. Upgrade receipt readers together with
the edge: they require the matching schema. A schema 6 edge does not enforce
agreement. To roll back below schema 6, restore the pre-upgrade backup.
Changes since that backup will be lost.

#### Rolling back below signed control messages

An edge signs its control messages to every server whose `hello` asks for it
([Checking the connection](#checking-the-connection)), and such a server records
that it does. Rolling the edge back to a release that does not sign them is
refused by every server that has recorded them: each keeps retrying and logs
`... did not sign its control messages on this connection (the ready is not
signed) ...`, until the edge is updated again or that server's operator runs
`sudo cloudfield-server edge trust`, with the service's `--config <file>` if it
has one. The updater's protocol check on
`--rollback` does not cover this: signing is a capability the server asks for,
not an edge protocol number, so `cloudfield-edge-update --rollback` goes to such a
release without a warning. Roll back below it only when you can update again or
reach every server's operator.

The updater's protocol check does not cover the edge's record of servers that
sign their control messages either. An edge rolled back below the release that
keeps it reads no record and accepts unsigned messages from every server; the
records stay in `edge.db`, and the edge refuses again once it is updated again.

#### Update servers that must stay claimable first

An edge from the release with the manual step `signed-claims` takes a claim,
and a claimed server's request to leave, only from a server whose control
messages are signed ([Server id and claiming](#server-id-and-claiming)).
Before you update it, every server that must stay claimable, re-claimable or
able to leave through this edge runs a release whose server signs its control
messages (`sign_frames`) and has a host key that is not DSA, which never
signs; any other server cannot be claimed, re-claimed or leave through this
edge until it is updated or given a host key of another type, and its owner
can still remove it with **Remove** on the edge's Servers page. Claimed
servers keep working. The step is blocking, so `cloudfield-edge-update` holds until
you run `sudo cloudfield-edge-update --manual-steps-done` ([When an update
stops](#when-an-update-stops)). The updater's protocol check does not cover
this: signing is a capability, not an edge protocol number.

A release below the one that waits for the edge's answer prints `left <url>`
even when the edge refuses its leave, forgets its owner and empties
`edge-url`, while the edge keeps the server. You can also remove it with
`cloudfield-edge servers remove <server id>`.

### Automatic updates

`cloudfield-edge-update` ([`scripts/edge-update.sh`](../scripts/edge-update.sh))
updates an edge, or a [regional relay](#updating-a-regional-relay), that runs in
Docker Compose to the newest release on a channel: `nightly`, `beta`, `stable`
(the default) or `latest`.
A systemd timer runs it daily at 04:00 UTC with up to an hour's random delay. It
never moves to a lower build number than the running release's signed manifest
carries, whatever the version says (an edge whose image predates release
channels compares versions instead), and never runs a digest that a signed
release does not name.
Before it switches, it checks with `cosign` that `promote-edge.yml` on `main`
promoted the digest onto the host's channel (except on `latest`), runs `cloudfield-edge release-check` from
the running image, and backs the database up to
`backups/pre-update-<version>-<UTC time>.db`. A blocking manual step holds the
update: it exits 3 and changes nothing. After `docker compose up -d --wait` it
checks that the edge is ready, serves the same key fingerprint and gets its
claimed servers back (within 10%). If a check fails it rolls back, restoring the
backup only when the old release cannot run the migrated database, and skips
that digest from then on.

Logs are in `journalctl -u cloudfield-edge-update`. It needs Docker with Compose,
`curl`, `flock`, `jq` 1.6 or later and [cosign](https://github.com/sigstore/cosign)
3 on the host, and the edge running from
[`packaging/edge/compose.yaml`](../packaging/edge/compose.yaml) in
`/opt/cloudfield-edge` behind Traefik on the external network `proxy` (a relay runs
from [`packaging/edge/compose.relay.yaml`](../packaging/edge/compose.relay.yaml)
there, with nothing in front). Give Traefik a
fixed address, put it in `CLOUDFIELD_EDGE_TRUSTED_PROXIES`, and keep
`forwardedHeaders.trustedIPs` and `forwardedHeaders.insecure` unset on the entry
point the edge uses.

The hosted Cloudfield Edge service follows `stable`, like any host left on the
default.

#### Installing the updater

At the release tag you install, copy `scripts/edge-update.sh` to
`/usr/local/sbin/cloudfield-edge-update`, `packaging/edge/cloudfield-edge-update.env.example`
to `/etc/cloudfield-edge-update.env` (on the edge's host, set
`CLOUDFIELD_EDGE_UPDATE_RELAY_URL`; the file documents the other settings, such as
`CLOUDFIELD_EDGE_UPDATE_CHANNEL`, default `stable`), and the three
`cloudfield-edge-update*` units from `packaging/systemd/` to `/etc/systemd/system/`.
Pin the running digest, check it, and start the timer:

```sh
echo 'CLOUDFIELD_EDGE_DIGEST=sha256:<digest>' | sudo tee /opt/cloudfield-edge/.env
sudo cloudfield-edge-update --check            # verifies the running digest; changes nothing
(cd /opt/cloudfield-edge && sudo docker compose up -d --wait cloudfield-edge)
sudo systemctl daemon-reload
sudo systemctl enable --now cloudfield-edge-update.timer cloudfield-edge-update-recover.service
```

`CLOUDFIELD_EDGE_DIGEST` must be the release's index digest, the `Digest:` that
`docker buildx imagetools inspect ghcr.io/3xdevops/cloudfield-edge:<release-tag>`
prints, not a platform digest. Otherwise every run stops with `the running
release <tag> signs the edge image <index digest>, not the running <digest>; pin
the edge to the index digest <index digest>`.

To change channel, set `CLOUDFIELD_EDGE_UPDATE_CHANNEL` and run `sudo
cloudfield-edge-update --check`: it accepts a running release promoted on the old
channel, but the next one must be promoted on the new channel. An edge that
leaves `nightly` stays on its build until the new channel reaches it; until
then each run exits 1 with `refusing to upgrade: <tag> (build <n>) is older
than the running <tag> (build <n>)`. An edge
whose image prints no `build` in `version --json` predates channels and cannot
verify a nightly release: update it once on `beta` or `stable` first.

Without cosign or jq `--check` fails with `cosign not found` or `jq not found`.
An edge whose image predates `version --json`, `release-check`, `backup` and
`schema` makes every run exit 1 with `<image>@<digest> predates ...`.
Upgrade it by hand once ([First upgrade](#first-upgrade)). To be told about
failures, add `OnFailure=` to the service.

#### Updating a regional relay

On a [regional relay](#regional-relays)'s host, install the updater as above,
without `CLOUDFIELD_EDGE_UPDATE_RELAY_URL`, and start its timer as below. It
updates a relay when the command of the `cloudfield-edge` service in
`/opt/cloudfield-edge/compose.yaml` starts with `relay`, as in
[`packaging/edge/compose.relay.yaml`](../packaging/edge/compose.relay.yaml). It
pulls, checks the promotion attestation, runs `release-check` from the running
image and switches with `docker compose up -d --wait`, then checks that the
relay reports the new release and passes `cloudfield-edge healthcheck --ready`;
otherwise it rolls back to the previous digest and skips the new one from then
on. A relay has no database, edge key or claimed servers, so there is no
backup, no fingerprint or server check and no restore. `--rollback` returns to
the previous release the same way. `release-check` holds a relay as it holds
the edge, so a blocking manual step holds each relay with exit 3 until `sudo
cloudfield-edge-update --manual-steps-done` on its host
([When an update stops](#when-an-update-stops)).

Updating the edge and updating a relay each end the connections the relay
carries. So that they do not end twice in the edge's window, 04:00 UTC plus up
to an hour, run each relay's updater before it. Write the timer's drop-in
before `systemctl enable --now`: a timer that has already run counts the new
time from its last run, so when a 02:00 has passed since then it runs within
the hour.

```sh
sudo mkdir -p /etc/systemd/system/cloudfield-edge-update.timer.d
printf '[Timer]\nOnCalendar=\nOnCalendar=*-*-* 02:00:00 UTC\n' | sudo tee /etc/systemd/system/cloudfield-edge-update.timer.d/window.conf
sudo systemctl daemon-reload
sudo systemctl enable --now cloudfield-edge-update.timer cloudfield-edge-update-recover.service
systemctl list-timers cloudfield-edge-update.timer   # NEXT: 02:00 UTC plus up to an hour
```

The empty `OnCalendar=` drops the unit's 04:00 time; without it the timer
fires at both.

A server that could not attach a connection at the relay while it restarted
sends its connections through the edge until its next measurement, within
about 10 minutes, chooses the relay again
([How a server chooses](#how-a-server-chooses)).

#### First upgrade

In `/opt/cloudfield-edge`, after checking the new digest's promotion attestation as
in [Verifying an image](#verifying-an-image):

```sh
sudo docker compose stop cloudfield-edge
sudo cp -a data data.pre-update
sudo sed -i 's/^CLOUDFIELD_EDGE_DIGEST=.*/CLOUDFIELD_EDGE_DIGEST=sha256:<digest>/' .env
sudo docker compose up -d --wait cloudfield-edge
```

`data.pre-update` is the copy to restore if the release fails. From then on the
updater does the rest.

#### When an update stops

- A `held` update needs a manual step. Read it in the journal (the
  `cloudfield-edge: hold: <reason>` lines), take it, then run `sudo cloudfield-edge-update
  --manual-steps-done`. A hold because the running release is older than
  `min_upgrade_from` is refused with `--manual-steps-done passes only blocking
  manual steps`: upgrade by hand to a release at or above it first.
  An edge whose release has a build number compares itself with
  `min_upgrade_from` and each step's `since` by the builds in their signed
  manifests; when one cannot be read, the step counts as needed and the floor as
  not met, and the reason names the tag. A boundary that names a beta not yet
  published therefore holds nightly hosts until that beta is published.
- A `broken` state means the rollback failed, and every run exits 1 with
  `state is broken since <time>: <reason>`. Run the edge on a release you trust
  (put its digest in `.env`, restore a backup first if `schema --json` asks for
  it, then `docker compose up -d --wait cloudfield-edge`) and delete
  `/var/lib/cloudfield-edge-update/state`.
- A digest in `/var/lib/cloudfield-edge-update/failed` is skipped on every run. Delete
  its line to try it again.
- `/var/lib/cloudfield-edge-update/releases/<tag>.json` and `.json.sig` are the signed
  manifests `release-check` verified, kept so updates still order after GitHub
  prunes the release the edge runs (nightlies after 3 days). An update switches
  only once the new release's copy is kept; otherwise nothing changes and the
  next run retries. A copy that does not verify is
  refused with `saved <file>: ... is not signed by a trusted release key`; delete
  both files and the next run downloads them again. Without a copy, `release-check`
  downloads the manifest, so an edge whose release was pruned before a copy was
  kept stops with `the running release: release <tag> has no signed
  cloudfield-release.json`: upgrade it by hand to the channel's current release
  ([First upgrade](#first-upgrade)).
- A host that reboots mid-update is recovered at boot by
  `cloudfield-edge-update-recover.service`, or by `sudo cloudfield-edge-update --recover`.
- An updater copied before the repository took its current name refuses every
  promotion made since: each run exits 1 with `<tag> (<digest>) on <channel> has
  no valid promotion attestation from promote-edge.yml on main`, after cosign's
  error naming the signer it got. Install the new updater on every host before
  the first promotion after the rename, from the release you install:

  ```sh
  curl -fsSL -o edge-update.sh https://raw.githubusercontent.com/3xDevOps/cloudfield/<release-tag>/scripts/edge-update.sh
  sudo install -m 0755 edge-update.sh /usr/local/sbin/cloudfield-edge-update
  sudo cloudfield-edge-update --check
  ```

`sudo cloudfield-edge-update --rollback` returns to the previous release. If that
release cannot run the migrated database it changes nothing and exits 1 with the
backup's age, because restoring loses every account, device and server change
since. To roll back anyway, add `--restore-backup`. While the edge's
`CLOUDFIELD_EDGE_ORIGIN_PAIRS` is set, it also refuses a release whose `version
--json` reports an edge protocol below 6, which serves only the first
[address pair](#more-than-one-address-pair), and exits 1 with `... reports no
edge protocol 6 or later in version --json`. Remove the setting first, or add
`--drop-origin-pairs` to cut off the servers enrolled at the other pairs. The
rollback after a failed update returns to the release that ran before and is
never refused. Neither check covers a rollback below the release that signs
control messages, which servers refuse until the edge is updated again or each
runs `edge trust` ([Rolling back below signed control
messages](#rolling-back-below-signed-control-messages)).

### Promoting an edge release to stable

This is for maintainers. The image tags `nightly`, `beta` and `stable` move
only through `.github/workflows/promote-edge.yml`, which copies the exact
index the release signed and attested; it never builds, and never moves a
tag to a lower build. Each move publishes an `edge-promotion/v1` attestation
naming the tag's channel, which hosts check ([Verifying an
image](#verifying-an-image)). The attestation is signed by `promote-edge.yml`
on `main`, which hosts pin, so only a run of that file on `main` moves a tag.

| Tag | Moved by | When |
| --- | --- | --- |
| `nightly` | `nightly.yml` calling `promote-edge.yml` | each nightly it publishes; the tag takes only a nightly release |
| `beta` | `promote.yml` calling `promote-edge.yml` | each time Promote moves `beta.json`, on a promotion to stable too. A hotfix moves `beta.json` only when it is above it, and never `:beta`, which follows at the next Promote |
| `stable` | an admin dispatching `promote-edge.yml` | by hand, as below |

Promote never waits on `stable`: an admin promotes a release's image once
it has been published for 24 hours. Edges on the previous stable keep
working meanwhile, because their compat floors let an older edge serve
updated servers. A stable that raises a compat floor cannot wait, so promote
its image at once with `soak_override_reason`.

```sh
docker buildx imagetools inspect ghcr.io/3xdevops/cloudfield-edge:<tag>   # Digest:
gh workflow run promote-edge.yml -f tag=<tag> -f digest=sha256:<digest>
# sooner than 24 hours after publication:
gh workflow run promote-edge.yml -f tag=<tag> -f digest=sha256:<digest> -f soak_override_reason='<why>'
```

The run refuses, with these errors:

- `release <tag> is a draft; promote only a published release`;
- `<tag> is a <channel> release, which cloudfield-edge:stable does not take`
  (`stable` takes a stable release, or one from before channels; `beta` anything
  but a nightly);
- `<tag> was published <n> hours ago; wait until 24 hours have passed or give soak_override_reason`;
- `ghcr.io/3xdevops/cloudfield-edge:<tag> is <digest>, not <digest>` when the
  digest you passed is not the tag's index;
- `ghcr.io/3xdevops/cloudfield-edge:stable carries <tag>; release-check refuses to move it to <tag> (see its output above); promote a release between them first if <tag> upgrades only from a later one`
  when the new release is not above the carried one by build, or its
  `min_upgrade_from` is above the carried one. A blocking manual step does
  not refuse the move: edges on the channel hold until their operator
  takes it.

The admin check applies to a dispatch for `stable` only. `beta` moves only
from `promote.yml` and `nightly` only from `nightly.yml`, each running on
`main`; `promote-edge.yml` refuses a call from any other workflow or ref.

### Operator commands

Run them as the edge's user: they refuse any other user than the owner of
`edge.db`. `--data` (default `CLOUDFIELD_EDGE_DATA`, else `/var/lib/cloudfield-edge`) goes
before the argument. They never migrate while an edge runs, so use the running
edge's binary or image, as `docker exec <container> cloudfield-edge servers list`
does. `reviewer`, `relay` and `relays list` are the exceptions: none opens
`edge.db`; `relay` runs on a host of its own and `relays list` reads only the
metrics listener, as `healthcheck` does. None admits a device or an account
to a server. Only `servers provision` and
[`servers provision-install`](#order-receipts) record an owner. The server
admits that owner only with a signed statement that names the same server
id and account.

```sh
sudo -u cloudfield-edge cloudfield-edge servers list
sudo -u cloudfield-edge cloudfield-edge servers remove <server id>
sudo -u cloudfield-edge cloudfield-edge servers block <server id>
sudo -u cloudfield-edge cloudfield-edge servers unblock <server id>
sudo -u cloudfield-edge cloudfield-edge servers accept-unsigned <server id>
sudo -u cloudfield-edge cloudfield-edge servers provision [--anchor <anchor>] <order file>
sudo -u cloudfield-edge cloudfield-edge accounts list
sudo -u cloudfield-edge cloudfield-edge accounts block github:<user id>
sudo -u cloudfield-edge cloudfield-edge accounts unblock github:<user id>
sudo -u cloudfield-edge cloudfield-edge accounts delete github:<user id>
sudo -u cloudfield-edge cloudfield-edge retiring [--origin <relay origin>] [--json]
sudo -u cloudfield-edge cloudfield-edge reviewer --login <login> --server-id <server id> <file>
sudo -u cloudfield-edge cloudfield-edge relays list [--json]
```

| Command | Effect |
| --- | --- |
| `servers remove` | Forgets the server's claim and directory and refuses new connections. The server learns it is unclaimed when it next connects, which also ends the ssh connections relayed to it before the removal unless their accounts may connect to it again by then, and its administrator claims it again with a new code. The edge accepts a server's claim report that arrives within 60 seconds of granting the claim connection, and can record it after the removal. To keep a pending claim from being recorded, use `servers block`, which no claim passes |
| `servers block` | Forgets the claim and directory and refuses new connections as `remove` does, and refuses the id at enrollment with `server is blocked by this edge's operator`; the block itself ends no connection already relayed to it |
| `servers accept-unsigned` | Clears the edge's record that the server signs its control messages ([Checking the connection](#checking-the-connection)), so its next connection is accepted with unsigned ones. A signed `signing` message records it again |
| `servers provision` | Records the server a signed order names as claimed by the account it names, before that server first connects ([A server a program made](#a-server-a-program-made)). The order file is the server's provisioning file; the command reads its key certificates and owner statement and checks them under `--anchor` (default `CLOUDFIELD_EDGE_OPERATOR_ANCHOR`), the operator's root public key in unpadded base64url, never under the anchor the file carries. A command you run by hand does not read the unit's environment file, so pass `--anchor` there. Without an anchor it is off: `cloudfield-edge servers provision is off: this edge has no operator anchor`. The file must be readable by the edge's user, owned by it or by root, and not writable by its group or by others. The record keeps the order's server id and account only. The account must have signed in at this edge. The same order again succeeds; an order for a server that has any other record, or for a blocked server or account, is refused and changes nothing |
| `accounts block` | Deletes the account's sessions, device tokens and pending sign-ins, and refuses its sign-ins with `account is blocked by this edge's operator`. Servers it owns stay claimed |
| `accounts delete` | What the person's own deletion does, except that it closes no live connection and each server receives the deletion at its next enrollment. A block stays |
| `retiring` | Prints who the edge last saw on each origin pair ([Monitoring](#monitoring)). It changes nothing |
| `reviewer` | Writes a [reviewer account](#reviewer-account) file, mode 0600, with a new random password, and prints the password once. It touches no database; the edge reads the file at start |
| `relay` | Runs a [regional relay](#regional-relays). It reads no database and holds no signing key, so it grants nothing |
| `relays list` | Prints the edge's regional relays as it last probed them ([Checking the relays](#checking-the-relays)). It changes nothing |

`servers unblock` and `accounts unblock` lift a block. Connections already open
stay up until they end or the edge restarts (`sudo systemctl restart
cloudfield-edge`). A server id comes from a host key anyone can generate, so blocking
an id stops that one server, and a blocked person can sign in with another GitHub
account. Anyone who signs in can claim a server and relay SSH to it. When a server
or an account misuses the relay, block it.

### Order receipts

To confirm which file the edge installed before a server connects, run
these local commands as the edge user. They are off by default. Start the
updated edge once to upgrade its database. Set
`CLOUDFIELD_EDGE_PROVISION_RECEIPTS=1` for each command that needs them.
Leave it unset to turn them off.

Before signing, save a fresh random 128-bit installation id as 32 lowercase
hexadecimal digits. Use it for all three commands. The account must have
signed in at this edge. Replace `42` with its numeric GitHub id.

```sh
export CLOUDFIELD_EDGE_PROVISION_RECEIPTS=1
cloudfield-edge servers provision-check --installation-id "$id" "$server" github:42
cloudfield-edge servers provision-install --installation-id "$id" --anchor "$anchor" provision.json
cloudfield-edge servers provision-read --installation-id "$id" "$server"
```

Check for `{"eligible_absent":true}` before signing. This reserves nothing.
Install checks again and records the claim and receipt together. Use the
same file and trusted root public key as for [a server a program
made](#a-server-a-program-made). The file's anchor must match that key.
Every identity certificate in the file must remain valid through the
statement’s expiry.

Install and read print one JSON object. Check `installation_id`, `server_id`,
`owner` (`type`, `provider`, `subject`), `statement_id`, `issued_at` and
`not_after` against your order. The times are UTC to the second.
Compare `provisioning_sha256` with the lowercase SHA-256 digest of the
exact bytes delivered to the server, including any trailing newline.

If the install reply is lost, use only `provision-read`. Never sign again
or repeat the install. Keep the server stopped on any mismatch, nonzero
exit or `cloudfield-edge: order unavailable`. A receipt expires at `not_after`.
A change of owner, removal, blocking either party or restoring the edge
database retires it. The edge retains the ids, digest and times to prevent
reuse. A claim made by `servers provision` has no receipt. A receipt confirms
the edge record only. Check `cfd-server edge status` after startup to see
whether the server took the owner.
