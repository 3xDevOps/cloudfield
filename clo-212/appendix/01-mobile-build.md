# How the mobile app is built and shipped today

Research for CLO-212 · main at 9d08a81a1 · 2026-12-14 · read-only; nothing here is built.

Read-only account from the repository code at commit `9d08a81a1`. Paths are repository-relative. Citations are `file:line`. "Not found" means the code has nothing. Nothing was run; no agent CLI was executed.

## 1. The Android shell: native versus WebView

### 1.1 Shape

- The shell is one Kotlin app, 4152 lines in 20 files under `android/app/src/main/kotlin/io/aether/android/`; 1464 more lines are JUnit tests (`wc -l`).
- Its own description: "The whole shell: one WebView on a dashboard" (`MainActivity.kt:57-58`).
- Two activities: `MainActivity` (the WebView, `singleTask`) and `SetupActivity` (native form) (`AndroidManifest.xml:45-97`).
- Everything the member does after connecting is the web dashboard in the WebView. The native layer is connection, security gates, push, update notices and system integration.
- Native layouts: `activity_main.xml` (WebView plus overlays: `update_notice`, `moved_notice`, a "Connection" button, `update_gate`, a `gateway_error` panel) (`android/app/src/main/res/layout/activity_main.xml:16-76`), `activity_setup.xml` (177 lines), `update_notice.xml`, `update_gate.xml`, `moved_notice.xml`.
- Dependencies are four: androidx activity, core, webkit, and the UnifiedPush connector 3.3.5 (`android/app/build.gradle.kts:114-120`, `android/gradle/libs.versions.toml:5-17`). No Play services, no Firebase, no Compose, no Kotlin plugin (AGP 9.4.0 carries its compiler, `libs.versions.toml:2`). The word "fcm" appears nowhere under `android/` (grep).

### 1.2 Two connection modes (the central design fact)

`ConnectionMode` has two values (`Prefs.kt:27-33`):

| Mode | What the WebView loads | Who authenticates |
| --- | --- | --- |
| `TAILSCALE` | The server's own HTTPS dashboard at the typed MagicDNS name (`ServerAddress.kt:24-57`, https only) | The phone's tailnet login, resolved per request by the server (`MainActivity.kt:60-64`). The shell holds no credential. |
| `EDGE` | `http://127.0.0.1:<port>/?token=<token>`, served by the Go CLI the APK carries | The CLI sidecar holds device key and tokens in app-private storage (`MainActivity.kt:65-68`). |

- Edge mode: the APK bundles the full Go `cloudfield` CLI as `libaether.so` per ABI (`Makefile:163-164`, `Makefile:501-507`). `Gateway.kt:204-206` spawns it as `libaether.so gui --json --port <port>` and supervises it.
- That CLI embeds the dashboard (`web/embed.go:7-8`). `make android-cli` builds `web/dist` first, then the Go CLI (`Makefile:499-507`). So in Edge mode the dashboard code is inside the CLI inside the APK. In Tailscale mode it is whatever the server serves.
- A pre-Edge install with only an address keeps working as Tailscale (`Prefs.kt:36-43`).
- No third mode, no direct-to-server-over-edge from Kotlin. The shell never speaks the server protocol itself except the narrow RPC calls in 1.7.

### 1.3 What each native piece does

**Setup / server address** (`SetupActivity.kt`, `ServerAddress.kt`, `Prefs.kt`)
- First launch with nothing stored: `MainActivity` opens setup and finishes (`MainActivity.kt:185-191`).
- Setup offers Edge (one tap, stores mode, starts MainActivity) or Tailscale (one field) (`SetupActivity.kt:71-99`). It also hosts "Check for updates" (`SetupActivity.kt:115-173`).
- `dashboardUrl()` accepts a bare name or URL, rejects non-https, credentials, bad ports, drops everything after the authority (`ServerAddress.kt:24-57`).
- State is SharedPreferences `aether` (`Prefs.kt:5-24`, `:170`): mode, dashboard URL, gateway port, update-check fields, push registration. No credential.
- Reached from first launch, the launcher "Connection" shortcut, and buttons on failure panels (`SetupActivity.kt:30-31`).

**Gateway (Edge)** (`Gateway.kt`)
- Locates `libaether.so` in `nativeLibraryDir`; `extractNativeLibs=true` and `useLegacyPackaging=true` make it an executable file (`AndroidManifest.xml:22`, `build.gradle.kts:99-106`).
- Writes `resolv.conf` from Android link properties and rewrites it on network change, because Go finds no `/etc/resolv.conf` on Android (`Gateway.kt:42-48`, `:129-160`, `:262-273`).
- Env for the CLI: `HOME=filesDir`, `AETHER_PACKAGED=Android app`, `AETHER_RESOLV_CONF`, `SSL_CERT_DIR` set to the system CA dir (`Gateway.kt:60-71`). `AETHER_PACKAGED` is `selfupdate.PackagedEnv` (`internal/selfupdate/check.go:29`).
- Handshake: reads one JSON line `{"url","addr"}` from stdout and accepts only a tokened `127.0.0.1` URL (`Gateway.kt:22-40`). 15 s timeout, up to 3 respawns with backoff, stderr tail shown on failure (`Gateway.kt:73-76`, `:164-201`).
- Gateway port is random in 20000-59999, picked once and stored, so dashboard origin-local storage survives restarts (`Prefs.kt:69-80`). If taken, the CLI falls back to an ephemeral port (`Gateway.kt:180-183`).
- Edge hardening: no WebView cache, no service-worker cache or network loads, page blanked when the CLI exits (`MainActivity.kt:705-723`, `:853-859`).

