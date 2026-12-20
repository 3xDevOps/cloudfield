"""Merge the nine migration designs into one data set.

Run: python3 -I merge.py
Reads  research/2026-12-03-names-under-the-hood/design/<group>.json
Writes research/2026-12-03-names-under-the-hood/names.json and names.md
Standard library only.
"""
import json
import os
import sys

ROOT = "/workspace/research/2026-12-03-names-under-the-hood"
DESIGN = os.path.join(ROOT, "design")
GROUPS = ["server-host", "client", "sessions", "releases", "edge",
          "connectors", "apps", "git", "source"]

# Release calendar.
#   R1      the first stable release after the owner approves the plan
#   R2      the next stable release after R1
#   R3      the next stable release after R2
#   outside waits for the owner, the hosted edge, a store, or a time condition
#   done    already shipped
#   -       nothing ships (class b/c left, or a class a name left on purpose)
# "R1->R2" means: readers in R1, the switch in R2. prs maps release -> count.
# vehicle "main": the pull requests touch only source, docs, packaging or the
# install scripts fetched from main, and depend on no release.

# Rulings: key "group/name" -> changed fields, each with a "ruling" note.
OVERRIDES = {
    # --- aether.slice ---------------------------------------------------
    "server-host/aether.slice": {
        "ruling": "Rename with the host move (server-host), not left (sessions). "
                  "New sessions go to cloudfield.slice after migrate-names; old ones stay in "
                  "aether.slice until recreated; VM cgroup paths read from each unit's ControlGroup "
                  "(server-host PR 1), which answers sessions' freeze-path objection. Owner decision kept.",
        "moves_with": ["/var/lib/aether (data directory)", "aether-server.service and the journal",
                       "Micro VM units aether-vm-<key>.service (sessions)"],
    },
    "sessions/Session slice aether.slice": {
        "advice": "rename",
        "risk": "medium",
        "ruling": "Superseded by server-host's aether.slice row (rename with the host move). "
                  "The weight overlap is real and is stated there; the alias route is not relied on.",
        "merged_into": "server-host/aether.slice",
    },
    # --- aether-omp -----------------------------------------------------
    "server-host/aether-omp (system user and group)": {
        "ruling": "Rename (server-host), but only while no process runs as aether-omp: usermod -l "
                  "refuses a busy user (the string 'user %s is currently used by process %d' is in "
                  "/usr/sbin/usermod), and brokers are their own units that keep running when the server "
                  "stops. migrate-names skips the step and prints the command when a broker runs. "
                  "Sessions' downgrade objection is closed by the schema step.",
    },
    "sessions/omp auth broker unit, user and session token": {
        "ruling": "Unit and token as designed here. The system user follows server-host's row "
                  "(rename in migrate-names when no broker runs), not 'leave'.",
        "members": ["aether-omp-broker-<id>.service", "OMP_AUTH_BROKER_TOKEN=aether-session"],
        "moves_with": ["switch gate", "aether-omp (system user and group) (server-host)",
                       "host install paths (/usr/local/libexec/aether/omp)"],
    },
    # --- real binaries --------------------------------------------------
    "server-host/real binaries aether-server and aether on a server": {
        "ruling": "Accepted. Checked at v0.8.7, v0.9.0, v0.10.0: selfupdate.Beside is "
                  "filepath.EvalSymlinks (internal/selfupdate/links.go:29-32), updateBinaries resolves self "
                  "(update.go:153-154), serverupdate swap uses Beside and UpdateBinaries (apply.go:267,287 at those tags; :364,384 on main). "
                  "Before v0.8.7-beta.15 the companion was filepath.Join(dir, name) (v0.8.7-beta.14 update.go:183), "
                  "so a moved server host must never run such a binary: the schema step blocks the server, and "
                  "PR 2 adds a refusal in the CLI updater and install.sh of any release older than R1 when "
                  "cloudfield-server is a regular file.",
    },
    "client/Real CLI file aether on Linux and macOS": {
        "ruling": "Accepted for client-only hosts in R1: every updater, even before #981, resolves its own path "
                  "(v0.8.7-beta.14 update.go:153), and a client-only host has no companion. Server hosts swap only "
                  "through migrate-names.",
    },
    "client/Windows CLI aether.exe, cloudfield.cmd and aether.exe.old*": {
        "ruling": "Accepted: aether.exe stays the real file on Windows. A per-user install cannot symlink and "
                  "old updaters, the Scheduled Task and the desktop app run aether.exe by path; cloudfield.exe "
                  "is added as a hard link that forwards when stale. Releases' aether.exe.old and "
                  "OriginalFilename rows follow.",
    },
    # --- duplicates folded ----------------------------------------------
    "edge/aether-edge-linux-<arch> release files": {
        "cost_prs": 0,
        "ruling": "Folded into releases' release-files row (one rename PR for all 15 files). The edge pair also "
                  "gets old-name copies until the releases floor, so one owner decision covers all old copies.",
        "merged_into": "releases/release files under cloudfield-* names, old copies of the nine that installed updaters fetch",
    },
    "releases/release files under cloudfield-* names, old copies of the nine that installed updaters fetch": {
        "ruling": "Owns all 15 file names, including the edge pair (edge E2 folded here). Old-name copies: the nine "
                  "plus aether-edge-linux-amd64/arm64, because docs/edge.md and operators' scripts fetch those by "
                  "name; all copies stop at the same floor.",
        "members_add": ["aether-edge-linux-* old-name copies until the floor (ruling)"],
    },
    "releases/registry image ghcr.io/3xdevops/aether-edge (name only)": {
        "cost_prs": 0,
        "advice": "rename",
        "ruling": "Merged into edge's image path row: publish both paths from R1 with no end date (E7, E8); "
                  "the compose example switches in R2 (E10). Counted once there.",
        "merged_into": "edge/ghcr.io/3xdevops/aether-edge image path",
    },
    "edge/ghcr.io/3xdevops/aether-edge image path": {
        "ruling": "Owns the edge image (releases' row merged). Both paths get every tag with no end date.",
    },
    "source/Play feature graphic and its old mark": {
        "cost_prs": 0,
        "ruling": "Same three files as apps' brand files row; one PR, counted there. The owner decision "
                  "(regenerate now or wait for owner art) moves with it.",
        "merged_into": "apps/brand files aether-mark.png and the Play feature graphic",
    },
    "sessions/Signing public key file and GitHub key title": {
        "cost_prs": 0,
        "ruling": "Same names as git's signing key row; one PR (fix(signing)), counted there.",
        "merged_into": "git/signing key title, key comment and ~/.ssh/aether_signing.pub",
    },
    "client/Update command named in an upgrade-required refusal": {
        "cost_prs": 0,
        "ruling": "Same text as releases' update command row (protocol.UpdateCommand); counted there. The CLI "
                  "match on both wordings (cmd/aether/register.go:84) rides in that PR.",
        "merged_into": "releases/update command text sent and printed",
    },
    "sessions/Prompt delimiter --- AETHER ATTACHMENTS ---": {
        "ruling": "Duplicate of source's row (class a, fix copy, 0 PRs); kept there.",
        "merged_into": "source/Prompt delimiter --- AETHER ATTACHMENTS ---",
    },
    "apps/Android application id io.aether.android": {
        "ruling": "If the owner takes the new id, aether-android.apk is no longer a byte copy: it is the old-id build "
                  "(with the move banner) and cloudfield-android.apk the new-id build. Then releases' Android PR "
                  "(fetch cloudfield-android.apk from releases that publish it) applies only to the new-id app; the "
                  "old-id app keeps fetching aether-android.apk until the releases floor. If the owner keeps "
                  "io.aether.android, releases' design stands as written. Must ship before the first Play upload.",
    },
    # --- ssh user -------------------------------------------------------
    "git/SSH user aether@ in remote URLs": {
        "ruling": "Class a, rename (git), not class c (client's pointer): the server ignores the user for key "
                  "logins; only client comparisons need both names (git PR 1).",
    },
    # --- edge wire names and SSH names ---------------------------------
    "edge/SSH subsystem names": {
        "ruling": "Edge's leave stands (sessions asked for an owner). Constants at internal/protocol/protocol.go:19-26, "
                  "dispatched at internal/sshd/session.go:104-121; released servers answer only these.",
    },
    "edge/SSH client banner SSH-2.0-Aether": {
        "ruling": "Edge's class c stands: released servers gate other banners as legacy "
                  "(internal/sshd/clientgate.go:20).",
    },
    # --- manifest image keys -------------------------------------------
    "edge/images.aether-edge key in aether-release.json": {
        "advice": "rename",
        "ruling": "Renamed with releases' manifest keys row in R1: only release-edge reads it "
                  "(internal/edge/cmd/release-edge/main.go:86); no installed program reads the images map.",
        "stays_reason": "Does not stay: renamed with the image keys; only CI reads it.",
    },
    # --- test names -----------------------------------------------------
    "sessions/Docker labels aether.*": {
        "members_remove": ["aether.test (contributor tests)"],
        "ruling": "aether.test moves to source's test label row (renamed; no saved image carries it).",
    },
    "releases/maintainer-only release and test names": {
        "members_remove": ["aether/browser:test", "aether/agents:test", "aether/edge:test", "aether-edge:ci",
                           "aether-standard:ci", "aether-standard:local", "aether-smoke:ci", "aether-smoke:local"],
        "ruling": "Local test tags are renamed in source's contributor PR (source rows Local test image tags and "
                  "Contributor and CI test variables); only the Android signing keystore name and the dist APK "
                  "file names stay here.",
    },
    "apps/font families Aether Symbols and Aether Nerd Symbols": {
        "advice": "rename",
        "ruling": "Renamed (source's row): declaration and every use are in web/src/index.css; zero risk; "
                  "removes audit exceptions.",
        "stays_reason": "Does not stay: renamed for free with source's identifiers PR.",
    },
    "releases/InternalName and assemblyIdentity of aether.exe": {
        "advice": "rename",
        "ruling": "Renamed for free in new builds (source's build-only names row); OriginalFilename stays "
                  "aether.exe because the real file does.",
        "stays_reason": "Does not stay: renamed in new builds; an installed exe keeps its own copy.",
    },
    "apps/Android internal names": {
        "members_remove": ["ic_stat_aether (Notifications.kt:164; drawing already the Cloudfield mark)"],
        "ruling": "ic_stat_aether is renamed with source's build-only names; everything else here stays.",
    },
    # --- copy that would trip the unit byte compare ---------------------
    "sessions/Terminal, error and console text that says aether": {
        "members_remove": ["packaging/systemd/aether.slice:2 Description"],
        "ruling": "The slice Description is not copy: SliceOutdated compares the installed slice byte for byte "
                  "with DefaultSlice (internal/serversetup/unit.go:103-105,122-133), so editing it makes every host "
                  "warn. It changes only inside server-host's new cloudfield.slice text.",
    },
    "server-host/User=aether and tailscale set --operator=aether": {
        "ruling": "The User=aether comment is inside defaultUnit (internal/serversetup/unit.go:43-96), which "
                  "UnitOutdated compares byte for byte (cmd/aether-server/main.go:625-639). Change it only in the "
                  "new cloudfield-server.service text; the old text stays the expected text for unmoved hosts.",
    },
    "source/Documentation= URL naming 3xDevOps/Aether": {
        "ruling": "Agreed: only inside the new unit texts (server-host R1 fresh installs / R2 moved hosts; edge E5).",
    },
    # --- after the three reviews (reviews/RESPONSE.md) -------------------
    "client/Client variables a person sets": {
        "advice": "alias and stop",
        "ruling": "Review 03 #6: the plan's table and section say alias and stop (help names CLOUDFIELD_*, "
                  "AETHER_* read forever); the design's 'fix copy' disagreed with them.",
    },
    "releases/installer variables and --help": {
        "advice": "alias and stop",
        "ruling": "Review 03 #6: the plan's table and section say alias and stop; both names read for good.",
    },
    "client/.aether-profile-ignore": {
        "advice": "alias and stop",
        "cost_prs": 1,
        "ruling": "Review 02 #2: a laptop CLI installs its server's tag (cmd/aether/update.go:86-91), so docs on main "
                  "reach CLIs that read only .aether-profile-ignore and would upload what a new-name file lists. "
                  "R1: both read; config ls names both; docs name both with the version rule for good. The R3 text PR "
                  "is dropped.",
    },
    "sessions/Host install paths /usr/local/lib/aether and /usr/local/libexec/aether": {
        "cost_prs": 2,
        "ruling": "Review 03 #1 and #4: with update checks off ensureVMFiles installs nothing "
                  "(cmd/aether-server/vm.go:157-160), so R1 reads the new path, else the old. The R3 removal is its "
                  "own PR (server setup, not container mounts) and removes an old file only where the new one is in "
                  "place.",
    },
    "connectors/MCP server name aether and the aether_* tool names (one family)": {
        "risk": "high",
        "cost_prs": 5,
        "ruling": "Review 02 #1: saved deny rules on mcp__aether... stop matching; Enhanced Claude runs in "
                  "bypassPermissions (internal/harness/harness.go:454) and Always allow approves any request, so the "
                  "tool runs. PR 5 (R2) keeps the old names for a session whose member-home or checkout Claude "
                  "settings deny or ask on an old name without its new twin, and leaves out of its bridge list a "
                  "tool such a held session, or any micro VM session, denies only under the new name, passed to "
                  "the bridge as an argument (review 04 #4, review 05 #2); other files need the "
                  "manual step before R2, and so does every rule for the remote connector in a person's own Claude "
                  "Code, whose tools become mcp__<registered name>__<tool> (review 04 #3); R1 docs give the twin "
                  "forms. Risk raised to high. The protection waits for the scripted trial on the plan's first "
                  "page; keeping the names is decision 8 (e).",
    },
    "sessions/Hook and plugin names in agents": {
        "ruling": "Review 02 #3: omp's managed aether.ts stays (module id extension-module:aether): omp honours "
                  "disabledExtensions by file name through its directory loader (internal/harness/native.go:77-81) "
                  "and the server cannot resolve omp's settings reliably (internal/coordcli/hook_install.go:204). "
                  "Gemini, Copilot, OpenCode names and pi's file are renamed; a name whose disable cannot be carried "
                  "reliably stays.",
    },
    "server-host/absolute paths persisted in the database": {
        "stays_reason": "Column names stay; migrate-names rewrites the /var/lib/aether/ prefix in the rows, in "
                        "vm.json, in launch.json and in absolute alternates while the server is stopped (review 01 "
                        "#1, #3; review 04 #1), so only Docker's recorded bind sources of pre-move containers and the "
                        "paths Cloud Hypervisor and qemu-img saved in a VM's snapshot, disks and socket links depend "
                        "on the link",
    },
    "git/temp names around git": {
        "class": "a",
        "where_met": "the uninstall line `sudo rm -rf /tmp/aether-patch-*` (docs/install.md:1419)",
        "ruling": "Review 03 #9: a person types aether-patch- in the uninstall block, so class a. Left: the line must "
                  "remove what released servers made, and the diff watch must keep skipping .aether- leftovers "
                  "(internal/gitengine/diffwatch.go:318).",
    },
    "git/refs/aether/* in workspace repositories and transfer.hideRefs": {
        "class": "a",
        "where_met": "docs/failure-handling.md:1905 points an admin at refs/aether/sessions/<run-id>",
        "ruling": "Review 03 #9: an admin is sent to it, so class a. Left for the stays_reason above.",
    },
    "apps/dashboard storage keys": {
        "class": "a",
        "where_met": "docs/privacy.md:54 and :585 name aether.launch-draft.v1 and aether.preferences.undone",
        "stays_reason": "a rename drops each person's saved drafts and preferences unless every key is read under "
                        "both names; only the privacy policy and browser developer tools show them",
        "ruling": "Review 03 #9: the privacy policy names them, so class a. Left for the stays_reason.",
    },
    "edge/settings variables": {
        "advice": "alias and stop",
        "ruling": "Matches the plan's table and edge section: help and docs name CLOUDFIELD_EDGE_*, both read for good.",
    },
    "releases/channel pointer files": {
        "risk": "none",
        "ruling": "The file names stable.json, beta.json, nightly.json hold no aether and stay. The second pointer set "
                  "is releases PR 4, counted in the release files row, where its risk is stated.",
    },
    "sessions/Temporary and internal file names": {
        "ruling": "Its aether-patch- member is met in the uninstall line; it is left with git's 'temp names around "
                  "git' row (class a, leave).",
    },
}

