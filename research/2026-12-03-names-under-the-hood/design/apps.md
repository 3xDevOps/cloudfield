# Apps: desktop app, Android app, dashboard in a browser

Group `apps`. Inventory: `inventory/desktop-phone-syncd.json` (39 records;
14 of them are designed by other groups, see the table at the end),
`inventory/desktop-phone-syncd.gaps.json`
(8 missed, 4 wrong claims), and what `release-history.json` and
`coverage.json` say about the same names. `installed-system.json` and
`evidence/installed/` hold nothing of this group: they were taken on a server
host and in a session, where no desktop app, phone or browser profile exists.
Every file:line below was opened on `main` at `204dfacdd`. Scratch scripts are
under `/tmp/nuh/apps/` (`search.py`, `leftover.sh`).

## Facts the design rests on

- **The desktop app is built per CLI version.** `cloudfield gui build` builds
  the app from sources embedded in the CLI, or on Windows downloads the zip of
  the CLI's own tag (`cmd/aether/gui_build.go:176,283`,
  `internal/localops/desktop_prebuilt.go:40`). So an exe or package name
  inside the app changes in one release; the CLI that installs the app and
  the app agree. Only code that finds an app built by another CLI version
  must know both names: `DesktopAppExe` (`internal/localops/desktop.go:98-106`),
  the Windows update handoff that launches it
  (`internal/localops/desktop_handoff.go:97`), the retire check `oldApp`
  (`internal/localops/rebuild.go:345-360`), and `scripts/install.ps1:745,1213`
  (fetched from `main`, so it changes for every install the day it merges).
- **`app.name` is `package.json`'s `name`, `aether-desktop`.** The code says
  so (`desktop/main.js:293-295,470-471`, `desktop/user-data.js:5-9`) and the
  Windows smoke test relies on `%APPDATA%\aether-desktop`
  (`scripts/update-smoke.ps1:913-916`). It names the data directory
  (`desktop/main.js:46-48`). `productName: Cloudfield`
  (`desktop/electron-builder.yml:9`) names only the macOS bundle and the
  install folders.
- **The data directory holds nothing durable.** The dashboard's origin is a
  new loopback port every launch, so its `localStorage` there lasts one launch
  (`docs/dashboard-frontend.md:3494-3495`). The shell itself keeps one file,
  `announced-updates.json` (`desktop/notify.js:579-588`), so an update is not
  announced twice. Losing the directory costs one repeated update notice.
- **The macOS menu shows no `aether-desktop`.** The gaps file says the
  roles-only menu shows `app.name`. The labels that would carry it are set:
  `About Cloudfield`, `Hide Cloudfield`, `Quit Cloudfield`
  (`desktop/main.js:306,312,316`). Not run on a Mac.
- **Clients are never older than their server.** A server refuses any client
  older than its own release (`internal/sshd/clientgate.go:52-54,65-78`), and
  the CLI and the Android app install the server's tag (group `releases`,
  `releases.md` fact 4). A link a server prints is still parsed by the client
  before it connects (`cmd/aether/link.go:104,123`).
- **`cloudfield://` handlers exist from `v0.8.7`.** `git show v0.8.7-beta.14`
  has no `cloudfield` in `desktop/deep-link.js` or the Android manifest;
  `v0.8.7`, `v0.9.0`, `v0.10.0` register both. Both shells re-spell a link
  as `aether:` before the dashboard sees it (`desktop/deep-link.js:57-59`,
  `android/.../DeepLink.kt:22-25,89`), because the dashboard parsers read
  `aether:` only (`web/src/lib/claim-link.ts:20,47`).
- **The Android app is not on Play.** `android/listing/README.md:59` keeps the
  Play link as `PLACEHOLDER - unpublished`; `README.md:69-70` and
  `docs/install.md:462-463` say the app is not on Google Play yet. Two later
  events fix the package name for good: the first Play upload, and the
  package-name registration of Android developer verification
  (`android/listing/README.md:125-141`; the 2027 rollout date is quoted there,
  not checked). Until then the id can still change.
- **How many phones run it is not known.** No telemetry. GitHub counts
  downloads of `aether-android.apk`: 9 on `v0.10.0`, 6 on `v0.9.0`, 3 to 11
  on every other release (`gh api repos/3xDevOps/cloudfield/releases`, read
  2026-12-03), including any automated fetch.
- **No cookie is set by the dashboard.** No `document.cookie` in `web/src` and
  no `http.Cookie` in `internal/localgw`, `internal/server`, `internal/gui`,
  `internal/push` (`grep -rni cookie`). The three `__Host-aether_edge_*`
  cookies are the edge's (`internal/edge/service/web.go:22-26`): group `edge`.

