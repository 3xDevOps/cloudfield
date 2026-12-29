# Revoke a lost device or change its edge address
If you lost a phone or computer, block its access on the edge and each server. If the CLI says your edge address is retiring, [move your device](#moving-a-device).

Server admins and edge operators should use the [edge guide](edge.md) to move a server or retire an address pair. To move a connector, [add it again at the new address](connectors.md#adding-a-connector-again-at-a-new-address).

## Revoke a lost device

Use a trusted computer. If you suspect someone also controls your GitHub account, [secure your account](edge.md#recovering-a-github-account).

### 1. Sign the device out of the edge

Open [Devices](https://auth.cloudfield.ai/devices) or your operator's Devices page. Check the device label, key fingerprint and last use. Select **Revoke** and check that the entry disappears.

This ends access through the edge. Direct access can continue for up to 24 hours after the last edge connection. Revoke the device on each server immediately.

### 2. Revoke the key on each server

On another computer linked to the server, run

```sh
cloudfield status
cloudfield device list
```

Check the server and member. Match the lost device's label and fingerprint in the `LABEL` and `KEY` columns. Replace `<device-id>` with its `ID`.

```sh
cloudfield device revoke '<device-id>'
cloudfield device list
```

Check for `revoked device` with the correct ID and a `revoked` status. Repeat on every server the device could reach.

### If you can't sign in

Ask the server administrator to run `sudo cloudfield-server device review` on the server. Match the member, label and key. Enter `r` to revoke that device. Enter skips a device. Run the command again to check that the device is gone from the review.

If the edge is down, do this first and finish step 1 when it returns. Check [other ways to sign in](networking.md#who-is-let-in) separately. Revoking a device key leaves independent tailnet logins intact.

## Moving a device

When the CLI says an edge address is retiring, confirm the new address with the edge operator before signing in. The notice alone doesn't prove who owns the address. Ask the server admin to confirm that the server has moved.

On a phone, follow [Android](#android). The other steps need a terminal.

### 1. Check the new address

Replace the examples with the relay URLs your operator confirmed. Sign in with the same account.

```sh
cloudfield login --edge https://edge-new.example.com
cloudfield servers --edge https://edge-new.example.com
```

Check each server's ID against the ID from its administrator. Stop if a server is missing or the ID differs.

### 2. Reconnect each link in the notice

Run `cloudfield status` to note your default server and find `config.json`. Copy that file somewhere private before you change any link. Relinking can clear settings.

If the notice lists the default link, reconnect it first. Replace `<server-id>` with the verified ID.

```sh
cloudfield link '<server-id>' --edge https://edge-new.example.com
cloudfield status
```

Check that the link shows the right server and new edge. For each named link, repeat with `--name '<name>'` on the link command. Each link becomes the default, so link your usual server again last, without `--name`. Every time you link, including this last time, add `--addr '<host:port>'` if the copy has an `addr` for that server.

Compare `config.json` with your copy. In an editor, put back any missing or changed `repo`, `known_hosts` and `user` for each link, and the top-level `gui_server`. Keep the new `edge_url`.

If the default link in your copy has no `server_id`, don't link it again. Put its top-level fields back from the copy, remove the top-level `edge_url`, `server_id` and `tailnet_addr`, and keep the new `links`. Run `cloudfield status` again to check the default server.

### 3. Check the sync daemon

If the notice names the sync daemon, repeat `cloudfield daemon install` with the same repository, server ID and other options. Replace only the value of `--edge-url`. This rewrites the whole service definition. On Linux, inspect the current options with `systemctl --user cat cloudfield-daemon` before reinstalling. Then reload and restart it.

```sh
systemctl --user daemon-reload
systemctl --user restart cloudfield-daemon
systemctl --user status cloudfield-daemon
```

On macOS or Windows, use the [service instructions](client-install.md#the-client-side-sync-daemon) instead.

Check that the service is running with the new URL.

### 4. Sign out at the retiring address

Once the links work, use the exact URL you originally signed in with.

```sh
cloudfield logout --edge https://edge-old.example.com
```

Check for `signed out of` and the retiring host. If the edge didn't confirm sign-out, find the old sign-in by label and sign-in time on the operator's **Devices** page. Select **Revoke**. If only one entry has this computer's key, leave it. It is your new sign-in. If you can't tell two entries apart, ask the operator to check the device ID printed by the command.

### Android

The app has no field for an edge address, so use a join link made after the server moved. Don't clear the app's storage. That deletes the device key.

1. Ask an admin to run `cloudfield invite --github '<login>' --workspace '<workspace>'` with the GitHub login you use on the phone. Only a super admin can omit `--workspace`.
2. Open the link on the phone and tap **Open in Cloudfield**. Sign in with the same GitHub account and tap **Join**. You keep your existing member and role.
3. Check that the dashboard opens. Ask the admin to find the unused invitation with `cloudfield invite list` and run `cloudfield invite revoke '<invitation-id>'`.
4. On the operator's **Devices** page, revoke the phone's entry with the earlier sign-in time. If there is only one entry, leave it.