**WebView lock-down** (`MainActivity.kt:422-436`, `Navigation.kt`)
- JS and DOM storage on; `useWideViewPort`; mixed content never allowed; file and content access off (`MainActivity.kt:424-436`).
- The WebView is "a browser locked to one origin" (`ServerAddress.kt:62-63`). `navigationFor` loads same-origin, sends http/https/mailto/tel elsewhere to the system browser, drops every other scheme (`Navigation.kt:41-47`).
- `shouldInterceptRequest` blanks any off-origin main-frame request, because POSTs skip `shouldOverrideUrlLoading` (`MainActivity.kt:495-513`, `Navigation.kt:62-66`).
- `window.open` and `target=_blank` go to a never-attached, script-off popup WebView that only forwards the URL to the browser (`MainActivity.kt:687-697`, `:730-772`).
- Cleartext allowed only to `127.0.0.1` (`network_security_config.xml`). Safe Browsing off (`AndroidManifest.xml:36-38`).

**Deep links** (`DeepLink.kt`, manifest)
- Schemes `aether://` and `cloudfield://`, hosts `run`, `join`, `claim` (`AndroidManifest.xml:56-78`, `DeepLink.kt:25`).
- Tailscale mode: only `run/<id>` works, becoming `?run=<id>` (`DeepLink.kt:34-37`). `join` and `claim` show a toast that they need Edge (`MainActivity.kt:784-786`).
- Edge mode: `run` appends `&run=<id>`; `join`/`claim` become a `#join=`/`#claim=` fragment after strict validation of edge origin, server id, invitation, secret (`DeepLink.kt:73-91`, `:143-163`). The fragment keeps the secret out of the gateway request.
- A deep link before setup is dropped (`MainActivity.kt:178-184`). A link is one-shot: not replayed after process recreation (`MainActivity.kt:254-258`).
- Not found: https App Links / assetlinks.

**Share target** (`Share.kt`, manifest `:81-85`)
- `ACTION_SEND text/plain` becomes `/?new=1&prompt=<text>`, capped at 8000 code points with a toast when cut (`Share.kt:8-24`, `MainActivity.kt:902-913`). Subject is prepended when not already in the text (`Share.kt:43-51`). Only text; no file/image share.
- The dashboard handles `new=1&prompt=` itself (web side: `web/src/components/launch/shared-prompt.ts:8`).

**Push** (see 1.5, section 4)

**Update check, gate, notice** (`UpdateCheck.kt`, `UpdateNotice.kt`, `UpdateGate.kt`, `GateCheck.kt`, `UpdateTarget.kt`)
- Notice: a banner, checked about hourly (`CHECK_INTERVAL_MS`, `UpdateCheck.kt:29`, ±10% jitter `:32`) on resume. Via the gateway's `update.check` when a gateway runs (server's release only, never newer), else by running `libaether.so update --check --json` (`UpdateNotice.kt:24-33`, `:150-157`, `:207-241`).
- The app downloads and installs nothing; the button opens Play or the release APK URL in the browser (`UpdateNotice.kt:24-31`, `UpdateTarget.kt:60-70`).
- Install source is detected: Play installer or a signature other than the pinned release cert means PLAY; otherwise RELEASE (`UpdateTarget.kt:40-41`, release cert SHA-256 pinned `:26`).
- A Play install hears of a stable release only after it is 7 days old (`PLAY_DELAY_MS`, `UpdateCheck.kt:44`, `:135-141`).
- Gate: a full-screen, non-dismissible panel when the server refuses this app as too old. Triggered by `update.check`'s `client_update_required`, by every HTTP 426 the page gets, and checked on resume and each gateway page load (`UpdateGate.kt:23-29`, `GateCheck.kt:76-83`, `MainActivity.kt:540-587`, `:204-221`). The WebView goes blank while it shows. The server side answers `-32005`/426 (`MainActivity.kt:573-587`).
- Not found: in-app APK download/install, Play in-app update API.

**Renderer loss** (`RendererLoss.kt`, `MainActivity.kt:444-472`, `:592-637`)
- A renderer WebView reports unresponsive twice in a row is terminated by the shell (`RendererLoss.kt:40`). On any renderer loss the WebView is destroyed and replaced.
- Reclaimed in background: reload the same route when back on screen (`recoveryUrl`, `RendererLoss.kt:50-56`). Killed/crashed/hung while on screen: a failure panel with Retry.

**Safe area and insets** (`SafeArea.kt`, `MainActivity.kt:349-420`)
- If WebView milestone is 140 or newer, insets pass through and the page pads itself with `env(safe-area-inset-*)`; otherwise the shell pads natively (`SafeArea.kt:16-28`). Comment says milestone 136-139 was never run (`SafeArea.kt:10-15`).
- The keyboard is always native padding on the container so the layout viewport shrinks, matching the page's `interactive-widget=resizes-content` (`MainActivity.kt:341-348`, `web/src/app/layout.tsx:37`).
- `configChanges` handled in place so rotation and dark/light never reload the page (`AndroidManifest.xml:40-48`).

**Shortcuts** (`android/app/src/{aether,cloudfield}/res/xml/shortcuts.xml`)
- One static launcher shortcut, "Connection", opening `SetupActivity` (`cloudfield/res/xml/shortcuts.xml:6-16`). Two copies differ only in `targetPackage`.

**"Moved" notice** (`Moved.kt`)
- Only in the `io.aether.android` build: a bottom banner says Cloudfield moved to `ai.cloudfield.android`, with Download (opens `cloudfield-android.apk` of the same release tag) or, once installed, Remove (App info) (`Moved.kt:17-64`, `:71-159`). The `aether` flavor manifest adds `<queries>` so it can see the new package (`android/app/src/aether/AndroidManifest.xml:7-9`).

