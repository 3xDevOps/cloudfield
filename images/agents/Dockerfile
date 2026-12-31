# Test fixture, not a shipped image. It carries the agent CLIs the
# real-agent suite (internal/server/realagents_integration_test.go) runs,
# pinned, so a vendor release reaches CI only when scripts/bump-agent-pins.sh
# moves the versions here. The ACP adapters are the versions Cloudfield installs
# for members, read from internal/harness/acpregistry.json, and omp, amd64
# only, is the release internal/serversetup/omp.go pins. docs/testing.md,
# "Real agents against a mock model".
ARG BASE=ghcr.io/cloudfield-ai/cloudfield-standard:latest
FROM ${BASE}
ARG CLAUDE_CODE_VERSION=2.1.308
ARG CODEX_VERSION=0.173.0
ARG OPENCODE_VERSION=1.19.6
ARG OPENCODE2_VERSION=2.4.5
ARG PI_VERSION=1.12.0
ARG COPILOT_VERSION=1.0.129
ARG GEMINI_VERSION=0.74.1

# A run mounts the member's home over $HOME and sets its own PATH, so the
# CLIs go where that PATH looks: /usr/local/bin. Both OpenCode majors install
# an opencode executable, so OpenCode 2 goes to /opt/opencode-2, which the
# suite links into the home of the member whose sessions run it.
COPY internal/harness/acpregistry.json /tmp/acpregistry.json
RUN npm install -g --prefix /usr/local --no-fund --no-audit \
        "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" \
        "@openai/codex@${CODEX_VERSION}" \
        "opencode-ai@${OPENCODE_VERSION}" \
        "@earendil-works/pi-coding-agent@${PI_VERSION}" \
        "@github/copilot@${COPILOT_VERSION}" \
        "@google/gemini-cli@${GEMINI_VERSION}" \
        $(node -p 'require("/tmp/acpregistry.json").agents.map(a => a.distribution.npx.package).join(" ")') \
    && npm install -g --prefix /opt/opencode-2 --no-fund --no-audit "@opencode/cli@${OPENCODE2_VERSION}" \
    && rm /tmp/acpregistry.json

COPY internal/serversetup/omp.go /tmp/omp.go
RUN field() { sed -n "s/^[[:space:]]*$1:[[:space:]]*\"\(.*\)\",\$/\1/p" /tmp/omp.go; } \
    && curl -fsSL --retry 3 -o /usr/local/bin/omp "$(field URL)" \
    && echo "$(field SHA256)  /usr/local/bin/omp" | sha256sum -c - \
    && chmod 755 /usr/local/bin/omp && rm /tmp/omp.go

# Claude Code would otherwise update itself into ~/.local/bin, which is ahead
# of the pinned CLI on a run's PATH.
ENV DISABLE_AUTOUPDATER=1

RUN claude --version && codex --version && command -v claude-agent-acp codex-acp pi-acp \
    && pi --version && omp --version && copilot --version && gemini --version \
    && opencode --version && /opt/opencode-2/bin/opencode --version