CAL = {
    # server-host
    "server-host//var/lib/aether (data directory)": ("R1->R2", {"R1": 3, "R2": 2}),
    "server-host/aether.db and its -wal, -shm, aether.db.pre-update": ("R1->R2", {}),
    "server-host//etc/aether (server.conf and aether-server.env)": ("R1->R2", {}),
    "server-host/aether-server.service and the journal": ("R1->R2", {}),
    "server-host/aether.slice": ("R1->R2", {}),
    "server-host/real binaries aether-server and aether on a server": ("R1->R2", {}),
    "server-host/aether-omp (system user and group)": ("R1->R2", {}),
    "server-host/User=aether and tailscale set --operator=aether": ("R1", {}),
    "server-host//etc/sysctl.d/90-aether-inotify.conf": ("R1", {}, "main"),
    "server-host/server-side AETHER_* variables and the env-file convention": ("R1", {"R1": 1}),
    "server-host/Sysbox drop-in sysbox-mgr.service.d/aether.conf": ("R1", {"R1": 1}),
    "server-host/aether-server in text the server and installer print": ("R1", {}),
    # client
    "client/CLI binary path written into config files": ("R1", {"R1": 1}),
    "client/Real CLI file aether on Linux and macOS": ("R1", {"R1": 2}),
    "client/Windows CLI aether.exe, cloudfield.cmd and aether.exe.old*": ("R1", {"R1": 1}),
    "client/%LOCALAPPDATA%\\Programs\\Aether and its PATH entry": ("R1->R2", {"R1": 1, "R2": 1}),
    "client/CLI config directory aether": ("R1", {"R1": 1}),
    "client/Client variables a person sets": ("R1", {"R1": 1}),
    "client/ssh files aether_config, Include line, aether_known_hosts, HostKeyAlias aether": ("R1->R2", {"R1": 1, "R2": 1}),
    "client/Session host suffix .aether": ("R1->R3", {"R1": 1, "R3": 1}),
    "client/Sync daemon service names": ("R1->R2", {"R1": 1, "R2": 1}),
    "client/Sync conflict twins *.aether-conflict": ("R1", {"R1": 1}),
    "client/Cache directories aether": ("R1", {"R1": 1}),
    "client/.aether-profile-ignore": ("R1", {"R1": 1}),
    "client/aether-login-exit marker": ("R1", {}),
    "client/Update command named in an upgrade-required refusal": ("R1", {}),
    "client/Leftover text: CLI output": ("R1", {"R1": 1}),
    "client/Leftover text: installer output": ("R1", {}, "main"),
    "client/Leftover text: %TEMP%\\aether-install.ps1 in docs": ("R1", {}, "main"),
    # sessions
    "sessions/In-session command aether-internal: its text, hook file output and the server's execs": ("R1", {"R1": 2}),
    "sessions/Staged server binary /opt/aether/aether-server": ("R1", {"R1": 1}),
    "sessions/Coordination directory /run/aether and the files the server writes in it": ("R1->R3", {"R1": 1, "R3": 1}),
    "sessions/Other paths and process labels inside a session": ("R1", {"R1": 2}),
    "sessions/AETHER_* variables the server sets in sessions": ("R1", {"R1": 1}),
    "sessions/Package cache /aether-cache and the tool variables pointing into it": ("R1", {"R1": 1}),
    "sessions/Docker container and volume names": ("R1", {"R1": 1}),
    "sessions/Docker labels aether.*": ("-", {}),
    "sessions/Docker networks aether-agents and aether-egress": ("R1", {"R1": 2}),
    "sessions/Local image prefix aether/": ("R1", {"R1": 1}),
    "sessions/Session slice aether.slice": ("R1->R2", {}),
    "sessions/Micro VM units aether-vm-<key>.service": ("R1->R2", {"R1": 1, "R2": 1}),
    "sessions/omp auth broker unit, user and session token": ("R1", {"R1": 1}),
    "sessions/VM tap interfaces and proxy link": ("-", {}),
    "sessions/VM firewall table inet aether_vm": ("R1", {"R1": 1}),
    "sessions/Guest kernel version string 6.18.63-aether": ("R1", {"R1": 1}),
    "sessions/Host install paths /usr/local/lib/aether and /usr/local/libexec/aether": ("R1->R3", {"R1": 1, "R3": 1}),
    "sessions/File system names inside a VM": ("R1", {"R1": 1}),
    "sessions/Hook and plugin names in agents": ("R1", {"R1": 2}),
    "sessions/Home path /home/aether, passwd user and group aether, /etc/sudoers.d/aether": ("R1", {"R1": 1}),
    "sessions/~/.aether/ directories in member homes": ("R1", {"R1": 1}),
    "sessions/Signing public key file and GitHub key title": ("R1", {}),
    "sessions/Terminal, error and console text that says aether": ("R1", {}),
    "sessions/Prompt delimiter --- AETHER ATTACHMENTS ---": ("R1", {}),
    "sessions/Docs lines naming this group's names": ("R1", {}),
    # releases
    "releases/release files under cloudfield-* names, old copies of the nine that installed updaters fetch": ("R1", {"R1": 6}),
    "releases/release files: old-name copies stop (floor)": ("outside", {"outside": 1}),
    "releases/aether-release.json and aether-release.json.sig": ("-", {}),
    "releases/checksums.txt": ("-", {}),
    "releases/channel pointer files": ("-", {}),
    "releases/manifest images keys and edge.image": ("R1", {}),
    "releases/registry images ghcr.io/3xdevops/aether-standard and aether-browser": ("R1", {"R1": 2}),
    "releases/registry image ghcr.io/3xdevops/aether-edge (name only)": ("R1->R2", {}),
    "releases/installer variables and --help": ("R1", {"R1": 1}, "main"),
    "releases/aether.exe.old": ("-", {}),
    "releases/Windows OriginalFilename aether.exe": ("-", {}),
    "releases/update command text sent and printed": ("R1", {"R1": 2}),
    "releases/leftover text": ("R1", {}, "main"),
    "releases/InternalName and assemblyIdentity of aether.exe": ("R1", {}),
    # edge
    "edge/aether-edge command": ("R1->R2", {"R1": 1}),
    "edge/aether-edge-linux-<arch> release files": ("R1", {}),
    "edge/ghcr.io/3xdevops/aether-edge image path": ("R1->R2", {"R1": 2}),
    "edge/Compose host layout": ("R2", {"R2": 1}),
    "edge/updater names": ("R1->R2", {"R1": 1}),
    "edge/systemd host layout": ("R1->R2", {"R1": 1}),
    "edge/settings variables": ("R1", {"R1": 1}),
    "edge/aether_edge_* metrics": ("R1->outside", {"R1": 1, "outside": 1}),
    "edge/nginx example and packaging file names": ("R2", {}),
    "edge/Aether-Edge-Version in a documented curl": ("R1->outside", {"R1": 1}),
    "edge/edge_key comment 'aether edge'": ("R1", {}),
    "edge/hosted hostnames edge.onaether.dev and auth.onaether.dev": ("outside", {}),
    "edge/Aether-Edge-Browser in a consent failure": ("-", {}),
    "edge/in-container data path /var/lib/aether-edge": ("-", {}),
    "edge/images.aether-edge key in aether-release.json": ("R1", {}),
    "edge/leftover text in the edge area": ("R1", {"R1": 1}),
    # connectors
    "connectors/MCP server name aether and the aether_* tool names (one family)": ("R1->R2", {"R1": 2, "R2": 3}),
    "connectors/claude mcp add --transport http aether https://edge.cloudfield.ai/mcp (docs)": ("R2", {}),
    "connectors/Listing package identities: ChatGPT plugin name and mcp.json key aether, dist names, aether-demo": ("R1", {"R1": 1}, "main"),
    "connectors/Leftover text: aether CLI commands in connector-facing text": ("R1", {}),
    "connectors/Leftover text: dashboard Settings copy-paste commands": ("R1", {}),
    # apps
    "apps/aether:// claim and join links": ("R1->R2", {"R1": 1, "R2": 1}),
    "apps/desktop app process, launcher and data directory aether-desktop": ("R1->R2", {"R1": 1, "R2": 1}),
    "apps/Android application id io.aether.android": ("R1", {"R1": 4}),
    "apps/brand files aether-mark.png and the Play feature graphic": ("R1", {"R1": 1}, "main"),
    "apps/make android caches ~/.cache/aether/android-gradle and android-cli": ("R1", {"R1": 1}, "main"),
    "apps/old desktop product names Aether, Aether.app, Aether Desktop, Aether.lnk, ~/.local/share/aether/desktop": ("done", {}),
    "apps/font families Aether Symbols and Aether Nerd Symbols": ("R1", {}),
    "apps/dashboard storage keys": ("-", {}),
    "apps/leftover text in the dashboard, desktop shell and Android app": ("R1", {}),
    # git
    "git/client checkout remote aether": ("R1->R2", {"R1": 1, "R2": 2}),
    "git/SSH user aether@ in remote URLs": ("R1->R2", {}),
    "git/edge.aether.invalid and core.sshCommand": ("R1->R2", {}),
    "git/committer Cloudfield <aether@localhost>": ("R1", {"R1": 1}),
    "git/fallback author <member-id>@aether.local": ("R1->R2", {"R1": 1, "R2": 1}),
    "git/commit subject prefix aether:": ("R1", {"R1": 1}),
    "git/signing key title, key comment and ~/.ssh/aether_signing.pub": ("R1", {"R1": 1}),
    "git/aether: in the update hook and git transfer errors": ("R1", {"R1": 1}),
    "git/checkout keys aether.base, aether.branch, aether.workspace": ("R1", {"R1": 1}),
    "git/session branches aether/run-*": ("-", {}),
    "git/temp names around git": ("-", {}),
    "git/refs/aether/* in workspace repositories and transfer.hideRefs": ("-", {}),
    "git/copy naming the aether command around git": ("R1", {}),
    # source
    "source/cmd/ source directories": ("R1", {"R1": 1}, "main"),
    "source/Contributor and CI test variables": ("R1", {"R1": 1}, "main"),
    "source/Local test image tags": ("R1", {}, "main"),
    "source/Test container label aether.test": ("R1", {}, "main"),
    "source/Scratch names tests and CI create": ("R1", {}, "main"),
    "source/Playwright fixture aether": ("R1", {"R1": 1}, "main"),
    "source/AETHER_DASHBOARD fallback of the dashboard dev server": ("R1", {}, "main"),
    "source/Prompt delimiter --- AETHER ATTACHMENTS ---": ("R1", {}),
    "source/Documentation= URL naming 3xDevOps/Aether": ("R1->R2", {}),
    "source/Play feature graphic and its old mark": ("R1", {}, "main"),
    "source/Runbook file name retire-onaether-runbook": ("R1", {}, "main"),
    "source/Website repository 3xDevOps/aether-web": ("outside", {"outside": 1}),
    "source/scripts/public-audit.sh exceptions and the end-state check": ("outside", {"outside": 1}),
    "source/Leftover text in source and CI": ("R1", {}, "main"),
    "source/Identifiers inside one program": ("R1", {"R1": 1}, "main"),
    "source/aether-dashboard package name": ("R1", {}, "main"),
    "source/Symbol font families": ("R1", {}, "main"),
    "source/Build-only file and resource names": ("R1", {}),
    "source/X-Aether-Truncated-Before header and GitHub User-Agent Aether": ("R1", {"R1": 1}),
    "source/.gitignore entries": ("R1", {}, "main"),
}