**Microphone / dictation** (`AudioCapture.kt`, `MainActivity.kt:665-685`)
- No native audio capture. The shell only answers the WebView's `getUserMedia` permission request: grant only for the dashboard origin and only `AUDIO_CAPTURE` (`AudioCapture.kt:10-14`). It asks Android's `RECORD_AUDIO` runtime permission the first time the page asks (`MainActivity.kt:672-680`; manifest `:6-7`). Recording itself is the page's code (section 5).

**File upload** (`MainActivity.kt:647-663`)
- `onShowFileChooser` launches the system picker via `ActivityResultContracts.StartActivityForResult`, with exactly-once callback handling. This is how the dashboard's image upload works (`android/listing/data-safety.md` calls the gallery picker the only upload reachable from the phone).
- No download handler: the page hides Download buttons when it sees the Android shell (`web/src/lib/commands.ts:589-590`, `web/src/routes/files/ops.ts:114-115`).

**Back handling** (`MainActivity.kt:119-174`, `:244-252`, `:884-892`)
- Back walks WebView history; with none, routes inside the page to dashboard home by script (`Navigation.kt:128-134`); only from home moves the task to back (never finishes, to keep terminal scrollback).
- From API 31 where the platform backgrounds the task itself, the callback stands down at home so predictive back runs (`platformBackgroundsUs`). `enableOnBackInvokedCallback=true` (`AndroidManifest.xml:21`).

**Other**
- `onCreateWindow`, `onConsoleMessage` (muted in release), `WebView.setWebContentsDebuggingEnabled(debuggable)` (`MainActivity.kt:439-442`, `:645`).
- Edge-to-edge window; native panels follow system light/dark; dashboard is dark (`MainActivity.kt:412-420`).

### 1.4 The JS and native bridge (full surface)

Only one injected object exists: `window.AetherAndroid`, added by `WebViewCompat.addWebMessageListener(web, "AetherAndroid", {dashboard origin}, ...)` (`PushBridge.kt:19`, `:73`). `addJavascriptInterface` is not used anywhere (grep). Subframes are ignored (`PushBridge.kt:73-75`).

Page to native (the `postMessage(JSON.stringify({op}))`, `web/src/lib/android-push.ts:65`):

| `op` | Native handling |
| --- | --- |
| `state` (any other value) | replies with the current `PushState` (`PushBridge.kt:96-100`) |
| `enable` | needs a distributor, then asks `POST_NOTIFICATIONS` on Android 13+, then registers (`PushBridge.kt:104-118`) |
| `disable` | unregisters at the server and the distributor (`PushBridge.kt:98`, `PushRegistration.kt:140-159`) |

Native to page:
- Replies and unsolicited updates via `JavaScriptReplyProxy.postMessage(json)` with `{kind: on|off|blocked|no-distributor|pending, endpoint?, error?}` (`PushBridge.kt:120-130`, `PushRegistration.kt:16-26`). It also sends on app resume (`PushBridge.kt:79-82`).
- `evaluateJavascript` runs two native-built scripts: `routeHomeScript` and `openPathScript`, both `history.pushState/replaceState` plus `dispatchEvent(new PopStateEvent('popstate'))` (`Navigation.kt:128-134`, `:146-165`; `MainActivity.kt:170`, `:934`). A `token` in a path is stripped; the path must match `isDashboardPath` (`Navigation.kt:167-174`).
- URL loading: `loadUrl` with `?run=`, `&run=`, `?new=1&prompt=`, `#join=`, `#claim=` (sections above).

How the page detects the shell:
- `androidShell()` is `window.AetherAndroid !== undefined` (`web/src/lib/android-push.ts:22-24`). Used by `web/src/lib/commands.ts:590`, `web/src/lib/push.ts:61,86,107,120`, `web/src/routes/files/ops.ts:115`, `web/src/routes/settings/notifications.tsx:34`.
- `androidGateway(caps)` means a local gateway with no filesystem, from the capabilities descriptor, not a JS object (`web/src/lib/capability.ts:40-41`; used `web/src/components/workspace-create.tsx:73`, `workspace-repository.tsx:46`). The CLI reports `packaged: "Android app"` (`web/src/lib/types.ts:2446-2448`).
- UA sniff: `/Android/` plus `/; wv\)/` gives a "phone" origin chip in the assistant composer, which decides nothing (`web/src/components/assistant/composer.tsx:31-34`).
- Drafts stay in memory on the Android gateway (fixed port, so no durable browser storage) (`web/src/store/palette.ts:67`, `web/src/lib/snapshot-cache.ts:40-49`).

There is no bridge for: camera, files, share-out, biometrics, haptics, status bar, clipboard, deep-link registration, or analytics. Not found.

### 1.5 Native server calls (not through the page)

`Context.callServer(method, params)` does `POST /api/v1/<method>` on the tailnet dashboard (no auth, identity by tailnet) or on the running Edge gateway with its bearer token (`ServerCall.kt:31-69`, `PushNotice.kt:137-143`). Used for `push.status`, `push.subscribe`, `push.unsubscribe`, `assistant.confirm` (Decline), and `update.check` on the gateway (`PushRegistration.kt:112,147,192,225`, `Notifications.kt:293-297`, `UpdateGate.kt:163-182`). With no gateway running in Edge mode, native has nothing to call with (`ServerCall.kt:36`).

## 2. Build, signing and release of the Android app

