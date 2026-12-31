# Revoke a lost device or change its edge address
If you lost a phone or computer, revoke it on the edge and each server. If the CLI says your edge address is retiring or retired, [move your device](#moving-a-device).

Server admins [move each server](edge.md#moving-to-another-address-of-the-edge). Operators [retire the address pair](edge.md#retiring-an-address-pair). To move a connector, [add it again at the new address](connectors.md#adding-a-connector-again-at-a-new-address).

## Revoke a lost device

Use a trusted computer. If possible, lock the device remotely. It may still display [push notifications](privacy.md#push-notifications).

If someone could use the lost device's browser or your GitHub account, [secure your account](edge.md#recovering-a-github-account). Ask the edge operator to block the account. This ends browser sessions and removes the account’s devices from the edge, including this computer. Existing server connections can stay open. While blocked, have each server admin [review the server’s devices](#if-you-cant-sign-in) and immediately revoke the lost device and any unfamiliar ones.

Once your GitHub account is secure, confirm the account ID with the operator and ask them to unblock it. Run `cloudfield login` on the trusted computer, adding `--edge '<edge-url>'` for a custom edge. Check each server’s device list again. The edge’s Devices page alone cannot confirm server access has ended.

### 1. Sign the device out of the edge

Open [Devices](https://auth.cloudfield.ai/devices) or your operator's Devices page. If the device is already gone, continue to step 2. Otherwise, check its label, key fingerprint and last use. Select **Revoke** and check that the entry disappears.

This signs the selected device out of the edge. Direct access can continue for up to 24 hours after the last edge connection. Revoke the device on each server immediately.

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

Check for `revoked device` with the correct ID and a `revoked` status. These commands use only your default link. For every other server the device could reach, ask its admin to [review and revoke the key](#if-you-cant-sign-in).

### If you can't sign in

Ask the server administrator to run `sudo cloudfield-server device review` on the server. Match the member, label and key. Enter `r` to revoke that device. Enter skips a device. Run the command again to check that the device is gone from the review.

If the edge is down, do this first and finish step 1 when it returns. Check [other ways to sign in](networking.md#who-is-let-in) separately. Revoking a device key leaves independent tailnet logins intact.

## Moving a device

When the CLI says an edge address is retiring or retired, confirm the new address with the edge operator before signing in. The notice alone doesn't prove who owns the address. Ask the server admin to confirm that the server has moved.

On a phone, follow [Android](#android). The other steps need a terminal.

### 1. Check the new address

Replace the examples with the relay URLs your operator confirmed. Sign in with the same account.

```sh
cloudfield login --edge https://edge-new.example.com
cloudfield servers --edge https://edge-new.example.com
```

Check each server's ID against the ID from its administrator. Stop if a server is missing or the ID differs.

### 2. Reconnect each affected link

Run `cloudfield status` to note your default server and find `config.json`. Copy that file somewhere private before you change any link. Relinking can clear settings.

If the old address already returns HTTP 410, you may have no notice.
Check the default link and each entry in `links` for the old `edge_url`.
Reconnect only affected links, starting with the default if it uses that address.
Replace `<server-id>` with the verified ID.

```sh
cloudfield link '<server-id>' --edge https://edge-new.example.com
cloudfield status
```

Check the server and edge. Repeat for each affected named link with `--name '<name>'`. Include `--addr '<host:port>'` whenever your copy lists an `addr` for that server.

Each link becomes the default. If your usual server has a `server_id`, link it last without `--name`. Use the new edge only if that server used the retiring address. For a different edge, use its saved `edge_url` with `--edge`.

Compare `config.json` with your copy. Restore missing or changed `repo`, `known_hosts` and `user` fields for each link and the top-level `gui_server`. Check each `edge_url` against the address you used.

If the default link in your copy has no `server_id`, don't link it again. Put its top-level fields back from the copy, remove the top-level `edge_url`, `server_id` and `tailnet_addr`, and keep the new `links`. Run `cloudfield status` again to check the default server.

### 3. Check the sync daemon

If the notice names the sync daemon or its `--edge-url` uses the old address, save the current service options first. On Linux, run `systemctl --user cat cloudfield-daemon`. On macOS, inspect the LaunchAgent plist. On Windows, check the task's action in Task Scheduler.

On macOS or Windows, follow **only step 2** of [Client](server-recovery.md#client) to stop and remove the old service before reinstalling it.

Repeat `cloudfield daemon install` with the same repository, server ID and other options. Replace only the value of `--edge-url`. This rewrites the whole service definition. On Linux, reload and restart it.

```sh
systemctl --user daemon-reload
systemctl --user restart cloudfield-daemon
systemctl --user status cloudfield-daemon
```

On macOS or Windows, [activate the new service](client-install.md#the-client-side-sync-daemon). Check that the daemon is running and its arguments show the new URL. If the old URL remains, stop there and check which service you replaced.

### 4. Sign out at the retiring address

Once the links work, use the exact URL you originally signed in with.

```sh
cloudfield logout --edge https://edge-old.example.com
```

Check for `signed out of` and the retiring host. If the edge didn't confirm sign-out, open the operator's **Devices** page. Match this computer's label and key fingerprint. If two entries match, select **Revoke** on the earlier sign-in. Leave a single entry alone. If you can't tell them apart, don't guess.

### Android

The app has no field for an edge address, so use a join link made after the server moved. Don't clear the app's storage. That deletes the device key.

1. Ask an admin for a [new invitation](teams.md#invite-a-teammate) for the GitHub login you use on the phone.
2. Open the link on the phone and tap **Open in Cloudfield**. Sign in with the same GitHub account and tap **Join**. You keep your existing member and role.
3. Check that the dashboard opens. Ask the admin to find the unused invitation with `cloudfield invite list` and run `cloudfield invite revoke '<invitation-id>'`.
4. On the operator's **Devices** page, revoke the phone's entry with the earlier sign-in time. If there is only one entry, leave it.