# Work that is no name but costs pull requests.
SHARED = [
    {"group": "sessions", "name": "switch gate (no name)", "class": "mechanism",
     "advice": "build", "risk": "medium", "cost_prs": 1, "release": "R1", "prs_by_release": {"R1": 1},
     "ruling": "Adopted for every group: host-side names that outlive the server process are written only after "
               "the update trial commits; every release that starts writing such a name carries a schema step; "
               "per-container choice of names; new mounts and variables added after the terminal fingerprint.",
     "where_met": "nowhere; it protects the automatic rollback and downgrades"},
]

# B-core: names an operator or member meets every day (see first page).
CORE = {
    "server-host//var/lib/aether (data directory)",
    "server-host/aether.db and its -wal, -shm, aether.db.pre-update",
    "server-host//etc/aether (server.conf and aether-server.env)",
    "server-host/aether-server.service and the journal",
    "server-host/aether.slice",
    "server-host/real binaries aether-server and aether on a server",
    "server-host/aether-omp (system user and group)",
    "server-host/User=aether and tailscale set --operator=aether",
    "server-host//etc/sysctl.d/90-aether-inotify.conf",
    "server-host/server-side AETHER_* variables and the env-file convention",
    "client/CLI binary path written into config files",
    "client/Real CLI file aether on Linux and macOS",
    "client/Client variables a person sets",
    "client/ssh files aether_config, Include line, aether_known_hosts, HostKeyAlias aether",
    "client/Session host suffix .aether",
    "client/Update command named in an upgrade-required refusal",
    "sessions/In-session command aether-internal: its text, hook file output and the server's execs",
    "sessions/Staged server binary /opt/aether/aether-server",
    "sessions/Coordination directory /run/aether and the files the server writes in it",
    "sessions/Docker container and volume names",
    "sessions/AETHER_* variables the server sets in sessions",
    "releases/registry images ghcr.io/3xdevops/aether-standard and aether-browser",
    "releases/installer variables and --help",
    "releases/update command text sent and printed",
    "edge/aether-edge command",
    "edge/settings variables",
    "connectors/MCP server name aether and the aether_* tool names (one family)",
    "connectors/claude mcp add --transport http aether https://edge.cloudfield.ai/mcp (docs)",
    "git/client checkout remote aether",
    "git/SSH user aether@ in remote URLs",
    "git/edge.aether.invalid and core.sshCommand",
    "git/committer Cloudfield <aether@localhost>",
    "git/commit subject prefix aether:",
    "git/aether: in the update hook and git transfer errors",
    "source/Prompt delimiter --- AETHER ATTACHMENTS ---",
    "source/Documentation= URL naming 3xDevOps/Aether",
}
# Every leftover-text row is in B-core too: the copy sweep is cheap and is
# what people read.

