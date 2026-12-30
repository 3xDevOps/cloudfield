# Data safety

Use this inventory for **App content > Data safety**. Check all versions
currently distributed on Google Play for each package, not just the release
being submitted. See the [Privacy Policy](https://cloudfield.ai/privacy)
and [app data guide](../../docs/privacy.md). Play's form guide is at
<https://support.google.com/googleplay/android-developer/answer/10787469>.

In Tailscale mode the dashboard sends data to the selected server over HTTPS.
In [Edge mode](#edge-mode), SSH encrypts the dashboard stream through the
relay. Include WebView data flows because the app controls the dashboard.
Both modes check GitHub for updates. Review optional push notifications,
agent providers and integrations as well as the server connection.

Distinguish device-only preferences and the private SSH key from data that
leaves the phone: the public key and sign-in token reach the edge. The app
opts out of Android cloud backup and device transfer for private storage;
that does not control backups made by the server or providers.

## Overview

| Question | Answer |
| --- | --- |
| Does your app collect or share any of the required user data types? | Yes |
| Is all of the user data collected by your app encrypted in transit? | Review all recipients and SDKs. The dashboard uses HTTPS or SSH. CLI update checks in both modes and Edge gateway lookups use plain DNS on stock Android, which can reveal hostnames. |
| Do you provide a way for users to request that their data is deleted? | Yes. For Aether Cloud Inc. contact <team@cloudfield.ai>. Edge account: <https://auth.cloudfield.ai/account>. For self-hosted data contact the server administrator. Uninstalling removes app-private storage, not remote data, backups or exports. See [deletion details](../../docs/privacy.md#deleting-your-data). |

## Before submitting

- Under Play's [User Data policy](https://support.google.com/googleplay/android-developer/answer/10144311),
  verify that the listing links to a public, non-editable, non-geofenced
  privacy policy and that the app links to or displays it. Check the
  **Connection** screen against the actual release, including optional push
  and DNS lookups. Do not rely on a store description or policy link in
  place of prominent in-app disclosure and consent when required.
- [Account deletion](https://support.google.com/googleplay/android-developer/answer/13327111)
  applies even though GitHub opens outside the app and Tailscale mode does
  not create an edge account. Verify both a readily discoverable in-app
  path and a working web link for deleting the account and associated data
  without reinstalling. Test **Connection** from the app icon’s shortcut
  menu, then **Delete your Cloudfield edge account**, including when the
  browser is already signed in. Verify the web page names
  Cloudfield, explains what remains and offers a way to request deletion.

## Data types

Dashboard activity supports app functionality. Servers can retain session
records. Separate required functions from optional ones such as attachments,
notifications and dictation. Assess collection, sharing, purposes and retention
for each type rather than applying one answer to every flow.

| Category | Type | What it is |
| --- | --- | --- |
| App activity | Other user-generated content | What the member types into an agent's terminal and the instructions sent to a session. Play defines the type as "any other user-generated content not listed here, or in any other section"; terminal input and run instructions are content the member writes, not messages addressed to another person |
| App activity | Other actions | Approvals, session launches and the other controls the dashboard sends the server |
| App activity | App interactions | Whether you are online and which sessions you have open, shown to your teammates (`cfd who`) |
| Personal info | User IDs | Member IDs associated with dashboard requests, presence and session records |
| Device or other IDs | Device or other IDs | Optional push endpoint identifying the app installation. Review IP addresses by use, including GitHub update requests and edge connections; disclose approximate location if inferred from them |
| Photos and videos | Photos | Images picked for a terminal or attached to a prompt |
| Files and docs | Files and docs | Files edited or attached in the dashboard |
| Messages | Other in-app messages | Team communication in sessions and rooms |

Android Share can put text, links and a subject in the dashboard URL. In
Tailscale mode the server receives that URL even before launch. Include
shared prompts when assessing user-generated content. Also review URLs sent
for the session browser against Play's Web browsing category.

[Dictation](../../docs/privacy.md#dictation) is optional. Report audio even
when processed ephemerally. Local transcription runs in server memory.
For hosted transcription, assess the transfer to the dictation relay and
Deepgram in the US, plus the relay’s use of account IDs and audio usage
for access and limits. Mark audio ephemeral only if every recipient keeps
it in memory no longer than needed for the real-time request. Text saved
or sent follows the same retention rules as typed text.

| Category | Type | What it is |
| --- | --- | --- |
| Audio | Voice or sound recordings | The member records a clip or live stream. Their server transcribes it locally or, with their permission, sends it through the operator’s relay to Deepgram in the US. |

Evaluate collection separately from sharing. Include transfers between
servers and to other apps, including the UnifiedPush distributor. A
recipient is not necessarily a service provider acting on the developer's
instructions. SSH protects the dashboard stream from the relay, not from
the server or services that receive content from it. Assess Play's
end-to-end encryption exception separately for each flow.

For each recipient, apply Play's user-initiated exemption only when the user
took a specific action and reasonably expected that transfer. Review automatic
presence updates, push registration and delivery, release checks and provider
requests separately. Optional integrations can send content outside the team.
For example, [remote MCP connectors](../../docs/connectors.md) expose tool
calls, results and tokens to the edge. The connected client receives the
results and may share them with other services.

## Edge mode

The public edge is operated by Aether Cloud Inc. Other deployments can
use their own edge. Review the [edge inventory](../../docs/privacy.md#what-an-edge-stores),
including retained account and device records for sign-in, app functionality
and security.

| Category | Type | What it is |
| --- | --- | --- |
| Personal info | User IDs | The edge account id and GitHub user id and login |
| Personal info | Email address | GitHub sends the edge an email list. It keeps the verified primary address if available. An invitation may also include an email address |
| Personal info | Name | GitHub display name, if supplied |
| Device or other IDs | Device or other IDs | The device's public key and label, and a sign-in token presented to the edge and stored there as a hash |

The GitHub sign-in itself happens in the phone's browser, not in the app.
Distinguish these server-side identity exchanges from what the phone
transmits. The edge also sees the address, destination server, times and
traffic volume. A regional relay can see network addresses, connection ID,
timing and byte counts. GitHub receives the phone's IP address and request
metadata for release checks in both modes.

## Other declarations on the same page

| Section | Answer |
| --- | --- |
| Ads | No, the app contains no ads |
| Advertising ID | Not used; the manifest declares no `com.google.android.gms.permission.AD_ID` |
| Target audience | 18 and over; not designed for children |
| Content rating questionnaire | Utility / productivity. Members can communicate through shared sessions, messages and approvals according to permissions. Review the Users Interact descriptor. |
| News app | No |
| Government app | No |
| Financial features | None |
| Health | None |
| Account deletion | The app creates no accounts in Tailscale mode. Public edge: <https://auth.cloudfield.ai/account>. See [deletion details](../../docs/privacy.md#deleting-your-data). |
