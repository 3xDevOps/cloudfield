# Edge remote access
As a member or admin, connect to Cloudfield with GitHub or [run your own relay](#running-your-own-edge).

## Using an edge

An **edge** signs you in and relays SSH between your computer and
a Cloudfield server. Both dial out over HTTPS. Neither needs a public
inbound port. On the project edge use `https://edge.cloudfield.ai`
for relay commands and `https://auth.cloudfield.ai` for account pages.
Replace angle brackets and their contents before running commands.
Use `cloudfield` if the `cfd` alias is unavailable.

- With an invitation, [sign in and link](#signing-in-and-linking).
- On a new server, [check the connection](#checking-the-connection),
  then [claim ownership](#server-id-and-claiming).
- For a [lost device](#revoking-access), revoke access on the edge and each server.
- For other failures, check [outages](#during-an-edge-outage) or [account recovery](#recovering-a-github-account).

### How it works

The edge sees who connects to which server and when. SSH encrypts Git,
commands and terminals end to end. [Remote MCP](#mcp-connectors) traffic
is readable at the edge. The server decides what each member can do.

| Term | What to check |
| --- | --- |
| Account | Your GitHub numeric user ID identifies you across login changes. |
| Device | One client installation has its own key and a token per relay address. Signing in on a new device gives it your member permissions. |
| Server ID | A 26-character ID derived from the SSH host key. Your saved connection (link) checks the key against it on every route. |
| Owner | The account that claims the server at the edge. Server roles govern administration separately. |

### Signing in and linking

On the Cloudfield-operated edge, choosing **Sign in with GitHub** above
the notice means you agree to the [Terms of Service](https://cloudfield.ai/terms)
and [Acceptable Use Policy](https://cloudfield.ai/acceptable-use).
The edge records agreement after successful sign-in. Review separately
if prompted after skipping the notice or a version change. You can still
sign out or delete your account. Agreement grants no device or connector
access. Independent edges do not require this step.

1. On your computer run `cfd login`. Open the printed address and enter
   the code within ten minutes. Check the code, device name, key and
   originating address. **Not this browser's address** flags a difference.
   Deny any request you did not start. Choose **Confirm sign-in** and
   check `Signed in as` for your login.
2. Run `cfd servers`. Check the server name, ID, `ACCESS` and `INVITED`.
   An invitation can require the link even without an `INVITED` mark.
3. Linking sets your default server. Use the whole invitation from
   your admin, including the secret after `#`. On Windows use
   `cloudfield` to preserve `&` and `%`.

   ```sh
   cfd link '<join link>'
   ```

   Check `Connected to server` for the expected ID, member and role.
   Run `cfd status` and [check your workspace](teams.md#check-your-workspace).

| Option or result | When to use it |
| --- | --- |
| `--edge '<relay-url>'` | Set it for another edge on `login`, `logout`, `logout --delete-account`, `servers`, `link '<server-id>'` and `link --claim '<code>'`. A full join or claim link supplies its own address. Without a selection, the CLI prefers the sole signed-in edge, then hosted tokens, then hosted links. Otherwise it uses the current hosted address. |
| `cfd login --json` | A script can relay `user_code`, `verification_uri` and `expires_at` from the `pending` line. No browser opens. Check `signed_in`, or `failed` and `error` with exit 1. It never prints the token. |
| `cfd link '<server-id>'` | Use an ID from your admin. This also accepts eligible invitations by sign-in. A bare host only relinks a [previous address](networking.md#a-direct-address). |
| `cfd link --from-edge '<server-id>'` | The edge supplies the ID and could substitute another server. Before confirming, compare the fingerprint with `sudo ssh-keygen -lf /var/lib/cloudfield/ssh/host_ed25519_key` on the server. Noninteractive use requires `--yes`. |
| `--addr host:2222` | Try a [private route](networking.md#a-direct-address) first. A successful link alone does not prove which path worked. |
| `--repo '<path>'` | Sets the clone's remote to use `<server-id>.edge.cloudfield.invalid` and configures `core.sshCommand` for `edge-ssh`. Check the printed remote and `git remote -v`. Cloudfield replaces an earlier Cloudfield command but prints the needed change for a custom command. |
| `your GitHub sign-in is over 24 hours old` or missing invitation | Sign in again. Login and verified email match invitations for 24 hours after GitHub sign-in. Use the admin's link. |

#### Device lease

Your registered device key works on a direct or Tailscale address for
24 hours after a claim or connection through the edge. Direct use never extends it.
Cloudfield checks expiry after verifying the device key. It closes expired
direct connections within three seconds, subject to the
[reply exception](#revoking-access). Relayed connections have no lease limit.

For `the edge has not vouched for device`, run `cfd link '<server-id>'`
without `--addr`. This resets the default link. Check `Connected to server`. Automatic fallback also
renews the lease, silently for the discovered tailnet route. For
`this server has no edge`, the admin must re-enable the edge and, after
leaving it, claim again.

### Turning it on

New `cloudfield-server install` and `cloudfield-server setup` installations
enable the project edge. For a disabled server keep console access.
The service trusts the first edge key it sees and saves it as the **pin**.
Anyone controlling the edge can impersonate members. Confirm the address
and published fingerprint independently before connecting.

1. On the server inspect `systemctl cat cloudfield-server`. The shipped unit
   uses `--config /etc/cloudfield/server.conf`. Match any custom file with
   `--config '<file>'` on server configuration and edge commands. A service
   flag overrides the file. Set `HTTPS_PROXY` in `/etc/cloudfield/cloudfield-server.env`
   if required.
2. On the server run

   ```sh
   sudo cloudfield-server config set edge-url https://edge.cloudfield.ai
   ```

   Check the printed `edge-url`. If you need to pin before first use,
   run `sudo cloudfield-server edge trust` and confirm only a matching key.
3. Restarting interrupts connections. On the server run

   ```sh
   sudo systemctl restart cloudfield-server
   ```

   Repeat `sudo cloudfield-server edge status` until you see `connected since`.
   Exit 3 is normal in the first few seconds. Check the [status rows](#checking-the-connection) before claiming.

| Other task | Consequences and steps on the server |
| --- | --- |
| Disable the relay | Nobody new can join. Device access on private routes expires within 24 hours of the last relayed connection. Existing tailnet logins and the console remain. Run `sudo cloudfield-server config set edge-url ""`, then restart. Status says `the edge is off`. Re-enable with the original URL to return. |
| Change to a different edge | First get its address and published fingerprint. Run `sudo cloudfield-server edge leave`, `sudo cloudfield-server config set edge-url '<relay-url>'`, then `sudo cloudfield-server edge trust`. Confirm only the published key. After restarting, use [console recovery](#console-recovery) if the old relay was your only route. With a working direct link, a super admin signed in at the new edge can run `cfd edge connect`. For a new address of the same edge, [move](#moving-to-another-address-of-the-edge) instead. |
| Leave | `sudo cloudfield-server edge leave` also requests removal, forgets the local owner and claim code on success and keeps the pin. Check for `left` and verify removal on the sign-in host's `/servers` page. Restart to apply the empty URL. Returning requires another claim. |
| `edge-url is unchanged` | The leave failed. Check the error. An unsigned connection cannot remove a claimed server. Its owner can choose **Remove** on **Servers** even when offline. The operator can use `servers remove`. |
| `the edge did not answer within 15s` | Local removal can succeed while the edge still lists the server. Check **Servers** and remove the entry. |
| Suspected compromise | Changing keys or leaving cannot undo access already granted. On the server check first-seen times with `sudo cloudfield-server device review`. Revoke devices registered since the earliest possible compromise and [audit accounts](#recovering-a-github-account). |

### Moving to another address of the edge

One edge can serve several relay addresses. Moving between them keeps the
pinned key, owner and members. Existing links and connectors keep working
until the operator [retires the old address](#retiring-an-address-pair).

1. Confirm the new relay address with the operator. On the server run

   ```sh
   systemctl cat cloudfield-server | grep ExecStart
   sudo cloudfield-server edge status
   ```

   Require exit 0 from status and no `--edge-url` on `ExecStart`. That flag
   overrides the file this move changes. For a custom options file add
   `--config '<file>'` to the end of each `cloudfield-server` command.
2. Run

   ```sh
   sudo cloudfield-server edge move https://edge-new.example.com
   ```

   Check for `enrolled at` the new address and `still pinned`.
   A refusal leaves `edge-url` unchanged.
3. Restarting interrupts connections. Run `sudo systemctl restart cloudfield-server`.
   Repeat status until it shows `connected since` at the new address with
   the same key and owner and no `running` row.

To undo the move, run the printed `to move back` command and restart.
A move off a retiring or retired address cannot be undone.

| Status or refusal | Action |
| --- | --- |
| `retiring` | Run the printed `edge move` command before the operator retires the address. |
| `410 Gone` | The old address is retired. Run the same move. It succeeds only if the new address proves the retirement with the pinned key. |
| `no longer answers for this edge` | Confirm the new address and fingerprint with the operator. Then run the printed `config set edge-url` command and restart. |
| `no edge key is pinned` | Let the server connect once and retry. If the old address is gone, confirm the new one as above, set `edge-url`, run `sudo cloudfield-server edge trust` and restart. |
| `presents edge key` | Another edge answers there. Stop and check the address with the operator. |
| `speaks edge protocol` or `announces the relay addresses` | The operator must upgrade the edge or add the new address first. |

### Checking the connection

On the server run `sudo cloudfield-server edge status`. Check the relay,
server ID, connector URLs, pinned fingerprint and owner. The control
connection lets the server receive requests. Only a client connection
tests the whole path.

| Status or error | Check or recovery |
| --- | --- |
| Exit 0, `connected since` | Require `the edge last answered` and no `running` row. `unchecked` means the server reported no heartbeat. `running` indicates an unapplied address change. |
| Exit 3, `never connected`, `disconnected since` or `stale` | Check `sudo systemctl status cloudfield-server` and `sudo journalctl -u cloudfield-server -n 50 --no-pager`. A missing process or over 40 seconds without a heartbeat makes status stale. Correct the displayed error and retry. |
| Exit 1 | Check permissions, configuration and `edge-url`. `--show-server-public-key` prints the raw Ed25519 public key in unpadded base64url and fails for other key types. |
| `cannot sign in`, `sign in by a tailnet login alone` or `never admitted` | Verify each identity before following the printed GitHub linking command. Linking preserves sessions and admits a previously pending member. |
| `edge key changed` | Stop. Verify the new fingerprint with the operator outside the edge. Only for a confirmed rotation or change of edge, use `sudo cloudfield-server edge trust`. Check ownership after reconnection. |
| `key proof` | `none recorded` still allows connections without proof. After the first valid proof, Cloudfield requires signed notices for this server, address and connection. After `control messages signed since` it also rejects unsigned control messages. This also applies when leaving an edge. A bad signature or message sequence can close the connection. |
| `did not prove`, `did not sign its control messages` or `unreadable` | Have the operator check signing. Only for a verified damaged record, `edge trust` with confirmation clears that key's `signs.json`, even for the same key. This permits weaker connections until proof returns. Recheck the fingerprint and proof. If the pin changes during confirmation, start over. |
| `signing not recorded` | Check edge storage and reconnect. On the edge host check `SIGNS` in [servers list](#operator-commands). Before recording, unsigned connections can still work. |
| Restored an old server backup | Check `key proof`. A backup from before first proof permits unproved connections until proof returns. |
| `unsigned; signed since` | Update the server again. Only the edge operator can allow unsigned connections again with [`servers accept-unsigned`](#operator-commands). Removing and reclaiming cannot bypass signed claims. |

### Server id and claiming

Back up `<data-dir>/ssh/host_ed25519_key` securely. Replacing it changes
the server ID and requires a new claim and new links. A fresh unclaimed
server accepts only claims through the edge. The first claimant becomes
owner and super admin. Keep claim codes private.

1. On the server check `sudo cloudfield-server edge status` for a live
   connection and no owner. Use the code from setup. If necessary,
   `sudo cloudfield-server edge claim-code` **replaces** it. Check
   `valid for 30 min` and five attempts.
2. On your computer [sign in](#signing-in-and-linking) to the correct
   edge and run `cfd link --claim '<code>'`. For another edge add
   `--edge '<relay-url>'` to a bare code. Check `Connected to server`
   for your name and role. On the server check `owner` in status.
   The console's `cloudfield://claim` link also works after `--claim` and
   carries the address. Use `cloudfield` on Windows for links.

| Claim result | Recovery |
| --- | --- |
| Server already has members | On a linked computer a super admin runs `cfd login --edge '<relay-url>'` if needed, then `cfd edge connect`. Check `connected server` and `owner`. This binds your account to your existing member without changing roles. For lost access use [console recovery](#console-recovery). |
| `the edge has not recorded this server yet` | Complete the claim before inviting or linking accounts. Check status for `ownership report refused`. |
| `server is not connected to the edge` | Wait for a live heartbeat. A refusal before the claim reaches the server spends no attempt. A disconnect during admission can cost an attempt or consume an admin code. For `this code is used` request another for the same admin. |
| `The claim was not confirmed` | After EOF, reset or a handshake timeout, retry the same code. If `server is already claimed`, run `cfd link '<server-id>'`. Check the account before retrying an identity mismatch. |
| `claim code is wrong`, `claim code expired` or `claim code has no attempts left` | Get a new code. If a failed claim already created an admin, use that member's ID with `--admin`. |
| `server is connected to the edge but not claimed` after a reported claim | The owner records may disagree. Restarting disconnects clients. Restart the server, recheck the owner and use [console recovery](#console-recovery) if ownerless. |
| `the server sent no control message within 10 seconds` | Retry after reconnection. For `does not sign its control messages`, [check signing](#checking-the-connection). Neither refusal spends an attempt. |

### Members, invitations and devices

[Invite a teammate](teams.md#join-the-server). On your computer check
`cfd member list` and `cfd member identities '<member-id>'` for their
role and linked accounts.

#### Join page

Open `https://<relay host>/join/<server id>/<invitation id>#<secret>`
only on a trusted edge. The browser omits the fragment from HTTP requests,
but the page's scripts can read it. Choose **Open in Cloudfield** or
**Copy** for the app's **Have a link to a server?** field. Check the
server and role. For a 404 on either ID, request the whole link.
Claims have no web page.

### Access policy

Under `account`, signing in admits every device with your role.
Review devices on the server with `sudo cloudfield-server device review`.
[Revoke access](#revoking-access) for any device you distrust.

#### What an attacker can do

| Compromise | Exposure and response |
| --- | --- |
| Member's GitHub account | All their workspaces and permissions, including adding sign-ins and connectors. Admins can invite into workspaces they own. Super admins can change roles and ownership. [Audit every server](#recovering-a-github-account). |
| Mistyped or reassigned login or verified email | Its holder can accept an open invitation for a new member by signing in. Verify the recipient first. A conflicting identity or device record, a competing link, or a previously removed account can require the secret instead. See [invitation errors](teams.md#join-the-server). |
| Edge host, database or signing key | Treat all accounts as exposed. A forged grant can impersonate members and take open new-member invitations, even for super admins. The intended recipient loses the invitation. A forged deletion removes access. A malicious join page can steal even an existing member's link secret. |
| Hostile edge | It can deny service, substitute the first `--from-edge` target and trigger [regional probes](#how-a-server-chooses) to chosen hosts on every reconnect. SSH still checks a known ID and protects claim codes. Review [connector exposure](#mcp-connectors) and revoke planted devices on each server. |
| Device key | Direct access through lease expiry unless revoked sooner. Relayed SSH also requires a token or a cooperating edge. |
| Device token | Can list servers and sign the device out. SSH also requires the key. Revoke both. |

### Revoking access

On your computer revoke the device at [Devices](https://auth.cloudfield.ai/devices)
and on **each** server with `cfd device revoke '<device-id>'`.
Check Devices and `cfd device list` again. Server revocation works
during outages. It also invalidates a claim code bound to the device.

| Action | When access ends |
| --- | --- |
| On your computer, `cfd member remove '<id>'`, device revocation or `cfd member unlink '<member-id>' 'github:<user-id>'` | Affected connections close immediately on both routes. Unlinking revokes that account's devices and authorized connectors. |
| On the server, `sudo cloudfield-server device review` | Within three seconds on both routes. |
| Your own sign-in ends during removal, unlink, revocation or merge | Your connection waits for the reply, at most five seconds from recording the change. Other closures can interrupt it. Check the result from another connection before retrying. |
| `cfd logout` or Devices | Relayed access ends immediately. Direct access lasts until lease expiry. Links and key remain. Retry logout if unreachable. For `device token revoked`, sign in again. Independent tailnet logins still work. |
| [Delete your account](#deleting-an-account) | Relay closes immediately. Servers revoke devices on receipt, on reconnect if offline. |
| Operator blocks or deletes an account | Review connectors on each linked server as part of [account recovery](#recovering-a-github-account). Existing streams can last until they close or the edge restarts. Direct leases expire within 24 hours. Deletion also reaches servers on enrollment. |

### During an edge outage

Running work continues. Servers reconnect automatically. Edge streams
drop. Regional streams close when the server learns the edge dropped them,
or after up to 60 seconds to detect silence plus 30 seconds without
confirmation. The same delay can affect regional revocation.

Use [direct access](networking.md#a-direct-address) until the lease
expires, an existing Tailscale login or the console. New sign-ins,
server lists, logout and deletion need the edge. When it returns,
check [status](#checking-the-connection) and reconnect through the edge.
If a reinstall replaced the ID, independently verify the new one
before [linking](#signing-in-and-linking) a suggested server.

### Recovering a GitHub account

After securing your GitHub account, ask the edge operator to
[block the account](#operator-commands) to end browser sessions and
pending sign-ins. Existing connections can stay open. Direct access
can last up to 24 hours. Have each server admin revoke lost or unfamiliar
devices immediately. Confirm the account ID together before
the operator unblocks it. Sign in again from a trusted device.

Check each linked server separately, including its connectors.
Run each list again to confirm removal.

1. Run `cfd device list`. [Revoke](#revoking-access) unfamiliar devices.
   On the server use `sudo cloudfield-server device review` to check
   first-seen times, accounts and tailnet logins.
2. Run `cfd member list` then `cfd member identities '<member-id>'`.
   Unlink unfamiliar accounts as above. This keeps the member, role and
   tailnet identity.
3. Check `cfd invite list` for unused links and `cfd mcp` for connectors.
   Use `cfd invite revoke '<id>'` and `cfd mcp revoke '<id>'` for
   additions you did not authorize.
4. For an admin, check roles, invitations and new members. Removing a
   member ends their access. Use `cfd member remove '<id>'` for intruders.
   For a super admin check the audit history and every member's linked
   accounts. Verify ownership too.

### Console recovery

For an ownerless server restore a known admin or super admin. The
claimant becomes owner and keeps the existing role.

1. Confirm the member ID with `cfd member list` on a linked computer.
   Without one, `sudo cloudfield-server edge claim-code` on a server
   with existing members lists eligible admins in the refusal.
   Check `sudo cloudfield-server edge status` on the server for no owner.
2. On the server run `sudo cloudfield-server edge claim-code --admin '<member-id>'`.
   Send the printed claim link privately to that admin.
3. On their computer the admin runs `cfd link --claim '<claim-link>'`
   while signed in with their new account. Verify the owner in status
   and the account in `cfd member identities '<member-id>'`.

| Refusal | Recovery |
| --- | --- |
| Code used or interrupted | Binding can fail after consumption. Check identities first. Repeat for the same member. An account bound to another member cannot claim. |
| `not an admin` or server already owned | On the server run `sudo cloudfield-server member link '<member-id>' --github '<login>'`. Have the member [use the join link](teams.md#link-or-merge-sign-ins). Check identities again. |

### Ownership and deleting an account

Before deleting an owner, a super admin transfers each server. On a
linked computer verify the target is an admin or super admin with exactly
one linked GitHub account. Run `cfd member transfer '<member-id>'`.
Check the owner in server status. Roles stay the same.

For `ownership report refused` check the reason and connectivity.
Refusal or a ten-second timeout keeps the previous local owner.
Losing the owner leaves members connected. Use `cfd edge connect` as
a super admin or [console recovery](#console-recovery).

#### Deleting an account

Deletion removes agreement records and ends your sessions and tokens.
Each server removes that identity, its devices, authorized connectors and matching invitations to join as a
new member. Members, roles, data and other sign-ins stay. Offline servers
receive deletion later. The edge retains pending delivery records with
user ID, server ID and time. Check removal with each admin. Until
confirmation you cannot relink there. Backups, logs and blocks can
retain records. A new sign-in creates a new account.
You need a [link](teams.md#link-or-merge-sign-ins) to rejoin the same member.
A new invitation creates another member.

1. On your computer run `cfd logout --delete-account --edge '<relay-url>'`
   with the edge that holds the account. Check the address and server
   list. Transfer ownership and verify another super admin or
   surviving tailnet login. Otherwise recovery needs the console.
2. Open the printed Account page. Sign in again in this browser if
   prompted. Within five minutes type the requested login or email
   and confirm deletion. Check `The account is deleted.`

### The dashboard

Run `cfd gui` on your computer or use [Android](client-install.md#android-app)
in Edge mode. The edge hosts no dashboard. For existing Tailscale
logins see [the server dashboard](networking.md#the-dashboard).

### MCP connectors

Remote Model Context Protocol (MCP) clients act as you within granted
permissions. TLS ends at the edge. It can read and alter calls, replies,
tokens and pairing codes. A stolen edge key can forge sign-in assertions.

On your computer run `cfd mcp`. Follow [connector setup](connectors.md#the-universal-url)
with `https://<relay host>/mcp`. Check the server on **Choose a server**
even with one choice. Select **Continue** and verify the permissions
on the server's consent form. Check the connector in `cfd mcp`.

| Connection or error | Action |
| --- | --- |
| Shared URL | The edge routes by server ID in codes and tokens. The server issues and checks them. Use a pairing code with the server-specific URL. |
| Consent | Keep the same browser and allow the relay cookie. A signed five-minute assertion binds your account, server, client, proof key and redirect. Consent spends it. After a restart wait 30 seconds and start over. |
| `502 the server sent the browser to` | Check shared redirects. Use the relay's `/mcp/authorize`, `chatgpt.com`, `claude.ai` or Claude Code's HTTP `/callback` on localhost or 127.0.0.1. |
| 401 or `400 invalid_grant` | Check the authentication metadata and reconnect with a token or code for this server and URL. |
| `404 unknown server`, 409 or 503 | Check ID, ownership and control connection. Allow 30 seconds after a disconnect for reconnection. The edge never replays a delivered request. Check writes before retrying. |
| 501 | The server is too old for this endpoint. Ask the operator to update it with `sudo cloudfield-server update`. If the error offers a server-specific connector URL, you can use that instead. |
| `403 this server does not serve MCP connectors` | The server has no connector handler. Ask the operator to check the server build. |
| 413 or `503 this server already has 8 MCP connector requests in progress` | Keep bodies within 1,048,576 bytes. For saturation wait five seconds and check [limits](#limits). |

#### Reviewer account

Use a dedicated viewer or collaborator and protocol 5+ for an app directory
review. The password grants connector sign-in for one server. It starts
no edge session and grants no device, invitation or claim access.

1. On the edge host choose an unpredictable lowercase login. Replacing
   the file changes the password at restart. Save the password privately
   when printed. This is its only copy.

   ```sh
   sudo -u cloudfield-edge /usr/local/bin/cloudfield-edge reviewer \
     --login '<login>' --server-id '<server-id>' /var/lib/cloudfield-edge/reviewer.json
   ```

2. Set `CLOUDFIELD_EDGE_REVIEWER_ACCOUNT_FILE` to that path on the edge. On the server
   run `sudo cloudfield-server config set edge-reviewer true`. Restarting
   disconnects clients. Restart each service on its host. Check for
   **Sign in with the reviewer account** during connector sign-in.
3. On a linked computer a super admin runs
   `cfd member link --reviewer '<login>' '<member-id>'`. Check for
   `bound reviewer:` and verify **Choose a server** offers only that server.
4. After review run `cfd member unlink '<member-id>' 'reviewer:<login>'`.
   Verify removal in member identities. This deletes the connectors.
   Disable both settings and restart. Password rotation alone leaves
   connectors active. Disabling review or promoting the member stops
   calls at the next check.

| Result | Recovery |
| --- | --- |
| 404 at `/connectors/reviewer` | Check file configuration and restart. |
| 429 | Check edge logs for `client_ip`. Address limits apply. Four simultaneous checks are allowed. Ten consecutive wrong passwords for the right login lock it across addresses for 15 minutes or until restart. This can reveal the login. |

### Limits

| Resource | Limit and recovery |
| --- | --- |
| SSH | 48 connections per server, 16 per device. Regional connections count against that device only on their own server. Close unused connections. |
| MCP | Eight active and 16 waiting per server including opens and reconnects. Wait up to 15 seconds for capacity. `subscriptions/listen` returns immediately. |
| `ended early` | Four calls per server can exceed five seconds. Launch and assistant waits end first when possible. Check launch status or poll the returned `turn_id`. Retry reads. Verify writes first. |
| Shared authorization | Per address, 20 choices or consent pages then one every three seconds. Per address and server, 60 token requests then one per second. |
| Claims | Three unclaimed servers per address for 30 minutes each. Five claim connections then one per minute per address and account. Per server, ten then one per 30 seconds. |
| Address budgets | Rate limits can share IPv6 budgets across /64, /56 and /48 ranges. |
| Directory | 1,000 members and open invitations per server. Invitations expire after seven days. Browser sessions expire after 30 days idle. |

## Running your own edge

As an operator, install the edge on a fresh Debian or Ubuntu host.
Check a connection through nginx before inviting members.

### Requirements

Use Linux amd64 or arm64 with systemd 248 or newer, public DNS and
[bandwidth](#egress-budget). For Docker see [In a container](#in-a-container).
Use a clean directory on the edge host.
Replace all `example.com` and `example.net` hosts throughout.

### GitHub OAuth app

Register a GitHub OAuth app for Cloudfield. Check that the homepage is
`https://auth.example.com` and callback is exactly
`https://auth.example.com/signin/github/callback`. The edge requests
`user:email` and runs its own device flow. Keep the client ID and
secret for installation.

### DNS

Point both names directly at the host. Another proxy can read credentials,
hide client addresses and break WebSockets. From outside check
`getent ahosts auth.example.com` and `getent ahosts edge.example.com`
for the host's addresses. Check IPv6 too if published.

### Firewall

Keep console access. Changing incoming rules can lock you out. Keep
SSH reachable and check a second key-based session before closing the
first. On the host check `sudo sshd -T | grep -E '^(password|kbdinteractive)authentication'`
for two `no` values. Keep any source restrictions recoverable outside
the host.

Allow incoming TCP 443 and TCP 80 for certificate validation. Keep
8443 and metrics private. Allow outbound HTTPS to `github.com`,
`api.github.com`, the certificate authority and any regional relays.
[Check public access](#first-start-and-checks) on each address family.

### Installing

1. On the edge host set the release and architecture. Check
   `uname -m` for `x86_64` (amd64) or `aarch64` (arm64).

   ```sh
   tag='<release-tag>'
   arch=amd64
   base="https://github.com/cloudfield-ai/cloudfield/releases/download/$tag"
   src="https://raw.githubusercontent.com/cloudfield-ai/cloudfield/$tag/packaging"
   curl -fLO "$base/cloudfield-edge-linux-$arch" &&
     curl -fLO "$base/checksums.txt" &&
     sha256sum --check --ignore-missing checksums.txt
   ```

   Require `OK` for that binary. Stop on any mismatch.
2. On a fresh host, install the binary and service. Stop if the files already exist.

   ```sh
   sudo install -m 0755 "cloudfield-edge-linux-$arch" /usr/local/bin/cloudfield-edge &&
     sudo useradd --system --home-dir /var/lib/cloudfield-edge --no-create-home --shell /usr/sbin/nologin cloudfield-edge &&
     sudo install -d -m 0700 /etc/cloudfield-edge &&
     sudo curl -fsSL -o /etc/systemd/system/cloudfield-edge.service "$src/systemd/cloudfield-edge.service" &&
     sudo curl -fsSL -o /etc/cloudfield-edge/cloudfield-edge.env "$src/edge/cloudfield-edge.env.example" &&
     sudo chmod 0600 /etc/cloudfield-edge/cloudfield-edge.env &&
     sudo systemd-analyze verify /etc/systemd/system/cloudfield-edge.service
   ```

   Require exit 0. Use `sudoedit /etc/cloudfield-edge/cloudfield-edge.env`.
   Check both HTTPS URLs, byte budget (`0` for unlimited), client ID
   and loopback proxy port against [Configuration](#configuration).
3. Keep the secret out of history. Run the first command privately,
   paste the secret, press Enter then Ctrl-D. Check for `600 root`.

   ```sh
   sudo sh -c 'umask 077 && cat > /etc/cloudfield-edge/github-client-secret'
   sudo stat -c '%a %U' /etc/cloudfield-edge/github-client-secret
   ```

### Setting up nginx

1. In the same shell on the edge host run

   ```sh
   sudo apt-get update && sudo apt-get install nginx certbot python3-certbot-nginx
   sudo ss -ltnp 'sport = :8443'
   ```

   Expect only the header. If busy, change both proxy destinations
   and the edge listener together.
2. Review the certificate authority's terms before accepting. Run

   ```sh
   email='<contact-email>'
   sudo certbot certonly --nginx --email "$email" --agree-tos -d auth.example.com --deploy-hook "systemctl reload nginx" &&
     sudo certbot certonly --nginx --email "$email" --agree-tos -d edge.example.com --deploy-hook "systemctl reload nginx" &&
     sudo certbot renew --dry-run
   ```

   Require successful simulated renewals for both hosts.
3. Install the [proxy configuration](../packaging/nginx/cloudfield-edge.conf.example).
   Check for `test is successful` and `active`.

   ```sh
   curl -fsSL -o edge.conf "$src/nginx/cloudfield-edge.conf.example" &&
     sed -e 's/<signin-host>/auth.example.com/g' -e 's/<relay-host>/edge.example.com/g' edge.conf |
     sudo tee /etc/nginx/conf.d/cloudfield-edge.conf >/dev/null &&
     sudo nginx -t && sudo systemctl reload nginx && systemctl is-active nginx
   ```

### First start and checks

1. On the edge host start the service.

   ```sh
   sudo systemctl daemon-reload &&
     sudo systemctl enable --now cloudfield-edge
   ```

   Wait for `cloudfield-edge healthcheck --ready` to exit 0. If it keeps
   failing, run `sudo journalctl -u cloudfield-edge -n 50 --no-pager`.
   Once ready, save the fingerprint and [back up](#backup-and-recovery)
   the key before enrollment.

   ```sh
   sudo ssh-keygen -lf /var/lib/cloudfield-edge/edge_key
   ```

2. From another machine check for two `ok` responses and the same
   fingerprint. Share it independently with server admins.

   ```sh
   curl -fsS https://auth.example.com/healthz
   curl -fsS https://edge.example.com/healthz
   curl -fsS -H 'Cloudfield-Edge-Version: 1' https://edge.example.com/v1/edge
   ```

3. On your computer run `cfd login --edge https://edge.example.com`.
   Confirm the code and check your login. Run
   `cfd servers --edge https://edge.example.com`. Require exit 0.
4. On a test server [enable the edge](#turning-it-on) with
   `https://edge.example.com`. Check the fingerprint and `connected since`.
   [Claim](#server-id-and-claiming) from your computer with the full
   claim link. Check `cfd sessions` exits 0. Keep this server connected
   for [monitoring](#monitoring).

### Behind a reverse proxy

| Symptom or risk | Check |
| --- | --- |
| `400`, `the proxy in front of this edge sent no X-Forwarded-For header` | Even local probes need this header. Replace client input with `proxy_set_header X-Forwarded-For $remote_addr`. Preserve `Host $host`. Only the private hop uses HTTP. |
| 403 or `not in the edge's --trusted-proxies` | For an external proxy specify only its fixed peer address, such as `10.0.0.5/32`. Every listed peer can set client addresses. Others including loopback lose access. Never expose the listener. Both /0 networks are refused. |
| Disconnects | Keep the WebSocket handshake headers and seven-day read and send timeouts. Turn buffering off. Allow enough `worker_connections` for both ends. Retest and reload nginx after edits. |
| Credentials in logs | Keep the sample log format. It omits queries on sign-in and connector authorization and choice pages. |

### Without a reverse proxy

On the edge host reserve 443 for the edge. Keep 80 closed.
Remove `CLOUDFIELD_EDGE_PROXY_LISTEN`. Set `CLOUDFIELD_EDGE_ACME_EMAIL`. Run `sudo systemctl edit cloudfield-edge`
and save

```ini
[Service]
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
```

Run the [first checks](#first-start-and-checks). The edge uses TLS
validation on 443 and caches certificates in `<data>/acme/`.
Monitor expiration externally.

### In a container

Use the [Compose file](../packaging/edge/compose.yaml) on a new
Docker host with Traefik on the external `proxy` network.
Publish only Traefik. Losing `data` changes the signing key, breaks
pins and requires new sign-ins. Mount the secret read-only. Environment
secrets appear in `docker inspect`.

1. On the host run `sudo docker buildx imagetools inspect ghcr.io/cloudfield-ai/cloudfield-edge:stable`.
   [Verify](#verifying-an-image) the index digest and tag. Keep
   `pull_policy: never` and the 30-second stop grace period.
2. Install the matching file. In `sudoedit` replace the example hosts,
   client ID, certificate resolver and fixed proxy address. Check
   the router includes both hosts. Put the secret in a private file
   outside your checkout. Use its absolute path below.

   ```sh
   tag='<release-tag>'
   digest='sha256:<index-digest>'
   sudo install -d -m 0755 /opt/cloudfield-edge && cd /opt/cloudfield-edge &&
     sudo curl -fsSL -o compose.yaml "https://raw.githubusercontent.com/cloudfield-ai/cloudfield/$tag/packaging/edge/compose.yaml" &&
     sudoedit compose.yaml &&
     sudo install -d -m 0700 -o 65532 -g 65532 data &&
     sudo install -m 0400 -o 65532 -g 65532 '<secret-file>' github-client-secret &&
     printf 'CLOUDFIELD_EDGE_DIGEST=%s\n' "$digest" | sudo tee .env &&
     sudo docker compose config --images
   ```

   Require the verified digest.
3. On that host run

   ```sh
   sudo docker pull "ghcr.io/cloudfield-ai/cloudfield-edge@$digest" &&
     sudo docker compose up -d --wait &&
     sudo docker exec cloudfield-edge cloudfield-edge healthcheck
   ```

   Require exit 0. Repeat [external checks](#first-start-and-checks)
   against `sudo ssh-keygen -lf data/edge_key`.

| Option or error | Action |
| --- | --- |
| `is not writable by uid 65532` | Check the mounted directory owner and mode against step 2. |
| Direct TLS | Remove proxy settings. Set `CLOUDFIELD_EDGE_LISTEN=:8443` and `CLOUDFIELD_EDGE_ACME_EMAIL`. Publish `443:8443` only where client source addresses survive forwarding. |

#### Check image pins

For a Compose edge or relay, check that `/opt/cloudfield-edge/compose.yaml`
uses `ghcr.io/cloudfield-ai/cloudfield-edge` with the `@` suffix and
the verified digest in `.env`. If you use the updater, first
[install its current script and settings](#installing-the-updater), then run
`sudo cloudfield-edge-update --check`. If verification fails, keep the
running container while you [check the error](#when-an-update-stops).

For [server image pins](server-admin.md), use
`ghcr.io/cloudfield-ai/cloudfield-standard` for `standard-image` and
`ghcr.io/cloudfield-ai/cloudfield-browser` for `browser-image`.
Keep the verified digests.

#### Verifying an image

On the Docker host install [cosign](https://github.com/sigstore/cosign) 3,
`jq` and the GitHub CLI (`gh`). Use the index digest for channel checks. In Bash
run `set -o pipefail` before checking attestations. Stop on any failure.

Require promotion proof for stable, beta and nightly. Check that the
predicate names the intended channel, digest and release tag. For a
software bill of materials use the **platform** digest from the image
index.

```sh
cosign verify-attestation --new-bundle-format \
  --type https://github.com/cloudfield-ai/cloudfield/edge-promotion/v1 \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity-regexp '^https://github\.com/cloudfield-ai/cloudfield/\.github/workflows/promote-edge\.yml@refs/heads/main$' \
  ghcr.io/cloudfield-ai/cloudfield-edge@'sha256:<index-digest>' |
  jq -e '.payload | @base64d | fromjson | .predicate'
```

```sh
gh attestation verify oci://ghcr.io/cloudfield-ai/cloudfield-edge@'sha256:<platform-digest>' \
  --repo cloudfield-ai/cloudfield --predicate-type https://spdx.dev/Document/v2.3 \
  --format json --jq '.[0].verificationResult.statement.predicate'
```

### Configuration

Edit [the environment file](../packaging/edge/cloudfield-edge.env.example)
on the edge host. Flags override environment settings.
For `no GitHub OAuth app is configured`
or `holds no secret` check the ID and credential file before retrying.

| Flag | Environment | Default |
| --- | --- | --- |
| `--signin-origin` | `CLOUDFIELD_EDGE_SIGNIN_ORIGIN` | Required. `https://<signin-host>` |
| `--relay-origin` | `CLOUDFIELD_EDGE_RELAY_ORIGIN` | Required. `https://<relay-host>` on a different host |
| `--proxy-listen` | `CLOUDFIELD_EDGE_PROXY_LISTEN` | None. `127.0.0.1:8443` in the environment file |
| `--trusted-proxies` | `CLOUDFIELD_EDGE_TRUSTED_PROXIES` | None. The proxy is on loopback |
| `--listen` | `CLOUDFIELD_EDGE_LISTEN` | `:443`, with the edge's own certificates. Unused with `--proxy-listen` |
| `--data` | `CLOUDFIELD_EDGE_DATA` | `/var/lib/cloudfield-edge` |
| `--metrics-listen` | `CLOUDFIELD_EDGE_METRICS_LISTEN` | `127.0.0.1:9464`, loopback only |
| `--acme-email` | `CLOUDFIELD_EDGE_ACME_EMAIL` | None |
| `--acme-directory` | `CLOUDFIELD_EDGE_ACME_DIRECTORY` | `https://acme-v02.api.letsencrypt.org/directory` |
| `--egress-budget` | `CLOUDFIELD_EDGE_EGRESS_BUDGET` | `0` bytes per UTC month, a plain integer. 0 means none |
| `--github-client-id` | `CLOUDFIELD_EDGE_GITHUB_CLIENT_ID` | Required |
| `--github-client-secret-file` | `CLOUDFIELD_EDGE_GITHUB_CLIENT_SECRET_FILE` | None. The unit sets it |
| `--reviewer-account-file` | `CLOUDFIELD_EDGE_REVIEWER_ACCOUNT_FILE` | None. The [reviewer account](#reviewer-account) file. Unset answers 404 at `/connectors/reviewer` |
| `--openai-challenge` | `CLOUDFIELD_EDGE_OPENAI_CHALLENGE` | None. OpenAI's domain verification token, served as `text/plain` at `https://<relay host>/.well-known/openai-apps-challenge`. Unset answers 404 |
| `--dev-listen` | `CLOUDFIELD_EDGE_DEV_LISTEN` | None. Plain HTTP on a loopback address for local testing |
| none | `CLOUDFIELD_EDGE_GITHUB_CLIENT_SECRET` | None. The secret itself, instead of a file. Setting both is refused |
| `--origin-pairs` | `CLOUDFIELD_EDGE_ORIGIN_PAIRS` | None. More origin pairs, each with its own GitHub OAuth app ([More than one address pair](#more-than-one-address-pair)) |
| `--retiring-pairs` | `CLOUDFIELD_EDGE_RETIRING_PAIRS` | None. Pairs that still work but tell people to move ([Retiring an address pair](#retiring-an-address-pair)) |
| `--retired-pairs` | `CLOUDFIELD_EDGE_RETIRED_PAIRS` | None. Pairs that answer 410 ([Retired](#retired)). Deletes sign-ins at start |
| `--regional-relays` | `CLOUDFIELD_EDGE_REGIONAL_RELAYS` | None. Origins of the [regional relays](#regional-relays) servers may choose, comma-separated, at most 16 |
| `--wake-socket` | `CLOUDFIELD_EDGE_WAKE_SOCKET` | None. Unix socket of a program that starts servers ([Starting a server for a connection](#starting-a-server-for-a-connection)) |

### More than one address pair

An origin includes scheme, host and port. Serve up to 16 pairs of
sign-in and relay origins.

1. Prepare distinct
   [host names](#dns), an [OAuth app](#github-oauth-app), certificates
   and proxy rules for each new pair. For nginx add server blocks only.
   Check `sudo nginx -t` before reloading.
2. On the edge host install the second secret as in [Installing](#installing)
   with filename `github-client-secret-2`. Run `sudo systemctl edit cloudfield-edge`.
   Check `systemctl cat cloudfield-edge` includes

   ```ini
   [Service]
   LoadCredential=github-client-secret-2:/etc/cloudfield-edge/github-client-secret-2
   ```

3. Add this line to the environment file. Separate additional entries
   with commas.

   ```ini
   CLOUDFIELD_EDGE_ORIGIN_PAIRS=https://auth.example.net https://edge.example.net <github-client-id-2> /run/credentials/cloudfield-edge.service/github-client-secret-2
   ```

4. Restarting drops connections. Run `sudo systemctl restart cloudfield-edge`.
   Repeat [external checks](#first-start-and-checks) on every pair.
   Require identical fingerprints on all pairs.

| Result | Action |
| --- | --- |
| `this sign-in was started for the relay origin` | Complete device sign-in on the same pair. After re-pairing, restart `cfd login --edge '<relay-url>'`. |
| Login prompt | Browser cookies belong to one host. The GitHub ID links the same account across pairs. Device tokens work across active relay origins. |
| `invalid_target` or `the access token is for` | Use the exact connector URL that issued the token. Tokens survive restarts until they expire. |
| 421 | Check host routing and that the edge announced this origin on the current connection. A server checks grants against its enrollment origin even when a client uses another. |

### Retiring an address pair

First [serve the replacement pair](#more-than-one-address-pair). Nothing
moves by itself. Set these options in the environment file, not as flags.
In Compose put them under `environment:` as `NAME: value` and apply with
`sudo docker compose up -d --wait`. Every restart drops connections.

If [automatic updates](#automatic-updates) are enabled, pause the timer
for each manual change. Leave the recovery service enabled.

1. Run `sudo systemctl disable --now cloudfield-edge-update.timer`.
2. Check `systemctl is-active cloudfield-edge-update.service cloudfield-edge-update-recover.service`.
   Wait for both to be `inactive`. If either failed, [resolve the failure](#when-an-update-stops)
   first. Never stop an update or recovery in progress.
3. Make and verify the change. Before resuming updates, check that the
   release the updater would install supports both address options below.
   Run `sudo systemctl enable --now cloudfield-edge-update.timer` and
   check the next run with `systemctl list-timers cloudfield-edge-update.timer`.

#### Moving clients

1. On the edge host check that `cloudfield-edge serve -h` lists
   `-retiring-pairs` and `-retired-pairs`. [Back up](#backup-and-recovery)
   the database and key. Set the old relay, its replacement and an optional
   date. The date is only shown to people.

   ```ini
   CLOUDFIELD_EDGE_RETIRING_PAIRS=https://edge-old.example.com https://edge-new.example.com 2027-03-01
   ```

   Use two different served relay origins. Separate entries with commas.
   List each old host once. A replacement cannot itself be retiring.
   Use a real date in `YYYY-MM-DD` format or omit it.
   Run `sudo systemctl restart cloudfield-edge`. Check its log for
   `cloudfield-edge: retiring`. The edge now records which pair each
   sign-in uses. Anyone in the middle of a device sign-in starts again.
2. Allow at least 30 days. Have people move in this order.
   - Server admins [move each server](#moving-to-another-address-of-the-edge),
     then replace unused join links.
   - Members [reconnect each device](edge-retire.md#moving-a-device).
   - Connector users add the connector again at the new relay's URL,
     check it works, then run `cfd mcp revoke '<old-id>'`.
3. See who is left and tell the listed owners.

   ```sh
   sudo -u cloudfield-edge cloudfield-edge retiring --origin https://edge-old.example.com
   ```

   In Compose run `sudo docker exec cloudfield-edge cloudfield-edge retiring`
   with the same option. An empty list does not prove everyone moved.
   `unknown origin` counts sign-ins not used since recording began.
   Retirement deletes those on **every** pair. Add `--json` for the
   report time (`at`), `status`, recording times (`recording_since`,
   `recording_started`, `recording_stopped`), `origins`, `unpaired`
   sign-in hosts and `unknown` counts. Check `servers` and
   `connector_servers` under each origin.
4. If the old pair is the first pair, swap it with the replacement.
   Put the new hosts and client ID in `CLOUDFIELD_EDGE_SIGNIN_ORIGIN`,
   `CLOUDFIELD_EDGE_RELAY_ORIGIN` and `CLOUDFIELD_EDGE_GITHUB_CLIENT_ID`.
   Put the old pair in `CLOUDFIELD_EDGE_ORIGIN_PAIRS`. Each client ID keeps
   its own secret. With the packaged unit, swap the contents of the two
   secret files. In Compose swap their paths. Keep the retiring entry and
   restart. Sign in at both hosts, since only a real sign-in tests a secret.
5. Repeat the list and [retire the pair](#retired).

To cancel before retirement, remove the retiring entry and restart.

#### Retired

**The first start deletes device tokens, browser sessions and pending
sign-ins of the old pair, and those with no recorded pair everywhere.**
Removing the option does not bring them back.

1. [Back up](#backup-and-recovery) the database and key. If you use the
   updater, set `CLOUDFIELD_EDGE_UPDATE_RELAY_URL` to the new relay.
2. In one edit remove the old pair from `CLOUDFIELD_EDGE_ORIGIN_PAIRS` and
   `CLOUDFIELD_EDGE_RETIRING_PAIRS`. Add its sign-in origin, relay origin
   and replacement relay.

   ```ini
   CLOUDFIELD_EDGE_RETIRED_PAIRS=https://auth-old.example.com https://edge-old.example.com https://edge-new.example.com
   ```

3. Restart the edge. From outside run

   ```sh
   curl -sS -i https://edge-old.example.com/v1/edge
   curl -fsS -H 'Cloudfield-Edge-Version: 6' https://edge-new.example.com/v1/edge
   ```

   Require 410 from the old relay and the original fingerprint from the new
   one. Sign in at the new pair and check that a server reconnects.
4. Keep the retired entry for good and keep control of the old host names.
   Behind a proxy keep their rules and certificates until you remove their DNS.

| Error or task | Action |
| --- | --- |
| `is still served` | Remove the pair from `CLOUDFIELD_EDGE_ORIGIN_PAIRS` in the same edit. Swap the first pair before retiring it. |
| `would delete, on every pair, the sign-ins with no recorded origin` | The edge never recorded sign-ins. Serve the pair again without the retired entry, then complete the retiring steps. |
| `is an IPv6 address; a retired pair is named by host names` | The old sign-in and relay addresses cannot be IPv6 literals in a retired entry. Keep serving the old pair until clients have moved. |
| Roll back | Use only an image whose `serve -h` lists both options. Never restore the database to undo a retirement. It revives revoked tokens and loses later changes. |

### Regional relays

A **regional relay** carries encrypted member SSH closer to the server.
Claims and connectors still use the edge. Both endpoints need outbound
TCP 443 to each relay. A relay sees addresses, connection IDs and byte
counts. It can disrupt traffic, hold connection slots and inflate billed
usage against the [egress budget](#egress-budget). It gets no account,
device token, signing key or SSH plaintext.

1. From your computer [verify the edge fingerprint](#first-start-and-checks).
   Copy `key` from `/v1/edge`. [Verify the image](#verifying-an-image).
2. Give the relay its own host and DNS with direct TCP 443.
   On that host install [relay Compose](../packaging/edge/compose.relay.yaml).
   In `sudoedit` set `CLOUDFIELD_EDGE_REGIONAL_ORIGIN`,
   `CLOUDFIELD_EDGE_PUBLIC_KEY` and `CLOUDFIELD_EDGE_ACME_EMAIL`.
   For real IPv6 client addresses use Docker Engine 27 or newer, leave
   `ip6tables` on in `/etc/docker/daemon.json` and keep the file's IPv6
   network enabled. Check for a matching fingerprint.

   ```sh
   tag='<release-tag>'
   digest='sha256:<index-digest>'
   sudo install -d -m 0755 /opt/cloudfield-edge && cd /opt/cloudfield-edge &&
     sudo curl -fsSL -o compose.yaml "https://raw.githubusercontent.com/cloudfield-ai/cloudfield/$tag/packaging/edge/compose.relay.yaml" &&
     sudoedit compose.yaml &&
     sudo install -d -m 0700 -o 65532 -g 65532 data &&
     printf 'CLOUDFIELD_EDGE_DIGEST=%s\n' "$digest" | sudo tee .env &&
     sudo docker pull "ghcr.io/cloudfield-ai/cloudfield-edge@$digest" &&
     sudo docker compose up -d --wait &&
     curl -fsS https://relay-eu.example.com/v1/relay
   ```

3. From outside deliberately send plain HTTP with
   `curl -4 http://relay-eu.example.com:443/` and
   `curl -6 http://relay-eu.example.com:443/`. Check
   `sudo docker logs cloudfield-edge` on the relay for each client's
   address in the TLS errors. A gateway address makes clients share
   limits. Fix forwarding before adding the relay.

| Option or error | Action |
| --- | --- |
| `--regional-origin`, `--public-key` | Use an independent HTTPS origin and one or two edge public keys. Keep `--listen` at `:8443` in Compose. `--data` holds the certificate cache. |
| `remove it from this host's environment` | Remove sign-in, GitHub, reviewer, extra pair, relay list, proxy and budget settings. Never mount `edge.db` or `edge_key` here. |
| Suspected compromise | Remove the relay from the edge list, restart the edge and stop the relay. No signing key lives there. Two cooperating endpoints can reuse unexpired passes outside edge tracking. Stopping the relay ends these connections. |

#### Two edge keys

During rotation either private key can authorize traffic or take a
known connection's side. Remove a compromised key immediately even
if handshakes fail. Otherwise on the relay host in `/opt/cloudfield-edge`
set `CLOUDFIELD_EDGE_PUBLIC_KEY` to two different base64 keys separated
by one comma without whitespace.
Put the current edge key first. Before rolling a relay back to a release
that accepts only one key, keep just the current key in that setting.

Restarting cuts relay connections. Run `sudo docker compose up -d --wait`.
Check `/v1/relay` lists both fingerprints. Once `/v1/edge` shows the
new key, allow 60 seconds for passes plus 30 seconds of clock skew.
Keep only the new key, redeploy and check for one matching fingerprint.
[Verify new server pins](#checking-the-connection).

#### Adding a relay to the edge

Restarting disconnects clients. On the edge host set
`CLOUDFIELD_EDGE_REGIONAL_RELAYS=https://relay-eu.example.com` in
the environment file. Run `sudo systemctl restart cloudfield-edge`.
Check for `up` below. List up to 16 distinct HTTPS origins separated
by commas. Default port 443 counts as omitted. Use distinct hosts for relays and address pairs.

#### Checking the relays

On the edge host run `sudo -u cloudfield-edge cloudfield-edge relays list`.
Check `STATE`, `SERVERS`, `CONNECTIONS` and `REASON`.
Use `--json` for automation. Probes run at startup and every
20 seconds with a five-second timeout. One failure marks the relay
`down`. One success restores it. Edge readiness is independent.

| Result | Action |
| --- | --- |
| `other edge key`, `other origin`, `clock off by` or `draining` | Match key, origin and clocks within 30 seconds. Require 200 from `/v1/relay` after draining. |
| 403, 421, 429 or `504 server did not attach` | Check pass, host, duplicate side or reachability. Each side waits ten seconds for the other. |
| `through a regional relay` followed by `instead` | The client retries through the edge once and avoids relays there for ten minutes. Check `HTTPS_PROXY`, TCP and TLS (three seconds each) and first byte (12 seconds). If both fail, inspect the second error too. |

#### How a server chooses

On the server check `sudo cloudfield-server edge status` for `regional`.
After enrollment and every ten minutes it times a second request on
each connection within five seconds. Probes carry no credentials.
The fastest eligible host gets new connections. The edge wins ties.
A failed attachment resets the choice until the next measurement.

A relay needs an explicit request and remaining budget.
For reconnect and revocation delays see
[During an edge outage](#during-an-edge-outage).

### Monitoring

On the edge host run `cloudfield-edge healthcheck --ready --json`.
Expect exit 0 and the usual claimed server count. Keep the container
health check on liveness alone. From outside repeat [public probes](#first-start-and-checks)
for every pair. Check certificate expiry separately.

| Signal | Action |
| --- | --- |
| Loopback `http://127.0.0.1:9464/healthz` and `/readyz` | Liveness and readiness respectively. For 503 check draining, public listener and one-second database check. Probe GitHub and certificates separately. In Docker use the container's network namespace. |
| `/metrics` on that listener | Scrape locally or through SSH. Alert on falling `cloudfield_edge_servers{state="claimed"}`, `cloudfield_edge_throttled` at 1, rising `cloudfield_edge_github_errors_total` or sustained `cloudfield_edge_refusals_total` by reason. |
| `MCP connection limit` | Check `cloudfield_edge_mcp_waiting` and per-server counts in `sudo journalctl -u cloudfield-edge`. Repeated refusals can share one log entry. |
| `edge busy` | A write waited five seconds. Check database load and `enrollments refused in the last second`. Servers retry within a minute or 15 seconds while holding regional connections. |
| `relay: directory not stored` with `retrying` | The old member and invitation list can hide new members and list removed ones. Servers still enforce removal. Retry delays double from five to 60 seconds. Check storage, then `cfd servers` after reconnect. |
| `closing the control channel` | Check the claim and pending deletions. A newer deletion can force reconnection and a fresh list. Delivery remains pending until confirmation, server removal or block. Have the server admin check identities and unlink any that still have access. |
| `edge: push directory` or `edgeproto: invalid directory` | Check `sudo journalctl -u cloudfield-server` on the server for invalid entries or more than 1,000. Decode errors end the control connection. Correct the source before reconnecting. |
| Regional routing | Check `cloudfield_edge_regional_relay_up`, `cloudfield_edge_servers_by_regional_relay`, `cloudfield_edge_carried_connections` and `cloudfield_edge_handoffs_total`. `cloudfield_edge_splices` and `cloudfield_edge_relayed_bytes_total` count only local traffic. On a relay check `cloudfield_edge_regional_waiting` and `cloudfield_edge_draining` too. |
| Client addresses in TLS and enrollment logs | Limit journal retention with `MaxRetentionSec=`. Cover nginx's separate access log and document retention in your [privacy notice](privacy.md#what-an-edge-stores). |

### Starting a server for a connection

To wake a [sleeping server](server-sleep.md), provide a local program
on the edge host. Set `CLOUDFIELD_EDGE_WAKE_SOCKET` to its Unix socket.
Allow the `cloudfield-edge` user to connect. The systemd service has a
private `/tmp`, so keep the socket elsewhere.
Restarting drops connections. Run `sudo systemctl restart cloudfield-edge`.
Start with a sleeping test server disconnected from the edge. An
already connected server needs no wake request.
Linking changes the default server. On a test computer connect through
the edge with `cfd link '<server-id>'`.
Check `Connected to server` and one request at your program.

| Contract | Check or recovery |
| --- | --- |
| `POST /v1/wake` | Accept JSON `{"server_id":"<server id>"}`. Return 2xx for accepted starts. Reject unknown IDs immediately. No redirects or retries. The server must enroll within ten seconds of the request. |
| Eligibility | Only an admitted member's authenticated SSH request triggers a start. Claims never do. Up to 16 MCP requests can wait for an SSH start. |
| Capacity | 64 simultaneous starts, four per initiating account and 48 waiting SSH connections per server. Callers share one start. A disconnect leaves the start running. |
| `503 server is not connected to the edge` | Check socket path, limits and `relay: server not started for a connection`. After the wait, another admitted connection can retry. |

### Egress budget

Set `CLOUDFIELD_EDGE_EGRESS_BUDGET` in bytes per UTC calendar month.
Watch `cloudfield_edge_egress_month_bytes`. The count includes both directions
and regional reports. It excludes TLS overhead and can miss relay bytes
between probes across restarts.

**This cannot cap provider charges.** At the threshold the edge shares
256 KiB/s across its streams until next month. Allow about 654 GiB more
over 31 days plus overhead. New connections stay on the edge.
Existing regional streams remain unpaced. Set provider limits separately
on every host. Removing a relay cannot reverse reported usage.

### Backup and recovery

Keep `/var/lib/cloudfield-edge` on local storage with file locking.
Whoever holds `edge_key` can impersonate the edge. Encrypt backups
and keep an offline copy. Protect the environment file, credentials,
proxy configuration and certificates too.

1. On the edge host back up immediately after first start.

   ```sh
   sudo install -d -o cloudfield-edge -m 0700 /var/backups/cloudfield-edge &&
     sudo -u cloudfield-edge cloudfield-edge backup --with-key /var/backups/cloudfield-edge/
   ```

   Require `backed up` for the database and matching key fingerprint.
   Copy both off-host. Repeat daily without `--with-key` for the database.
   Rotate copies yourself. Backups accumulate.
2. **Restoring drops connections, loses later changes and can revive
   revoked tokens.** Check for newer revocations first. On the edge
   host place both files where the service user can read them. Run

   ```sh
   sudo systemctl stop cloudfield-edge &&
     sudo -u cloudfield-edge cloudfield-edge restore --key '<backup.db.key>' '<backup.db>'
   ```

   Require `restored` for both files and the original fingerprint.
   If only the database restored, fix the key before starting.
3. Run `sudo systemctl start cloudfield-edge`. Repeat [public checks](#first-start-and-checks)
   and reapply lost blocks and revocations. Server-side revocations persist.

| Failure or option | Action |
| --- | --- |
| Container backup | From `/opt/cloudfield-edge` run `sudo docker exec cloudfield-edge cloudfield-edge backup --with-key /var/lib/cloudfield-edge/backups/`. Check `data/backups/`. For database-only output use `backup -` with private redirection. |
| `another` process holds the lock | Stop the service and wait for other operator commands. Restore saves previous files under `backups/`. Omit `--key` to retain a valid local key. |
| `signing key` missing with accounts or servers | Restore both. Without a key copy, starting over with empty data breaks every pin. Each server admin must verify and trust the replacement independently. |
| Lost database | Accounts, tokens and claims disappear. Members, roles and devices remain on servers. Sign in again and [reclaim](#server-id-and-claiming) after `the edge does not know this server's owner`. |
| Power or kernel failure | Access removals, ownership, agreements and egress persist after commit. Recent sessions, confirmations or directory refreshes can roll back. Sign in again, restart expired device flows and check lists after reconnection. |

### Upgrades

Use these steps for the systemd service. For Compose use
[automatic updates](#automatic-updates). **Upgrade the edge before its
servers**, except where a [blocking step](#update-servers-that-must-stay-claimable-first)
tells you to update servers first.

1. On the edge host back up the database and keep the running binary.

   ```sh
   sudo -u cloudfield-edge cloudfield-edge backup /var/lib/cloudfield-edge/backups/ &&
     sudo cp -p /usr/local/bin/cloudfield-edge /usr/local/bin/cloudfield-edge.previous
   ```

   Require `backed up` and note the file.
2. Download and check the new binary with step 1 of [Installing](#installing).
   Compare the new release's unit and environment example with yours.
3. Restarting drops connections. In the same shell run

   ```sh
   sudo install -m 0755 "cloudfield-edge-linux-$arch" /usr/local/bin/cloudfield-edge &&
     sudo systemctl restart cloudfield-edge
   ```

   Check `cloudfield-edge version` and `cloudfield-edge healthcheck --ready --json`.
   Repeat the [public checks](#first-start-and-checks) for the same fingerprint.
4. Upgrade the servers.

The edge migrates its database at start and first saves a copy as
`backups/edge-v<from>-v<to>-<UTC time>.db`. For `the edge does not migrate
without a verified backup`, free disk space or fix access to `backups/`,
then start it again.

**To roll back**, check whether the old binary can run the database.

```sh
sudo -u cloudfield-edge /usr/local/bin/cloudfield-edge.previous schema --json
```

If `supported` is below `compat_floor`, you must restore the backup from
before the upgrade. This loses every later change and can revive revoked
tokens. Otherwise skip the restore line. Restore with the new binary
**before** installing the old one.

```sh
sudo systemctl stop cloudfield-edge
sudo -u cloudfield-edge cloudfield-edge restore '<backup.db>'
sudo install -m 0755 /usr/local/bin/cloudfield-edge.previous /usr/local/bin/cloudfield-edge
sudo systemctl start cloudfield-edge
```

Stop if any command fails. Repeat the checks above.

#### Rolling back below signed control messages

A server that has recorded signed messages refuses an edge release that
does not sign them. It logs `did not sign its control messages`.
Neither the schema check nor the updater detects this. Roll back that far
only if you can upgrade again or every server admin can verify the
fingerprint and run `sudo cloudfield-server edge trust`.

#### Update servers that must stay claimable first

From v0.11.0-beta.3 an edge accepts claims and requests to leave only from
servers that sign their control messages. Servers already claimed keep working.

1. Before crossing that release, update every server that must stay
   claimable or able to leave.
2. On each server run `sudo cloudfield-server edge status`. A `signing`
   row that names a DSA host key means it cannot sign. Another key type
   changes the [server ID](#server-id-and-claiming).
3. If the updater holds for `signed-claims`, run
   `sudo cloudfield-edge-update --manual-steps-done` on that host.

An owner can still **Remove** a server that cannot sign on the edge's
**Servers** page.

### Automatic updates

The updater keeps a Compose edge or [regional relay](#regional-relays) on a
signed release channel. It runs daily at 04:00 UTC plus up to an hour and
drops connections when it switches. It backs up an edge's database, checks
the new release and rolls back if a check fails.

#### Installing the updater

Use a host set up as in [In a container](#in-a-container) or
[Regional relays](#regional-relays). Install Docker with Compose, `curl`,
`flock`, `jq` 1.6 or newer and [cosign](https://github.com/sigstore/cosign) 3.

1. On that host install the script, settings and units from one release.
   To replace an older updater, keep your settings file and skip its download.

   ```sh
   tag='<release-tag>'
   raw="https://raw.githubusercontent.com/cloudfield-ai/cloudfield/$tag"
   curl -fsSL -o edge-update.sh "$raw/scripts/edge-update.sh" &&
     sudo install -m 0755 edge-update.sh /usr/local/sbin/cloudfield-edge-update &&
     sudo curl -fsSL -o /etc/cloudfield-edge-update.env "$raw/packaging/edge/cloudfield-edge-update.env.example" &&
     sudo curl -fsSL -o /etc/systemd/system/cloudfield-edge-update.service "$raw/packaging/systemd/cloudfield-edge-update.service" &&
     sudo curl -fsSL -o /etc/systemd/system/cloudfield-edge-update.timer "$raw/packaging/systemd/cloudfield-edge-update.timer" &&
     sudo curl -fsSL -o /etc/systemd/system/cloudfield-edge-update-recover.service "$raw/packaging/systemd/cloudfield-edge-update-recover.service"
   ```

2. Run `sudoedit /etc/cloudfield-edge-update.env`. For an edge set
   `CLOUDFIELD_EDGE_UPDATE_RELAY_URL=https://edge.example.com`. For a
   regional relay delete that line. The script cannot read the file while
   the `<relay-host>` placeholder remains. `CLOUDFIELD_EDGE_UPDATE_CHANNEL`
   defaults to `stable`.
3. Check that `/opt/cloudfield-edge/.env` pins the running **index** digest.
   Run `sudo cloudfield-edge-update --check`. It switches nothing.
   Require exit 0. For exit 3 or an error see
   [When an update stops](#when-an-update-stops).
4. For a regional relay [set an earlier time](#updating-a-regional-relay)
   first. Then run

   ```sh
   sudo systemctl daemon-reload &&
     sudo systemctl enable --now cloudfield-edge-update.timer cloudfield-edge-update-recover.service &&
     systemctl list-timers cloudfield-edge-update.timer
   ```

   Check the next run. Logs are in `sudo journalctl -u cloudfield-edge-update`.
   For alerts add `OnFailure=` to the service.

#### Updating a regional relay

Updating the edge or a relay ends the connections that relay carries.
Update relays before the edge. On the relay host set an earlier time
**before** enabling the timer.

```sh
sudo install -d /etc/systemd/system/cloudfield-edge-update.timer.d &&
  printf '[Timer]\nOnCalendar=\nOnCalendar=*-*-* 02:00:00 UTC\n' |
  sudo tee /etc/systemd/system/cloudfield-edge-update.timer.d/window.conf
```

Keep the empty `OnCalendar=`, which removes the 04:00 run. A relay has no
database to back up. After an update check
[its status on the edge](#checking-the-relays).

#### First upgrade

An image whose error says `predates` cannot use the updater yet.
[Verify the new digest](#verifying-an-image), then upgrade once by hand.

```sh
cd /opt/cloudfield-edge &&
  sudo docker compose stop cloudfield-edge &&
  sudo cp -a data data.pre-update &&
  sudo cp -p .env .env.pre-update &&
  sudo sed -i 's/^CLOUDFIELD_EDGE_DIGEST=.*/CLOUDFIELD_EDGE_DIGEST=sha256:<index-digest>/' .env &&
  sudo docker pull ghcr.io/cloudfield-ai/cloudfield-edge@'sha256:<index-digest>' &&
  sudo docker compose up -d --wait cloudfield-edge
```

If it fails, stop the container. Move the failed `data` directory and
`.env` file aside. Restore `data.pre-update` as `data` and
`.env.pre-update` as `.env`, then start the container again.

#### When an update stops

Read the error in `sudo journalctl -u cloudfield-edge-update`.
When a step below calls for a different digest, [verify it](#verifying-an-image)
and set it in `/opt/cloudfield-edge/.env`. Compose never pulls the image.
Before restarting, replace the placeholder and run

```sh
sudo docker pull ghcr.io/cloudfield-ai/cloudfield-edge@'sha256:<index-digest>'
```

After any required restore, run `sudo docker compose up -d --wait cloudfield-edge`
in `/opt/cloudfield-edge` and check the edge.

| Error or state | Action |
| --- | --- |
| `CLOUDFIELD_EDGE_UPDATE_RELAY_URL is not set`, `jq not found` or `cosign not found` | Complete [the installation](#installing-the-updater). |
| Exit 3, `held` | Nothing changed. Complete each step in the `hold:` lines, then run `sudo cloudfield-edge-update --manual-steps-done`. If only `--check` has reported the hold, run `sudo cloudfield-edge-update` once first to record it. If the command is refused, first upgrade by hand to the release the reason names. |
| `pin the edge to the index digest` | `.env` holds a platform digest. Use the index digest from the error. |
| `no valid promotion attestation` | Check the channel and [install the current updater](#installing-the-updater), then retry `--check`. `nothing changed` means the new release was refused. If the error still says `do not run it`, the running digest is unverified. Replace it with a [verified one](#verifying-an-image). |
| `refusing to upgrade` after changing channel | The new channel is behind the running build. Wait for it to catch up. |
| `state is broken` | The rollback failed too. Set a trusted digest in `/opt/cloudfield-edge/.env`. Restore a backup first if that release's `schema --json` shows `supported` below `compat_floor`. Only after the edge is healthy, delete `/var/lib/cloudfield-edge-update/state`. |
| `state is empty or has no valid state= line` | Check that the edge is healthy, then delete that file. |
| `skipping` a digest that failed before | Fix the cause. Delete its line from `/var/lib/cloudfield-edge-update/failed` to retry. |
| `is not signed by a trusted release key` for a saved manifest | Delete that release's `.json` and `.json.sig` in `/var/lib/cloudfield-edge-update/releases/`. The next run downloads them again. |
| Host restarted during an update | The recover service finishes or rolls back at boot. To run it by hand use `sudo cloudfield-edge-update --recover`. |

To return to the previous release run `sudo cloudfield-edge-update --rollback`.
If that release cannot run the database, it changes nothing and prints the
backup's age. Adding `--restore-backup` loses every change since then.
If it refuses because of extra address pairs, remove them first.
`--drop-origin-pairs` instead cuts off servers enrolled there.
Check [signed control messages](#rolling-back-below-signed-control-messages)
before any rollback.

### Promoting an edge release to stable

This is for Cloudfield maintainers. `nightly` and `beta` follow their
release workflows. An admin moves `stable` by hand, at least 24 hours
after publication. Use the index digest.

```sh
docker buildx imagetools inspect 'ghcr.io/cloudfield-ai/cloudfield-edge:<release-tag>'
gh workflow run promote-edge.yml -f tag='<release-tag>' -f digest='sha256:<index-digest>'
```

Add `-f soak_override_reason='<why>'` to promote sooner, as when a stable
release raises a compatibility floor. Check that the run succeeds.

| Refusal | Action |
| --- | --- |
| `is a draft` or `which cloudfield-edge:stable does not take` | Publish the release or choose a stable one. |
| `wait until 24 hours have passed` | Wait or give the override reason. |
| Tag and digest differ | Use the index digest the first command prints. |
| `release-check refuses to move it` | The release is not newer, or needs a release between them promoted first. |

### Operator commands

On the edge host run the installed version as the database owner.
Use `--data '<directory>'` before the argument for custom storage.
In Compose use `sudo docker exec cloudfield-edge cloudfield-edge servers list`.

```sh
sudo -u cloudfield-edge cloudfield-edge servers list
sudo -u cloudfield-edge cloudfield-edge accounts list
```

Check ID, state and owner. Any signed-in account can claim a server.
Blocks apply to one account or host key. They leave live connections
open. Restarting the edge ends **everyone's** streams. Repeat the
lists after each action.

| Consequence | Command on the edge host |
| --- | --- |
| Forget claim and directory. Reclaim after reconnection. A pending claim can still arrive within 60 seconds. | `sudo -u cloudfield-edge cloudfield-edge servers remove '<server-id>'` |
| Forget the record and prevent enrollment and pending claims. | `sudo -u cloudfield-edge cloudfield-edge servers block '<server-id>'` |
| Permit enrollment again. | `sudo -u cloudfield-edge cloudfield-edge servers unblock '<server-id>'` |
| Allow unsigned control messages until signing is recorded again. This weakens verification. Claims still require signing. | `sudo -u cloudfield-edge cloudfield-edge servers accept-unsigned '<server-id>'` |
| End edge browser sessions, device access and pending sign-ins. Owned servers stay claimed. Check [server access](#recovering-a-github-account) separately. | `sudo -u cloudfield-edge cloudfield-edge accounts block 'github:<user-id>'` |
| Permit sign-in again. | `sudo -u cloudfield-edge cloudfield-edge accounts unblock 'github:<user-id>'` |
| [Delete account](#deleting-an-account) but retain blocks. Servers get the notice at next enrollment. | `sudo -u cloudfield-edge cloudfield-edge accounts delete 'github:<user-id>'` |

See also [reviewer credentials](#reviewer-account), [relay checks](#checking-the-relays)
and [provisioning](#a-server-a-program-made).

### A server a program made

For automated setup, use a signed order before the server first connects.
**The named account becomes the first member and super admin.** The
edge record and server statement must agree on server ID and account.
Neither alone grants access. Provisioned servers refuse claim codes.
A statement works once, even after transfer or removal.

1. On the owner's computer run `cfd login --edge '<relay-url>'`.
   Check the login. On the new stopped server with `edge-url` configured,
   run `sudo cloudfield-server edge status`. This creates a missing host
   key. Expect exit 3 and record `server id`.
2. If you need [receipts](#order-receipts), check eligibility **before**
   signing. In your provisioning tool sign the statement below. Finish
   within ten minutes. Install `/etc/cloudfield/provision.json` on the server,
   mode 0600, owned by root or the service user. Run
   `sudo cloudfield-server config set provisioning-file /etc/cloudfield/provision.json`.
   Check the printed path.
3. Copy the same file securely to the edge host, readable by the edge
   user, mode 0600. When using receipts complete the receipt installation
   instead of this step. Otherwise run on the edge host

   ```sh
   sudo -u cloudfield-edge cloudfield-edge servers provision --anchor '<root-public-key>' provision.json
   ```

   Check `is recorded as claimed by` for the correct GitHub ID and
   statement ID. Use your independent root key. The command ignores the service environment file.
4. On the new server run

   ```sh
   sudo systemctl enable --now cloudfield-server
   ```

   Repeat `sudo cloudfield-server edge status` until you see `connected since`.
   Exit 3 is normal during enrollment. Check `owner` after connection. On the owner's computer run
   `cfd link '<server-id>' --edge '<relay-url>'` and verify the role.

| Status or failure | Recovery |
| --- | --- |
| `this edge has no operator anchor` | Supply `--anchor` or `CLOUDFIELD_EDGE_OPERATOR_ANCHOR`. The edge checks the statement against this trusted public key. Keep private keys off both hosts. |
| `has no claimed record` | Complete step 3. Ordinary provisioning accepts the same order again. Conflicting records or blocks stop it. |
| `named no owner` or different account | Check account and server lists. Respect intentional blocks. Only after confirming a wrong ordinary record, [remove it](#operator-commands) and repeat step 3. |
| `outside its validity window` or `first owner claim outside the statement interval` | Synchronize clocks. Wait for `issued_at` or sign a fresh ordinary order after expiry. With [operator-first-owner](server-admin.md#confirm-the-first-owner) the server must record the claim before `not_after`, without clock tolerance. |
| `issued for another scope` or `signature is not from the expected key` | Correct IDs or certificates. Restart after fixing the file. The server rereads it on connection. |
| `the server already has members` | Never use a statement to add another owner. Check existing identities. |
| Interrupted after creating a member | That account already has super admin rights. Check `connection` for storage errors. Reconnect with the same recorded account to finish without another statement. Restore a changed ordinary edge record for the original account only. |

#### Provisioning file format

Use this provisioning file shape. Unknown outer fields are ignored.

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

| Signed field | Required format |
| --- | --- |
| Envelope | Unpadded `base64url(JSON).base64url(signature)` without line breaks. Sign `cloudfield-<kind>-v1`, one zero byte and the exact compact JSON with Ed25519. Use only the ordered members below. Maximum 8,192 bytes for each encoded certificate or statement. |
| Time and scope | UTC to the second with `Z`. Allow 30 seconds of skew except for the strict write above. Match operator, cell ID and team ID wherever applicable. |
| Certificates | Verify every certificate under the root. Use the highest identity `seq`. Keep only public keys on the edge and server. |

| Kind | Signed by | Members, in order | Life |
| --- | --- | --- | --- |
| `key-certificate` | The root key | `version` (1), `operator`, `purpose` (`identity` or `limits`), `cell_id`, `seq` (from 1), `public_key`, `issued_at`, `not_after` | At most 90 days |
| `owner-statement` | The identity key | `version` (1), `operator`, `cell_id`, `team_id`, `server_id`, `owner` (`{"type":"account","provider":"github","subject":"<user id>"}`), `statement_id` (26 characters of a-z and 2-7), `issued_at`, `not_after` | At most 10 minutes |

#### Signed team limits

For [operator-managed servers](server-admin.md#operator-managed-servers),
include a `limits_document` string and a root-signed `limits` certificate
with empty `cell_id` for all cells. Keep the identity certificate.
The signed limits replace that team's operator-file limits. Local session
settings, pauses and boot ceilings still apply.

1. Sign kind `limits` with the limits key. Use the field order below,
   current UTC times at most 24 hours apart and at most 64 KiB encoded.
   Omit unlimited quantities.

   ```json
   {"version":1,"min_reader":1,"operator":"example-operator","team_id":"tabcdefghijkl","seq":1,"issued_at":"2026-12-18T06:00:00Z","not_after":"2026-12-19T06:00:00Z","limits":{"awake_sessions":2,"vcpus":4,"memory_bytes":8589934592,"disk_bytes":68719476736}}
   ```

2. Include the first document before startup. Check `signed_seq` on
   the operator socket. Keep the anchor and file in place. Correct
   startup read or parse errors before restarting.
3. To update, increase `seq` and replace the file. Check `signed_seq`
   after the next ten-second poll. For key rotation replace the
   certificate and re-sign. Reuse a sequence only for an identical
   payload. The server checks the previous document with its original
   certificate, including after restart.

| Result | Action |
| --- | --- |
| Pause compute | Append `"hold":{"reason_code":"maintenance"}` after `limits`. Resume with a higher sequence without the hold. |
| `stale` | Replace the expired document. Last accepted limits survive restart. |
| `unsupported` | Existing sessions continue. Upgrade the server before starting new ones. A new start fails with `operator limits require a newer server`. |

### Order receipts

Use this path when you need proof of the exact installed file.
Start the edge once to initialize its database. Keep the Cloudfield
server stopped. On the edge host run these commands with the matching
binary. Each runs as the edge's user and turns receipts on for that command only.

1. Before signing, save a fresh random 128-bit installation ID in
   your provisioning system. Replace the example GitHub ID. Check
   for `{"eligible_absent":true}`. This reserves nothing.

   ```sh
   id='<32-lowercase-hex-digits>'
   server='<server-id>'
   anchor='<trusted-root-public-key>'
   sudo -u cloudfield-edge env CLOUDFIELD_EDGE_PROVISION_RECEIPTS=1 \
     cloudfield-edge servers provision-check --installation-id "$id" "$server" github:42
   ```

2. Sign and deliver the [order](#a-server-a-program-made). Copy the same
   file to the edge host, mode 0600, owned by `cloudfield-edge`, in a
   directory that user can open. Set `order` to its absolute path. Match its
   anchor to the trusted root. Every identity certificate must stay
   valid through statement expiry. Install once. **If the reply is
   lost, only read the receipt. Never re-sign or repeat installation.**

   ```sh
   order='<absolute-path>/provision.json'
   sudo -u cloudfield-edge env CLOUDFIELD_EDGE_PROVISION_RECEIPTS=1 \
     cloudfield-edge servers provision-install --installation-id "$id" --anchor "$anchor" "$order"
   ```

3. Installation checks eligibility again and records claim and receipt
   together. Read with the original ID.

   ```sh
   sudo -u cloudfield-edge env CLOUDFIELD_EDGE_PROVISION_RECEIPTS=1 \
     cloudfield-edge servers provision-read --installation-id "$id" "$server"
   ```

   For each available result compare `installation_id`, `server_id`,
   `owner` (type, provider, subject), `statement_id`, `issued_at` and
   `not_after`. Match `provisioning_sha256` to `sha256sum provision.json`
   on the server including any final newline.

`unknown command` means the receipts variable did not reach the command.
Keep the server stopped on mismatch, nonzero exit or `order unavailable`.
Only after verification [start and check ownership](#a-server-a-program-made).
An ordinary provision has no receipt. Expiry, owner change, removal,
blocking either party or database restore invalidates receipts. IDs,
digest and times remain to prevent reuse.
