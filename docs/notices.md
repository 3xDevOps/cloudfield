# Open source notices
If you use or redistribute Cloudfield, match the source and license notices to your build.

| What you received | Where to look |
| --- | --- |
| Release or desktop ZIP | [Match the tag and commit](#find-source-and-notices-for-your-build). Check image digests separately. |
| Android app | [APK and bundle files](#in-the-apk) |
| Web interface or relay | [Dashboard dependencies](#in-the-dashboard-bundle) and [edge assets](#in-the-edge-binary) |
| Session runtime | [Standard image](#in-the-standard-environment-image), [browser image](#in-the-headless-browser-companion-image) and [earlier guest kernels](#earlier-guest-kernels) |
| Source checkout | [Agent skills](#in-the-repositorys-agent-skills), [CLI word list](#cli-word-list) and [design sources](#design-sources) |

Cloudfield, including the Android app and dashboard, is distributed under the
[GNU General Public License version 3](../LICENSE), without warranty to the
extent permitted by law. You may modify and redistribute it under that license.
Bundled components retain their own licenses.

## Find source and notices for your build

Select the matching tag on the [releases page](https://github.com/cloudfield-ai/cloudfield/releases).
Download **Source code** for Cloudfield’s files, including the build scripts,
patches, dependency locks and [build instructions](../CONTRIBUTING.md#build-from-source).
Match the commit in the release manifest and, for images, the platform and
image digest. The checkout does not include the Linux source or all external
dependencies. Don’t substitute the latest branch for the build you received.

Supplemental application notices are available for
[v0.8.7](https://github.com/cloudfield-ai/cloudfield/releases/download/v0.8.7/cloudfield-notices.txt),
[v0.9.0-nightly.8](https://github.com/cloudfield-ai/cloudfield/releases/download/v0.9.0-nightly.8/cloudfield-notices.txt),
[v0.9.0](https://github.com/cloudfield-ai/cloudfield/releases/download/v0.9.0/cloudfield-notices.txt),
[v0.10.0](https://github.com/cloudfield-ai/cloudfield/releases/download/v0.10.0/cloudfield-notices.txt),
[v0.11.0](https://github.com/cloudfield-ai/cloudfield/releases/download/v0.11.0/cloudfield-notices.txt)
and [v0.12.0-nightly.1](https://github.com/cloudfield-ai/cloudfield/releases/download/v0.12.0-nightly.1/cloudfield-notices.txt).
These files were added after signing. Match your download to the checksums
in the notice for your build.
The v0.10.0 Play listing artwork uses
[VT323](https://github.com/cloudfield-ai/cloudfield/blob/v0.10.0/web/public/fonts/LICENSE-vt323.txt).
The inventory below describes the **current source**. Earlier releases may not
have the same components or files. If source or notices are missing, contact
team@cloudfield.ai with the version, platform and download location.

- The release build collects Go, dashboard and edge font notices in
  `cloudfield-notices.txt`. The dashboard includes `/third-party-notices.txt`.
- The Windows desktop ZIP includes `LICENSE.cloudfield.txt` and
  `NOTICE.cloudfield.txt`, separate from `LICENSE.electron.txt` and
  `LICENSES.chromium.html`.
- The edge, standard and browser images include `LICENSE` and `NOTICE` under
  `/usr/share/doc/cloudfield/`. The edge image adds Go and font notices.
  The other two record installed distribution packages and corresponding
  source package names and versions in `packages.tsv` there.
- The separate Linux guest kernel is [GPL version 2 only with the Linux
  syscall exception](https://www.kernel.org/doc/html/latest/process/license-rules.html).
  Look for `cloudfield-vmlinux-x86_64-source.tar` beside the matching kernel.
  It includes the upstream source, license, effective configuration and
  build instructions. It does not cover the container images.

If you redistribute downloads, keep the applicable notices and licenses
with them. Under GPLv3 section 6(d), offer equivalent access to the complete
Corresponding Source at no extra charge. If hosted elsewhere, give clear
instructions next to the download and keep the source available. A list of
packages or a link to the latest upstream code is not a substitute. See
[Distributing source and licenses](../CONTRIBUTING.md#distributing-source-and-licenses).

## Earlier guest kernels

Match the full SHA-256 of the x86-64 guest kernel in your verified release
manifest to the table, including for a beta or nightly build. On the linked release page,
choose the asset ending in `-vmlinux-x86_64-source.tar` for that kernel. These supplements postdate the signed manifests.
Check the separate `.sha256` files beside the downloads and compare the
rebuilt kernel with the original signed digest.

| Kernel SHA-256 | Linux source and build files |
| --- | --- |
| `70737206f4bfb62d60219793493188b49d5f6d104d2ef44d2eef9735d59a7560` | [Release assets for v0.11.0](https://github.com/cloudfield-ai/cloudfield/releases/tag/v0.11.0) |
| `46759a3ce9f9a8379100a3e43b5871aa1d1202d33c7394e5584232ff945053d8` | [Release assets for v0.10.0](https://github.com/cloudfield-ai/cloudfield/releases/tag/v0.10.0) |
| `645c2b157222f42b7930627257edd6f42270cad1a02c79e978279315f7d7b8d4` | [Release assets for v0.9.0-nightly.8](https://github.com/cloudfield-ai/cloudfield/releases/tag/v0.9.0-nightly.8) |
| `7917639678f38be9e665a73cc2f5e13c52913d004eae2f55c946aeace22071d7` | [Release assets for v0.8.7](https://github.com/cloudfield-ai/cloudfield/releases/tag/v0.8.7) |

## In the APK

These notices apply to `cloudfield-android.apk` (`ai.cloudfield.android`). Setup links to the license and
notices on the main branch. For the packaged GPL and Go and dashboard notices,
see `assets/cloudfield-notices.txt` in the APK or `base/assets/cloudfield-notices.txt`
in the Android App Bundle. Neither packages the server or container images.

The app bundles the client CLI, which embeds the dashboard. The
dashboard JavaScript runs on the phone. The server runs on the Linux host.
The dashboard and Go dependencies are listed in
[`web/package.json`](../web/package.json) and [`go.mod`](../go.mod), each
under its own licence.

The Android app links these libraries, all under the Apache License 2.0:

- `androidx.core:core`
- `androidx.activity:activity`
- `androidx.webkit:webkit`
- `org.unifiedpush.android:connector`, by UnifiedPush

Transitive dependencies include the Kotlin standard library, kotlinx
coroutines, AndroidX, Google's Tink, Gson and Error Prone annotations
(Apache-2.0), and Protocol Buffers (`com.google.protobuf:protobuf-java`,
through Tink; BSD 3-Clause below). Gradle records versions and checksums
for build and runtime dependencies in
[`android/gradle/verification-metadata.xml`](../android/gradle/verification-metadata.xml);
the direct ones are in
[`android/gradle/libs.versions.toml`](../android/gradle/libs.versions.toml).
A copy of the Apache-2.0 text ships inside the APK at
`META-INF/androidx/annotation/annotation/LICENSE.txt`.

Protocol Buffers:

```text
Copyright 2008 Google Inc.  All rights reserved.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are
met:

    * Redistributions of source code must retain the above copyright
notice, this list of conditions and the following disclaimer.
    * Redistributions in binary form must reproduce the above
copyright notice, this list of conditions and the following disclaimer
in the documentation and/or other materials provided with the
distribution.
    * Neither the name of Google Inc. nor the names of its
contributors may be used to endorse or promote products derived from
this software without specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS
"AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT
LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR
A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT
OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,
SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT
LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```

## In the dashboard bundle

Chat uses [Mermaid](https://github.com/mermaid-js/mermaid) for diagrams,
[remark-math-extended](https://www.npmjs.com/package/remark-math-extended)
for math notation and [KaTeX](https://github.com/KaTeX/KaTeX) for equations.
All three libraries use the MIT License.

The dashboard bundles these fonts under the SIL Open Font License 1.1:

- KaTeX math fonts, copyright 2009–2010 Design Science, Inc. and 2014–2018
  Khan Academy ([licence](../web/public/fonts/LICENSE-katex.txt)).

- Instrument Sans for UI text
  ([`web/public/fonts/LICENSE-instrument-sans.txt`](../web/public/fonts/LICENSE-instrument-sans.txt)).
  Only the Latin variable WOFF2 from the
  [`@fontsource-variable/instrument-sans`](https://github.com/fontsource/font-files/tree/main/fonts/variable/instrument-sans)
  package is bundled.
- Inter for the full stop, comma, colon, semicolon and ellipsis in UI text
  ([`web/public/fonts/LICENSE-inter.txt`](../web/public/fonts/LICENSE-inter.txt)).
  Only the Latin variable WOFF2 from the
  [`@fontsource-variable/inter`](https://github.com/fontsource/font-files/tree/main/fonts/variable/inter)
  package is bundled.
- `JetBrainsMono NFM`, a Nerd Fonts Mono patch of JetBrains Mono, for xterm
  and the UI's private-use symbol fallback
  ([`web/public/fonts/LICENSE-jetbrains-mono-nfm.txt`](../web/public/fonts/LICENSE-jetbrains-mono-nfm.txt)).
- Noto Sans Symbols 2 v2.008 for Braille and geometric spinner symbols
  ([`web/public/fonts/LICENSE-noto-sans-symbols-2.txt`](../web/public/fonts/LICENSE-noto-sans-symbols-2.txt)).
  `noto-sans-symbols-2-spinners.woff2` is a subset of the regular font from
  [Google Fonts revision `2eb0b48d`](https://github.com/google/fonts/blob/2eb0b48d5f760f62e286216f0859a8c540dbc1bd/ofl/notosanssymbols2/NotoSansSymbols2-Regular.ttf).
  It contains Geometric Shapes (`U+25A0–25FF`) and Braille Patterns
  (`U+2800–28FF`), generated with FontTools 4.66.1:

  ```sh
  pyftsubset NotoSansSymbols2-Regular.ttf \
    --unicodes=U+25A0-25FF,U+2800-28FF --flavor=woff2 \
    --output-file=web/src/fonts/noto-sans-symbols-2-spinners.woff2
  ```

Agent glyphs are their vendors' marks, used only to identify each agent; each
mark is its owner's trademark. The paths in `web/src/components/icons.ts` come
from:

| Agent | Mark | Source | Licence of the file |
| --- | --- | --- | --- |
| Claude Code | Claude, Anthropic | [Simple Icons 16.34.0 `claude`](https://cdn.jsdelivr.net/npm/simple-icons@16.34.0/icons/claude.svg) | none stated |
| Codex | OpenAI Blossom, OpenAI | `OAI_OpenAI-Blossom_Black.svg` in [openai-logos.zip](https://cdn.openai.com/brand/openai-logos.zip), from [openai.com/brand](https://openai.com/brand/) | OpenAI brand terms |
| pi | pi | [Simple Icons 16.38.0 `pi`](https://cdn.jsdelivr.net/npm/simple-icons@16.38.0/icons/pi.svg), from pi.dev's favicon | none stated |
| oh-my-pi | oh-my-pi | [`packages/collab-web/public/favicon.svg` at v18.20.3](https://github.com/can1357/oh-my-pi/blob/v18.20.3/packages/collab-web/public/favicon.svg), drawn in one colour instead of its gradient | [MIT](https://github.com/can1357/oh-my-pi/blob/v18.20.3/LICENSE), with the repository |
| OpenCode | OpenCode | the frame of [`opencode-logo-transparent-dark.svg`](https://opencode.ai/brand/files/opencode-logo-transparent-dark.svg) from [opencode.ai/brand](https://opencode.ai/brand) | none stated |
| GitHub Copilot CLI | Invertocat, GitHub | [Primer Octicons 19.42.0 `mark-github-24`](https://cdn.jsdelivr.net/npm/@primer/octicons@19.42.0/build/svg/mark-github-24.svg) | [MIT](https://cdn.jsdelivr.net/npm/@primer/octicons@19.42.0/LICENSE) |
| Gemini CLI | Gemini CLI icon, Google | [`gemini-cli-icon_full-color.svg`](https://geminicli.com/brandassets/gemini-cli-icon_full-color.svg), and the one path of [`gemini-cli-icon_monotone_on_dark.svg`](https://geminicli.com/brandassets/gemini-cli-icon_monotone_on_dark.svg), from the [Gemini CLI brand kit](https://geminicli.com/brand-kit/) | none stated; the kit's [guidelines](https://geminicli.com/brandassets/gemini_cli_logo_icon_guidelines.pdf) apply |
| Antigravity CLI | Antigravity icon, Google | [`antigravity-icon__full-color.svg`](https://antigravity.google/assets/image/brand/antigravity-icon__full-color.svg), and the path of [`antigravity-icon__one-color.svg`](https://antigravity.google/assets/image/brand/antigravity-icon__one-color.svg), from Google's [press assets](https://antigravity.google/press) | none stated |
| Cursor CLI | Cursor cube | `General Logos/Cube/SVG/CUBE_2D_LIGHT.svg` in the kit on [cursor.com/brand](https://cursor.com/brand) | none stated |

Simple Icons is CC0, but its
[disclaimer](https://github.com/simple-icons/simple-icons/blob/16.38.0/DISCLAIMER.md)
says that does not make every icon in it CC0. The table records sources,
not permission to use a trademark or a claim of endorsement. See the
[Anthropic](https://www.anthropic.com/legal/trademark-guidelines),
[OpenAI](https://openai.com/brand/), [OpenCode](https://opencode.ai/brand)
and [GitHub](https://brand.github.com/foundations/logo) guidelines.

Gemini CLI and Antigravity are trademarks of Google LLC. Google provides
[product icon](https://about.google/brand-resource-center/brand-elements/#product-icons)
and [compatibility guidance](https://partnermarketinghub.withgoogle.com/brands/google/use-cases/product-co-branding/).
The dashboard uses the full-colour Google files in `web/public/agents/`
for colour views and renders monochrome paths in the UI colour elsewhere.
Text and theme colours can differ from the original files. See [NOTICE](../NOTICE)
for the oh-my-pi, Octicons and Lucide notices.

The Automations page shows the logos of two tools, only to name what
launches a template. Each is its owner's trademark, and the files in
`web/public/tools/` are unchanged:

| Tool | Source | Licence of the file |
| --- | --- | --- |
| Sentry | the wordmark, light and dark, from [sentry.io/branding](https://sentry.io/branding/) | none stated |
| PagerDuty | the white and black logos from [PagerDuty's brand files](https://brandfolder.com/pagerduty/external) | none stated |

The terminal uses [xterm.js](https://github.com/xtermjs/xterm.js), including its
fit, search and web-links addons, under the
[MIT license](https://github.com/xtermjs/xterm.js/blob/6.0.0/LICENSE).
Dashboard dependency versions and resolved integrity records are in
[`web/package.json`](../web/package.json) and [`web/bun.lock`](../web/bun.lock).

## In the edge binary

`cloudfield-edge` embeds two fonts for its browser pages, under the SIL Open Font
License 1.1, with their licence texts in
`internal/edge/service/templates/fonts/`:

- DM Sans, `dm-sans-latin-wght-normal.woff2`, the Latin variable WOFF2 from
  [`@fontsource-variable/dm-sans`](https://github.com/fontsource/font-files/tree/main/fonts/variable/dm-sans)
  ([`LICENSE-dm-sans.txt`](../internal/edge/service/templates/fonts/LICENSE-dm-sans.txt)).
- Open Sans, `open-sans-latin-wght-normal.woff2`, the Latin variable WOFF2
  from
  [`@fontsource-variable/open-sans`](https://github.com/fontsource/font-files/tree/main/fonts/variable/open-sans)
  ([`LICENSE-open-sans.txt`](../internal/edge/service/templates/fonts/LICENSE-open-sans.txt)).

Its GitHub sign-in buttons show GitHub's Invertocat from
`internal/edge/service/templates/images/github-mark.svg`, the
[Primer Octicons 19.42.0 `mark-github-24`](https://cdn.jsdelivr.net/npm/@primer/octicons@19.42.0/build/svg/mark-github-24.svg)
file unchanged, under the
[MIT license](https://cdn.jsdelivr.net/npm/@primer/octicons@19.42.0/LICENSE);
the mark is GitHub's trademark, and the dashboard draws the same path.

Its device sign-in pages draw the `check`, `x` and `triangle-alert` icons of
`lucide-react` 0.548.0, the icon set the dashboard uses. Its
[license file](https://cdn.jsdelivr.net/npm/lucide-react@0.548.0/LICENSE)
includes the ISC license and the MIT license for portions derived from Feather.

## In the standard environment image

Git is installed from Ubuntu 24.04's distribution packages, not a separate
upstream source build. It is covered by Git's GPL version 2 terms and the
per-file notices recorded in `/usr/share/doc/git/copyright`. The exact
installed version is recorded in the image's dpkg database; the
[Ubuntu Git package page](https://packages.ubuntu.com/noble/git) links its
copyright record and corresponding source package, including Ubuntu's
packaging and patches. The package page may list a newer version. The
image installs binaries, not the corresponding source packages.

The other installed toolchains and Ubuntu packages are selected by
[`images/standard/Dockerfile`](../images/standard/Dockerfile). Ubuntu packages
carry their copyright and license records under `/usr/share/doc/<package>/`;
their source-package records are available through the
[Ubuntu package archive](https://packages.ubuntu.com/noble/).
This notice is not a complete transitive-license audit or a source-distribution
claim for every toolchain in that image.

## In the headless browser companion image

The separately distributed `cloudfield-browser` image includes:

| Component | Version/source | License/notice source |
| --- | --- | --- |
| Node.js | 24.20.0, Debian Bookworm slim base pinned by digest in [`images/browser/Dockerfile`](../images/browser/Dockerfile) | [Node.js license and third-party notices](https://github.com/nodejs/node/blob/v24.20.0/LICENSE) |
| Playwright and playwright-core | 1.63.0, pinned with integrity hashes in [`images/browser/package-lock.json`](../images/browser/package-lock.json) | [Apache-2.0](https://github.com/microsoft/playwright/blob/v1.63.0/LICENSE) and package notices |
| Chromium / Chrome for Testing | 153.0.8010.12, Playwright revision 1243, selected by the pinned [browser manifest](https://github.com/microsoft/playwright/blob/v1.63.0/packages/playwright-core/browsers.json) | [Chromium BSD-style license](https://github.com/chromium/chromium/blob/153.0.8010.12/LICENSE), plus the browser distribution's third-party notices; Chromium is not covered solely by Playwright's license |
| FFmpeg | Playwright revision 1011, installed alongside Chromium by Playwright | [FFmpeg license terms](https://ffmpeg.org/legal.html); the [Linux distribution archive](https://cdn.playwright.dev/dbazure/download/playwright/builds/ffmpeg/1011/ffmpeg-linux.zip) carries `COPYING.LGPLv2.1`, retained under `/opt/playwright/ffmpeg-1011/` |
| xterm.js | 6.0.0, pinned in the same package lock | [MIT](https://github.com/xtermjs/xterm.js/blob/6.0.0/LICENSE) |
| JetBrains Mono NFM regular and bold | The same WOFF2 assets used by the dashboard, copied from `web/src/fonts/` | [SIL OFL 1.1](../web/public/fonts/LICENSE-jetbrains-mono-nfm.txt), copied into `/opt/cloudfield-browser/fonts/` |
| Element description in [`images/browser/inspect.mjs`](../images/browser/inspect.mjs) | Selector, React component and redaction logic adapted from [Orca](https://github.com/stablyai/orca) `src/main/browser/grab-guest-*.ts` at commit `81867c8e` | [MIT](https://github.com/stablyai/orca/blob/81867c8ea044e220f78316e41b0a3fa11e5d4680/LICENSE), Copyright (c) 2026 Lovecast Inc.; the notice is at the top of that file and ships in the image |

Playwright's pinned
[Debian dependency list](https://github.com/microsoft/playwright/blob/v1.63.0/packages/playwright-core/src/server/registry/nativeDeps.ts)
also selects browser libraries and fallback fonts: `fonts-noto-color-emoji`,
`fonts-unifont`, `xfonts-scalable`, `fonts-liberation`, `fonts-ipafont-gothic`,
`fonts-wqy-zenhei`, `fonts-tlwg-loma-otf`, and `fonts-freefont-ttf`.
These are Debian packages, not copies relicensed under Playwright's Apache
license. Exact installed versions are recorded in the image's dpkg database;
the font and library terms are in `/usr/share/doc/<package>/copyright`.
The [Debian Bookworm package archive](https://packages.debian.org/bookworm/)
links each package's source and copyright records. This includes font-specific
terms and exceptions; do not assume every fallback font has the same license.

The image build keeps npm package license files and distribution package
copyright records. Consult those records and Chromium's third-party notices
when redistributing an image. This inventory does not assert that every
transitive component has been independently license-audited.

## In the repository's agent skills

Two skills under `.agents/skills/` are adapted from
[pstack](https://github.com/cursor/plugins/tree/ee0b0d82edfc0b352f78943a4703b7866d0f98e6/pstack)
in `cursor/plugins`, read at commit
`ee0b0d82edfc0b352f78943a4703b7866d0f98e6`, under the
[MIT licence](https://github.com/cursor/plugins/blob/ee0b0d82edfc0b352f78943a4703b7866d0f98e6/pstack/LICENSE),
Copyright (c) 2026 Lauren Tan:

| Skill | Source | What changed |
| --- | --- | --- |
| [`create-verification-skill`](../.agents/skills/create-verification-skill/SKILL.md), with `references/feature-map-example/` | `pstack/skills/create-verification-skill/` | `.cursor/skills/` paths name `.agents/skills/`; the pointer to the maintenance skill names its file instead of a slash command. The example is unchanged. Names the required frontmatter fields. |
| [`maintain-verification-skill`](../.agents/skills/maintain-verification-skill/SKILL.md) | `pstack/skills/maintain-verification-skill/SKILL.md` | `.cursor/skills/` paths name `.agents/skills/`; the two pointers to the creation skill name the skill instead of a slash command. Distinguishes the coordinator from individual live sessions. |

Three more are adapted from the same project, read at commit
[`c6a1d764ee9eb0308ee099e17c04e566c76128b9`](https://github.com/cursor/plugins/tree/c6a1d764ee9eb0308ee099e17c04e566c76128b9/pstack),
under the same licence and copyright:

| Skill | Source | What changed |
| --- | --- | --- |
| [`create-formal-verification-skill`](../.agents/skills/create-formal-verification-skill/SKILL.md) | `pstack/skills/create-formal-verification-skill/SKILL.md` | The generated skill is written under `.agents/skills/`; the pointers to the `statechart` and maintenance skills name the skill and its file instead of a slash command. Clarifies required frontmatter, chart limits and how to mirror a regression in the model. |
| [`maintain-formal-verification-skill`](../.agents/skills/maintain-formal-verification-skill/SKILL.md) | `pstack/skills/maintain-formal-verification-skill/SKILL.md` | Verify skills are looked for under `.agents/skills/`; the two pointers to the creation skill name the skill instead of a slash command. Clarifies outcome selection, check bounds, scratch changes and counterexample replay. |
| [`statechart`](../.agents/skills/statechart/SKILL.md), with `references/` and `scripts/` | `pstack/skills/statechart/` | `SKILL.md` names the `TLA2TOOLS` and `JAVA` variables and the `MISE_DATA_DIR` workaround for a shared home. `scripts/test/`, the skill's own test suite, is left out, and `scripts/package.json` drops the `test` script and the `fast-check` development dependency that only it used. `SKILL.md` clarifies runtime selection, tool installation, chart limits and output. `references/render.md` clarifies Pele limits and styling. |

The licence text and copyright notice are the `LICENSE` file in each of the
five directories.

## Not distributed by the app

Enhanced-mode adapters are not distributed with Cloudfield. `agent.install` and
`cfd agent add --enhanced` install them from the npm registry into the
member's home, each under its own licence, which
`internal/harness/acpregistry.json` records: `@agentclientprotocol/claude-agent-acp`
(proprietary), `@agentclientprotocol/codex-acp` (Apache-2.0), and `pi-acp`
(MIT).

## CLI word list

The word list the CLI makes sign-ins passphrases
from, [`internal/signinfile/words.go`](../internal/signinfile/words.go), is the
BIP39 English list as `filippo.io/age` v1.4.0 carries it in
`cmd/age/wordlist.go`, under age's BSD 3-Clause licence:

```text
Copyright 2019 The age Authors
Copyright 2019 Google LLC
Copyright 2022 Filippo Valsorda

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are
met:

   * Redistributions of source code must retain the above copyright
notice, this list of conditions and the following disclaimer.
   * Redistributions in binary form must reproduce the above
copyright notice, this list of conditions and the following disclaimer
in the documentation and/or other materials provided with the
distribution.
   * Neither the name of the age project nor the names of its
contributors may be used to endorse or promote products derived from
this software without specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS
"AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT
LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR
A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT
OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,
SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT
LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```

## Design sources

Keeping one isolated sign-in per Claude Code login, made only through Claude
Code's own sign-in, and resuming a conversation on another login without
replaying its prompt ([agents.md](agents.md#several-logins)) follow the design
of [Orca](https://github.com/stablyai/orca), read at commit
`055555dfa7d78ce12ac3244f8d95dbba21d8556d` (MIT licence, Copyright (c) 2026
Lovecast Inc.). No Orca code was copied for this feature.
