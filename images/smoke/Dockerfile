# Test fixture, not a shipped image. It carries the agent CLIs and no
# credentials, so the real-harness smoke tests
# (internal/harness/smoke_integration_test.go) can prove the argv Aether
# ships is still the argv the current CLI accepts.
#
# The install commands are the vendors' own, deliberately unpinned and
# deliberately duplicated from harness.Profile.InstallScript: this image
# exists to fail when today's release of an agent stops accepting a flag,
# so pinning a version would defeat it. OpenCode's installer installs only
# OpenCode 1, the major a member gets, and refuses a 2.x version; with no
# version it takes the newest 1.x from npm's opencode-ai, and asks GitHub's
# rate-limited API only while that release's assets are not yet up. CI still passes OPENCODE_VERSION, GitHub's Latest
# release, which is 2.x since 2026-12-03 (#1677); it is not used.
ARG BASE=ghcr.io/3xdevops/aether-standard:latest
FROM ${BASE}

# Root, like a real run on the standard image.
USER root
ENV HOME=/root

ENV PATH="/root/.local/bin:/root/.opencode/bin:${PATH}"

# Each installer pulls from its vendor's servers, which fail now and then,
# so each step gets three tries. The installers are saved before they run:
# sh has no pipefail, so curl | bash would run an empty script and pass.
# Each try ends by running the CLI: npm skips a failed optional platform
# binary and still exits 0, and an installer that silently moves the
# executable should fail the build rather than the test run.
RUN for try in 1 2 3; do \
      curl -fsSL --retry 3 -o /tmp/claude-install.sh https://claude.ai/install.sh && \
      bash /tmp/claude-install.sh && claude --version && exit 0; \
      [ "$try" = 3 ] || sleep 15; \
    done; exit 1
RUN for try in 1 2 3; do \
      npm install -g --prefix "$HOME/.local" @openai/codex && codex --version && exit 0; \
      [ "$try" = 3 ] || sleep 15; \
    done; exit 1
RUN for try in 1 2 3; do \
      curl -fsSL --retry 3 -o /tmp/opencode-install.sh https://opencode.ai/install && \
      bash /tmp/opencode-install.sh && \
      opencode --version && exit 0; \
      [ "$try" = 3 ] || sleep 15; \
    done; exit 1
