# Google Play listing

Assemble the listing from these files. Submit it manually in Play Console.

## Before you submit

Play requires [review access](https://support.google.com/googleplay/android-developer/answer/9859455).
A setup form and a WebView error risk rejection for
[limited functionality](https://support.google.com/googleplay/android-developer/answer/9898783).
Test the complete sign-in on a fresh phone. If the reviewer cannot sign
in without help, stop and ask the owner before submitting.

GitHub can ask for an emailed code on a new device. The
[Edge reviewer account](../../docs/edge.md#reviewer-account) works only
for connectors and cannot sign a phone in.

Use the review tailnet instructions only with all of the following.

1. A dedicated review identity already linked by Tailscale login to a
   Cloudfield member. New GitHub invitations do not create this binding.
2. An always-on `cloudfield-server` on that tailnet with MagicDNS and HTTPS
   certificates enabled, `tailnet-sign-in` enabled and `web-port` set to 443
   ([Tailscale access](../../docs/networking.md#tailscale)).
3. A viewer or collaborator role with access only to the samples.
   Restrict the review account to the test server on the tailnet
   ([docs/teams.md](../../docs/teams.md)).
4. A workspace with a few sessions in different states, including one with a diff
   and one waiting on a permission request, so the reviewer sees the app
   working.

For tailnet review, keep it running until the review clears. Fill the account's sign-in details
and the server's MagicDNS name into [app-access.md](app-access.md)'s
instruction set 1 at submission; neither value is in the repository.
Remove review access when it is no longer needed.

## Files

| Console field | Source |
| --- | --- |
| App name | `Cloudfield` |
| Short description (80 characters max) | [short-description.txt](short-description.txt) |
| Full description (4000 characters max) | [full-description.txt](full-description.txt) |
| App icon, 512x512 32-bit PNG | Export the full-bleed [maskable icon](../../web/public/icons/icon-maskable-512.png) as RGBA. The source PNG is RGB |
| Feature graphic, 1024x500 PNG with no alpha | [feature-graphic.png](feature-graphic.png); see [Feature graphic](#feature-graphic) |
| Phone screenshots | Taken on a real phone; see below |
| Privacy policy URL | <https://cloudfield.ai/privacy> ([app data guide](../../docs/privacy.md)) |
| App access | [app-access.md](app-access.md) |
| Data safety | [data-safety.md](data-safety.md) |
| Category | Productivity |
| Contact email | Aether Cloud Inc., <team@cloudfield.ai> |
| Website | <https://github.com/cloudfield-ai/cloudfield> |
| Release file | Upload only the signed `cloudfield-android.aab` for `ai.cloudfield.android`. The Makefile builds it with `bundlePlayRelease`. Never upload the APK: it installs its own updates, which Play's [Device and Network Abuse policy](https://support.google.com/googleplay/android-developer/answer/9888379) forbids. See [CONTRIBUTING.md](../../CONTRIBUTING.md#releases) |

Play's asset rules are at
<https://support.google.com/googleplay/android-developer/answer/9866151>.

After publication, verify the store link before adding it to the root
README and the [Android instructions](../../docs/install.md#android-app).

```
Play store link: <https://play.google.com/store/apps/details?id=ai.cloudfield.android>   PLACEHOLDER - verify publication
```

## Feature graphic

`feature-graphic.png` is `web/public/cloudfield-logo-small.svg`, unmodified,
centred on the dashboard's dark `--canvas`.
[make-feature-graphic.ts](make-feature-graphic.ts) renders it with
Playwright's Chromium. From the repository root, once:

```sh
(cd web && bun install --frozen-lockfile && bunx playwright install chromium)
```

On a minimal Linux without Chromium's system libraries, install them too
with `(cd web && bunx playwright install --with-deps chromium)`. Then:

```sh
bun android/listing/make-feature-graphic.ts
```

## Screenshots

Play wants between two and eight phone screenshots, JPEG or 24-bit PNG
without alpha, up to 8 MB each, each side between 320 and 3840 pixels and
the longer side no more than 2.3 times the shorter. To be eligible for
Play's large-format recommendations, at least four, each 9:16 portrait at
1080x1920 or larger or 16:9 landscape at 1920x1080 or larger
([Add preview assets to showcase your app](https://support.google.com/googleplay/android-developer/answer/9866151),
originally cited 2026-12-03). Take them on a phone signed in to a tailnet with a
running server, in this order, so the listing reads as a tour:

1. Open **Sessions**, then **Lanes**, with several sessions visible on the timeline.
2. A session's terminal with the key bar showing.
3. An Enhanced session's Chat view with a pending permission request.
4. A session's diff.
5. The first screen, **Connect to Cloudfield**, with its two choices.

Tablet screenshots are optional and the app declares no tablet-specific
layout; skip them.

## Alt text

Play asks for it on every graphic: "Alt text is important for screen-reader
users who cannot see your uploaded assets." Check each description against the captured screen before adding it to the Console.

| Asset | Alt text |
| --- | --- |
| Feature graphic | The Cloudfield logo in white on a dark background |
| Screenshot 1 | Cloudfield on a phone showing several sessions along a timeline |
| Screenshot 2 | A session's terminal filling the phone screen, with the key bar above the keyboard |
| Screenshot 3 | An Enhanced session's Chat view on a phone, with a pending permission request from the agent |
| Screenshot 4 | A session's diff on the phone, added lines green and removed lines red |
| Screenshot 5 | The app's first screen, "Connect to Cloudfield", with the Cloudfield Edge and Tailscale choices |

## Signing

Release CI signs the APK and the bundle with one keystore. If Google
generates the app signing keys, the bundle signer is the upload key.
A GitHub APK and a Play APK with the same package ID but incompatible
signatures cannot update each other or install side by side.

Before rollout to open testing or production, have the owner decide
whether to provide the existing app signing key to Google for compatible
updates. That can limit Play protections, including hybrid signing.
Check **Change key** on the [Play app signing page](https://support.google.com/googleplay/android-developer/answer/9842756).
Google recommends a separate upload key. To split signing in CI, configure
separate credentials and update signature checks
([CONTRIBUTING.md](../../CONTRIBUTING.md#releases)).

## Android developer verification

After choosing signing keys, have the owner check
[Android developer verification](https://developer.android.com/developer-verification/guides).
Registration links each package name to its signing keys.

1. Check registration for `ai.cloudfield.android` in Play Console after release.
2. For distribution both on and off Play, use Play Console to register
   any additional GitHub APK signing certificate for that package.

## Policy positions

Review these policies against the release and its enabled features before
submission.

**User Generated Content**
(<https://support.google.com/googleplay/android-developer/answer/9876937>).
The policy covers user contributions visible to other users, including
private groups. Check reporting for content and users, and blocking for
direct interactions.
Workspace access controls and administrative removal of members or sessions
do not by themselves provide user reporting and blocking.

**AI-Generated Content**
(<https://support.google.com/googleplay/android-developer/answer/14094294>).
The policy covers apps built around conversational AI and distinguishes
apps that only host generated content.
Cloudfield lets users prompt external agents and the Assistant, not just
read existing output. Assess the release against the requirements for
in-app reporting of offensive generated content
(<https://support.google.com/googleplay/android-developer/answer/13985936>).