- Local: `make android` (`Makefile:443-477`). First `android-cli` builds the dashboard (`bun install --frozen-lockfile && bun run build` on Node 22 with Bun copied in) and cross-compiles the CLI for `arm64-v8a` (android/arm64) and `x86_64` (linux/amd64, static, since Go android/amd64 needs cgo) into `android/app/src/main/jniLibs/<abi>/libaether.so` (`Makefile:163-164`, `:490-507`). All in digest-pinned containers (`Makefile:124`, `:167-177`).
- Then Gradle in the pinned Cirrus Labs SDK container: `./gradlew test assembleCloudfieldRelease assembleAetherRelease bundleCloudfieldRelease` (`Makefile:450-452`). Tests run first (JUnit, 1464 lines of tests).
- Outputs in `dist/`: `cloudfield-android.apk` (`ai.cloudfield.android`), `aether-android.apk` (`io.aether.android`), `aether-android.aab` (the Cloudfield id only) (`Makefile:433-439`, `:453-455`). Unsigned builds carry `-unsigned` names (`Makefile:193-201`).
- Verification built in: both ABIs' `libaether.so` must be present, `aapt2` package name must match, and `scripts/android-verify-signature.sh` checks signer when a keystore is given (`Makefile:456-477`).
- `make android-debug` builds a debuggable `aether-android-debug.apk` with the debug key for `adb install` and `chrome://inspect` (`Makefile:479-488`).
- SDK: `minSdk 26`, `targetSdk 36`, `compileSdk 36`, buildTools 36.0.0, Java 17 (`android/app/build.gradle.kts:46-55`, `:108-111`). Comment: 26 is where adaptive icons and the modern WebView start (`:50`).
- Flavors: dimension `id`, `cloudfield` = `ai.cloudfield.android`, `aether` = `io.aether.android` (`build.gradle.kts:60-70`). Namespace and Kotlin package stay `io.aether.android` (`:43`).
- Signing: four env vars `ANDROID_KEYSTORE_FILE/PASSWORD`, `ANDROID_KEY_ALIAS/PASSWORD`; all or none; v2 and v3 only (`build.gradle.kts:11-35`, `:72-86`). Release build type is unminified (`:88-97`).
- Version code derives from the tag: `MAJOR*10000000 + MINOR*100000 + PATCH*1000 + rank` (alpha 100+N, beta 300+N, rc 500+N, final 999), with build/hotfix extras on channels (`scripts/android-version-code.sh:1-25`, `Makefile:141-149`). `versionName` is the tag without `v` (`Makefile:152-153`).
- CI, pull requests: job `release-build (binaries, desktop, android)` in `.github/workflows/ci-suite.yml:441-442` runs `make android` unsigned (retrying dependency-download failures up to 3 times, `:595-613`) and uploads `binaries-android` (`:629-633`).
- CI, releases: job `android` in `.github/workflows/release-build.yml:773`. It is the only job that gets the keystore secrets (`:779-802`). It runs `make android VERSION="$TAG" RELEASE_BUILD=... RELEASE_HOTFIX=...` and asserts the three files exist (`:817-827`), uploads `binaries-android` (`:831-837`), and the release job lists `aether-android.apk cloudfield-android.apk aether-android.aab` among the exact assets it will accept (`:1278`). Android is a `needs:` of the release job (`:1185`).
- Destination: GitHub release assets, signed with the release key (`docs/install.md:630-631`, `:759-766`). Callers `release.yml`, `promote.yml`, `nightly.yml` pass the four secrets down (`nightly.yml:209-212`, `promote.yml:188-191`).
- Play Store: the `.aab` is built for it but nothing uploads it. `android/listing/README.md:3-5` says "Nothing here is submitted automatically: a person pastes these texts and uploads these files". `docs/install.md:761` and `:2591` say the app "is not on Google Play yet". A Play link is a placeholder marked unpublished (`listing/README.md:59`).
- F-Droid: not found anywhere in the repo or workflows (grep).
- Play listing material in `android/listing/`: `short-description.txt`, `full-description.txt`, `feature-graphic.png` plus the Playwright script that renders it, `app-access.md` (review tailnet instructions), `data-safety.md`, `README.md` (signing choice, developer verification, policy positions).
- Signing choice still open: with Play App Signing, a Play install and the GitHub APK are different signing lineages that never update each other (`listing/README.md:116-141`); the app handles this by detecting source (`UpdateTarget.kt:8-41`).
- Update channel: Edge mode follows the server's release (`update.check` through the gateway, nothing newer than the server) (`UpdateCheck.kt:67-84`, `docs/install.md:831-846`). Tailscale mode runs the bundled CLI check, which follows the CLI's `config.json` channel, `stable` (`beta` until the first stable) by default (`docs/install.md:831-846`). Releases have nightly, beta, stable channels (`docs/install.md:1500-1511`).
- Rename: from `v0.11.0-nightly.15` releases carry both APKs; `v0.10.0` and older only `aether-android.apk` (`docs/install.md:759-766`).

## 3. iOS today

**Nothing native ships for iOS.**
- Repo-wide search for ios, iphone, WKWebView, xcode, `.ipa`, TestFlight and App Store finds no Swift, Xcode project or Apple build step. Mentions are only the PWA tags, push handling, CSS/keyboard workarounds, docs and research notes (greps above).
- `engineering/plans/2026-11-03-mobile.md:21-23` and `:88` state the decision: "iOS uses the home-screen web app (Web Push needs iOS 16.4 or later). Build a native iOS shell only if real use shows that web push is not enough." Later: "Native iOS shell (WKWebView plus APNs) only if phase 7 shows web push is not enough. Needs an Apple developer account and App Store review. Size L. Owner decision."
- Phase 7 "iOS" is described as: home-screen install guide, standalone safe areas, app badge from push (`setAppBadge`), a check on a real iPhone (`2026-11-03-mobile.md:87`). The code and docs show the first three exist (below). Whether the real-iPhone check was done is not found.

What an iPhone user gets: the same dashboard as a Safari home-screen web app.

