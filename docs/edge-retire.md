# Revoke a lost device
If you lose a signed-in phone or computer, block its access through the edge and directly on each server.

Use a trusted computer. If you suspect someone also controls your GitHub account, [secure your account](edge.md#recovering-a-github-account).

## 1. Sign the device out of the edge

Open [Devices](https://auth.cloudfield.ai/devices) or your operator's Devices page. Check the device label, key fingerprint and last use. Select **Revoke** and check that the entry disappears.

This ends access through the edge. Direct access can continue for up to 24 hours after the last edge connection. Revoke the device on each server immediately.

## 2. Revoke the key on each server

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

## If you can't sign in

Ask the server administrator to run `sudo cloudfield-server device review` on the server. Match the member, label and key. Enter `r` to revoke that device. Enter skips a device. Run the command again to check that the device is gone from the review.

If the edge is down, do this first and finish step 1 when it returns. Check [other ways to sign in](networking.md#who-is-let-in) separately. Revoking a device key leaves independent tailnet logins intact.