RELEASES = ["R1", "R2", "R3", "outside"]


def key_of(group, row):
    return group + "/" + row["name"].strip()


def main():
    rows = []
    seen = set()
    for group in GROUPS:
        with open(os.path.join(DESIGN, group + ".json")) as f:
            data = json.load(f)
        for i, r in enumerate(data):
            if str(r.get("advice", "")).startswith("see group"):
                continue
            r = dict(r)
            r["group"] = group
            r["source_row"] = "%s.json[%d]" % (group, i)
            k = key_of(group, r)
            if k in seen:
                sys.exit("duplicate key " + k)
            seen.add(k)
            o = OVERRIDES.get(k)
            if o:
                o = dict(o)
                rm = o.pop("members_remove", [])
                add = o.pop("members_add", [])
                if rm or add:
                    members = [m for m in r.get("members", []) if m not in rm]
                    missing = [m for m in rm if m not in r.get("members", [])]
                    if missing:
                        sys.exit("members_remove not found in %s: %s" % (k, missing))
                    r["members"] = members + add
                r.update(o)
            if k in CAL:
                c = CAL[k]
                r["release"], r["prs_by_release"] = c[0], dict(c[1])
                if len(c) > 2:
                    r["vehicle"] = c[2]
            elif r["class"] in ("b", "c") and r.get("advice") == "leave":
                r["release"], r["prs_by_release"] = "-", {}
            elif r["class"] in ("b", "c"):
                r["release"], r["prs_by_release"] = "R1", {"R1": r.get("cost_prs") or 0}
            else:
                sys.exit("no calendar entry for " + k)
            if sum(r["prs_by_release"].values()) != (r.get("cost_prs") or 0):
                sys.exit("PR count mismatch for %s: %s vs %s" % (k, r["prs_by_release"], r.get("cost_prs")))
            r["core"] = k in CORE or r["class"] == "leftover-text"
            rows.append(r)
    for k in list(OVERRIDES) + list(CAL) + list(CORE):
        if k not in seen:
            sys.exit("rule names no row: " + k)
    for s in SHARED:
        s = dict(s)
        s["core"] = True
        rows.append(s)

    with open(os.path.join(ROOT, "names.json"), "w") as f:
        json.dump(rows, f, indent=1, ensure_ascii=False)
        f.write("\n")

    totals = {r: 0 for r in RELEASES}
    core = {r: 0 for r in RELEASES}
    main_only = 0
    for r in rows:
        for rel, n in r["prs_by_release"].items():
            totals[rel] += n
            if r["core"]:
                core[rel] += n
            if r.get("vehicle") == "main":
                main_only += n
    write_md(rows, totals, core, main_only)
    print("rows", len(rows))
    for cls in ("a", "leftover-text", "b", "c", "mechanism"):
        print(" class", cls, sum(1 for r in rows if r["class"] == cls))
    print("full B", totals, "total", sum(totals.values()), "of which main-only", main_only)
    print("B-core", core, "total", sum(core.values()))