- Installability: `web/src/app/manifest.ts:16-43` (name, `start_url '/'`, `scope '/'`, `display: standalone`, four icons, dark theme and background colors). Layout adds `apple-mobile-web-app-capable`, `appleWebApp` (title, `black-translucent` status bar) and `apple-touch-icon` (`web/src/app/layout.tsx:14-24`). Why each exists: `engineering/dashboard-frontend.md:219-226`. Icons: `web/public/icons/*` including `apple-touch-icon.png`.
- Viewport: `viewportFit: 'cover'`, `interactiveWidget: 'resizes-content'` (`layout.tsx:33-39`). iOS Safari ignores `interactive-widget`, so `web/src/lib/keyboard-inset.ts:3-26` computes `--keyboard-inset` from `visualViewport` (comments in `engineering/dashboard-frontend.md:847`, `:1533`, `:1592`).
- Install steps in docs: Safari Share, then Add to Home Screen; Chrome on iOS can add it too (`docs/networking.md:346-353`).
- Web Push on iOS: works only in the installed app, iOS 16.4 or later; in a Safari tab the Settings switch is replaced by install steps (`docs/networking.md:355-360`; code `web/src/lib/push.ts:23-31`, `web/src/routes/settings/notifications.tsx:140-166`). The permission prompt appears when the switch is turned on, straight from the tap (`web/src/lib/push.ts:86-87`).
- Service worker `web/public/sw.js` (145 lines) exists only for push; no `fetch` handler, so nothing is cached and there is no offline mode (`sw.js:1-3`, `docs/networking.md:366-369`, `engineering/dashboard-frontend.md:211-217`).
- Server-side: `internal/push/webpush.go` implements RFC 8030, 8291, 8292 (VAPID) (`internal/push/service.go:1-5`); it posts to whatever endpoint the browser gave, including `web.push.apple.com` (`docs/networking.md:430-432`).
- App badge: while the app is open and push is on, the icon badge shows the Needs-you count via `setAppBadge`; a closed app keeps its last badge because pushes carry no count (`docs/networking.md:362-364`, `web/src/lib/app-badge.ts:5-40`).
- Notification actions: Safari shows no actions; a tap opens the card (`web/public/sw.js:58-61`, `docs/watches.md:373`).

Known limits written in docs and plans:
- iOS 16.4+ and home-screen launch only (`docs/networking.md:357-359`).
- Install the server URL, not a `cfd gui` one: its per-process token is dropped by the icon, so it opens unauthenticated (`docs/networking.md:366-368`).
- No offline mode: away from the tailnet it shows the connection error (`docs/networking.md:368-369`). The server-hosted dashboard needs the phone on the tailnet; the Tailscale iOS app is outside the repo (not found).
- No Edge mode for iOS: Edge relies on the local `cloudfield gui` gateway in a process on the phone, which is only the Android APK. The plan lists no iOS Edge path. A hosted home-screen page can only be the server's own tailnet dashboard.
- A push must show something or Safari drops the subscription, so the server replaces a cleared notification quietly instead of closing it (`docs/networking.md:403-404`, `sw.js:30-31`).
- `webgate` capabilities: the "gateway" descriptor decides whether the settings switch exists; only the server's own gateway can be opened by a notification later (`web/src/lib/push.ts:38-42`).
- Real iOS keyboard is a "manual check": WebKit is not installed for tests, so iOS Safari is not exercised (`engineering/testing.md:1463`, `web/e2e/mobile.ts:25-30`). Home-screen e2e checks tags only (`web/e2e/home-screen.mobile.spec.ts`).
- Plan's stated loss from web-only: "Live Activities, widgets, guaranteed iOS action buttons" (`2026-11-03-mobile.md:150`). The plan says to revisit if people still say the phone feels "not native" (`:152-153`).

## 4. Push end to end

Transports that exist:
1. Web Push to browsers (Chrome, Edge, Firefox, Safari): `fcm.googleapis.com`, `updates.push.services.mozilla.com`, `web.push.apple.com`, `*.notify.windows.com` (`docs/networking.md:430-432`). Server-hosted dashboard only; `cfd gui` has no switch (`:423-424`).
2. UnifiedPush in the Android app: the same Web Push payload sent to a distributor's endpoint (ntfy or any other). The app uses connector 3.3.5, which generates Web Push keys and decrypts RFC 8291 (`libs.versions.toml:13-15`, `Notifications.kt:42-58`).
3. Desktop app: its own OS notification while open (`docs/networking.md:424`, `desktop/notify.js`).
4. Slack as an alternative (`docs/networking.md:377-378`).
- No FCM in the app, no APNs anywhere. Not found.

How a phone subscribes (Android) (`PushRegistration.kt`):
1. The page calls the bridge `enable` (`PushBridge.kt:97`).
2. No distributor means state `no-distributor` with the message "Still no distributor. Install ntfy, then tap again." (`PushBridge.kt:104-108`).
3. Notification permission requested on Android 13+ (`:109-117`).
4. Native calls `push.status` for the server's VAPID public key, then `UnifiedPush.tryUseCurrentOrDefaultDistributor` and `register(..., vapid)` (`PushRegistration.kt:102-131`).
5. The distributor returns an endpoint plus pubkey and auth; `onNewEndpoint` stores them and calls `push.subscribe {endpoint, keys}` (`Notifications.kt:43-50`, `PushRegistration.kt:161-206`). A 60 s timeout fails a stalled enable (`:245-250`).
6. Server stores up to 16 devices per member (`internal/store/push.go:16`, `internal/push/service.go:772-783`).
7. Changing server moves the registration: unregister, tell the old tailnet server to forget it, register again (`PushRegistration.kt:208-243`). The registration is keyed to `pushServer()` (tailnet URL or `"edge"`) (`Prefs.kt:152-161`).
- Browsers subscribe by `PushManager.subscribe` through `/sw.js` (`web/src/lib/push.ts:86-100`).

