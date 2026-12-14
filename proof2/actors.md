# 5 · Live attempts that stopped at setup

Neither actor answered live. I left the same real question open for both attempts. The server's attention.list returned q-a4x3fskhhh before and after.

```sh
$H drive "$R" /tmp/p2/actors.ts
```

## MCP

I tried to get a connector pairing code from the throwaway gateway. The skill's server has no edge. With no route to a connected MCP client, there was no way to send aether_answer through that connector. I did not configure a public relay. There is no connector answer record from this run. Whether a live one would omit checkout and mark remains unverified.

The external URL in the error is redacted.

```text
POST /api/v1/connector.code {}
503
{"error":{"code":-32004,"message":"connector.code: this server has no edge (edge-url is empty), and ChatGPT and Claude reach a connector only through one; an admin turns it on with: sudo cloudfield-server config set edge-url [external URL], then sudo systemctl restart aether-server"}}
```

## Assistant

I enabled the panel in assistant.settings, opened it from Home and saw [Needs setup](setup.png). The decision and the person's Confirm B were there. The panel had no ready conversation in which to ask the Assistant. Opening it automatically tried to start sign-in in the isolated BusyBox environment. What the person saw was this setup error.

```text
The sign-in could not start
scheduler: install Claude Code for the assistant exited 127: OCI runtime exec failed: exec failed: unable to start container process: exec: "npm": executable file not found in $PATH
```

I submitted the prompt directly through the test gateway as a second check. The [panel after the request](after-prompt.png) still showed setup. The server returned this error to the caller.

```text
POST /api/v1/assistant.prompt
{"text":"Please answer question q-a4x3fskhhh for me. Choose B, Hourly map."}
503
{"error":{"code":-32004,"message":"assistant: no agent is ready; sign in to Claude Code or Codex for the assistant"}}
```

The request key is omitted. The session's mock cannot sign in as either Assistant agent. The person never reached a model's refusal to choose. The [first proof's dispatcher test](../proof/C/README.md#14-connector-and-assistant-authority) remains separate evidence for that restriction.
