# Tools for your Assistant

A connection lets your [Cloudfield Assistant](assistant.md) call tools on
a Model Context Protocol (MCP) server. For example, ask it to look up a
book with `list_books` on Catalog or create an issue with `create_issue` on
Tracker. To call Cloudfield from ChatGPT or Claude, use a
[connector](connectors.md).

## Turn on connections

The server operator enables this optional feature in
`/etc/aether/server.conf` and restarts the server. The three settings are
`assistant-sandbox = true`, `assistant-wake = true` and
`assistant-connections = true`. The last defaults to `false`.

Each member, including a super admin, turns on **Settings → Assistant →
Use the Assistant**, [signs in](assistant.md#first-use) and sends the
Assistant a message. Open **Settings → Connections → Tools for your
Assistant** on your linked device or the server's
[HTTPS dashboard](networking.md#the-dashboard).

## Add an HTTPS server as a super admin

1. Choose **Add connection**. Enter a **Name** such as Catalog and the
   **Server URL**, for example `https://catalog.example/mcp`.
2. Choose the **Sign-in method** supported by the server.
   - **OAuth** registers a client automatically. For a **Registered
     client**, use the client ID from the issuer and, if required, the
     client secret and the method for sending it.
   - **Bearer token** lets each member enter a personal token.
   - **No sign-in** lets members explicitly connect without a credential.
3. For OAuth, choose **Review destination**. Verify the server, issuer,
   authorization and token endpoints, registration endpoint if shown,
   callback and permissions requested. Register the callback with the issuer
   for a registered client. The app needs a loopback callback on any port.
   The HTTPS dashboard uses its own origin and `/connection/callback`.
4. Choose **Save**. Each member connects separately.

**Edit** changes the server for everyone. **Disable** takes it out of use.
Saving a new configuration clears sign-ins and reviews. To use the server
again, choose **Enable**, enter any required client secret, sign in and
review the tools.

## Add a local image

The operator needs a local Docker engine on Linux with cgroup v2 and
CPU, memory, swap and process limits. This applies to both Docker and
VM sessions. Check the driver with `docker info --format '{{.CgroupDriver}}'`.

With `systemd`, create `/etc/systemd/system/aether-connections.slice` on
the server with these contents.

```ini
[Slice]
MemorySwapMax=0

[Install]
WantedBy=slices.target
```

Run `sudo systemctl daemon-reload` and
`sudo systemctl enable --now aether-connections.slice`. Verify that
`cat /sys/fs/cgroup/aether.slice/aether-connections.slice/memory.swap.max`
prints `0`. With `cgroupfs`, skip the slice setup.

Load a trusted, credential-free MCP image that
reads and writes messages over standard input and output (stdio). It must
run as UID and GID `65534`, have an `ENTRYPOINT` or `CMD`, declare no
volumes and use neither `aether.*` nor `cloudfield.*` labels.

1. Set `image` to the local image name and run
   `docker image inspect --format '{{.Id}}' "$image"`.
2. As the Cloudfield server account, put the full lowercase ID, including
   `sha256:` and all 64 hex digits, on its own line in
   `<data-dir>/connection-images`. Use a regular file with mode `0600`.
   Remove a line to revoke that image without restarting the server.
3. As a super admin, choose **Add connection**, enter a name, select
   **Local image** and pick the approved **Image ID**. Choose **Save**.
4. Each member chooses **Connect**. Each operation gets a fresh container,
   30 seconds including startup, a read-only root filesystem and 16 MiB of
   temporary space in `/tmp`. It runs without network access, host mounts
   or injected sign-ins.

## Connect your account

Check the destination in the row. The Assistant uses your sign-in to send
requests to this server. For OAuth, choose **Sign in**, check the issuer
and permissions and select **Continue in browser**. Keep Settings open
while you authorize access. Return to that tab to finish. For a bearer,
choose **Sign in**, paste your personal token and select **Connect**. For
a service without credentials, select **Connect** and confirm.

Choose **Refresh tools** to read the list for your account. **Tools**
shows the descriptions and schemas. The server receives the arguments
sent to its tools. The Assistant and its model receive the tool results,
which can appear in the conversation. Check what you are sharing before
approving a write.

## Review a tool

The Assistant can use a tool only after a super admin reviews that exact
definition. New or changed definitions start at **Write**.

- As a member, choose **Request review** beside a tool. Read the entire
  definition before choosing **Share definition**. Eligible super admins
  can see this definition for up to 24 hours. Your sign-in stays private.
  **Withdraw request** ends sharing. If no super admin is available,
  choose another connection.
- As a super admin, choose **Review tools**. Review a shared definition
  without a service account, or connect your own account to review your
  list. Read the description, input and output schemas and annotations.
  Choose **Read** only for a tool that reads without changing anything.
  Leave **Write** for actions such as creating an issue. Choose **Save
  review**. The classification applies across the server to that exact
  definition.

Review each write on an [approval card](assistant.md#approve-an-action).
Check the account, destination and arguments before approving. General
auto-approval and approval rules never authorize connection writes. Only
a separate permission for specific tools on work you have delegated can
allow an eligible write to run automatically.

## Sign out or try again

**Sign out** removes your saved sign-in from Cloudfield. Confirm the name
in the prompt. With the Assistant off, use **Settings → Assistant → Saved
sign-ins**. To revoke access at the service too, use its account settings.

If sign-in expires or you close the initiating tab, reopen the connection
and choose **Sign in again**. If the configuration changed while you were
editing, choose **Review changes** and check the current values. After a
sign-in or review, ask the Assistant again. A stopped request stays stopped.
