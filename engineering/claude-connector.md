# Claude connector listing

For the project's maintainers. Claude's connector directory is Anthropic's
catalog of MCP servers that Claude users can install. Cloudfield's
listing points at the same URL as the [ChatGPT plugin](chatgpt-plugin.md),
`https://edge.cloudfield.ai/mcp`, the project edge's universal connector URL
([connectors.md](../docs/connectors.md#the-universal-url)). This page covers the
listing, Anthropic's requirements, testing and review.

Verify that the deployed endpoint matches the packaged URL before submission.

Anthropic's sources, originally cited on 2026-10-26:
[building](https://claude.com/docs/connectors/building),
[authentication](https://claude.com/docs/connectors/building/authentication),
[submission](https://claude.com/docs/connectors/building/submission),
[pre-submission checklist](https://claude.com/docs/connectors/building/review-criteria),
[testing](https://claude.com/docs/connectors/building/testing),
[troubleshooting](https://claude.com/docs/connectors/building/troubleshooting),
[directory policy](https://support.claude.com/en/articles/13145358-anthropic-software-directory-policy).
Recheck them before submitting. Treat historical observations separately.

## Requirements and where Cloudfield stands

The 2026-10-26 notes cite cabcf962 and, for the 401 and resource
checks, 81d14a23 after address pairs (#970, e28e43ee2) and relay
addresses (#974, b42026e7b). Live checks then used the previous edge address.
The edge derives metadata from the request origin
(`internal/edge/service/universal.go`). Verify `edge.cloudfield.ai` separately.

| Requirement | Anthropic | Cloudfield |
| --- | --- | --- |
| Transport | "Use Streamable HTTP, which the MCP specification defines for remote servers." ([building](https://claude.com/docs/connectors/building)) | Streamable HTTP at `/mcp` (also reported live in the original check) |
| IPv4 | "Connectors are IPv4-only, so a hostname that only publishes `AAAA` records can't be reached" ([troubleshooting](https://claude.com/docs/connectors/building/troubleshooting)) | Check the A record for `edge.cloudfield.ai` |
| 401 starts sign-in | "A `401` is required to start sign-in, and Claude ignores a `WWW-Authenticate` header on a `200` response" ([authentication](https://claude.com/docs/connectors/building/authentication)) | `401` with `WWW-Authenticate: Bearer resource_metadata="https://edge.cloudfield.ai/.well-known/oauth-protected-resource/mcp"` (code) |
| Resource | "the document's `resource` field must equal the URL as the user enters it in Claude, including any path component" ([authentication](https://claude.com/docs/connectors/building/authentication)) | `"resource":"https://edge.cloudfield.ai/mcp"` (code; `TestConnectorAtEveryRelayOrigin`). Compare it with the [URL advertised by the server](../docs/connectors.md#the-universal-url) |
| PKCE | "Your authorization server must support S256 PKCE." ([authentication](https://claude.com/docs/connectors/building/authentication)) | `code_challenge_methods_supported: ["S256"]` (also reported live in the original check) |
| CIMD | For [Claude authentication](https://claude.com/docs/connectors/building/authentication), advertise `"client_id_metadata_document_supported": true` and include `"none"` in `token_endpoint_auth_methods_supported`. | Both advertised, no registration endpoint. The listing's auth type is `oauth_cimd` |
| Callback | "register exactly this redirect URI: `https://claude.ai/api/mcp/auth_callback`" ([authentication](https://claude.com/docs/connectors/building/authentication)) | Must be listed in the client metadata document; only `claude.ai` and `chatgpt.com` clients are accepted (code: `internal/connector/authorize.go`) |
| Claude Code | "Claude Code declares `http://localhost/callback` and `http://127.0.0.1/callback` in its Client ID Metadata Document" ([authentication](https://claude.com/docs/connectors/building/authentication)) | The server permits these loopback callbacks for Claude Code's specific client ID with PKCE. See [Claude Code](#claude-code) |
| Refresh | "Rotate refresh tokens for public-client connections"; invalid ones return `invalid_grant` ([authentication](https://claude.com/docs/connectors/building/authentication)) | Rotated on each use; reusing a still-tracked token at least 60 seconds after rotation revokes the connector; `invalid_grant` (also reported live in the original check) |
| Timeouts | "up to 10 seconds for a response from your OAuth discovery, registration, and token endpoints" ([authentication](https://claude.com/docs/connectors/building/authentication)). Refresh requests get 30 seconds | The server bounds token handling to 5 seconds; the edge relays it (code) |
| Egress | Check [connector IP ranges](https://platform.claude.com/docs/en/api/ip-addresses), [network filters](https://claude.com/docs/connectors/building/troubleshooting) and [Origin handling](https://claude.com/docs/connectors/building/testing) | The server's MCP handler skips the `Origin` check. Verify proxy and edge settings separately |
| Tool names | "Tool names must be 64 characters or fewer." ([checklist](https://claude.com/docs/connectors/building/review-criteria)) | Longest is 32: `cloudfield_decide_assistant_card` |
| Tool hints | "Every tool must include a `title` and the applicable hint: `readOnlyHint: true` for read-only tools, and `destructiveHint: true` for tools that modify or delete data." ([checklist](https://claude.com/docs/connectors/building/review-criteria)) | Every tool has a title and all three hints; `TestConnectorToolList` checks them. Some writes lack a true destructive hint. Resolve this before submission ([Tool hints](chatgpt-plugin.md#tool-hints)) |
| No catch-all | "Don't ship a catch-all `api_request` tool with a `method` parameter." ([checklist](https://claude.com/docs/connectors/building/review-criteria)) | Named tools, including grouped lifecycle actions |
| Errors | "generic errors such as "Internal Server Error" or "Bad Request" with no detail fail review" ([checklist](https://claude.com/docs/connectors/building/review-criteria)) | Check tool-specific errors and validation responses ([connectors.md](../docs/connectors.md#troubleshooting)) |
| No conversation data | "Don't query Claude's memory, chat history, conversation summaries, or user files" ([checklist](https://claude.com/docs/connectors/building/review-criteria)) | No tool asks for them (code) |
| Result size | "~150,000 characters" on claude.ai and Desktop ([building](https://claude.com/docs/connectors/building)) | Test large results. Limits vary by tool ([connectors.md](../docs/connectors.md#what-it-can-do)) |
| Privacy policy | The listing materials include a "privacy policy URL", entered in the Listing step ([submission](https://claude.com/docs/connectors/building/submission)) | [Connector privacy policy](https://cloudfield.ai/connectors-policy#privacy) |
| Public docs | "required by your publish date. A blog post or help-center article is sufficient" ([checklist](https://claude.com/docs/connectors/building/review-criteria)) | [connectors.md](../docs/connectors.md) on GitHub |
| Test account | Prepare a populated test account for Verified review ([checklist](https://claude.com/docs/connectors/building/review-criteria)) | Verify deployment of the edge's reviewer account; see [Reviewer account](#reviewer-account) |
| Try it first | "Exercise every tool through the MCP Inspector and as a custom connector in Claude before you submit." ([checklist](https://claude.com/docs/connectors/building/review-criteria)) | Compare the portal's either-client confirmation. See [Test before submitting](#test-before-submitting) |

## The listing

`packaging/claude-connector/listing.json` supplies listing fields for the
[submission flow](https://claude.com/docs/connectors/building/submission).
Check prerequisites and sample prompts against the target release.

| Field | Portal step | Limit or rule |
| --- | --- | --- |
| `server_url` | 1. Connection | **Universal URL**: "every user connects to the same URL". Must equal the ChatGPT plugin's URL |
| `auth_type`, `callback_url` | 6. Authentication | `oauth_cimd`: OAuth sign-in with no client ID or secret entered, since Claude identifies itself with its client metadata document. `callback_url` is the redirect Claude uses; nothing to enter |
| `name`, `one_liner`, `description` | 3. Listing | "server name up to 100 characters, one-liner up to 200 characters, description up to 2,000 characters" |
| `categories` | 3. Listing | "one to five categories". Pick the closest to `Developer tools` in the portal |
| `documentation_url`, `privacy_policy_url`, `terms_of_service_url`, `support_contact` | 3. Listing | Local checks expect HTTPS URLs. Terms are optional and support may be an email |
| `icon` | 3. Listing | Reuses `web/public/icons/icon-512.png`. The build checks for a square PNG |
| `slug` | 3. Listing | "The slug is permanent once published." Confirm the published URL in the portal |
| `use_cases`, `prerequisites`, `access` | 4. Use cases | Use cases, "what users need before they can connect", and whether it "reads data, writes data, or both". The policy asks for "at least three working examples" |
| `example_prompts` | 4. Use cases | Local check requires at least three |
| `company` | 5. Company | "Company name and website, plus a primary contact" |
| `data_handling` | 7. Data handling | API ownership, personal health data, sponsored content. The directory accepts no connector that moves money or generates images, audio or video with AI (check design-tool exceptions) |
| `compliance_acknowledgments` | 9. Compliance | "Seven policy acknowledgments ... All seven are required." The owner accepts each in the portal; the file only lists them |

Step 2, Tools, syncs from the server. Step 8, Test & launch, confirms
testing. Keep [reviewer access](#reviewer-account) out of the package
and the portal. Before submitting, check the policy fields and obtain
the owner's approval for the listing and disclosures. The
[connector policy](https://cloudfield.ai/connectors-policy) supplements
Cloudfield's [terms](https://cloudfield.ai/terms), [privacy policy](https://cloudfield.ai/privacy)
and [acceptable use policy](https://cloudfield.ai/acceptable-use).

Stage the fields with `jq` installed.

```sh
make claude-connector    # writes dist/cloudfield-claude-connector/listing.json and icon.png
```

`scripts/claude-connector.sh` checks selected field lengths, categories, URLs and
the seven acknowledgment names. It rejects credential-like keys and
the package directory as output. Check values manually for secrets and
resolve any `PLACEHOLDER:` warnings.
`make test-scripts` runs `scripts/claude-connector-test.sh`, which
checks the shipped listing passes and broken ones are refused. The portal is a form, so
copy the applicable fields by hand.

## Claude Code

Claude Code connects with its own client,
`https://claude.ai/oauth/claude-code-client-metadata`, whose documented loopback redirects
are `http://localhost/callback` and `http://127.0.0.1/callback` with any
port. The server permits these callbacks only for this client ID with PKCE.
Other clients must use a listed HTTPS redirect on their own accepted host.
See [Claude Code setup](../docs/connectors.md#claude-code) and the
[remote client requirements](../docs/connectors.md#client-compatibility).
Check the hosted connector policy for each client before publication.

## Test before submitting

Test on the real Claude client as a
[custom connector](https://claude.com/docs/connectors/building/testing).

**In Claude.** As a maintainer on the demo server:

1. Add `https://edge.cloudfield.ai/mcp` as a custom connector in Claude.
   On Team or Enterprise, have an Owner add it for the organization.
2. **Connect**, sign in at the edge and pick the demo server. Read is always
   included. Check that **Launch and message** (`write`) and **Stop and
   approve** (`control`) both start unchecked. The latter also permits timed approvals, pushing
   session branches and opening and merging pull requests. For the full tool
   test, check both and select **Allow**.
3. Check the connection and tool permissions. A new grant with both boxes
   checked shows 37 tools. Older grants may lack timed approvals, branch
   pushes or both. [Reconnect](../docs/connectors.md#scopes) to grant those
   permissions. Check the client's confirmation settings.
4. Run each [example prompt](#the-listing) and exercise every tool.
   Use `cfd mcp` to find the connector and `cfd mcp revoke <id>` to revoke it.

**MCP Inspector.** The default client allowlist excludes Inspector's own
OAuth client. Do not impersonate Claude or pass bearer tokens on the
command line. The checklist asks for both clients while the submission
guide allows either. Resolve authenticated Inspector testing before
claiming both. Check discovery without a token.

```sh
url=https://edge.cloudfield.ai/mcp
curl -si -X POST "$url" -H 'content-type: application/json' -d '{}' | grep -iE '^HTTP/|^www-authenticate'
curl -s https://edge.cloudfield.ai/.well-known/oauth-protected-resource/mcp
curl -s https://edge.cloudfield.ai/.well-known/oauth-authorization-server/mcp
```

For the last check, `TestConnectorEndToEnd` in
`internal/connector/connector_test.go` reuses a rotated token before
and after the grace period. It checks that the new access token stops
working after late reuse. It does not check the CLI listing.

Checklist:

- [ ] Unauthenticated `POST /mcp` answers 401 with `resource_metadata`.
- [ ] Both metadata documents match the
  [requirements](#requirements-and-where-cloudfield-stands).
- [ ] `tools/list` returns every tool with a `title` and `readOnlyHint`,
      `destructiveHint` and `openWorldHint`.
- [ ] Each read tool returns a result with no generic error.
- [ ] Each write and control tool, called on a throwaway demo session, does what
      its description says.
- [ ] `cfd mcp revoke <id>` on a second connector makes its next call
      answer 401.
- [ ] In a controlled test, reusing an unexpired rotated token after the
      60-second grace period returns `invalid_grant`. Check separately
      that `cfd mcp` no longer lists the connector.

## Reviewer account

Community review requires no test account. For Verified review,
prepare a populated demo server with sample data and step-by-step
[setup instructions](https://claude.com/docs/connectors/building/testing).
A reviewer requests access by email. Confirm the request came from
Anthropic and matches your submission before sharing review access.
Never put credentials in the portal.

Use the [edge reviewer account](chatgpt-plugin.md#reviewer-setup).
GitHub can challenge a new device. An edge has one reviewer account.
Avoid overlapping reviews. Revoke previous access and set a fresh
password for each review.

## Submit in the portal

Check [submission eligibility](https://claude.com/docs/directory/publish#confirm-you-can-submit-to-the-directory).
Pro, Max and Ultra users can submit. Team and Enterprise require an Owner.
On Enterprise an Owner can also delegate **Directory** via a custom role.
Follow the [submission steps](https://claude.com/docs/connectors/building/submission).

At [claude.ai/directory/manage](https://claude.ai/directory/manage), select
**Submit new**, choose **MCP connector**, and fill the steps from
`dist/cloudfield-claude-connector/listing.json`:

1. **Connection**: paste `server_url`. Leave **Users connect to different
   URLs** unselected: Cloudfield is a **Universal URL** listing.
2. **Tools**: check all tools synced with titles and annotations.
3. **Listing**: copy the listing fields and upload `icon.png`.
4. **Use cases**: copy `use_cases`, `prerequisites`, `access` and
   `example_prompts`.
5. **Company**: confirm `company` with the owner before copying.
6. **Authentication**: under **Authentication requirement** choose
   **Always required**; under **Authentication methods** use the **OAuth
   sign-in** card (**Add OAuth sign-in** if there is none). Do not choose
   **Anthropic-held client credentials** or enter a client ID or secret:
   Claude identifies itself with its client metadata document (CIMD).
7. **Data handling**: copy `data_handling`.
8. **Test & launch**: confirm you ran every tool. Omit credentials.
9. **Compliance**: accept the seven acknowledgments.
10. **Review and submit**: read the quality warnings, then submit.

Check [status](https://claude.com/docs/directory/submission-status) after
the automated scan. Address any requested changes. After approval select
**Publish** and check for **Published**. For escalations, contact
`mcp-review@anthropic.com`.

Renaming a published listing "requires re-review"
([managing](https://claude.com/docs/connectors/building/managing-your-listing)),
and the policy requires telling Anthropic about "material changes" to tools,
data practices or endpoints.

## External prerequisites

The original deployment notes concern the previous edge address on 2026-10-26.
Verify deployment, submission and approval separately for the target URL.

- Check universal `/mcp` with CIMD, S256 and `iss` (#554), and browser-bound
  form sign-in (#590).
- Verify the demo server denies a merge with only `write` granted.
- Check the staged listing, [privacy policy](https://cloudfield.ai/connectors-policy#privacy)
  and [terms](https://cloudfield.ai/connectors-policy).
- Check sample data and reviewer access
  (`cloudfield-edge serve --reviewer-account-file <file>`).
- Test Claude Code loopback redirects and the live path from claude.ai.
- Obtain owner approval for all seven acknowledgments.