## The `aether://` link scheme (claim and join links)

**Class a.** `cloudfield-server setup` and `sudo cloudfield-server edge
claim-code` print `claim link: aether://claim?edge=…&server=…#…`
(`cmd/aether-server/edge.go:402-406`, built at
`internal/edge/proto/join.go:52`); a person pastes it into the dashboard's
Connect page or `cloudfield link --claim`, and the onboarding help names
`aether://claim` (`web/src/routes/onboarding/edge-link.tsx:696`). The edge's
join page has an **Open in Cloudfield** button to
`aether://join?edge=…&server=…&invitation=…` (`internal/edge/service/pages.go:232`,
`templates/join.html:2`), shown in the status bar on hover and in the
browser's open-this-app prompt. The Play description promises "an
aether://run link" (`android/listing/full-description.txt:10`); nothing emits
`aether://run` (`grep -rn "aether://"`).

Readers today:

| Reader | Accepts | Where |
| --- | --- | --- |
| Desktop app (OS handler) | both, from `v0.8.7` | `desktop/deep-link.js:5`, `electron-builder.yml:39-46`, launcher `MimeType` `internal/localops/desktop.go:726` |
| Android app (OS handler) | both, from `v0.8.7` | `AndroidManifest.xml:56-78`, `DeepLink.kt:25` |
| Dashboard `parseClaim`, `parseJoin` | `aether:` only | `web/src/lib/claim-link.ts:20,47` |
| `edgeproto.ParseClaimLink`, `ParseJoinLink` (CLI, gateway) | `aether` only | `internal/edge/proto/join.go:60,88`; callers `cmd/aether/link.go:104,123`, `internal/localgw/edge.go:436`, `internal/cli/link.go:160`, `internal/cli/edge.go:190` |
| `cloudfield link` misuse check | `aether://claim` prefix | `cmd/aether/link.go:112` |

### Migration

1. **Both accepted, which written.** Step 1: `ParseClaimLink` and
   `ParseJoinLink` take scheme `aether` or `cloudfield`; `parseClaim` and
   `parseJoin` take `aether:` or `cloudfield:`; `cmd/aether/link.go:112`
   checks both prefixes; the parse errors show the `cloudfield://` form.
   Emitters keep writing `aether://`. Step 2: `ClaimLink` writes
   `cloudfield://claim`, the join page writes `cloudfield://join`, and the
   onboarding help and the Play description say `cloudfield://`. The shells
   keep handing `aether:` to the dashboard (`deep-link.js:59`,
   `DeepLink.kt:89`): a shell can run beside an older dashboard, and that
   fragment is internal. `aether://` stays registered and read for good:
   links in mail and chat, and pages of old edges.
2. **Live server.** No state carries the scheme. A server update restarts
   nothing the scheme touches; the next `edge claim-code` prints the new
   form. A browser tab keeps the dashboard it loaded until the update gate
   reloads it. Sessions see nothing.
3. **Downgrade and rollback.** A server rolled back by its trial prints
   `aether://` again, which every client reads. An edge rolled back by
   `edge-update.sh --rollback` shows the `aether://join` button again. A
   client moved below step 1 refuses a `cloudfield://claim` link with its
   own error, `a claim link looks like aether://claim?…`; a server at
   step 2 would refuse that client anyway
   (`internal/sshd/clientgate.go:65-78`), and claim codes expire in 30
   minutes (`edge-link.tsx:696`).
4. **Half-finished.** Nothing to finish: no file or row changes. A link
   printed by a step-2 server and pasted into a pre-step-1 client is the only
   mixed case; the person replaces `cloudfield://` with `aether://` or
   updates the client.
5. **By hand.** Nothing.
6. **Hard-coded old name.** Scripts that build `aether://run/<id>` links keep
   working: both apps read `aether://` for good. OS handler entries made by
   old apps (`HKCU\Software\Classes\aether`, `x-scheme-handler/aether`) keep
   working. An app from before `v0.8.7` (all prereleases or betas) cannot
   open a `cloudfield://join` button: the person pastes the join link the
   same page shows for copying (`templates/join.html:3-5`).