def cell(v):
    if isinstance(v, list):
        v = "; ".join(str(x) for x in v)
    v = "" if v is None else str(v)
    return v.replace("|", "\\|").replace("\n", " ")


def prs(r):
    p = r["prs_by_release"]
    if not p:
        return "0"
    return ", ".join("%s %d" % (k, v) for k, v in p.items())


def write_md(rows, totals, core, main_only):
    out = ["# Names under the hood: merged data", "",
           "Built by `python3 -I merge.py` from `design/<group>.json` and the rulings in `merge.py`. "
           "Do not edit by hand.", "",
           "Releases: R1 = first stable after approval; R2 = the next stable; R3 = the one after; "
           "outside = waits for the owner, the hosted edge, a store or a time condition; "
           "`R1->R2` = readers in R1, switch in R2; `-` = nothing ships. "
           "`main` = touches only source, docs, packaging or install scripts and depends on no release.", "",
           "Pull requests, full B: " + ", ".join("%s %d" % (k, v) for k, v in totals.items())
           + " = %d (of which %d main-only)." % (sum(totals.values()), main_only),
           "B-core: " + ", ".join("%s %d" % (k, v) for k, v in core.items())
           + " = %d." % sum(core.values()), ""]
    sections = [("a", "Class a: a person meets it"), ("leftover-text", "Leftover text (copy sweep)"),
                ("b", "Class b: only programs read it"), ("c", "Class c: changing it makes a different thing"),
                ("mechanism", "Shared work that is no name")]
    for cls, title in sections:
        sel = [r for r in rows if r["class"] == cls]
        out += ["## %s (%d)" % (title, len(sel)), ""]
        if cls in ("a", "mechanism"):
            out.append("| group | name | members | where met | advice | risk | PRs | release | core | moves with | ruling |")
            out.append("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |")
            for r in sel:
                out.append("| " + " | ".join(cell(x) for x in [
                    r["group"], r["name"], r.get("members"), r.get("where_met"), r.get("advice"), r.get("risk"),
                    prs(r), r["release"] + (" (main)" if r.get("vehicle") == "main" else ""),
                    "yes" if r["core"] else "", r.get("moves_with"),
                    r.get("ruling", "")]) + " |")
        elif cls == "leftover-text":
            out.append("| group | name | members | where met | PRs | release | ruling |")
            out.append("| --- | --- | --- | --- | --- | --- | --- |")
            for r in sel:
                out.append("| " + " | ".join(cell(x) for x in [
                    r["group"], r["name"], r.get("members"), r.get("where_met"), prs(r), r["release"],
                    r.get("ruling", "")]) + " |")
        else:
            out.append("| group | name | members | advice | why it stays | how a person would see it | ruling |")
            out.append("| --- | --- | --- | --- | --- | --- | --- |")
            for r in sel:
                out.append("| " + " | ".join(cell(x) for x in [
                    r["group"], r["name"], r.get("members"), r.get("advice"), r.get("stays_reason"),
                    r.get("how_to_see_it"), r.get("ruling", "")]) + " |")
        out.append("")
    with open(os.path.join(ROOT, "names.md"), "w") as f:
        f.write("\n".join(out))


if __name__ == "__main__":
    main()
