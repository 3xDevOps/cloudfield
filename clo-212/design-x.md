# Connections for the Assistant

One member signs in to a remote MCP server. Their Assistant can look up a ticket, show exactly what it would send, file it, launch work from it and report back. A second member can use a different account. A second connection can be a wiki with completely different tools. Neither requires vendor code.

This is the design for X in [plan v2](https://github.com/3xDevOps/cloudfield/blob/848b27f7d514b61665d1598ad45d4398f4945905/clo-212/plan-v2.md) A, C, H and I. The client choice follows [spike c](https://github.com/3xDevOps/cloudfield/blob/f25420b5057bc7728a65da69e05103b4f2023b34/clo-212/spikes/c.md). W references are contracts in the [Wake design](https://github.com/3xDevOps/cloudfield/blob/7f2d97827b2fa362e20c8ba72a82f0e1d166a53c/clo-212/design-w.md) §§1–3, W-09 and W-17. Source references use `2fdecb1e1`. Paths without line numbers name planned work. Counts include tests and guides and are estimates.

## Decisions and order

- X belongs to the built-in Assistant. A server super admin approves destinations and reviews tools. Members choose their own sign-ins. Workspace admins may map reviewed tools to tracker actions. Only the member on a signed-in device may expand what runs for them. For configuration and sign-in, accept either a live device or the verified tailnet dashboard with its tab binding. A session, inbound connector or model never configures X.
- One static tool vocabulary, with remote definitions fetched on demand. All connection results take the context to `outside`. All free-form arguments sent to a service have audience `outward`, including searches. The server checks the audience before sending, then records the source before returning data. W-17's stored context and gate must be active for X.
- A pin names a definition. Review binds that pin to a classification. Sign-in binds one member to one destination generation. Permission binds those facts to a workspace and grant version. These checks compose. Passing one never substitutes for another.
- Every stop gets a durable, immediately pushed item with the next safe action. A tap opens sign-in, review or the relevant limit. A tap cannot give consent at another service, raise an operator cap or imply a second write. Unrelated work proceeds.
- One release branch and draft pull request. Merge with `assistant-connections` off. A separate change may turn it on after proof. Server preparation, page rendering, authority checks and notification delivery all respect the switch.

| Start | Independent files and integration order |
| --- | --- |
| After design review | Five builders start X-01, X-02, X-03, X-04 and X-10 against the contracts below. X-01 owns SDK and fake servers. X-02 owns the catalog, its migration and member lifecycle table rules. X-03 owns authentication, gateway identity and HTTP transport. X-04 owns service wiring, configuration handlers, pages and guide, including the X-10 instructions. X-10 owns container code. Integrate 01 → 02 → 03, 10 and 04. Attach settings registration after S6 and S7. |
| After both W merges | X-05 → X-06 → X-07 on the Assistant path. X-08 runs in parallel on the event path. X-05 owns the common attention service. Wire consumers using separate files. |
| After C1 | X-09 on S2, with X-06 for the final execution check. Reconcile C1's carried sets and M's decision surfaces against the merged contracts. |
| Final | X-11 exercises all paths with X-12's option in a private configuration. Land the default-off wiring and consolidated migration last. |

Each part is a contiguous commit range. Start with failing tests for every filter, refusal and authority record. A fresh Opus reviewer reads each range. A fresh Astra reviewer also reads each high-risk range (02–10 and 12, including 08 for delivery). Review behavior fixes against their tests. Review the whole release, dark desktop and phone pictures, then run the separate security pass. Use focused local suites and the final head's CI and merge queue. Keep the shared gate and table ownership in plan H.4. Use provisional append-only migrations per part locally, then combine X's SQL against the final migration count (`internal/store/migrate.go:16–19`) before publishing that history. Advance published branches by fast-forward only.

Estimated 17,400 lines, including 8,200 in wave 1. The largest allocations cover the two browser return paths, credential lifecycle, Settings, tracker mapping, recovery and delivery tests.

## X-01 · MCP client and local servers

**Wave 1, 950 lines.** One builder can start immediately. About 330 lines for the client and descriptors, 370 for the reusable fakes and 250 for client tests. X-02 can use the descriptor fields below in parallel. X-03 and X-10 supply transports. X-05 and X-06 own authorization and execution.

**Files and contract.** Use `github.com/modelcontextprotocol/go-sdk` v1.7.0 (`go.mod:27`). Follow the client and tool-call pattern in `internal/assistant/eval/scenario_test.go:83-95` and the transport setup in `internal/edge/edgetest/connector_test.go:305-313`.

- `internal/connection/client.go` opens an SDK client over a supplied `mcp.Transport`. A session exposes `List(ctx)`, `Call(ctx, name, arguments)` and `Close()`. A call accepts an exact tool name from this list and a JSON object. It returns text blocks, structured JSON and an explicit outcome. Keep the stage, status code, whether dispatch began and the bounded transport cause separate from outside text. Never fetch resource links, render returned HTML or automatically answer a request for more input.
- `internal/connection/tool.go` projects `Tool{Name, Title, Description, InputSchema, OutputSchema, Annotations, Pin}`. Hash the deterministic JSON encoding of the six named fields before `Pin` with SHA-256. Keep schema object keys sorted and preserve array order. Exclude icons, protocol metadata and the order of tools. A hint is descriptive only. All remote fields, including errors, are outside text.
- `internal/connection/connectiontest/{tracker,oauth}.go` supplies local TLS handlers for tests and the private proof. Support JSON and SSE responses, negotiation with and without initialization, pages, per-account lists, descriptor edits, large and delayed replies, a counted write followed by a lost reply, and an independent catalog with different tools. The tracker offers `search_issues`, `create_issue`, `comment` and `set_status`. The sign-in fake supplies metadata, registration, code exchange with S256 and resource checks, rotating refresh and recorded counts per synthetic account. Keep all login material in test memory or temporary directories. Record operations and synthetic account ids only.
- `internal/connection/client_test.go` runs both local servers using a test-owned transport. Production code accepts no address exception for tests.

**Checks.** Open a fresh session for each list, preview and execution. Re-list through that session before a call. Scope the SDK list cache to this operation (`go-sdk@v1.7.0/mcp/client.go:1256-1272`). Close on every exit. Set empty client capabilities, omit sampling and elicitation handlers, and discard remote logs (`go-sdk@v1.7.0/mcp/client.go:86-149`). For HTTP set `DisableStandaloneSSE: true` and `MaxRetries: -1` (`go-sdk@v1.7.0/mcp/streamable.go:1933-1958`). Require the guarded client from X-03. Use a transport without an SDK OAuth handler for a write. Send once, including on HTTP 401 and 403. X-03 can refresh for the next attempt. X-06 decides whether the first outcome is known.

Follow cursors until empty under one deadline. Accept at most 32 pages, 1,024 tools and 4 MiB of encoded descriptors per complete list, with X-03's per-response bound. Reject a repeated cursor, duplicate name, missing input schema or incomplete page set as a whole. Stop on cancellation, a limit, additional input requested or a transport error. Return the typed reason immediately to the caller. X-04 shows a direct settings error. X-05 and X-06 route every stopped Assistant operation to the person, including a stopped list.

**Named tests.** `TestConnectionListsJSONAndSSEAcrossProtocols`, `TestConnectionAccountsAndCatalogsStaySeparate`, `TestConnectionPinCoversReviewedFields`, `TestConnectionListAllOrError` (cursor, duplicate, interrupted page and each bound), `TestConnectionPreviewAndExecutionEachListFresh` (positive cache lifetime), `TestConnectionClientOffersOnlyToolRequests`, `TestConnectionCallReportsLimitAndDeadline` (also check the next operation succeeds), `TestConnectionWriteSendsOnce` (challenge and lost reply). At the X-05 boundary, `TestConnectionStoppedListPushesRecovery` follows the error into the owner's item and push.

## X-02 · Catalog and tool review

**Wave 1, 1,300 lines.** About 210 for shapes and migration, 570 for transactions and 520 for tests. One builder owns the schema and store. Pin the X-01 projection first. Use synthetic projections until the client is available. X-03, X-04 and X-10 can build against these contracts at once.

**Files.** Add `internal/domain/connection.go`, `internal/store/connection.go` and `internal/store/connection_test.go`. Append provisional SQL to `internal/store/migrate.go` under the positional migration rule (`internal/store/migrate.go:16-19`). Add member cleanup to `internal/store/merge_rows.go:71-80` and classify the columns in `internal/store/merge_test.go:15-25,132-180`. Use `newID` (`internal/store/id.go:16-28`) for the connection id. Scope a connection to the server. The member's own sign-in determines which tools the person can see.

| Table | Keys and values |
|---|---|
| `connections` | `id` primary key, positive `generation`, label, transport (http or stdio), endpoint or X-10 runner reference, auth_kind (oauth, bearer or none), oauth_mode (registered or dynamic for OAuth), digest of the approved non-secret OAuth configuration, disabled, updated_at. Store only non-secret configuration. |
| `connection_members` | Primary key (connection_id, member_id), generation, sign-in epoch, state (active or needs_signin, absent row means disconnected), list_revision, listed_at. Reference the connection and member with cascading deletes. A new sign-in gets a fresh opaque epoch. Rotation retains it. |
| `connection_tools` | Primary key (connection_id, member_id, name), cascading reference to the member's connection row, pin, tool_revision. Persist the current complete list of names and hashes. Load the descriptor itself from the caller's live list for display and review. |
| `connection_reviews` | Primary key (connection_id, name, pin), generation, monotonically increasing review_revision, class (read or write), reviewed_by, reviewed_at. Preserve the reviewer id as history. Cascade on connection deletion. |
| `connection_review_requests` | A consenting member shares one exact server-fetched descriptor with eligible super admins. Store request ID, member, connection, generation, epoch, name, tool revision, pin, bounded descriptor and expiry. One live request per member and target. |

**Server checks, tested first.**

1. Require X-04's live person identity for management. For every global edit and review require a nonempty actor and call `requireSuperAdmin` inside the transaction (`internal/store/member_role.go:80-96`, `internal/store/run_limits.go:34-42`). Record authority changes through `addAudit` in the same transaction (`internal/store/audit.go:99-120`, `internal/store/delegate_grant.go:316`). Use only actor, method, server-generated target and revision, decision and time. Use the authenticated member for every personal read and write. Require an approved, unmerged member and an enabled connection of the expected generation for use. Always permit the person to sign out. Never take a member id, class, pin or issuer from model text as proof.
2. Compare the expected generation on update. Changing the label, endpoint, transport, runner, sign-in configuration or disabled state advances the generation, invalidates member states and reviews, and triggers X-03 cleanup. Re-enabling requires fresh sign-in and review. Reject mismatched transport and auth fields. Sign-out deletes the member's connection state and tool rows. A merge deletes the absorbed member's state in the merge transaction. Deleting a member cascades from `members` (`internal/store/sqlite.go:845-870`). Keep credential material in X-03 files only.
3. Fetch outside transactions. Replace the member's list atomically on matching generation, epoch and prior list revision. Serialize refreshes per member and connection or reject a stale completion. Keep the tool revision for unchanged pins, assign a fresh revision on addition or change and remove absent rows. A failed refresh cannot authorize use from a previous list. Only the member sees their list. They can share a specific definition for review under X-04.
4. Treat a new or changed pin as **write, awaiting review**. Hold it until an explicit review of that pin. A super admin uses their own fresh list or a current, explicitly shared server snapshot and submits (id, generation, name, pin, expected review_revision, class). Check the exact descriptor against that source and compare the current review revision in the write transaction. Bind approvals to (connection, name, pin) so different accounts and rolling versions can coexist. On a review request, compare the server-derived descriptor hash, membership, epoch, generation, tool revision, consent and expiry in the transaction. Remove pending text after review, withdrawal, supersession, sign-out, generation change, member removal or absorption, or 24 hours, whichever comes first. Reject stale approvals. Start at zero for no review. Increment on every review. Apply the choice only to matching pins across members. A changed tool leaves unrelated approvals intact.
5. Return a server-owned target (member, connection id, generation, sign-in epoch, name, tool_revision, pin, review_revision, class). Compare the whole target at dispatch against a fresh list and current state. X-06 binds the same tuple to a card. A mismatch ends the attempt with a typed reason and a direct action for the person. An admin review never resumes an old call. Keep network activity outside SQLite transactions.

**Named tests.** `TestConnectionMigrationFromPreviousVersion`, `TestConnectionEditRequiresCurrentSuperAdmin` (including empty actor and demotion), `TestConnectionCatalogListsOnlyMyTools`, `TestConnectionReviewBindsExactDescriptor` (new, changed, misleading hint and unrelated tool), `TestConnectionReviewPerAccountAndRollingPins`, `TestConnectionReviewWithoutReviewerAccount`, `TestConnectionReviewSnapshotLifetime`, `TestConnectionReviewComparesRevision`, `TestConnectionAuthorityAndAuditCommitTogether`, `TestConnectionListPublishesOneCompleteVersion`, `TestConnectionTargetChangesOnRemovalAndReturn`, `TestConnectionGenerationAndSignInFenceCalls`, `TestConnectionMemberRemovalAndMergeDropAccess`, `TestMergeClassifiesEveryMemberColumn`. At X-05 and X-06, `TestConnectionReviewNeededPushesOwner` and `TestConnectionChangedTargetEndsCardAndPushesOwner` check immediate delivery and the link to recovery.

## X-03 · Sign in to one connection

**Order and size.** High, about 2,850 lines including 1,000 of tests. One
builder owns the HTTP transport, credential files, OAuth and browser return.
Join against X-01's fake servers and X-02's
member state. X-04 owns the Settings views and the audit projection. X-05
and X-06 consume the authenticated transport.

**Files and contracts.** Add `internal/connection/{transport,credentials,oauth}.go`,
`internal/{protocol,sshd,localgw,servergw}/connection_signin.go` and sibling
tests. Extend `internal/localgw/{local,localgw}.go` for callback lifecycle and
`internal/servergw/{servergw,backend}.go` for trusted dashboard requests. Register the control methods from their file
(`internal/sshd/control.go:300-344,351-361`). Use the gateway's local verbs
(`internal/localgw/local.go:26-29,187-214`) and tailnet HTTPS identity
(`internal/servergw/listen.go:28-57`, `internal/servergw/servergw.go:99-128`).
Add cleanup next to the per-member cleanup in
`internal/sshd/admin.go:251-265` and `internal/sshd/merge.go:374-385`.
Cover the storage, export and browser rules in `docs/privacy.md` and
`docs/security.md`.

| Request | Input and response |
|---|---|
| `connection.signin.start` | Connection id, expected generation and epoch, local callback port if applicable. Return mode, state, authorization URL, opaque finish handle and expiry. For `none`, explicit Connect activates only this member. |
| `connection.signin.finish` | Handle and local result (state, code, optional issuer) or handle alone for HTTPS. Return pending or the member’s connection status. |
| `connection.signin.cancel` | Handle. End just that attempt. |
| `connection.signin.token` | Connection id, expected generation and epoch, one write-only bearer value. Return status. |
| `connection.signout` | Connection id and expected epoch. End the local sign-in, cancel pending attempts and close transports. Return status. |

Use the person-only guard at start and completion. Take the member and
device from the authenticated request. Accept an active, owned edge device
or a verified HTTPS tailnet dashboard request. In the latter case, pass
the caller identity and peer address verified by the gateway into the
in-process call (`internal/servergw/backend.go:13-20`). Use a typed context
value for X. A generic Local call carries no X authority. On first catalog
read mint an opaque, expiring tab handle bound to the verified member,
peer address and configured dashboard origin. Require it in memory on
HTTPS mutations and revalidate the original identity. Only active devices
can broaden write permission. Edge device and connector identities are
distinct inputs (`internal/sshd/edge.go:27-56`). Bind local mutations to the dialog's
`gateway_link` and apply the gateway's single-send rule to sign-in, sign-out,
add, update, review and refresh
(`internal/localgw/backend.go:454-485,519-523,560-563`). Check access,
release, generation, expected epoch and enabled state again at activation.
Allow a member to remove their own saved sign-in even when the connection
is disabled. Scope every state transition to its original owner.

**Network boundary.** Use the SDK and OAuth dependency at
`go.mod:27,39`. Supply an explicit HTTP client for every request through
discovery, registration, exchange, refresh, listing, calls and session close.
Use the public-address check at actual dial time
(`internal/push/webpush.go:280-305`) with the local-interface and special
address checks from `internal/egress/proxy.go:485-507`. Put the connection
policy in a new file. Require HTTPS with valid name and certificate,
unambiguous absolute URLs, direct connections, bounded headers, body and
wall time. Reject credentials in URLs, fragments, zones, secret-bearing
configuration URLs and redirects. Validate every resolved peer used for a
dial, including IPv4-mapped addresses. Exclude local, private, shared,
link-local, documentation, translation, reserved and other nonpublic ranges.
Check the authorization URL before handing it to the browser. A browser
visit is the person's own navigation. All automated requests stay on the
server. Limit each decoded response to 1 MiB, and the full operation to 30 seconds
including paging and refresh. The browser step has a separate expiry. Local TLS fakes use test-only dial and CA injection.

**Sign-in.**

1. A super admin selects `none`, `bearer`, or `oauth`. For OAuth discover
   protected resource metadata by challenge or well-known location, verify
   the exact resource and select an advertised issuer. Use RFC 8414 or OIDC
   discovery. Require exact issuer agreement and explicit S256. Use
   `oauthex.GetProtectedResourceMetadata`, `auth.GetAuthServerMetadata` and
   `oauthex.RegisterClient` (SDK v1.7.0
   `oauthex/resource_meta.go:124-147`, `auth/shared.go:23-37`,
   `oauthex/dcr.go:179-196`). Pin the admin-approved issuer, authorization,
   token and registration endpoints, client mode and requested scopes to
   the configuration generation. A change requires new approval and sign-in.
   A pre-registered client's secret goes only to its pinned token endpoint.
   Alternatively register a public client dynamically for the exact return
   URI, native on loopback or web on HTTPS. Key registration by connection,
   generation, issuer and callback. For loopback, register once with
   any-port support and key by host and path. Keep the exact port for
   each authorization and exchange. Require the operator to select native
   any-port support in the preview for a pre-registered local client.
   Show the fixed HTTPS callback for exact-match clients. For dynamic
   loopback clients reuse a stable listener port across attempts where
   possible. Bound registration to one active record per binding, serialize
   creation and surface refusal with the fixed HTTPS alternative.
   Test `TestConnectionLoopbackCallbackStableAcrossAttempts`.
2. Generate three independent values on the server, a 32-byte random
   state, single-use finish handle and PKCE verifier. Keep only the handle hash in
   the pending map alongside state, verifier, issuer, resource, callback,
   client reference, scopes, member, device, connection, generation, epoch
   and a ten-minute expiry. One live attempt per member and connection.
   Replace it on restart of sign-in. Validate the attempt again at activation
   so a cancellation, including sign-out during exchange, wins over a late
   result. Send S256 and `resource` at authorization,
   the verifier and same `resource` at exchange, and `resource` at refresh.
3. For a local gateway, authorized `POST /local/v1/connection.signin.listen`
   returns a random pickup handle and bound ephemeral port. Construct the
   exact return URI `http://127.0.0.1:<port>/connection/callback` on the
   server from the numeric port alone. Use `.collect` to arm the listener
   with the server's state before opening the browser. This dedicated listener accepts only one matching GET,
   checks exact Host, path, state and bounded single-valued fields, and
   serves a constant completion page. Authorized
   `POST /local/v1/connection.signin.collect` polls by handle, consumes the
   result once or cancels it. Expiry, link change and gateway close discard
   the listener and result. For the HTTPS dashboard, construct the return URI from the
   server's own active dashboard origin (`internal/sshd/handlers.go:29-38`)
   and fixed `/connection/callback` path. Use an authenticated HTTPS return endpoint.
   Reject every caller-supplied callback URL. Validate the exact origin,
   peer, authenticated member, pending state and bounded response fields.
   Accept a single result into the pending attempt in memory. Serve a
   constant page that clears the query. The original tab polls finish with
   its separate handle and verified identity, including after the app
   returns to the foreground. Only that tab can authorize exchange.
   Test `TestConnectionSignInReturnOutsideInitiatingBrowser` with separate
   WebView and browser storage, plus a phone flow with the app suspended. Both returns
   use no-store, no-referrer and a restrictive content policy. The return
   pages perform no sign-in RPC. Only the original signed-in UI can finish.
4. Atomically consume the matching attempt before exchange. Compare a
   supplied `iss` exactly and require it when advertised. Use the recorded
   token endpoint, client authentication method, resource and callback.
   Accept only a valid bearer response within the requested scopes. Reject
   duplicate fields, an error mixed with a code, or a changed binding. Probe
   with a bounded authenticated list before committing a new sign-in.
   For a pasted bearer, validate the header value and send it only to the
   configured MCP endpoint. For every mode, use the signing-in member's
   own catalog and pin checks.

**Credentials and rotation.** X-02 stores `active` or `needs_signin` and an opaque epoch.
A missing row means signed out. Pending attempts stay in server memory. Use private
`0700` directories beneath `<data-dir>/connections/`, files `0600`, with
server-generated path components. Persist a registration record
`{issuer,resource,client_id,client_secret?,token_endpoint,auth_method,redirect_uri}`
and separate per-member records
`{member,connection,generation,epoch,registration?,access,refresh?,expiry?,scope}`.
Use an immutable path per epoch and atomic replacement for refresh
(`internal/selfupdate/statefile.go:10-37`). Durably write a new file before
activating its epoch by compare-and-set. Only the live row can select a
file. Invalidate the row first on sign-out or removal. Delete superseded
files on replacement, disable, configuration change, removal or absorption
of a member. Reconcile unused files on startup, including interrupted
changes, and report cleanup errors. Exclude these credentials from
`cfd export --logins`, sessions and Assistant homes. Project only validated
IDs, HTTP status, bounded known OAuth error codes and the failing operation
into errors and audit. Keep codes, tokens, verifiers, secret-bearing URLs,
raw response errors and known credential echoes out of every result,
schema, log, card, transcript and notification.

Serialize refresh by member and connection with a cancellable lock
(`internal/ctxlock/ctxlock.go:14-39`) and admit one service owner of the
credential directory. On expiry or HTTP 401, reread the epoch and compare
the failed token with the saved one. Reuse a replacement or refresh once
and atomically persist the rotation before releasing waiters. Serialize
registration separately. Cancel on revocation and recheck current state
before publishing or using a token. For a lost rotation or invalid grant,
mark sign-in needed and close the session. A 403 ends the request at its
current scope. Use the SDK OAuth handler only for discovery and reads, declining
403 and allowing at most one 401 refresh (SDK v1.7.0 `auth/client.go:14-39`,
`mcp/streamable.go:2276-2303`). Refresh before a write if needed.
Write transports omit the SDK OAuth handler. A sent write gets exactly one attempt, including across authorization
changes. X-06 settles the outcome.

**Tests first.** Each case uses made-up logins and local fakes.

- `TestConnectionPublicTLSOnEveryRequest` covers each endpoint, changing
  DNS answers, mapped and special ranges, redirect responses, proxy
  settings, certificate errors, compressed responses and deadlines.
- `TestConnectionOAuthDiscoveryAndRegistration` covers both metadata
  mechanisms, both client modes, S256, issuer, resource and scope binding.
  `TestConnectionClientSecretBoundToGenerationAndIssuer` verifies exactly
  which fake receives each credential.
- `TestConnectionReturnToOriginalDeviceOnce` covers both gateways, simultaneous
  returns, altered state, issuer presence, revocation, relink, cancellation,
  timeout and restart. `TestConnectionCallbackUsesConfiguredOriginOrLoopback`
  checks exact redirect URIs. `TestConnectionDashboardIdentityAndTab` checks
  gateway, tab, person, lease and device owner, including generic Local. `TestConnectionSignInSingleSend` counts gateway calls.
- `TestConnectionSecretLifecycle` checks permissions, two members, two
  connections, epoch replacement, interrupted writes, cleanup on delete and
  merge, restart and export. `TestConnectionCredentialEchoStaysPrivate`
  checks status, catalog, errors, logs, cards, events, audit and model input.
- `TestConnectionEightCallersOneRotation`, `TestConnectionRefreshRespectsSignOut`,
  `TestConnectionRotationRecovery`, `TestConnectionWriteSingleSendOnAuthResponse`
  assert exact request counts and the winning epoch under the race detector.
- `TestConnectionSignInExpiryShowsRetry` ends local and server waits on
  denial, cancel, timeout, link change and restart. `TestConnectionReauthPushOpensSignIn`
  and `TestConnectionAuthRefusalPushOpensDetails` require a durable item and
  immediate push for affected Assistant work, including expired credentials,
  refresh timeout, rejected scopes and interrupted rotation. One tap opens
  the matching action. End the blocked call and leave unrelated work running.

## X-04 · Settings and the guide

**Order and size.** Wave 1, high, about 2,050 lines including 750 for checks and guides.
The API and dashboard builders work separately against the wire shapes below.
Use X-02 for the catalog and X-03 for credential changes. Build the pages
with fixtures first. Wire the settings registry and client after S7 and S6.
X-07 and X-09 add their own components to the detail view.

**Files.** Wire `internal/server/svc_connections.go` through
`registerService` (`internal/server/services.go:21-35,72-84`) to
`internal/sshd/services.go` (`internal/sshd/services.go:10,65`). Own the shared service dependency
fields, lifecycle and X-12 option check. Supply X-03 and X-10 with one
connection service per server. Add `internal/protocol/connection.go`, `internal/sshd/connection.go`,
`web/src/lib/connection.ts` and `web/src/routes/settings/assistant-connections.tsx`
with `connection-editor.tsx` and `connection-signin.tsx` beside it. Register
the member section and the super admin controls under Settings → Connections
(`web/src/routes/settings/registry.ts:31,54-56`,
`web/src/routes/settings/index.tsx:39,62-79`). Keep the inbound section's
name, ChatGPT and Claude, and give outgoing tools the heading Tools for
your Assistant. Reuse `SettingsSection` and `SettingRow`
(`web/src/routes/settings/layout.tsx:7-58`). Add
`docs/assistant-connections.md` beside the Assistant task
(`docs/README.md:54-57`), cross-link from `docs/connectors.md` and document
the calls in `docs/local-gateway.md`. Cover prerequisites, both roles,
sign-in, review, visibility of arguments and results, sign-out, recovery
and the operator switch. Use made-up hosts and two different example tools.

**Wire and screen.** These are dashboard RPCs. Take identity from the
authenticated connection. Use a separate projection for the Assistant in X-05.

- `connection.catalog` pages a member's rows by id. Each has
  `id, generation, label, transport, endpoint or image_id, auth_kind, oauth_mode,
  disabled, signed_in, list_revision` and review counts. Include a caller's
  opaque sign-in epoch on that person's own row only. Detail by id pages
  that member's latest complete tool list with
  `name, title, description, input_schema, output_schema, annotations, pin,
  class, tool_revision, review_revision, reviewed`. Bind cursors to caller and revision.
  A super admin sees the same personal list plus configuration fields
  needed to edit and review. Return only presence flags for stored secrets.
- `connection.preview(endpoint, oauth_mode)` requires ServerAdmin, takes no credentials and returns the exact issuer, endpoints, scopes and callback for approval. Recheck that preview on add or update. Test `TestConnectionPreviewBindsExactOAuthConfiguration`.
- `connection.add` takes label and either an HTTPS endpoint with the X-03
  authentication choices or an X-10 approved image ID. `connection.update`
  takes id, expected generation and changed fields including disabled.
  Bind OAuth approval to the exact discovery preview. A client secret goes
  directly to X-03. Show the destination, issuer and approved scope before
  consent. Confirm a change that invalidates members' sign-ins and reviews.
- `connection.refresh` takes id, generation and sign-in epoch. It reads the
  caller's own list. `connection.review` takes id, generation, name, exact
  pin, expected review revision and class. Use the reviewing
  super admin's fresh list or an explicitly shared X-02 request. Verify the
  descriptor again before committing. A reviewer needs no vendor account
  for a shared request. `connection.review.request` takes the member's
  displayed pin and expected target, re-lists as the member, shows exactly
  which definition will be shared and records explicit consent. Only an
  unchanged server-fetched definition can be shared. `connection.review.withdraw`
  ends sharing. Filter requests by current eligible super admin access.
  Notify opted-in reviewers without revealing the definition in a push.
  Require at least one such reviewer before opening a request. If none is
  available, show the member that reason and offer another connection.
  Expiry, withdrawal and decisions immediately settle or update the member's
  item. Do not resume an old call.
  Show full schema and descriptions as inert, wrapped text with the decision
  beside each tool. New or changed tools start at write and require review.
  Review applies to the exact pin across the server.
- Each row has its own visible sign-in or sign-out action, status, tools
  and refresh. Use `connection.signin.start` for OAuth or explicit
  connection without credentials, `.token` for a bearer, `.finish`,
  `.cancel`, and `connection.signout` from X-03. Keep the active attempt
  in the initiating page. Arm X-03's loopback listener with the
  server-issued state before opening the browser, or use its bound HTTPS
  callback. Poll with the original finish handle, including on foreground return. Offer a working sign-in link if a popup was blocked.
  Dispose of the listener and clear input on cancel, expiry, navigation,
  identity change or completion. Re-read authoritative status after return.
  Signing in again ends at the affected item with its next action visible.

**Server and client checks.** Gate registry, search, direct routes, queries
and methods by X-12 and deliberate Assistant use. Use the same member
eligibility predicate as X-05. A saved sign-in remains removable while
the member's Assistant is off. Show only that removal action in Assistant
settings in this state. Use X-03's person check even for catalog reads.
Combine `signInsInPerson` (`internal/sshd/signins.go:106-112`) with an
active device bound to this member (`internal/sshd/edge.go:1075-1105`)
or the trusted HTTPS gateway's explicit verified tailnet identity and
tab binding (`internal/sshd/edge.go:52-56`). Require a bound active
device to expand permissions and use Floor for personal card reviews.
Use `registerGuarded` (`internal/sshd/guard.go:90-127`) with
`ServerAdmin` for add, update and review
(`internal/permissions/permissions.go:77-79`). Recheck device, member, role,
option and revisions at commit after remote work. An outdated form fetches
fresh state and asks for a fresh decision.

For the local gateway, bind mutations to the opened link (X-03,
`internal/localgw/backend.go:454-484`). For the HTTPS gateway return a
tab handle with the initial catalog read, bind it to the verified member,
gateway origin and tailnet peer and require it for mutations. Keep it in
page memory only. Extend `web/src/lib/api.ts`'s
request and error handling (`web/src/lib/api.ts:376-385,417-431,457-479`) for RPCs and local
verbs carrying credentials. Reject redirects, keep secrets out of client
storage, dashboard links, notices and query caches, and display the exact safe error
code and server-authored detail. Extend `internal/sshd/audit.go:135-174,259-267`
to record configuration, review and sign-in changes with server-resolved
identifiers, actor, method, outcome and time. Omit request and response
fields from audit extraction for these methods. Record authority changes
with their X-02 transaction.

**Tests.** Write the role, secret and delivery tests before handlers.
`TestConnectionSettingsRequireVerifiedPersonalOrigin`,
`TestConnectionCatalogUsesOnlyCallersList`,
`TestConnectionReviewRechecksAdminAndExactDescriptor`,
`TestConnectionReviewWithoutReviewerAccount`,
`TestConnectionReviewNoReviewerOffersAlternative`,
`TestConnectionReviewRequestExpiryPushesOwner`,
`TestConnectionUpdateComparesGeneration`,
`TestConnectionAuditUsesResolvedIDsOnly` and
`TestConnectionSettingsRequireAssistantUse` cover direct RPC and screen
eligibility. Include both gateway kinds and a revoked device. In `web/src/lib/connection.test.ts` test link changes, redirects,
request failure, navigation and secret disposal. In
`web/e2e/assistant-connections.spec.ts` and its mobile variant at 360
and 430 pixels, test discovery through Settings search, two services, two
members, separate sign-ins, reclassification, and long schemas in dark mode.
`TestConnectionSignInWaitPushOpensAffectedRow` and
`TestConnectionReviewWaitPushOpensDecision` require an immediate item
and push when work is blocked, including sign-in cancellation or expiry
and waiting on super admin review. X-05 delivers these stops to the affected
member. X-04 opens the row via
`?page=settings&id=assistant-connections&entry=<opaque-id>`
(`web/src/lib/url-state.ts:33-38,53-60`), checking access and resolving
the action from current state. Offer review for a super admin or the reason
and another eligible connection for a member. Test opening each push with the action in view in one
tap, losing the browser tab, and reconnecting after restart. Resolving the
item offers a fresh attempt. A write always follows X-06.

## X-05 · List, describe, read and surface stops

**Files and interfaces.** Add `internal/ops/connection.go`, `internal/protocol/connection_tools.go`, `internal/sshd/connection_tools.go`, `internal/assistant/tools/connection.go`, X's S1 rows and S4 and S8 sections, `internal/connection/read.go`, `internal/store/connection_attention.go`, `internal/push/connection.go` and `web/src/components/assistant/connection-attention.tsx`. Registration selects by scope and tier (`internal/ops/ops.go:405–421`). Put three fixed ops in the Assistant surface only, empty inbound scope. Budget all X additions including X-07 at 1,500 bytes, measured by the name, description and compact schema metric (`internal/ops/connector_test.go:269–297`).

| Method | Inputs | Member-only result |
| --- | --- | --- |
| `connection.list` | workspace, optional connection and cursor | IDs, labels, sign-in state, reviewed tool names, pin, class and tracker roles |
| `connection.describe` | connection, tool, optional cursor | exact definition, pin, review state, tracker mapping and version |
| `connection.call` | connection, tool, object arguments, optional workspace, tracker reference and page cursor | bounded text or structured JSON, result reference, continuation or typed stop |

Use `aether_list_connections`, `aether_describe_connection_tool` and `aether_call_connection_tool`. Keep only IDs, server-defined state and counts in the standing block. Require a live Assistant listener, running member turn or named wake, enabled member and current access. Derive identity at the server (`internal/sshd/local.go:34–45,74–75`). Refuse X tools on a connector-origin turn before lookup. Apply W-17's persisted read level before accepting a connector prompt and at outward reply, including replay and concurrent reads. Withhold the reply and return a typed reason when the context cannot send outward. Scope card lookup and decision to the personal door, including the grant-specific paths (`internal/assistant/connector.go:47–87,190–201`). Keep all X results, cards and history out of connector and session projections. Test `TestConnectorTurnCannotRelayEarlierConnectionResult` and `TestConnectorCannotDecideConnectionCard`.

**Checks.** Resolve tier from the reviewed tool at the method row before dispatch, with confirmed as the conservative tier. Dispatch and confirmation references are `internal/assistant/tools/tools.go:238–276,396–428`. Treat every nested value and key chosen by a model as outward text unless the server builds the entire payload from a closed choice or a scoped reference. Apply W-17 even to a read with arguments. An outside context can look up a server-listed object by opaque reference under the applicable typed-call rules. Any outward free text below server requires X-06 review. Revalidate tier, exact pin, membership, sign-in and current list at execution. X-05 alone refuses calls requiring review until X-06 is wired. Only a reviewed read with valid arguments reaches the read client.

Use one fresh protocol session per operation on a pooled, guarded HTTP transport. Bound each operation including paging and refresh. Restrict schema resolution to the document. Check argument structure, nesting, unique keys and size before validation. Limit model pages to 8 KiB of UTF-8. A short-lived opaque cursor indexes bounded server memory keyed by member, context, generation, sign-in, pin and result. Recheck access on page reads. Expiry requires a new read, never a repeated write. Return remote text as data, render as plain text, and do not follow embedded resources. Lower both W-17 levels to outside for every result, including errors, cached pages, list and writes, before any content reaches the model. Suppress the payload if lowering fails. Serialize release of results and authorization of concurrent sends on a context.

**One immediate route for every part.** Store `connection_attention(id, member, connection, operation, kind, safe_code, target_ref, created_at, settled_at, push_state, next_attempt_at)`. One open key per affected member and blocked operation or sign-in episode. Use the existing card as the item when approval is pending. A stop and its pending delivery commit together. An interrupted in-flight operation is reconciled on startup. Expose through the member's Assistant and Needs you, with a direct link to the exact item. Push an urgent generic title, opaque ID and link on commit via `Deliver` (`internal/push/deliver.go:49–69`), independent of digest, quiet hours, an active dashboard, the next wake and the refusal breaker. Give X cards this one delivery path. Persist delivery failures, retry transient errors with bounded backoff and the same topic, show the device status and a visible notification setup action when none can receive. Keep the item until resolved. Recheck owner and status at delivery, open and resolution. A stale link shows the outcome. Never send arguments, server text, authentication material or action authority in the push.

| Stop | One visible action | Test |
| --- | --- | --- |
| Sign-in needed or pending callback expired | Sign in again at this connection | `TestSignInStopPushesBeforeReturn` |
| Refusal, changed review, disabled destination | Open the reason and the permitted fix or dismiss | `TestFirstRefusalPushesAndThreeShareOneItem` |
| Limit, timeout, capacity, remote rate limit | Open exact limit and reset time when known, narrow or resume an eligible read | `TestSpentLimitPushesWithoutQueueing` |
| Card pending, expired or interrupted | Review that card or its outcome | `TestConnectionCardHasOneImmediateDelivery` |
| No subscription, push error or restart | Open the persistent item and notification settings | `TestConnectionAttentionSurvivesRestartAndDeliveryFailure` |

No hidden operation queue. Finish the call with the true safe error code and cause. Count refusals for W's breaker, coalesce later attempts into the same item, and avoid notifying an uninvolved member. A storage failure stops dispatch and surfaces a live error and immediate best-effort push. Test `TestAttentionStoreErrorStopsAndSignals`.

**Other tests.** `TestConnectionToolsFitAssistantOnly`, `TestConnectionCallerBoundToTurn`, `TestEveryConnectionResultIsOutside`, `TestUnrecordedConnectionResultStaysPrivate`, `TestConcurrentConnectionReadAndSendOrder`, `TestSearchWordsUseOutwardGate`, `TestReadRechecksReviewAtDispatch`, `TestResultPageBelongsToOneContext`, `TestPageExpiryNeverReissuesCall`.

**Order and size.** After W-17, W-09, S1, S4, S8 and 01–04. About 1,650 lines including 700 for attention and tests. X-06 and X-08 reuse this route.

## X-06 · Review and record a write

**Files.** Add `internal/assistant/connection_card.go`, `internal/connection/write.go`, `internal/store/connection_call.go`, `internal/sshd/connection_call.go`, X's dashboard action registration and `web/src/components/assistant/connection-card.tsx`. Use the confirmation's exact parameters (`internal/protocol/assistant.go:90–109`), card row (`internal/store/assistant_cards.go:20–43`), action voucher (`internal/assistant/confirm.go:500–532`) and parked claim and recheck (`internal/assistant/card.go:611–653`).

**Shape.** A server-issued operation ID travels in the internal call and card. Freeze the X-02 target, origin, workspace, optional carried set and tracker versions, destination, canonical arguments and digest, requested action, typed reason and repeat warning. Arguments are an object with unique keys, bounded to 32 KiB and depth 32, decoded with number fidelity and validated against the pinned local schema. Reject unsupported encodings and ambiguous representations. Present the exact bytes that will be sent as escaped, selectable, wrapping JSON, with the tool, account label, destination and workspace above it. No ellipsis or missing fields. Separate model prose from facts and render control characters visibly. Keep transport credentials separate. Review on a signed-in device, never through a notification action. A changed input creates a new proposal.

Store `connection_calls(id, member, connection, generation, epoch, tool, pin, tool_revision, review_revision, args_hash, workspace, origin, card_id, grant_id, grant_version, permission_revision, state, code, created_at, finished_at)`. Unique by operation and by non-null card ID. Keep metadata and digests in the ledger. Keep exact arguments in the protected card, not in audit entries or delivery records. Include a private action subject for the member. Retain terminal metadata for 30 days, following the card interval (`internal/store/assistant_cards.go:14–16`), and keep unresolved items until acknowledged. Member deletion or absorption removes personal rows. Apply W's history lifecycle to visible text.

**Server checks, in order.**

1. Re-list for preview. Require a reviewed write or a read raised by W-17. Use the floor, class, audience, door and narrowing gates. A server-approved X-09 pass is the only autonomous write path. Until then ask on every write, including in a wake. Park and notify immediately. Never apply general auto-approval or an approval rule to X. Bind a signed-in owner's approval to the immutable operation. Expiry, denial, withdrawal or an off switch closes the wait and publishes its status.
2. Re-list at execution. Compare the full target, card, operation and argument bytes. In one store transaction recheck active device approval or current X-09 eligibility, role, ownership, tracking versions, switches, pause, budgets and duplicate key. Claim the single send by inserting `intended` before dispatch. Serialize sign-out, disable and final admission. Abort an outstanding transport on revocation. Once sent, report only the observed outcome.
3. A second request with the same operation gets status only. A new operation matching member, destination, tool and canonical arguments within the retention period shows the earlier outcome and time, even after reauthentication. Compare atomically at claim. A concurrent intent waits for no network result and gets a visible item. A fresh, explicit repeat confirmation references the previous attempt. Never automatically replay a write after refresh, redirect, transport retry, process restart, page fetch or lost reply.
4. `done` requires explicit success. `failed` requires definite refusal before execution. A lost, partial, late, oversized or ambiguous answer, a possible partial tool effect, or an unresolved intent on restart is `uncertain`. Reconcile before serving calls. Report the write state independently of returning its result to the model. If recording the final state fails, keep the intent and surface uncertainty. Link to verification at the destination with an explicit action to record the observed outcome. Always route actionable stops through X-05.

**Tests.** `TestConnectionCardMatchesWireBytes`, `TestConnectionWriteRequiresPersonalCard`, `TestConnectionCardRechecksWholeTarget`, `TestConnectionWriteClaimIsAtomic`, `TestRepeatedConnectionWriteShowsPriorOutcome`, `TestConnectionLostReplyNeverReplays`, `TestConnectionUnfinishedIntentPushesOnRestart`, `TestConnectionResultStoreFailurePushesUncertain`, `TestConnectionWaitEndsOnDenialExpiryOrOff`, `TestParkedConnectionWritePushesBeforeWakeEnds`, `connection-card.spec.ts` (dark desktop, 360 and 430, long and nested arguments, one tap to the card).

**Order and size.** After 05 and Floor, before 07 and 09. About 1,450 lines including concurrent claim, recovery and browser tests.

## X-07 · Tracker roles, ticket templates and launch

**Order and size.** High, about 2,400 lines including 850 for tests,
evaluation and the guide. After W and X-06, split into mapping and storage,
settings UI, and Assistant launch integration against the shapes below.
Keep one editor for the launch op when integrating with D. X supplies the
run reference and done-when text. C2 owns carried launch decisions and the
work strip.

**Files.** Add `internal/protocol/connection_tracker.go`,
`internal/store/connection_tracker.go` with provisional SQL and merge rules,
`internal/sshd/connection_tracker.go`,
`internal/connection/tracker.go`, `internal/assistant/ticket.go`,
`web/src/routes/settings/connection-tracker.tsx` and
`web/src/components/assistant/ticket.tsx`. Extend X-04's client,
detail page and guide, X-05's result references and X-06's card checks.
Use the Assistant launch op and guarded launch path
(`internal/ops/write.go:39-60,108-116,396-432`,
`internal/protocol/wire.go:647-701`,
`internal/sshd/guard.go:131-132`,
`internal/sshd/handlers.go:152-169,231-249,285-318`).
Keep all X tool schema bytes inside X-05's budget.

**Shapes.**

- `connection.tracker.get(workspace_id)` returns the accessible mapping.
  `connection.tracker.set(workspace_id, expected_version, mapping)` replaces it
  or clears it. `connection_trackers` holds one active mapping per workspace,
  version, connection id and generation, role bindings, ticket template,
  launch choices and updated time. Keep a monotonically increasing version
  across clear and replace. The role is optional. Other tools remain
  callable through X-05 and X-06.
- A role may have a separate binding for each reviewed account-specific
  pin. Match only the member's exact pin. A binding names a reviewed tool,
  pin, review revision, role, fixed
  argument values and typed selector paths. Search uses a read. Create,
  comment and move use writes. Bind inputs such as query, title, body,
  ticket id, comment and state to fields in the tool's JSON object.
  Map structured result fields to id, title, body and done-when by JSON
  Pointer, relative to one item in an optional result array. Accept only
  explicit field paths with distinct destinations, bounded literals
  and state choices. No code, network lookup or model-supplied field paths.
  A text-only server retains generic tools. Enable ticket actions only for
  mappings that produce the required typed fields.
- Use `templates.Placeholders` and `templates.Render` for one-pass text
  substitution (`internal/templates/render.go:26-52,68-71`). Validate
  `{{goal}}`, `{{constraints}}` and `{{done_when}}` against the approved
  slots. Keep title separate. Show a preview with sample values before
  saving. The workspace assigns an available agent, model and effort to
  each risk tier, normal and high. Missing or unknown risk selects high.
  The person sees the tier and every resolved choice on the launch card.
- A search or create result returns scoped opaque ticket references
  through X-05. Bind each to member, context, workspace, tracker version,
  X-02 target and exactly one projected ticket. For the card, copy the
  bounded snapshot and digest into the owner-only confirmation and expire
  it with the card. `connection_ticket_launches` records member, workspace,
  connection, tracker version, ticket key, digest, card id, unique launch
  key, outcome and run id when known. Keep the launch record free of ticket body text. Use X-06's
  retention for launch outcomes. Keep only the run-to-ticket reference
  for the life of the session. Remove private links on member removal or
  absorption and on workspace deletion. An accessible launch record resolves
  its run under current ownership and workspace access.

**Server checks and flow.**

1. Require X-04's person checks and `WorkspaceAdmin` in the named workspace
   to set the mapping (`internal/permissions/permissions.go:70-73,162-186`).
   Verify the configuration and each exact reviewed tool against the
   administrator's list or a reviewed pin with its approved structural
   schema, then the caller's own list at use. Keep account-specific
   definitions private. A member who has a different pin may propose
   a matching role through the exact-definition sharing flow. Require
   explicit consent naming the workspace admin before showing them
   the schema. Expire the shared copy on X-02's schedule. Revalidate
   the consent and schema at mapping time. A mapping change ends any
   X-09 pass tied to its previous version. Recheck access,
   revision, class and schema at each action. Workspace mappings supply
   neither sign-ins nor write grants. Treat template text as team and
   every connection result as outside. Fields sent to an MCP server pass
   the X-05 outward gate even for search.
2. For a dictated idea, show the person's words from the signed-in turn
   beside the proposed title, body and whole outgoing arguments. Verify
   the source against the message (`internal/assistant/preference.go:216-223,384-390`).
   Offer search first and show matching ticket choices. A match can be
   opened or used for a launch. Filing a distinct ticket after a match
   requires an explicit choice. A failed search stays visible with its
   actual cause. Use the X-05 call's tracker reference for the approved
   binding and version. Validate the final object, then apply X-06,
   including duplicate warnings and the outcome record, to every mutation.
   Treat tracker operations as outward and raise further for spending or
   irreversible transitions. A mapping can only raise the tool's class.
3. Accept `ticket_ref` on the Assistant's launch op only, together with
   workspace and the person's task constraints. Resolve the choice on
   the server before the card. The server supplies the target, account,
   model, effort and launch key. Delimit the ticket text as outside
   material and show the exact task, destination and account, including
   who can read it. Ticket text supplies no launch options, account,
   workspace, permissions, inferred issue link or branch. Require explicit
   person approval before sending the ticket to the new session. Recheck
   the pinned snapshot, tracker, sign-in, account, budget, limits and launch
   permission before dispatch. Show changed facts on a fresh card. Use the
   normal watch and launch path (`internal/assistant/tools/tools.go:460-467,800-835`).
   The session receives the approved task and no connection access.
   Suppress vendor-specific issue inference only for this path
   (`internal/sshd/handlers.go:231-240,317`).
4. Reserve one intent per card before launch. Use the same launch key
   through the receipt path (`internal/sshd/launch_replay.go:28-41,64-90`).
   Reconcile an interrupted launch from its receipt. Keep an ambiguous
   outcome visible for inspection, never automatically send it again.
   A successful launch offers a separate run-id comment through X-06.
   After merge, move, comment and follow-up creation each keep their own
   permission check, arguments and outcome. A failed or uncertain comment
   leaves the session running and opens only the comment's recovery item.
   Send every blocked step through X-05 immediately.

**Named tests.** `TestTrackerMappingRequiresCurrentWorkspaceAdmin`,
`TestTrackerMapsTwoDifferentToolSchemas`,
`TestTrackerMappingUsesReviewedAccountPin`,
`TestTrackerMappingShareRequiresScopedConsent`,
`TestTrackerTemplateRendersOnePass`,
`TestTrackerSearchUsesOutwardGate`,
`TestTrackerDuplicateShowsOriginalWordsAndArguments`,
`TestTrackerSnapshotBoundToMemberWorkspaceAndPin`,
`TestTicketLaunchUsesReviewedRiskChoices`,
`TestTicketLaunchRequiresPersonAndCurrentBudget`,
`TestTicketLaunchOnlyReceivesShownTask`,
`TestTicketLaunchReceiptReconcilesAfterRestart`,
`TestTicketLinkFollowsMemberAndWorkspaceLifetime`.
`TestTrackerSearchOrMappingStopPushesResolution`,
`TestTicketLaunchLimitAndUnknownOutcomePushImmediately` and
`TestTicketCommentStopOpensOnlyComment` assert one immediate action and
the remote and launch counts before and after restart. In
`web/e2e/assistant-tracker.spec.ts` and its mobile variant run plan I
steps 3–5 and the ticket actions of 17 against local fakes with the
X-11 harness. Verify the launch card, the run, the comment and the exact
push target on desktop and phone.

## X-08 · Quiet, stale and failing sessions

**Files and data.** Add `internal/watch/assistant_detectors.go`, `internal/memberevent/connection_detectors.go`, `internal/store/assistant_detector.go` and W-09 producer registration. The watch service follows and sweeps runs (`internal/watch/grant_follow.go:64–180`). Use scheduler liveness (`internal/scheduler/liveness.go:15–62`), typed status sequence (`internal/domain/domain.go:1008–1009`) and verified pull request readings (`internal/watch/pr_source.go:417–465`). Feed the member event and unique need key (`internal/store/member_event.go:28–75`). Persist one detector row per member, run and kind with observed sequence, latest progress, typed fingerprint, count, first observation, episode and settled time. No task, transcript, check log or ticket text.

| Event | Inputs and transition | Test |
| --- | --- | --- |
| Quiet | Active work with a known progress clock, 90 minutes with no progress outside a declared wait. Start a fresh interval when a wait ends. | `TestQuietAtNinetyMinutesOutsideDeclaredWait` |
| Stale | A declared wait's typed deadline passed or its watched condition settled and work has yet to resume. Recheck immediately on settlement, distinguish a pending wake from ready work and reuse W's stall key for the same need. | `TestStaleWaitUsesOneNeedAfterRestart` |
| Failing | New failed required check on the current head, or the same typed failure twice on distinct attempts with no intervening progress. Count each observation ID once. | `TestFailureCountsDistinctAttemptsOnCurrentHead` |

**Checks.** With X and W enabled, start only for W-09's deliberate users, their own adopted or eligible sessions, under current access. Exclude sessions another member controls, terminal sessions without active work and open human decisions already routed. Evaluate at status, progress, check and wait transitions and at timer deadlines, plus recovery on startup. Re-read before emit and delivery. Suppress an unchanged episode and settle on progress, ownership change, resolution or disable. Unknown timestamps and unavailable checks are unknown, never a positive result. Use current typed state regardless of prose. Route a reference, tree and level through W-09 and W-17. Any outside text is outside. Keep checks on separate trees separate.

A stuck item reaches its owner immediately with **Open session** or **Open check**. A wake may prepare a response. No detector edits a session, removes a wait, launches work or writes to a service. A later C2 action uses C2 authority. A held, failed, ineligible or over-budget wake leaves the action visible. Link an existing need in place of a second push for the same episode.

**Tests and order.** `TestDetectorDeadlineFiresWithoutStatusChange`, `TestDetectorHandoffSettlesOldOwner`, `TestDetectorPushDoesNotWaitForWake`, `TestIneligibleWakeLeavesStuckItemVisible`, `TestDetectorLeavesWaitAndBoardUntouched`, `TestNeverOpenedAssistantHasNoDetectorWork`. After W-09, in parallel with 05–07. About 1,250 lines including fake-clock and delivery tests.

## X-09 · Permission for a carried set

**Files.** Add `internal/grant/connection.go` at S2, `internal/store/connection_permission.go`, `internal/protocol/connection_permission.go`, `internal/sshd/connection_permission.go` and `web/src/routes/settings/connection-permission.tsx`. Use the grant, pause and ceiling snapshot (`internal/store/delegate_grant.go:80–139,501–545`) and the authority checks illustrated by `internal/grant/decide.go:276–295`. Keep C1's capability vocabulary and grant tables intact.

**Shape.** `connection_permissions(member, workspace, grant_id, grant_version, carried_set, connection, generation, sign_in_epoch, tool, pin, review_revision, tracker_version, mapping_digest, decision, revision, device, changed_at)`. Unique current row per member, workspace, carried set, connection and tool. The device submits expected grant and permission revisions and either one tool or the displayed set of reviewed writes on one connection. A connection choice stores that exact finite set in one transaction. Show the count and every tool before confirmation. Per-tool removal takes effect independently. Revocation is effective immediately and cancels any unclaimed pass. Show and bind the exact tracker version and a canonical digest of the binding, including selectors, constants, state choices, effect and permitted transitions. Compare both again at claim. A change to the grant, sign-in, connection, tool, review or mapping requires fresh permission. A mapping change closes the previous permission and raises one immediate review item for its member. Record the actor and scope in the same transaction. No secrets or arguments.

**Checks.** Default to asking. Only the member's active device can turn on or broaden a permission. Resolve carried set and workspace from C1 records, require the current member's own carried work, an active nonempty grant for this set, a matching ceiling, turn, class and budget, enabled step and confirmed permission. Recheck at claim. Use a server-defined classifier for reviewed actions. An unknown effect, spending, irreversible action, authority change or uncertain destination always comes to the person. Eligible automation covers known, reversible team-internal operations such as a mapped status transition between approved values. W-17 treats the external destination as outward. No automatic send from own, team or outside context. Enforced narrowing, pause, first-use restrictions and floor always win. A permission cannot enable another action such as launch. Show why a call ran or what requires review. Permission removal and changed facts produce one immediate review item for the affected attempt.

**Tests and order.** After C1 and 06. About 1,000 lines. `TestConnectionPermissionRequiresOwnerDevice`, `TestConnectionPermissionSnapshotsReviewedTools`, `TestConnectionPermissionMappingChangeRequiresFreshPermission`, `TestConnectionPermissionBoundToCarriedSet`, `TestConnectionPermissionUsesCurrentGrantAndCeiling`, `TestConnectionPermissionCannotLowerFloor`, `TestConnectionOutwardMatrixAllLevels`, `TestConnectionPermissionRevokeWinsBeforeClaim`, `TestConnectionPermissionChangePushesReview`, `TestConnectionPermissionAllowsOnlyMappedTransition`, `TestConnectionDoesNotAddGrantCapability`.

## X-10 · Run an offline stdio server in a container

**Order and size.** High, about 1,050 lines including 430 of tests.
Build the Docker boundary alongside X-01 to X-04. Join X-01's transport,
X-02's generation checks and X-04's admin picker. No W files.

**Files and data.** Add `internal/runtime/docker_connection.go`,
`internal/connection/stdio.go`, sibling unit and Docker integration tests,
and the operator steps in the Connections guide. Use the server service
runtime input (`internal/server/services.go:29-48`). A server operator
preloads an image built to speak MCP on stdin/stdout and approves its
immutable local image ID, one `sha256:<64 hex>` per line in a private
operator-managed `<data-dir>/connection-images` file. A super admin selects
one allowed ID. X-02 stores `{transport:stdio,image_id,auth_kind:none}`.
A member explicitly connects. Sessions, agents and remote metadata supply
neither a command nor image configuration.

**Server checks.**

1. Recheck the release, actor, connection, epoch and generation. At
   admission require the local Docker engine, capacity controls, a matching
   operator entry, and a matching locally inspected image with fixed start
   command. Use the engine and image checks at
   `internal/runtime/docker_capacity.go:35-57` and
   `internal/runtime/docker_image.go:149-157`. Reject a declared volume or
   reserved management labels. Start by immutable ID. Leave image acquisition
   to the operator.
2. Run one short-lived container per operation, including the fresh tool
   list and call in the same process. Use a unique instance label and
   server ownership label. A non-root UID, read-only root, no network,
   private IPC, dropped capabilities, no new privileges, no daemon logs,
   no host mounts, no injected credentials, no devices and a bounded tmpfs
   define the boundary. Limit to one CPU, 256 MiB RAM, no swap, 64 processes,
   one active operation per member and four per server. Refuse a spent
   limit immediately. Base create and attach on
   `internal/runtime/docker_dictation.go:88-132`. Set no TTY. Open stdin for one attachment, attach stdin,
   stdout and stderr before starting, demultiplex to a bounded lossless
   stdout stream and discard stderr. Use `mcp.IOTransport`
   (`internal/mcpbridge/mcpbridge.go:78-81`) with a 1 MiB frame limit and an 8 MiB
   aggregate read limit before JSON decoding. Apply the 30-second limit to
   startup and I/O together.
3. Use the same pins, classification, card, outside-text and write rules as
   HTTP. Check the allowed ID again at dispatch. Close the transport on
   completion, cancellation, expiry, sign-out, disable or shutdown. Force
   removal by container ID under a fresh bounded cleanup context
   (`internal/runtime/docker.go:938-947`). Sweep only this server's marked
   leftovers on restart, even with the release off. Return cleanup errors
   to the operator. Preserve the recorded write outcome.

**Tests first.** `TestConnectionImageRequiresOperatorAndSuperAdmin` checks
both independent permissions, immutable identity, approved command, local
availability and changes between selection and dispatch.
`TestConnectionStdioSandbox` inspects a real local fake's container,
exercises a read and a card write and checks both resource and filesystem
rules. `TestConnectionStdioEachOperationIsolated` alternates members,
connections and generations. `TestConnectionStdioStopsAndReapsOwnedOnly`
covers partial start, shutdown, disable, sign-out and restart.
`TestConnectionStdioFailurePushOpensAction` covers unsupported runtime,
revoked image approval, capacity, oversized output, silence and early exit.
Each blocked operation ends with one actionable item and an immediate push.
`TestConnectionStdioLostWriteOpensUncertain` proves one send, no automatic
replay, and one tap to inspect the outcome.

## X-11 · Private proof and scripted evaluation

**Files and data.** Add `internal/server/connection_integration_test.go`, `internal/assistant/eval/connection_test.go`, synthetic scenarios in `internal/assistant/eval/testdata/`, the dashboard specs named above and a reproducible proof in `engineering/testing.md`. Use R1's scripted Assistant and X-01's local TLS servers. Keep scenario outcomes as counts of requests per member, card and intent, state transitions, result levels, push targets and elapsed time on a test clock. Use an isolated data directory, made-up logins and mock push devices. Allow only test endpoints. Use a test dependency to route fixture hosts to local TLS, with production address policy tested independently. Do not run a signed-in vendor eval. The live-model suite is documented separately (`engineering/testing.md:969–991`).

**Checks at the private instance.**

1. `TestConnectionsOffAndUnused` compares off, on but never opened, and opted-in. Capture session list, board, Needs you, audit and fake request counts. Require no X work or UI for the first two.
2. `TestConnectionsTwoMembersTwoServices` adds a tracker and a wiki. Sign in twice, classify from the super admin's own list, show each account its own tools and exercise paging. Rotate eight callers with one refresh. Confirm a second service works while the first needs sign-in.
3. `TestConnectionsTicketDay` exercises plan I steps 3–5 and the ticket actions of 17. Find a duplicate, file another idea with exact arguments, launch on a card, comment the run ID and change status on separate decisions. Compare the actual wire bytes and count every effect.
4. `TestConnectionsOutsideThroughRestart` reads a remote instruction, tries a message, search and write under broad permission, restarts and verifies the outside level, card or park and zero unapproved sends. A new conversation starts at W-17's level. Assert zero inbound connector calls.
5. `TestConnectionsRecoverInOneTap` expires sign-in, refuses a call, exhausts a limit and loses a write response. Verify the owner's push before another wake, item, exact destination and available action at desktop and phone widths. Exercise offline push recovery, uncertain outcome, repeat warning and restart. A simultaneous unrelated session keeps working.
6. `TestConnectionsStopDuringWork` disables the connection, signs out, removes permission and switches X off at each admission boundary. Check cleanup and actual attempt counts. Exercise the Docker fake and all three detector clocks.

**Order and size.** After 01–10 with the option enabled on the private fixture only. About 1,000 lines. Save redacted dark desktop and phone evidence on the pictures branch. Keep account files, transcripts and private proof data out of git. Record measured outcomes separately from design targets.

## X-12 · Operator switch and migration

**Files and shape.** Add a boolean `assistant-connections`, default false, to `cmd/aether-server/main.go` alongside server flags and config construction (`cmd/aether-server/main.go:373,440–443,570`). Use the configuration command (`cmd/aether-server/config.go:68–84,100–132`) and `server.Config.AssistantConnections` at service construction (`internal/server/server.go:640–655`). Project an effective eligibility bit through Assistant settings to the dashboard. Add the final SQL to `internal/store/migrate.go`, update the Connections guide and option help. Use `sudo cloudfield-server config set assistant-connections false` then `sudo systemctl restart cloudfield-server` for operator shutdown on systemd.

**Checks.** Require the W sandbox, stored-level gate and wake option when enabling X. Refuse inconsistent startup configuration with the exact option names. C1 automation remains separately gated. Use W-09's first personal prompt and member eligibility for participation. Gate the bridge's Assistant registration (`internal/mcpbridge/mcpbridge.go:65–81`, `internal/mcpbridge/assistant.go:15–19`) on server-provided availability. Check the option at the listener, RPC, callback, timer, service and final admission. On disable, end pending attempts, withdraw unsent approvals and reconcile started operations, remove owned containers and preserve outcomes for inspection. Keep personal sign-out and cleanup available. No continuing work for a member who never used the Assistant. Never edit session, board or Needs you behavior for that member.

**Tests.** `TestConnectionsOptionDefaultsOff`, `TestConnectionsRequireContextGate`, `TestConnectionsOffHasNoToolsOrProducers`, `TestConnectionsOffWithdrawsPendingAndRecordsOutcome`, `TestConnectionsNeverOpenedDashboardUnchanged`, `TestConnectionsMigrationFromReleaseParent`, `TestConnectionsSwitchDoesNotReplayWork`.

**Order and size.** Last, about 450 lines including the option, cross-surface checks and final migration assembly. Verify the upgrade from the exact merge parent and a clean install. The same default applies to both.

## Design review

One fresh Opus review covered authority, secrets and feasibility. The resulting requirements and named tests are in the affected parts.

| Requirement | Parts | Acceptance check |
| --- | --- | --- |
| Review account-specific and rolling versions independently | 02, 07 | `TestConnectionReviewPerAccountAndRollingPins`, `TestTrackerMappingUsesReviewedAccountPin` |
| Let an eligible reviewer check a member-shared definition | 02, 04 | `TestConnectionReviewWithoutReviewerAccount` |
| Support browser return across separate app and browser storage | 03, 04 | `TestConnectionSignInReturnOutsideInitiatingBrowser` |
| Bind registration to the chosen callback mode | 03 | `TestConnectionLoopbackCallbackStableAcrossAttempts` |
| Keep connection content and decisions within personal access | 05 | `TestConnectorTurnCannotRelayEarlierConnectionResult`, `TestConnectorCannotDecideConnectionCard` |
| Confirm the exact mapping permitted to act | 07, 09 | `TestConnectionPermissionMappingChangeRequiresFreshPermission` |

## Wording for the liaison

Flags mark feature names, data handling, promises and limits. No price is quoted. Braces identify substitutions from server records.

1. X-01 [limit] A tool list can contain up to 1,024 tools across 32 pages and 4 MiB of tool descriptions and schemas.
2. X-01 [limit] The tool list reached the {limit} limit. Review the tools this account can use.
3. X-01 The tool server asked for more input. Open the connection to check it.
4. X-02 [data] Changing the label, server, sign-in settings or runner, or disabling the connection, clears everyone’s sign-in and tool reviews.
5. X-02 [promise] Only a super admin can review tools. A review applies to everyone who sees the same version of that tool.
6. X-02 This tool needs a super admin to review it. · Open connection
7. X-02 This tool changed. Review the new version before trying again. · Open connection
8. X-03 [limit] Each reply can contain up to 1 MiB. A call has 30 seconds, including setup and refresh.
9. X-03 [data] “Cloudfield saves this sign-in on the server for your use. It stays out of sessions and sign-ins exports.”
10. X-03 [data] “Sign out removes your saved sign-in from Cloudfield. To revoke access at the service, open its settings.”
11. X-03 [data] “Send your token to {host}” / “Sign in at {host}” / “Allow {scopes}”
12. X-03 [limit] “Finish sign-in within 10 minutes.” / “Sign-in expired. Start again.”
13. X-03 [promise] “Return to Cloudfield to finish signing in.”
14. X-03 [promise] “{connection} needs you to sign in again.” / “Sign in again”
15. X-03 “{connection} refused {operation} (HTTP {status}, {code}).” / “View details”
16. X-03 “The server changed. Reopen Settings to sign in.” / “Open Settings”
17. X-04 [name] Settings → Connections → Tools for your Assistant
18. X-04 [name] ChatGPT and Claude · Connect ChatGPT or Claude to Cloudfield.
19. X-04 [data] Your Assistant uses your sign-in to send requests to this server.
20. X-04 Add connection · Name · Server URL · Sign-in method · OAuth · Registered client · Client ID · Client secret · Bearer token · No sign-in · Local image · Image ID
21. X-04 Review destination · Server · Issuer · Permissions requested · Save · Edit · Disable · Enable
22. X-04 Connect · Sign in · Continue in browser · Cancel · Sign out · Sign in again · Refresh tools
23. X-04 Signed in · Signed out · Disabled · Awaiting review · Review tools · Read · Write · Save review
24. X-04 [promise] The Assistant can use this tool only after a super admin reviews it.
25. X-04 [data] Sign out of {name}? This removes your saved sign-in from Cloudfield.
26. X-04 This connection changed while you were editing it. · Review changes
27. X-04 Sign-in expired. · Sign in again
28. X-04 Choose another connection · Open connection · Try again
29. X-05 [name] Connection needs attention
30. X-05 [data] Your Assistant sends the arguments below to {host} using your sign-in. Results can enter your Assistant conversation and be sent to its model provider.
31. X-05 [limit] The Assistant reads up to 8 KiB at a time. · Read more
32. X-05 [promise] Cloudfield tries to notify your devices immediately, even during quiet hours.
33. X-05 Cloudfield couldn’t deliver this notification. · Set up notifications
34. X-05 {operation} stopped. {reason} · Review call · Open connection · Dismiss
35. X-05 [limit] {limit} reached. {reset time if known} · Review limit
36. X-06 Review request · Destination · Account · Tool · Arguments · Approve once · Decline
37. X-06 [data, limit] Arguments can contain up to 32 KiB and nest 32 levels deep. Cloudfield keeps the call record for 30 days and unresolved items until you acknowledge them.
38. X-06 Waiting for approval · Sending · Done · Failed · Outcome unknown
39. X-06 [promise] Cloudfield could not confirm the result. It won’t send the request again automatically. · Check result
40. X-06 [data] This repeats a request from {time}. Its result was {state}. · Send again · Cancel
41. X-07 [name] Workspace tracker · Ticket template · Search · Create · Comment · Move
42. X-07 Workspace · Tool · Input fields · Ticket fields · Status choices · Preview · Save tracker · Remove tracker
43. X-07 Title · Goal · Constraints · Done when · Risk · Normal · High · Agent · Model · Effort
44. X-07 Your words · Possible matches · Open ticket · File a separate ticket · Launch from ticket
45. X-07 [data] The session will receive the task below, including text from {name}. People with access to this session can read it.
46. X-07 [data] Post the session ID to {name} on {ticket}?
47. X-07 The tracker changed. · Review tracker
48. X-07 Cloudfield couldn't confirm whether the session started. · Check sessions
49. X-07 Session started. The comment failed. · Review comment
50. X-08 [limit] No progress for 90 minutes. · Open session
51. X-08 The wait ended. · Open session
52. X-08 A required check failed. · Open check
53. X-08 [limit] This step failed twice. · Open session
54. X-09 [name] Write permission · Ask every time · Allow selected tools · Remove permission
55. X-09 [promise, data] Allow these {count} tools to make changes for your carried work in {workspace} using your sign-in? · Turn on · Keep asking
56. X-09 Permission changed. · Review request
57. X-10 [name, data] “Offline MCP server” / “Runs in a separate container with no network or saved sign-ins.”
58. X-10 [limit] “One call at a time per person, four per server. Each container gets one CPU, 256 MiB of memory and 64 processes.”
59. X-10 “The server operator must approve this image.” / “View details”
60. X-10 “This server needs Docker for offline MCP servers.” / “View details”
61. X-10 [limit] “All available containers are in use.” / “Review call”
62. X-10 [limit] An offline server can return up to 1 MiB per message and 8 MiB per operation.
63. X-12 [name] Allow Assistant connections to tool servers
64. X-12 [limit] assistant-connections requires assistant-sandbox and assistant-wake
65. X-04 [data, limit] Share this tool definition with your server’s super admins for review? Sharing ends within 24 hours. · Request review · Withdraw request
66. X-04 No super admin is available to review this tool. · Choose another connection
67. X-03 [limit] Local sign-in requires a client that accepts any loopback port. For a fixed callback, use the HTTPS dashboard.
68. X-03 Return to the Cloudfield tab where you started sign-in.
69. X-07 [data, limit] Share this schema with the workspace admin to map the tool? Sharing ends within 24 hours. · Share schema · Cancel
70. X-05 [data] This conversation has read outside text. Open Cloudfield to continue.
71. X-09 [promise] The tracker mapping changed. Review the new actions before allowing them. · Review permission