What triggers a notification (`internal/push/*`, 6168 lines incl. tests; docs `docs/networking.md:380-419`):
- Bus consumer: every event that can change what a run needs makes the service re-read the run and decide from its state; a need is announced once and only while it still stands (`internal/push/service.go:1-14`).
- Needs: permission, question, blocked, needs-input, waiting for reply or usage limit, Enhanced failures, turn failed, finished (once, quiet), failed with an unseen result (`docs/networking.md:385-396`; reason constants in `internal/push/need.go:17-35`). Attached subsessions never notify their owner of success/failure.
- Budget: admins hear once when workspace spend passes the warning or cap (`internal/push/budget.go`, `docs/networking.md:396`).
- Assistant cards raised for approval (`internal/push/cards.go:19-28`), with outcome replacement (`Approved`, `Declined`, `Expired`) (`:38-47`).
- Watches and the assistant's notices go through `Deliver` (`internal/push/deliver.go:34-59`).
- Waits while any dashboard is in use: sent after the member has been away for `DefaultQuiet = 1 min` (`service.go:30-33`).

Levels, digest, coalescing:
- Kinds: need, card, done, failed, merged, checks, other; only need and card are blockers (`internal/push/level.go:12-22`).
- Routes: now, digest, overnight (`:24-34`). Quiet hours hold all. Level `all` pushes everything; `blockers` and `batched` (default) push needs and cards at once, the rest wait (`level.go:37-45`, `docs/watches.md:314-325`).
- Digest: one push, max 5 lines, title counts everything, items re-checked before send, retried each minute up to 5 times (`internal/push/digest.go:17-37`, `docs/watches.md:327-352`). `batched` digest on the next half hour; `blockers` daily at `digest.at` default 09:00.
- Coalesce: pushes within 2 minutes of another join into one quiet summary; it alerts only when it brings the burst's first need (`internal/push/coalesce.go:15-17`, `:37-45`).
- Cap: body at 240 runes, title at 120 (`internal/push/need.go:38-44`); a whole push message is one 4096-octet record (`webpush.go:36-41`). TTL 24 h; urgency high for needs, normal for finished (`webpush.go:43-51`).
- Payload JSON fields: `title, body, run, workspace, clear, notice, quiet, card, url, tag` (`internal/push/service.go:177-192`, `deliver.go:41-45`).
- Egress: public addresses only; no proxy; so a tailnet-only ntfy fails with `refusing to connect to <ip>: not a public address` (`webpush.go:280-305`, `docs/networking.md:504-509`).

Cards and actions in a notification:
- Browser: `Review…` (opens the card) and `Decline` (calls `assistant.confirm`) (`web/public/sw.js:58-65`, `:67-101`). Never `Approve`; "Always" is never offered (`docs/watches.md:363-367`). A private or over-240-rune card carries no card id, so no buttons.
- Android app: the same two buttons, but `Decline` only in Tailscale mode on Android 12 or later, with `setAuthenticationRequired(true)`; in Edge mode no Decline, only the notification tap (`Notifications.kt:115-132`, `PushNotice.kt:107-111`, `docs/networking.md:466-479`). A `DeclineReceiver` makes the call off-thread via `goAsync` with a 4 s limit, shows "Declining…", then "Declined" or the server's error (`Notifications.kt:251-322`).

Android notification presentation:
- Two channels: "needs-you" (high importance) and "updates" (default) (`Notifications.kt:21-22`, `:139-146`). Watch, assistant notice, budget and the test push go to updates (`PushNotice.kt:36-41`).
- One notification per tag; `clear` replaces quietly (card outcomes) or removes (needs); assistant notices survive a clear (`Notifications.kt:69-95`).
- Lock screen shows only a generic public version (`VISIBILITY_PRIVATE` plus public version, `Notifications.kt:148-182`).
- Messages not decrypted with this registration's keys are dropped (`Notifications.kt:52-58`).

What tapping opens:
- Android: `MainActivity` with `ACTION_OPEN` and a path: `url` if the push has it, else `/?run=<id>`, else `/?page=workspace&id=<id>`, else `/` (`PushNotice.kt:113-118`). Paths must match `isDashboardPath` (`PushNotice.kt:125-129`). If the dashboard is on screen, the page routes in place by `openPathScript` to keep unsent drafts; a card path replaces the query in place (`MainActivity.kt:925-936`, `Navigation.kt:146-165`). Otherwise it loads the URL.
- Browser: focuses an existing window and posts `aether:open-run`, `aether:open-workspace` or `aether:open-url`, falling back to `openWindow`/`navigate` after a 1 s no-ack (`sw.js:103-145`).
- Card link: `/?assistant=1&card=<id>` (`internal/push/cards.go:19-24`, `:62`).

## 5. Dictation

How it works:
- Server-side opt-in: `sudo cloudfield-server dictation install` downloads a pinned sherpa-onnx runtime and NVIDIA Parakeet TDT 0.6B v2 (English only) into the data dir, then the engine runs in a no-network Docker container per owner (`docs/dictation.md:8-17`, `:52-89`, `:116-137`). `internal/dictation/` holds the service. Absent unless installed: `server.info` omits the `dictation` feature (`engineering/dashboard-frontend.md:5736-5738`).
- Page side: `web/src/components/dictation/` (`dictation-button.tsx`, `capture.ts`, `wav.ts`, `live.ts`, `veil.tsx`). A mic button beside Send in the session composer, the assistant composer and New session Task (`engineering/dashboard-frontend.md:5731-5735`).
- Capture: `navigator.mediaDevices.getUserMedia`, an `AudioContext` at the hardware rate, an `AudioWorklet` loaded from a blob URL, mono downmix, resample to 16 kHz PCM16 (`capture.ts:48-60`, `engineering/dashboard-frontend.md:5775-5784`). Max 2:00 per clip.
- Two paths: live text streamed about once a second to `dictation.stream` (when `dictation.live` is listed), else one `dictation.transcribe` call with the base64 WAV after stop (`engineering/dashboard-frontend.md:5801-5838`). The result is inserted at the caret and never sent.
- Hold-to-talk and tap-to-toggle; Escape cancels; 44px targets on touch (`engineering/dashboard-frontend.md:5764-5799`).
- Privacy: audio stays in memory, no transcript kept, nothing leaves the server (`docs/dictation.md:256-264`, `docs/privacy.md:1432-1438`).