7. **Tests.** `internal/edge/proto/join_test.go` (both schemes parse; emitter
   writes the new one), `web/src/lib/claim-link.test.ts`,
   `web/src/routes/onboarding/edge-link.test.tsx`, `desktop/deep-link.test.js`
   and `android/.../DeepLinkTest.kt` (already both),
   `web/e2e/run-deep-link.spec.ts`, the edge suite (`docs/testing.md` "The
   edge suite") for the join page. `AETHER_UPGRADE_FROM` and
   `AETHER_RESTART_FULL` (`docs/testing.md:299-433`) are unaffected: no
   session or stored name changes. Add one `join_test.go` case: a link built
   by step 2's `ClaimLink` parses with step 1's parser.
8. **Cost: 2 pull requests. Risk: medium** (the join button needs the app
   from `v0.8.7` or later).
   1. `feat(edge)`: accept cloudfield:// claim and join links everywhere a link is parsed.
   2. `feat(edge)`: print and open cloudfield:// claim and join links.
9. **Moves with:** the onboarding help (`edge-link.tsx:696`), the Play
   description line, `docs/edge.md` and `docs/install.md` lines that print a
   claim link (copy sweep).
10. **Release step 2.** PR 2 ships in a release after the stable release
    that carries PR 1. The join button changes when the hosted edge deploys
    that release.
11. **Release note:** "Claim and join links now start with cloudfield://;
    aether:// links keep working."

**Owner decision:** the join page button. (a) switch it at step 2; an app
from before `v0.8.7` gets no answer from the button and uses the copy link
beside it [pick]; (b) keep `aether://join` on the button for good; a person
sees it only on hover and in the browser's prompt.

Rejected: switching the emitters in the same release as the parsers. Laptops
update after their server, so a claim link printed by a just-updated server
would meet older parsers.

## Old-scheme registrations kept

`x-scheme-handler/aether` in the launcher (`desktop.go:726`), the macOS
`CFBundleURLSchemes` and Windows `HKCU\Software\Classes\aether` that Electron
writes (`electron-builder.yml:39-46`, `main.js:611`), the Android intent
filters (`AndroidManifest.xml:60-68`), and the shells' re-spelling to
`aether:` for the dashboard.

**Class b.** They are how old links keep opening; a person sees them only
with `xdg-mime query default x-scheme-handler/aether`, `reg query
HKCU\Software\Classes\aether`, or in the app's `Info.plist`.

## Desktop app names: `aether-desktop`

Members:

- `desktop/package.json:2` `name: aether-desktop`, which is `app.name`, which
  names the data directory `~/.config/aether-desktop`,
  `~/Library/Application Support/aether-desktop`, `%APPDATA%\aether-desktop`.
- Linux and Windows executable `aether-desktop` / `aether-desktop.exe`
  (`electron-builder.yml:61,67`, `desktop_prebuilt.go:24`), and so the root
  of the Windows zip (`.github/actions/desktop-windows-zip/action.yml:139,225`).
- Linux launcher `~/.local/share/applications/aether-desktop.desktop`
  (`electron-builder.yml:15`, `desktop.go:665`), printed by `gui build`
  (`gui_build.go:249`); its icon `aether-desktop.png` (`desktop.go:126`) and
  `StartupWMClass=Aether` (`desktop.go:727`).
- The renderer flag `--aether-shell-version=<v>` (`main.js:490`,
  `preload.js:28`). Electron appends `additionalArguments` to the renderer's
  command line, so `ps -ef` shows it (not run here).

**Class a.** `ps`, `top` and the system monitor show `aether-desktop` on
Linux; Task Manager > Details shows `aether-desktop.exe`; `gui build` prints
the launcher path; `ls ~/.config`, `%APPDATA%` and `docs/install.md:428,
1441-1495,1550-1554` show the names. macOS already runs
`Cloudfield.app/Contents/MacOS/Cloudfield` (`desktop.go:100-102`); there only
the data directory carries the old name.

### Migration

New names: `cloudfield-desktop`, `cloudfield-desktop.exe`,
`cloudfield-desktop.desktop`, `cloudfield-desktop.png`,
`--cloudfield-shell-version=`.

1. **Both accepted, which written.**
   - Step 1 (accept). `DesktopAppExe` returns `cloudfield-desktop[.exe]` when
     that file exists in the app directory, else `aether-desktop[.exe]`;
     `DesktopFromZip` accepts either at the zip root; `oldApp` accepts
     either. `install.ps1` looks up both process names (`:745`) and both exe
     paths (`:1213`). `chooseUserData` also takes `cloudfield-desktop` as the
     earlier directory, so a step-1 app run after a step-2 app keeps its
     data. The launcher gets `TryExec=<absolute exe path>` so a menu hides it
     when its executable is gone.
   - Step 2 (switch). `package.json` name `cloudfield-desktop`;
     `executableName` and `desktopName` follow; the icon file and the flag
     are renamed in the same commit (main and preload ship together). After
     the swap, `InstallDesktop` removes `aether-desktop.desktop` when its
     `Exec` points into the install directory, then runs
     `update-desktop-database`. When no app runs from either install
     (`DesktopAppRunning`, `rebuild.go:200-215`; on Windows after the
     handoff waited for the old pids) and only `aether-desktop` exists under
     appData, it renames it to `cloudfield-desktop`; otherwise it leaves it,
     and `chooseUserData`'s fallback keeps using it until the next build.
     The app never moves its own directory: an instance running on the old
     path would recreate it. `StartupWMClass` is set to the class the window
     really has, measured with `xprop WM_CLASS` (today's value is not
     known).
   - Old names stop being written at step 2 and stay read for good in
     `DesktopAppExe`, `oldApp` and `install.ps1`.
2. **Live server.** Nothing on the server changes. On a laptop, `cloudfield
   update` replaces the CLI and rebuilds the app; Linux and macOS replace it
   while it runs (the old process keeps running from memory until it is
   quit), Windows waits for it to exit (`desktop_handoff.go`). A dashboard in
   the running app keeps working: its gateway is the CLI process already
   running.
3. **Downgrade.** `cloudfield update --version <older>` makes the older CLI
   build the older app into the same folder. From step 1 or later it finds
   both exe names and the moved data directory. Below step 1: its launcher
   `aether-desktop.desktop` comes back; `cloudfield-desktop.desktop` stays
   but is hidden by `TryExec`; the old app opens `aether-desktop` as a new,
   empty data directory and announces the newest update once more; Electron
   in the old app makes `aether-desktop.desktop` the default `aether://`
   handler again (`main.js:611`). A Windows downgrade whose swap fails starts
   the app in place by the old name and fails to find it; the error is
   recorded for the dashboard (`desktop_handoff.go:85-91`) and the Start
   Menu shortcut still opens the newer app. The server update trial is not
   involved.
4. **Half-finished.** The install swap is atomic per directory
   (`desktop.go:400-420`, `.aether-staging-*`). Power lost after the swap and
   before the launcher is written: the old launcher points at a missing exe
   and is hidden by its `TryExec` from step 1 on; the next `cloudfield gui
   build` writes the new one. Lost before the data rename: the fallback keeps
   using `aether-desktop`; the next build renames it.
5. **By hand.** Pin the app to the Linux dock or Windows taskbar again: those
   pins name `aether-desktop.desktop` and `aether-desktop.exe`. After a
   downgrade below step 1 and back, an empty `aether-desktop` data directory
   may remain: `rm -rf ~/.config/aether-desktop` (Linux), `rm -rf
   ~/Library/Application\ Support/aether-desktop` (macOS),
   `Remove-Item -Recurse "$env:APPDATA\aether-desktop"` (Windows).
6. **Hard-coded old name.** `pkill aether-desktop`, `Get-Process
   aether-desktop`, autostart entries that name `aether-desktop.desktop`,
   `xdg-mime default aether-desktop.desktop x-scheme-handler/aether`, and
   AppLocker, Defender or firewall rules on the exe path stop matching. No
   alias exists for a process name. Backup scripts that copy
   `~/.config/aether-desktop` copy nothing after the move.
7. **Tests.** Linux: the `ci-suite.yml` desktop job (`:655-705`) runs
   `desktop-file-validate` and `test -x` on the new names; `scripts/install-test.sh`
   (`:59,582-674`). Windows: `scripts/install-test.ps1`,
   `scripts/install-smoke.ps1` and `scripts/update-smoke.ps1`, run by
   `.github/workflows/windows-install.yml:72-92,129-173,290-315`.
   `update-smoke.ps1` already installs a published release's app and updates
   it (`$LegacyNameTag = 'v0.8.7'`, `:21-24`, cases at `:860-960`). Add a
   case with the published stable (`-PublishedTag`): install its app, start
   it, update with the new CLI, then assert the running process is
   `cloudfield-desktop.exe`, the Start Menu shortcut targets it,
   `%APPDATA%\cloudfield-desktop` exists and `%APPDATA%\aether-desktop` does
   not; then `gui build` with the published CLI and assert the old app
   starts. Unit: `desktop/user-data.test.js`, `internal/localops` tests for
   `DesktopAppExe`, `DesktopFromZip`, the launcher removal and the data
   rename. `AETHER_UPGRADE_FROM` and `AETHER_RESTART_FULL` are server suites
   and do not touch the app.
8. **Cost: 2 pull requests. Risk: medium** (a move with a fallback; pins are
   lost once).
   1. `feat(desktop)`: find the desktop app under either executable name.
   2. `feat(desktop)!`: name the desktop app's process, launcher and data directory cloudfield-desktop.
9. **Moves with:** `docs/install.md:428,440,1441-1495,1550-1554`,
   `CONTRIBUTING.md:358-361`, the desktop zip asset name (group `releases`),
   the CLI probe paths in `desktop/main.js:79,83,127` (group `client`, real
   CLI file name), `.aether-staging-*` prefixes (group `client`: left).
10. **Release step 2.** PR 2 ships in a release after the stable release
    that carries PR 1, so a downgrade to the previous stable still finds both
    names.
11. **Release note:** "The desktop app now runs as cloudfield-desktop with
    its data in cloudfield-desktop; pin it to the dock or taskbar again."

**Owner decision:** the data directory. (a) the CLI renames it when no app
runs [pick]; (b) keep using `aether-desktop` through the fallback that is
already coded, so old machines keep the old name and new machines get the
new one. (b) costs nothing and leaves the name in `~/.config` on every
machine installed before.

Rejected: keeping the executable and launcher names fixed, as the code
comments ask (`electron-builder.yml:11-14`). Their reason, that a new
launcher name leaves the old one behind, is handled by removing it and by
`TryExec`.

## Desktop app id `io.aether.desktop`

**Class b.** Read by macOS (bundle identity, notification and microphone
grants) and by `oldApp` (`rebuild.go:355`). The app UI never shows it. To see
it: `mdls -name kCFBundleIdentifier /Applications/Cloudfield.app`, or look for
`io.aether.desktop` files under `~/Library/Preferences` and
`~/Library/Saved Application State` (expected, not checked on a Mac).

**Owner decision:** (a) leave [pick]; (b) rename to `ai.cloudfield.desktop`
in one pull request, with `oldApp` accepting both ids: macOS asks again for
notification and microphone permission, and a downgrade asks again.

## Android application id `io.aether.android`

Members: `applicationId` (`android/app/build.gradle.kts:50`), the static
shortcut's `targetPackage` (`res/xml/shortcuts.xml:14-15`), the Play address
`?id=io.aether.android` (`android/listing/README.md:59`), the developer
verification registration (`README.md:134`).

**Class c.** It is the app's identity: Android installs an update only over
the same id and key. Today a person sees it only with `adb shell pm list
packages`; once the app is on Play, its address carries it for good.

### What a rename does

A new id is a second app. It has its own empty storage, so it gets a new
device key and signs in again, and a server that approves devices approves it
again (`docs/install.md:478-481`). Notifications are turned on again from the
dashboard. The old app is removed by its owner. Nothing can carry the device
key across, and moving a credential between apps is not wanted anyway.

### Migration

1. **Both accepted, which written.** From release R the build makes two
   APKs from one source: `ai.cloudfield.android` (the app) and
   `io.aether.android` (the old app, still a full working app). The old app
   shows a banner: "Cloudfield moved to a new app" with **Download the new
   app** (opens `<tag>/cloudfield-android.apk`) and, once
   `ai.cloudfield.android` is installed, **Remove this app** (opens its App
   info page; no delete permission needed). Seeing the new package needs a
   `<queries>` entry (package visibility, Android 11 and later).
   `shortcuts.xml` takes no manifest placeholder, so the old app gets its own
   copy in a flavor source set. The `.aab` for Play is the new id only.
   `aether-android.apk` carries the old app until the old-name floor of group
   `releases`; `cloudfield-android.apk` carries the new one.
2. **Live server.** Nothing on the server changes. Each app is a separate
   device; both work until the old one is removed. While both are installed,
   Android asks which app opens an `aether://` or `cloudfield://` link, and
   both get notifications if both had them on.
3. **Downgrade.** An older `aether-android.apk` installs over the old app only.
   A server rollback does not touch either app. The new app never sees an
   older server's `aether-android.apk`: it offers updates only from releases
   that publish `cloudfield-android.apk`, and never a downgrade.
4. **Half-finished.** New app installed, not signed in: both apps exist, the
   old one still works and keeps its banner. Old app removed first: the new
   one signs in as usual. No shared state exists to tear.
5. **By hand.** On the phone: install the new app, sign in, turn on **Notify
   this device** in Settings, remove the old app. Then remove the old device:
   `cloudfield device list` and `cloudfield device revoke <device-id>`
   (`cmd/aether/device.go:20-39`). Its push subscription is dropped when the
   distributor answers 404 or 410 (`internal/push/webpush.go:271`).
6. **Hard-coded old name.** MDM allow-lists, `adb shell am start -n
   io.aether.android/...`, automation addressed to the package, and the
   distributor's per-app registration follow the new id by hand. No alias
   exists for a package name.
7. **Tests.** `make android` (JUnit, both APKs);
   `scripts/android-verify-signature.sh` on both APKs and
   `scripts/android-verify-signature-test.sh`,
   `scripts/android-version-code-test.sh` (`make test-scripts`); a
   `UpdateTargetTest.kt` case per app. No device suite exists
   (`docs/testing.md:1383-1391`), so one manual pass on a phone: install
   `v0.10.0`'s `aether-android.apk`, update to R, follow the banner, sign in,
   receive a notification, remove the old app. The server suites
   (`AETHER_UPGRADE_FROM`, `AETHER_RESTART_FULL`) are unaffected.
8. **Cost: 4 pull requests. Risk: high** (every person with the app installs
   a new one and signs in again).
   1. `build(android)`: build the app as ai.cloudfield.android, and the old id from the same source.
   2. `feat(android)`: tell people in the old app to install the new one.
   3. `build(release)`: publish the new app beside the old one.
   4. `docs(android)`: explain the move in the install guide and the Play listing notes.
9. **Moves with:** the APK asset names (group `releases`; `cloudfield-android.apk`
   must carry the new id, `aether-android.apk` the old one, not byte copies),
   the Play listing (`android/listing/`), `docs/install.md:460-520`.
10. **Release step 1, before an outside event.** It can ship alone, and must
    ship before the first Play upload and before the package name is
    registered for developer verification. It cannot be done after either.
11. **Release note:** "The Android app is now ai.cloudfield.android: install
    cloudfield-android.apk, sign in, then remove the old app."

**Owner decision:** (a) rename to `ai.cloudfield.android` before the first
Play upload [pick: the installed base is a handful of sideloaded phones, and
the Play address and package name are permanent]; (b) keep `io.aether.android`
for good (plan decision 5), which costs nothing now and puts `io.aether` in
the Play address for good. Second question, if (a): when the old app stops
getting releases. Pick: with group `releases`' old-name floor; after it the
old app's **Download update** opens a 404.

Rejected: publishing the new id under `aether-android.apk` with no banner.
Each old app's Update would install a second app without saying why, and the
old one would keep asking to update.

## Android internal names

`namespace` and Kotlin package `io.aether.android` (`build.gradle.kts:43`,
source directory), SharedPreferences file `aether` (`Prefs.kt:5,170`),
`libaether.so` (`Gateway.kt:123`, `Makefile:476-478`), `AetherPushService`
(`AndroidManifest.xml:103`), intent actions and extras `io.aether.android.*`
(`Notifications.kt:25-34`), `aether-push` (`Notifications.kt:202,206`),
notification tag `aether` (`PushNotice.kt:57`), logcat tag `aether`
(`MainActivity.kt:47`, `Notifications.kt:20`), thread `aether-gateway`
(`Gateway.kt:105`), `Theme.Aether` (`res/values/themes.xml:7,13`,
`values-night/themes.xml:3`), `ic_stat_aether` (`Notifications.kt:164`; the
drawing is the Cloudfield mark since #1089), `rootProject.name aether-android`
(`android/settings.gradle.kts:17`), `aetherVersionName`/`aetherVersionCode`
(`build.gradle.kts:8-9`). The channel ids `needs-you` and `updates`
(`Notifications.kt:21-22`) carry no old name.

**Class b.** Only Android and the app read them; a person sees them with
`adb logcat -s aether`, `adb shell dumpsys notification`, or by unpacking the
APK. The SharedPreferences name must stay while the old-id APK is built from
the same source, or that app would lose its settings on update.

## Dashboard storage, messages and bridges

- `localStorage`: `aether.ui`, `aether.server-too-old-continued`,
  `aether.preferences.undone[.<member>]`, `aether.launch-draft.v1:<id>`,
  `aether.snapshot.v1:<origin>`, `aether:connector-move-claims`,
  `aether.ios-install-hint.dismissed`, `aether.assistant.sent`
  (`web/src/store/index.ts:191`, `app/theme-script.ts:6,12`, `App.tsx:28`,
  `components/assistant/preference-notice.tsx:17,21`,
  `components/launch/draft.ts:29`, `lib/snapshot-cache.ts:6`,
  `routes/settings/connectors.tsx:73`, `routes/settings/notifications.tsx:138`,
  `store/assistant.ts:49`).
- `sessionStorage`: `aether.token`, `aether.script-reload`,
  `aether.launchSplashShown`, `aether.update-gate-reloaded` (`lib/api.ts:376`,
  `app/script-load-script.ts:18`, `components/launch-splash.tsx:20`,
  `components/update-checks.tsx:27`).
- IndexedDB `aether-terminal-history` (`routes/terminal/history-cache.ts:90`).
- Service-worker messages `aether:open-run`, `aether:open-workspace`,
  `aether:open-url`, window event `aether:push-changed`, notification tag
  `aether` (`web/public/sw.js:55,122-125`, `lib/push.ts:21,139,154,158`).
- AudioWorklet `aether-dictation` (`components/dictation/capture.ts:41,65`),
  drag type `application/x-aether-home-path` (`routes/files/home.tsx:18`),
  sudo input session id `aether-sudo` (`lib/run-requests.ts:15`, set by the
  server as `domain.SudoSessionID`, `internal/domain/input.go:24`).
- Font families `Aether Symbols`, `Aether Nerd Symbols`
  (`web/src/index.css:71,78,85,383-385`).
- Bridges `window.aetherDesktop` (`desktop/preload.js:55`,
  `components/shell/window-bar.tsx:34`) and `window.AetherAndroid`
  (`PushBridge.kt:19`, `lib/android-push.ts:19`).
- The binding file `resources/aether-cli.json` and the `package.json` keys
  `aetherCliPath`, `aetherCliVersion` (`desktop.go:337-342,392`,
  `desktop/cli-binding.js:12,18`, `main.js:29`). The inventory says the
  binding file holds those keys; it holds `path` (`cli-binding.js:22`), and
  the keys are in `package.json`. `oldApp` uses the binding file to recognise
  an app on Linux and Windows (`rebuild.go:357-358`).
- `aether@users.noreply.github.com`, the deb maintainer and package author
  (`electron-builder.yml:70`, `package.json:10`).
- The inbox-wake pattern `^(?:Aether|Cloudfield) has …`
  (`web/src/store/session-rows.ts:80`), which already reads both.

**Class b.** Each is read by the dashboard, its service worker, the shells or
Electron. A person sees them only in browser developer tools (Application >
Storage, the computed font list), `/proc/<pid>/environ`, inside the app's
`resources` folder, or with `dpkg -s` on a deb built by hand.
`docs/privacy.md` names some keys, which stays true. A rename would sign a
tab out and drop drafts on every server rollback, because a rolled-back
server serves the old dashboard on the same origin, and old shells expose only
the old bridge names.

## Brand files: `aether-mark.png` and the Play feature graphic

`web/public/aether-mark.png` is the old Aether mark (`CONTRIBUTING.md:385-389`),
served at `/aether-mark.png` and the source of `scripts/make-icons.py:21`,
which also writes the wordmark `aether` (`:37`) into
`android/listing/feature-graphic.png`.

**Class a.** A contributor reads the name in `CONTRIBUTING.md`; Play will show
the feature graphic with the Aether mark and name
(`android/listing/README.md:87-88`).

1. Nothing reads the PNG at run time (`grep -rn aether-mark web/src`: none),
   so the file is replaced, not aliased: render the Cloudfield mark to
   `web/public/cloudfield-mark.png`, point `make-icons.py` and
   `FEATURE_WORDMARK` at the new mark and word, regenerate the graphic,
   delete `aether-mark.png`.
2. Live server, downgrade, half-finished: none; only a bookmarked
   `/aether-mark.png` 404s.
3. By hand: none. Tests: `python3 scripts/make-icons.py` and the design
   review loop on the graphic.
4. **Cost: 1 pull request. Risk: low.**
   1. `build(android)`: draw the Play feature graphic from the Cloudfield mark.
5. **Release step 1**, before the first Play upload. Release note: "The Play
   graphic shows the Cloudfield mark."

## `make android` caches `~/.cache/aether/android-*`

`ANDROID_GRADLE_HOME ?= $(HOME)/.cache/aether/android-gradle` and
`ANDROID_CLI_CACHE ?= $(HOME)/.cache/aether/android-cli` (`Makefile:125,177`).

**Class a.** A contributor finds several GB under `~/.cache/aether` after
`make android`.

1. Change both defaults to `$(HOME)/.cache/cloudfield/android-*`. Nothing else
   reads them (`grep` of `.github/`, `docs/`, `CONTRIBUTING.md`: none).
2. Live server, downgrade, half-finished: none. An older checkout's `make`
   uses the old path again.
3. By hand, once: `rm -rf ~/.cache/aether/android-gradle
   ~/.cache/aether/android-cli`. A setup that sets either variable is
   unaffected.
4. Tests: `make android` twice (second run warm).
5. **Cost: 1 pull request. Risk: low.** `build(android)`: keep make
   android's caches under ~/.cache/cloudfield.
6. Moves with group `client`'s cache rename (`<cache>/aether/update`, `node`,
   `desktop-build`), so `~/.cache/aether` is no longer made. **Release step 1.**
   Release note: none (contributor-only); the commit says it.

## Old desktop product names `Aether`, `Aether.app`, `Aether Desktop`, `Aether.lnk`

Already migrated. `RetireLegacyDesktop` (`rebuild.go:274-343`, called from
`cmd/aether/gui.go:134`) removes the old app once the Cloudfield app has
started, leaving the data directory; `update-smoke.ps1:21-24,860-960` tests
it from `v0.8.7`. The literal `Aether` (`desktop.go:45`) stays as the retire
target. Nothing to build.

## Leftover text

Fixed by the copy sweep; no migration. Counted with `/tmp/nuh/apps/leftover.sh`.

- Dashboard: 82 lines in 35 files of `web/src` (tests and fixtures
  excluded), most of them commands with a Copy button:
  `components/connection-error.tsx:62,111,183,210,271`,
  `components/shell/connection.tsx:87,92,97,105,112`,
  `components/cli-update-banner.tsx:123,137,204,207,308`,
  `components/update-banner.tsx:274,292,358,471`,
  `routes/onboarding/edge-link.tsx:385,696,726,786,870`,
  `routes/onboarding/connect-step.tsx:193,228,253,269,280`,
  `routes/members/sign-ins.tsx:273,277,367,472,473`,
  `routes/settings/connectors.tsx:45,200,477,578,590` (also counted by group
  `connectors`), and 47 more lines in 27 files. Several name `aether-server`,
  `systemctl … aether-server` or the git remote `aether`; their new text
  follows those groups' renames.
- Desktop shell dialogs and stderr: `desktop/main.js:150,151,158,161,162,163,
  188,206,264,267` (10 lines; `161,163` name `AETHER_BIN`, group `client`).
- Android: `res/values/strings.xml:39` (names the APK; follows group
  `releases`), `Gateway.kt:125,193`, `UpdateNotice.kt:225`.
- Play listing: `android/listing/full-description.txt:10` (`aether://run`;
  `cloudfield://run` works from `v0.8.7`), `README.md:20,49,59,87,88,134`,
  `data-safety.md:20,48`.

Total 104 lines.

## Names in these files that other groups design

| Record | Group |
| --- | --- |
| `%LOCALAPPDATA%\Programs\Aether`, `aether.exe`, CLI probe paths | `client` |
| `AETHER_BIN` | `client` (variables a person sets) |
| `AETHER_SHELL_EXE`, `AETHER_SHELL_QUITS_ON_76`, `AETHER_PACKAGED`, `AETHER_RESOLV_CONF` | `client` (internal variables) |
| `~/.cache/aether/desktop-build`, `node` | `client` (cache directories) |
| `.aether-staging-*`, `.aether-old-*`, `.aether-retired-*`, `.aether-probe-*`, `.aether-desktop-*.zip` | `client` (temporary names) |
| `files/.config/aether` on Android | `client` (CLI config directory) |
| `<run-id>.aether` | `client` |
| `aether-daemon`, `com.aether.daemon`, git remote `aether`, SSH user `aether`, `aether-events`, `aether daemon` output | `client` |
| `io.aether.client`, `InternalName`, `OriginalFilename aether.exe` | `releases` |
| `aether-android.apk`, `aether-android.aab`, `aether-desktop-windows-<arch>.zip` asset names | `releases` |
| assistant tool names `aether_*`, server name `aether` | `connectors` |
| `aether-dashboard` (`web/package.json:2`) | `source-repo` |
| edge cookies `__Host-aether_edge_*` | `edge` |

## Not known

- The WM_CLASS the Electron window has on Linux: run `xprop WM_CLASS` and
  click the window. `StartupWMClass=Aether` may already be wrong.
- Whether macOS writes `io.aether.desktop` files under `~/Library`: check on a
  Mac after a `gui build`.
- `app.name` on a packaged macOS and Linux build: `ls ~/.config` or
  `~/Library/Application Support` after a build (Windows is shown by
  `update-smoke.ps1:913-916`).
- How many phones run the app: no telemetry; GitHub download counts include
  automated fetches.
- Whether `--aether-shell-version` shows in `ps`: `ps -ef | grep
  shell-version` while the app runs.
