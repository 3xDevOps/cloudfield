# Test fixture, not a shipped image. It carries the agent CLIs and no
# credentials, so the real-harness smoke tests
# (internal/harness/smoke_integration_test.go) can prove the argv Cloudfield
# ships is still the argv the current CLI accepts.
#
# The install commands are the vendors' own, deliberately unpinned and
# deliberately duplicated from harness.Profile.InstallScript: this image
# exists to fail when today's release of an agent stops accepting a flag,
# so pinning a version would defeat it. npm's opencode-ai carries only
# OpenCode 1, the major a member gets. CI still passes OPENCODE_VERSION,
# GitHub's Latest release, which is 2.x since 2026-12-03 (#1677); it is not
# used.
ARG BASE=ghcr.io/cloudfield-ai/cloudfield-standard:latest
FROM ${BASE}

# Root, like a real run on the standard image.
USER root
ENV HOME=/root

ENV PATH="/root/.local/bin:${PATH}"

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
      npm install -g --prefix "$HOME/.local" opencode-ai && opencode --version && exit 0; \
      [ "$try" = 3 ] || sleep 15; \
    done; exit 1