Android WebView:
- Works through the shell: `RECORD_AUDIO` is declared and requested on first use, granted only to the dashboard origin (`AndroidManifest.xml:6-7`, `MainActivity.kt:665-685`, `AudioCapture.kt:10-14`). `android/listing/data-safety.md` declares it as optional audio collection. `docs/privacy.md:1448-1454` describes it.
- Secure context: Tailscale mode is https; Edge mode is `http://127.0.0.1`. The page's own error says dictation needs "an https page or localhost" (`capture.ts:49-52`, `docs/dictation.md:34-36`), so loopback should qualify, but no test in the repo confirms it in the WebView. I did not find a test that runs dictation inside the WebView.
- Constraint carried by the page code: AudioWorklet and `getUserMedia` must exist in the device's WebView; min SDK 26 and no explicit WebView minimum beyond that (not found). One WebView version note is in `web/src/routes/run/details.tsx:293` (`AbortSignal.any` missing on older WebViews).

Mobile Safari:
- The same page code runs. Nothing in the dictation code branches on iOS (grep: no `iPhone|Safari` in `web/src/components/dictation/`). `capture.ts:48` records at the hardware rate because a 16 kHz AudioContext records silence on some macOS devices. Dictation on an iPhone home-screen app: not tested and not documented in the repo (not found). `docs/dictation.md` says only "Browsers offer the microphone only on https pages and on localhost" (`:34-36`). The server-hosted dashboard is https on the tailnet (`docs/local-gateway.md:23-30` table), which meets that rule.

## 6. Desktop shell (Electron), for comparison

- `desktop/` is an Electron 33.4.11 shell with `main.js` (658 lines), `preload.js` (76), `notify.js` (666) (`desktop/package.json:20-22`).
- It spawns `cloudfield gui --json --port 0` as a sidecar and renders that tokened loopback gateway; respawns up to 3 times (`desktop/main.js:169`, `:262-273`). Same architecture as the Android Edge mode.
- Renderer is `contextIsolation: true`, `nodeIntegration: false`, `sandbox: true` (`main.js:486-488`). Bridge is `window.aetherDesktop`: platform, `chooseFolder`, update-check hooks, window controls (non-mac), shell version (`desktop/preload.js:55-76`).
- Adds over the web page: a native folder chooser for linking a repo, window chrome and menu, OS notifications and dock badge (`notify.js`), `aether://` protocol handler (`main.js:611`), zoom keys, single-instance lock, packaged installers (electron-builder mac/win/linux) (`electron-builder.yml:50-73`).
- The page falls back when `desktopBridge()` is set (`web/src/lib/app-badge.ts:11`).
- Releases ship Windows zips (`release-build.yml:1277`); other platforms are built locally with `aether gui build` (`desktop/preload.js:23-27`).

## 7. How the dashboard is built and embedded

- Framework: Next.js 16.3.4 with React 19 and TypeScript; Tailwind v4 and Radix-based primitives in `web/src/components/ui/`; Zustand for state (`engineering/dashboard-frontend.md:9-16`, `web/package.json:35-60`).
- Static export: `output: 'export'`, `distDir: 'dist'` outside dev (`web/next.config.ts:18-24`). No production Next server. `web/embed.go:7` embeds `all:dist`. Build: `next build && bun head-script.ts` (`web/package.json:7`).
- Router: none in the Next sense. `src/app/page.tsx` mounts `client-runtime.tsx`, which dynamically imports `App.tsx` with `ssr: false` (`engineering/dashboard-frontend.md:41-54`). Navigation is a route registry plus in-memory `navigate()` and URL query state (`?run=`, `?page=`, `?new=1&prompt=`, ...) with popstate (`web/src/lib/url-state.ts`; `engineering/dashboard-frontend.md:259-261`, `:1459`). This is why the shell routes by `popstate` scripts.
- State: Zustand store `web/src/store/*`. `connect()` in `src/store/sync.ts` loads `server.info`, `workspace.list`, `member.list`, `run.list`, `run.overlaps` and `/api/v1/capabilities`, then `/ws/events` is the only thing that changes it (`engineering/dashboard-frontend.md:1630-1633`). Events are applied in sequence order; reconnect replays from the cursor with jittered backoff (`:1723-1746`).
- Transport to the server: both gateways share `internal/webgate`: `POST /api/v1/{method}` (JSON-RPC style), `GET /ws/events`, plus `/ws/attach`, `/ws/terminal`, a patch endpoint, disk and capabilities (`internal/webgate/gateway.go:100-112`, `docs/local-gateway.md:23-30`). Local gateway (`cfd gui`): loopback HTTP, bearer token, SSH backend, also `/local/v1/*`. Server gateway (`--web-port`): HTTPS on tailnet, Tailscale WhoIs identity, no token, no `/local/v1/*` (`docs/local-gateway.md:23-30`).
- Token handling: `?token=` moves into `sessionStorage` key `aether.token` and is sent as Bearer or as a WebSocket query param (`engineering/dashboard-frontend.md:88-91`).
- Offline behavior: no service-worker caching (`sw.js:1-3`). A saved snapshot (workspaces, runs, members, server info, capabilities, up to 1,000,000 bytes) is kept in `localStorage` under `aether.snapshot.v1:<origin>`, painted at once on load (`web/src/lib/snapshot-cache.ts:7-9`, `:67-125`). Terminal history in IndexedDB `aether-terminal-history` (`:53`). A local gateway on a repeating port, such as Android's, keeps none of them (`snapshot-cache.ts:40-49`, `docs/local-gateway.md:Running it`). Unreachable server shows an offline page ("Cannot reach your Cloudfield server") (`web/src/offline.test.tsx:20-30`). No offline writes or queue: not found.
- Mobile layout is in the same bundle: below 768px (`mobileScreen`, `web/src/lib/breakpoints.ts:3-9`) a bottom tab bar (Needs you, Sessions, New, Assistant, More) and a full-screen session with tabs (`engineering/dashboard-frontend.md:706-726`).
- Reuse of the dashboard's code in a new app: the app is a single bundle that expects (a) a same-origin `/api/v1`, `/ws/*` gateway, (b) a URL query as its router, (c) `window.AetherAndroid` as the only native seam. A new shell can host it only by serving or proxying it from a gateway origin, or by loading the server's own dashboard URL. There is no packaged library, SDK or API client package outside the bundle: `web/src/lib/api.ts` and `src/store/sync.ts` are inside the app (not found as a separate package).
- Plan decision that created the current setup: "Keep one web UI. Don't go native." and "A second UI in React Native" listed under what to leave, because the dashboard is the product and one team cannot keep two UIs equal (`engineering/plans/2026-11-03-mobile.md:7-8`, `:129-131`).

