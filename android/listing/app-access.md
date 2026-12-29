# App access

Use **App content > App access** in Play Console. Cloudfield connects to a
self-hosted server over a private Tailscale network (a tailnet) or through
Cloudfield Edge. Play requires working access to restricted features
(<https://support.google.com/googleplay/android-developer/answer/9859455>.)

Mark access restricted. Add the first instruction set only for a tested
review tailnet. The second set only demonstrates setup. A new server
needs a sign-in the reviewer can complete on a fresh phone. GitHub can
ask for an emailed code, and the Edge reviewer account cannot sign in
a device. Hold the submission until the full sign-in works.

Check prerequisites before submission in
[README.md](README.md#before-you-submit). The account's sign-in details and
the server's real MagicDNS name are filled in by hand at submission; they are
never in the repository.

## Instruction set 1 - Review tailnet (existing Tailscale member only)

- Instruction name: `Review tailnet`
- Username: the review Tailscale account's email, filled in at submission
- Password: that account's password, filled in at submission
- Any other instructions, paste as is, replacing the server name in step 2:

```
Cloudfield shows the dashboard of a server the user runs on their own private
Tailscale network. The account above is on a tailnet with a server running
for this review.

1. Install "Tailscale" from Google Play and sign in with the account
   above. Accept the VPN prompt.
2. Open Cloudfield, choose "Tailscale", type the server name below and tap
   "Open dashboard".
   Server name: <the review server's MagicDNS name>
3. Open Sessions. Choose Lanes to see the timeline, or select a session
   to inspect its terminal and changes.

In this mode the app has no accounts, no sign-in and no password of its own:
the phone's Tailscale login identifies it, and the server decides what that
member may do. The server and the dashboard are open source, with
documentation at https://github.com/cloudfield-ai/cloudfield. The dashboard
connects to the named server over HTTPS. The app also checks GitHub for updates.
The other choice, "Cloudfield Edge", signs in with GitHub through the
edge and needs no tailnet; it is not needed to review the dashboard.
```

## Instruction set 2 - Without a server

This covers setup only. It cannot replace working review access.

- Instruction name: `Self-hosted server on a private network`
- Username: `none`
- Password: `none`
- Any other instructions, paste as is:

```
Cloudfield is a client for a server the user runs themselves on their own
private Tailscale network (a "tailnet") or through Cloudfield Edge. In
Tailscale mode the app has no accounts, no sign-in and no password: the
phone's Tailscale login identifies a previously linked member. The server
checks each request. Use the supplied review instructions for full access.

What the app does before a server is reached:

1. The first screen, "Connect to Cloudfield", offers "Cloudfield Edge" or
   "Tailscale". Choose "Tailscale": "Cloudfield server" asks for a server name.
2. Type "example.invalid" and tap "Open dashboard". If the WebView
   shows a connection error, tap "Connection" to return to setup.
3. Choose "Tailscale" and type "http://example.invalid". Tap "Open dashboard".
   The app reports "The dashboard is served over HTTPS only. Enter the
   server's tailnet name, or an https:// address."
4. Type "user:pw@example.invalid" and tap "Open dashboard". It rejects
   credentials in the server address.
5. Long-press the app icon on the launcher: the "Connection" shortcut
   opens the first screen again.
6. Follow the app data guide and licence links on the setup screen.

The server and dashboard are open source. See the documentation and screenshots at
https://github.com/cloudfield-ai/cloudfield.
In Tailscale mode the dashboard connects to the named server over HTTPS.
The app also checks GitHub for updates.
```