## 8. Size numbers

| Measure | Value | How |
| --- | --- | --- |
| Kotlin, main sources | 4152 lines, 20 files | `wc -l android/app/src/main/kotlin/io/aether/android/*.kt` |
| Kotlin, unit tests | 1464 lines, 15 files | same, `src/test` |
| Largest Kotlin file | `MainActivity.kt`, 964 lines | |
| Android XML layouts | 5 files, 583 lines | |
| `web/src` TS/TSX, non-test | 126,462 lines in 704 files | all `.ts/.tsx` excluding `*.test.*` and `src/test/` |
| `web/src` test files | 100,347 lines | `*.test.ts(x)` |
| Files referencing `useIsMobile` or `mobileScreen` | 40 (incl. the defining file `breakpoints.ts`; 39 others) | grep -l, non-test; 37 use `useIsMobile`, 5 use `mobileScreen` |
| Mobile Playwright specs | 31 `*.mobile.spec.ts` in `web/e2e/` | |
| Go, `internal/push` | 6168 lines incl. tests | |
| `web/public/sw.js` | 145 lines | |
| `desktop/main.js` | 658 lines | |

`engineering/dashboard-frontend.md` is 12,312 lines; its phone sections start at `:706` (phone layout) and `:905` (phone session).

## Surprises and gaps

1. The Android app is not a thin remote-viewer app. In Edge mode it embeds and runs the full Go CLI (`libaether.so`) as a loopback gateway, which is how the app reaches an edge-relayed server with SSH end to end. A new cross-platform app would have to replace or reproduce that on iOS, where an app cannot spawn an arbitrary child executable the way Android does here.
2. The dashboard code reaches the Android app two ways: from the server (Tailscale mode) or from inside the APK's CLI (Edge mode). In Edge mode the dashboard version is tied to the APK version, which is why an update gate exists.
3. Push on Android does not use FCM or Play services. It is Web Push over a user-chosen UnifiedPush distributor (ntfy), and the server will not post to non-public addresses, so tailnet-only ntfy fails. This puts a setup burden on every Android user. No path for iOS push other than Web Push in a home-screen app.
4. The Android app is not on Google Play and F-Droid is not found. Distribution is GitHub release APKs. The `.aab` is produced but uploaded by hand, and the Play app-signing choice is still open (`android/listing/README.md:116-141`).
5. Two Android packages exist (`ai.cloudfield.android` and `io.aether.android`) built from one source by flavors, including a "Moved" banner. The old id is a rename leftover.
6. Hard-coded release certificate fingerprint in `UpdateTarget.kt:26` decides whether an install counts as Play or GitHub, so any new signing change touches shell code.
7. The only JS to native seam is one `AetherAndroid` object carrying push `state/enable/disable`. Everything else (share, deep link, file picker, microphone, back) is handled by the WebView plumbing or by URL parameters. A second shell would need only that seam plus the URL conventions (`?run=`, `?new=1&prompt=`, `#join=`, `#claim=`, `?assistant=1&card=`).
8. Decline from a notification works only in Tailscale mode on Android 12 or later. In Edge mode there is no credential while the CLI is closed.
9. iOS is a decision, not a gap in code: the plan postpones a native iOS shell until real use shows web push is not enough, and no evidence in the repo says that check happened. Docs list iOS limits (16.4 or later, home-screen only, no actions on notifications, badge only while open).
10. The iOS path assumes a server-hosted tailnet dashboard. A phone with no tailnet and no Edge has no route: Edge needs the CLI, which only the Android app carries on a phone. Not found: any iOS Edge story.
11. The dashboard has no offline mode beyond a stale snapshot that the Android Edge gateway deliberately does not keep (fixed port, security reasoning).
12. Dictation depends on the page's `getUserMedia` plus `AudioWorklet`; the Android shell supplies only the permission. No test runs it in a WebView and nothing documents iPhone behavior.
13. No native camera, biometrics, widgets, share-out, haptics or background execution beyond UnifiedPush message handling. The plan lists Live Activities and widgets as what the web path loses (`2026-11-03-mobile.md:150`).
14. A reader note: `docs/dashboard-frontend.md` is cited by the Kotlin comments (`MainActivity.kt:441`), but the file now lives at `engineering/dashboard-frontend.md`. Not changed here.
