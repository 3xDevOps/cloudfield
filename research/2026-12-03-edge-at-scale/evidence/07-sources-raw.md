# 07 - Raw sources: what enterprise buyers and security reviewers ask of an identity-aware relay

All pages read on 2026-12-03. Every row carries its URL.

How each quote was checked:

- **V** = verbatim-checked: the page was fetched with `curl -sL <url>` to a
  file under `/tmp/edge-src/pages/`, tags stripped, and the phrase found
  with `grep` in that copy. Quotes are cut with "..." where shortened.
- **W** = via WebFetch summary only (a small model read the page; wording
  not confirmed against a curl copy).
- **X** = extracted from a downloaded file (CAIQ spreadsheet, VSAQ JSON);
  the text is the cell or JSON string as stored.

Nothing here is from memory. Gaps are listed in the last section.
Pricing-table check marks on tailscale.com/pricing are icons and do not
survive text extraction; plan facts for Tailscale come from the plan cards,
the pricing FAQ and each doc page's own "available for" line.

## 1. Tailscale

Plans read on the pricing page: Personal ($0), Standard ($8), Premium ($18),
Enterprise (custom).

| # | Item | Plan / tier | Quote | URL | Check |
|---|---|---|---|---|---|
| 1.1 | Plan prices | all | "$0 for up to 6 users" / "$8 per user, per month" / "$18 per user, per month" / "Custom" | https://tailscale.com/pricing | V |
| 1.2 | SCIM | Standard and up | Standard card: "Deploy users and groups with SCIM". FAQ: "user provisioning through SCIM, which was previously only available to Enterprise plans, is now accessible to all paid plans!" | https://tailscale.com/pricing | V |
| 1.3 | SCIM (doc) | Standard, Premium, Enterprise | "This feature is available for the Standard, Premium, and Enterprise plans." | https://tailscale.com/kb/1290/user-group-provisioning | V |
| 1.4 | Configuration audit logs | all plans | "All plans get access to Webhooks and Configuration audit logs!" | https://tailscale.com/pricing | V |
| 1.5 | Configuration audit logs (doc) | all plans, 90 days | "Configuration audit logs are enabled by default for all tailnets, and are available for the most recent 90 days." | https://tailscale.com/kb/1203/audit-logging | V |
| 1.6 | Network flow logs | Premium, Enterprise | "Premium and higher plans can now access network flow logs, which let you understand how and when nodes on your tailnet connect." | https://tailscale.com/pricing | V |
| 1.7 | Network flow logs (doc) | Premium, Enterprise; 30 days | "Network flow logs are available for the most recent 30 days." / "This feature is available for the Premium and Enterprise plans." | https://tailscale.com/kb/1219/network-flow-logs | V |
| 1.8 | Log streaming to SIEM | Premium, Enterprise | "Log streaming is available for the Premium and Enterprise plans." / "...collect and send configuration audit logs or network flow logs ... into various systems for collection and analysis." | https://tailscale.com/kb/1255/log-streaming | V |
| 1.9 | Regional routing | Premium card | Premium card lists "MagicRoute and regional routing" | https://tailscale.com/pricing | V |
| 1.10 | Regional routing (doc) | Premium, Enterprise | Table cells: "Premium and Enterprise." / "Premium and Enterprise, with support enablement." / "Regional routing groups connectors by Tailscale DERP region." | https://tailscale.com/docs/features/route-selection | V |
| 1.11 | Device posture | by attribute type | Table: Default = "All plans"; "Third-party integration attributes (MDM and EDR)" = "Standard, Premium, Enterprise"; Geolocation = same; Custom = "Premium, Enterprise" | https://tailscale.com/kb/1288/device-posture | V |
| 1.12 | Advanced roles | paid plans | "Personal tailnets get access to the basic user roles of Owner, Admin, and Member. Paid plans can access advanced user roles..." | https://tailscale.com/pricing | V |
| 1.13 | Enterprise extras | Enterprise | "Custom MSA" / "Custom tailnet subdomains" / "Pay by invoice" / "Solutions Engineer consultation and implementation assistance" | https://tailscale.com/pricing | V |
| 1.14 | Custom OIDC SSO | plan not stated on the doc page | "Tailscale can integrate with identity providers that support OpenID Connect (OIDC)." Requires "Proof of domain ownership and OIDC discovery using WebFinger." | https://tailscale.com/kb/1240/sso-custom-oidc | V |
| 1.15 | SSO row | not established (icons) | Compare table has a row "SSO with any IdP"; which columns are ticked could not be read from text | https://tailscale.com/pricing | V (row name only) |
| 1.16 | Support tiers | paid add-on | "All plans include Standard support: best-effort help during business hours." / "Customers on Standard, Premium, and Enterprise plans can purchase SLA-backed support packages" (Silver, Gold, Platinum) | https://tailscale.com/pricing | V |
| 1.17 | Support (doc) | - | "...best-effort help during business hours, without a contractual first-response Service Level Agreement (SLA)." / "Gold adds faster first-response SLAs and 24/7 coverage for Severity 1 issues." | https://tailscale.com/docs/reference/support-options | V |
| 1.18 | Uptime figure | SLA document | "Tailscale will make commercially reasonable efforts to maintain at least 99.9% Uptime." Scope named: "website and Documentation, admin console, API, coordination server, DERP relay servers, and package server" | https://tailscale.com/sla | V |
| 1.19 | Maintenance notice | SLA document | "...we will strive to provide notice at least forty-eight (48) hours in advance." | https://tailscale.com/sla | V |
| 1.20 | Status page | - | Components listed include "Coordination service", "DERP relay servers", "API (api.tailscale.com)", "Admin console (console.tailscale.com)" | https://status.tailscale.com/ | V |
| 1.21 | Cannot read traffic | - | "Tailscale is built on top of WireGuard... Tailscale cannot read your traffic." / "Tailscale does not (and cannot) inspect your traffic." | https://tailscale.com/security | V |
| 1.22 | Keys and relays | - | "Your devices' private encryption keys never leave their respective nodes, and our coordination server only collects and exchanges public keys. DERP relay servers do not log your data..." | https://tailscale.com/security | V |
| 1.23 | Relay sees ciphertext | - | "Even when your connection uses a DERP relay server, the only data Tailscale could see and capture is encrypted." | https://tailscale.com/security | V |
| 1.24 | Metadata it does hold | - | "We do receive metadata about which of your private nodes connect to which other private nodes, including public IP addresses." | https://tailscale.com/security | V |
| 1.25 | Works when control plane is down | - | "Even if Tailscale's coordination server is down, you can still access your network." | https://tailscale.com/security | V |
| 1.26 | SOC 2 | - | "Tailscale has completed a SOC 2 Type II certification, meeting AICPA's Trust Services Criteria for security, availability, and confidentiality." | https://tailscale.com/security | V |
| 1.27 | Third-party audits | - | "Security audits are available on request, for more information see our Data Processing Addendum." (an outside security firm is named on the page) | https://tailscale.com/security | V |
| 1.28 | Disclosure | - | "Tailscale publishes security bulletins to disclose security issues in our product." A bug bounty is not mentioned on this page. | https://tailscale.com/security | V |
| 1.29 | Stated controls | - | "Requires SSO and MFA to manage the production environment." / "Backs up data at least hourly, and tests recovery at least annually." / "Reviews access permissions at least quarterly." / "Requires a peer review for source code changes." | https://tailscale.com/security | V |
| 1.30 | Vendors | - | "Reviews new vendors prior to using their services, and existing vendors at least annually." | https://tailscale.com/security | V |
| 1.31 | DERP cannot decrypt | - | "Because Tailscale private keys never leave the local device that generated them, it's impossible for a DERP server to decrypt your traffic. A DERP server blindly forwards already-encrypted traffic..." | https://tailscale.com/kb/1232/derp-servers | V |
| 1.32 | DERP regions | - | "Tailscale has DERP servers across multiple geographic regions... Most regions have at least three DERP servers." / "Tailscale clients automatically select the nearest relay for low latency." | https://tailscale.com/kb/1232/derp-servers | V |
| 1.33 | DERP region choice | policy file | "You can customize the DERP map that Tailscale uses for your tailnet... you can explicitly disable using a DERP region by setting its RegionID to null." | https://tailscale.com/kb/1232/derp-servers | V |
| 1.34 | DERP state | - | "The DERP servers run in multiple regions and have no shared state between regions, which means a DERP region can have an outage and your Tailscale clients will fail over to a different one." | https://tailscale.com/security | V |
| 1.35 | Custom DERP | alpha | "Custom DERP servers are currently in alpha." / "In most cases, there's no need to run a custom DERP server." / "Custom DERP servers won't benefit from some optimizations from the Tailscale control plane." | https://tailscale.com/kb/1118/custom-derp-servers | V |
| 1.36 | DERP auth | - | "DERP servers never access your unencrypted data; they only handle WireGuard packets that are already encrypted." | https://tailscale.com/kb/1504/encryption | V |
| 1.37 | FIPS | - | "Tailscale's cryptographic implementations are not FIPS compliant..." | https://tailscale.com/kb/1504/encryption | V |
| 1.38 | SSH session recording: where it runs | "Personal and Enterprise plans" (as written) | "...stream recordings of Tailscale SSH sessions from the destination node to a recorder node in your tailnet. The recorder is a tsnet binary, which you deploy to a machine or Kubernetes cluster you manage." | https://tailscale.com/kb/1246/tailscale-ssh-session-recording | V |
| 1.39 | Recording not visible to vendor | same | "Logs are streamed over your tailnet to your node, so they are end-to-end encrypted and not visible to Tailscale." Storage: "host filesystem, or export them to Amazon S3..." | https://tailscale.com/kb/1246/tailscale-ssh-session-recording | V |
| 1.40 | Recording being retired | - | "Tailscale no longer offers Tailscale SSH session recording through tsrecorder. Support for existing users is scheduled to end on August 2027. For session recording and privileged access management, use Tailscale PAM or contact Tailscale Sales." | https://tailscale.com/kb/1246/tailscale-ssh-session-recording | V |
| 1.41 | PAM (new home of recording) | "platform extension", contact sales | Pricing row: "Privileged Access Management K8s, DB, and SSH recording" = "See platform extensions". Doc: "Each session is authorized, logged, and available as a recording to replay." Where PAM recordings are stored: not established. | https://tailscale.com/pricing ; https://tailscale.com/docs/privileged-access-management/what-is-tailscale-pam | V |
| 1.42 | Tailnet Lock: why | "Personal and Enterprise plans" (as written) | "With Tailnet Lock enabled, even if Tailscale were malicious or Tailscale infrastructure hacked, attackers can't send or receive traffic in your tailnet." | https://tailscale.com/kb/1226/tailnet-lock | V |
| 1.43 | Tailnet Lock: threat | same | "If Tailscale were malicious, and stealthily inserted new nodes into your network, then Tailscale could send or receive traffic to your existing nodes in plaintext." | https://tailscale.com/kb/1226/tailnet-lock | V |
| 1.44 | Tailnet Lock: trust model | same | "...you don't need to trust the Tailscale coordination server for distributing public node keys to peer nodes..." / "Tailnet Lock follows a 'Trust on first use (TOFU)' model..." | https://tailscale.com/kb/1226/tailnet-lock | V |

## 2. ngrok

Plans read: Free ($0), Hobbyist ($10/month), Pay-as-you-go ($20/month plus
usage), Enterprise (contact).

| # | Item | Plan / tier | Quote | URL | Check |
|---|---|---|---|---|---|
| 2.1 | SSO / RBAC | Pay-as-you-go add-on | "SSO/RBAC - Federate auth to your Identity Provider (IdP) with SAML or OpenID Connect - $10 per user/month - must be applied to all users" | https://ngrok.com/pricing | V |
| 2.2 | SCIM, IP restrictions, audit logs | Pay-as-you-go add-on | "Identity and Access Governance Suite - SCIM, Account-Wide IP Restrictions, Audit Logs. Requires SSO/RBAC add-on. - $15 per user/month - regardless of user count, for all users" | https://ngrok.com/pricing | V |
| 2.3 | Enterprise card | Enterprise | "SSO/SAML and SCIM" / "SLAs with dedicated support" / "Contracts, invoicing, and security reviews" / "SOC 2 reports and custom terms" | https://ngrok.com/pricing | V |
| 2.4 | Users | Pay-as-you-go | "3 - then $5 per user"; "Service users ... Unlimited - Doesn't count as a user" | https://ngrok.com/pricing | V |
| 2.5 | Support SLA | add-ons | "Dedicated On-Call - Email support with an 8 business hour SLA ... $200 per month"; "24x7 Paging add-on - ...with a 1 hour response SLA, 24x7 ... + $1,000 per month" | https://ngrok.com/pricing | V |
| 2.6 | Region pinning price | Pay-as-you-go | "Region-specific routing - Restrict or 'pin' your domains to only route traffic through specific geographic regions. - $0.02 per hour - Billing will be enabled soon" | https://ngrok.com/pricing | V |
| 2.7 | Dedicated connect IPs | Pay-as-you-go | "Dedicated Agent Connect IPs ... $900 per month per region" | https://ngrok.com/pricing | V |
| 2.8 | Traffic log export | Pay-as-you-go | "Traffic Log Exporting - Export event logs ... to S3, Datadog, Azure Logs, CloudWatch Logs + more - $0.25 per 2k events" | https://ngrok.com/pricing | V |
| 2.9 | End-to-end TLS | "Contact us" | "End to End TLS - Terminate TLS at your upstream service or at the ngrok CLI to achieve end-to-end encryption." | https://ngrok.com/pricing | V |
| 2.10 | Security questionnaire | contact | "If your team has a security questionnaire, we'll complete it as part of the contract process." / "We're SOC 2 Type II certified and can share the report under NDA." | https://ngrok.com/pricing | V |
| 2.11 | HIPAA | Pay-as-you-go add-on | "...turn on the HIPAA Compliance add-on and sign the BAA yourself in the dashboard (+50% on usage-based charges)." | https://ngrok.com/pricing | V |
| 2.12 | Invoicing floor | contract | "Yes, on contracts starting at $10,000 per year." | https://ngrok.com/pricing | V |
| 2.13 | Default: vendor terminates TLS | - | "By default, ngrok terminates TLS at the edge - this is what enables authentication modules, webhook verification, and Traffic Policy rules to work." | https://ngrok.com/security | V |
| 2.14 | End-to-end option | - | "...configure a TLS or TCP tunnel to terminate at the ngrok CLI or at your upstream service. In that mode, ngrok forwards the connection without decrypting it and never sees the plaintext." | https://ngrok.com/security | V |
| 2.15 | End-to-end option (doc) | - | "When you use end-to-end encryption, the ngrok cloud service can not see payload that transit through your endpoints." | https://ngrok.com/docs/universal-gateway/tls/ | V |
| 2.16 | "Zero-knowledge TLS" (doc) | - | "...to achieve end-to-end encryption (E2EE), often referred to as Zero-knowledge TLS." | https://ngrok.com/docs/universal-gateway/tls-termination/ | V |
| 2.17 | SOC 2 | - | "ngrok is SOC 2 Type 2 compliant... Reports are available on request." | https://ngrok.com/security | V |
| 2.18 | Pen test | - | "An independent firm tests our infrastructure and applications every year, with critical findings remediated before the engagement closes." | https://ngrok.com/security | V |
| 2.19 | Sub-processors | - | "The current list of sub-processors is published at trust.ngrok.com, with 10 days' advance notice before any changes." | https://ngrok.com/security | V |
| 2.20 | Audit logging | - | "Every configuration change, authentication event, and API call is logged. Stream events to your SIEM or query them directly through the Event Store and event subscriptions." | https://ngrok.com/security | V |
| 2.21 | Audit log events (doc) | - | "ngrok emits Audit Logs when changes are made to your account, such as creating, updating, or deleting domains, API keys, and IP policies." Destinations listed: Amazon CloudWatch, Amazon Kinesis, AWS S3 (via Kinesis Firehose), Datadog Logs | https://ngrok.com/docs/obs/events/ | V |
| 2.22 | Regions and failover | - | "ngrok operates across 8 isolated regions, each with multiple availability zones inside AWS. If a region degrades, traffic fails over automatically." | https://ngrok.com/security | V |
| 2.23 | Points of presence | - | Codes listed: ap (Singapore), au (Sydney), eu (Frankfurt), in (Mumbai), jp (Tokyo), sa (Sao Paulo), us (Ohio), us-cal-1 (California) | https://ngrok.com/docs/universal-gateway/points-of-presence/ | V |
| 2.24 | Region pinning | - | "Pin domains to specific Points of Presence so HTTP/HTTPS traffic is processed only in the regions you choose - a practical path to data residency for GDPR and similar requirements." | https://ngrok.com/security | V |
| 2.25 | Region pinning (doc) | - | "This feature is designed for customers with data residency and compliance requirements who need to ensure traffic is processed only within specific geographic boundaries." | https://ngrok.com/docs/universal-gateway/region-pinning/ | V |
| 2.26 | Single-tenant option | separate edition | "ngrok is a multi-tenant service... If your organization requires complete infrastructure isolation, ngrok offers a Private Cloud Edition where you control the deployment." | https://ngrok.com/security | V |
| 2.27 | SCIM (doc) | - | "ngrok supports a limited subset of RFC 7644 to enable SCIM provisioning and deprovisioning." | https://ngrok.com/docs/iam/sso/ | V |
| 2.28 | Trust centre | - | Documents listed include "SOC 2 Report", "Pentest Report", "CAIQ Lite", "Business Continuity/Disaster Recovery (BC/DR) Policy"; "Hosting: Major Cloud Provider" | https://trust.ngrok.com/ | V |
| 2.29 | Status page | - | "All Systems Operational" / "Uptime over the past 90 days." No contractual uptime figure found on the pages read. | https://status.ngrok.com/ | V |

## 3. Cloudflare Access / Tunnel (Zero Trust)

| # | Item | Plan / tier | Quote | URL | Check |
|---|---|---|---|---|---|
| 3.1 | Identity providers | plan not stated on the page | "Cloudflare supports all SAML and OIDC providers and can integrate with the majority of OAuth providers." | https://developers.cloudflare.com/cloudflare-one/integrations/identity-providers/ | V |
| 3.2 | Identity providers (product page) | - | "Cloudflare Access integrates with any SAML or OIDC-compliant identity provider... You can connect multiple IdPs simultaneously..." | https://www.cloudflare.com/zero-trust/products/access/ | V |
| 3.3 | Log retention by plan | Free / Standard / Access / Gateway / Enterprise | "Cloudflare stores Zero Trust logs for different periods of time based on the service and plan type". Access logs: Free "24 hours", Standard "30 days", Access "30 days", Gateway "24 hours", Enterprise "180 days" | https://developers.cloudflare.com/cloudflare-one/insights/logs/ | V |
| 3.4 | Admin log retention | all columns | Admin logs: "18 months" in all five columns | https://developers.cloudflare.com/cloudflare-one/insights/logs/ | V |
| 3.5 | Logpush | paid Zero Trust plan | "Logpush is available to all customers, but most Zero Trust datasets require a paid Zero Trust plan." | https://developers.cloudflare.com/cloudflare-one/insights/logs/logpush/ | V |
| 3.6 | SSH: design | - | "...it uses the Cloudflare One Client on user devices and Cloudflare Tunnel on the server to create a secure, private connection through Cloudflare's network. Access for Infrastructure adds ... per-target and per-username controls, as well as SSH command logging." | https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/use-cases/ssh/ssh-infrastructure-access/ | V |
| 3.7 | SSH: vendor proxy in the path | - | "When the user runs ssh <username>@<target IP>, the SSH proxy checks if MFA is required for the matching policy... The proxy then completes the connection." | same URL as 3.6 | V |
| 3.8 | SSH: server trusts vendor CA | - | "...configure your SSH server to trust the Cloudflare SSH CA. This allows Access to authenticate using short-lived certificates instead of traditional SSH keys." / "For SSH logging to work, you must create a new CA using the gateway_ca API endpoint." | same URL as 3.6 | V |
| 3.9 | SSH command logs | all plans; Logpush Enterprise | "SSH command logs contain the actual SSH commands that a user ran on the target. Customers on all plans can store SSH logs on Cloudflare and download the logs from the dashboard." | same URL as 3.6 | V |
| 3.10 | SSH logs encrypted to customer key | - | "Downloadable logs are encrypted using a public key provided by the customer and are not visible to Cloudflare. Delivery of downloadable SSH logs is best effort; for guaranteed delivery, Enterprise customers can configure a Logpush job..." | same URL as 3.6 | V |
| 3.11 | Logpush copy not encrypted to customer key | Enterprise | "Logpush payloads are not encrypted with a customer-provided public key." | same URL as 3.6 | V |
| 3.12 | SSH proxy key exchange | - | "Cloudflare's SSH proxy defaults to post-quantum encryption across both ingress and egress SSH connections..." (two SSH legs, ingress and egress) | same URL as 3.6 | V |
| 3.13 | Inference | - | Inference, not a quote: a vendor proxy that logs "the actual SSH commands" and has separate ingress and egress SSH connections terminates SSH. The page read does not use the word "terminate" for SSH. | same URL as 3.6 | inference |
| 3.14 | Data Localization Suite | Enterprise add-on | "Enterprise-only paid add-on" / "...enable customers to choose the location where Cloudflare inspects and stores data..." | https://developers.cloudflare.com/data-localization/ | V |
| 3.15 | Regional Services: what it pins | Enterprise add-on | "Regional Services gives you the ability to accommodate regional restrictions by choosing which subset of data centers decrypt and service HTTPS traffic." / "Regional Services is an Enterprise add-on." | https://developers.cloudflare.com/data-localization/regional-services/ | V |
| 3.16 | Regional Services: limit | - | "Regional Services controls where traffic is ingested and processed (decrypted), not where it exits to your origin." / "Regional Services is a compliance solution, not a performance optimization." | same URL as 3.15 | V |
| 3.17 | Regional Services: SLA exclusion | Enterprise | "For Regional Services configurations restricted to a single country (except the US), Cloudflare's SLA includes specific exclusions: because traffic cannot fail over to data centers outside that country..." | same URL as 3.15 | V |
| 3.18 | Other DLS parts | Enterprise add-on | "Geo Key Manager - Control where your private encryption keys are stored..." / "Customer Metadata Boundary - Ensure that any traffic metadata ... stays in the region you selected." | https://developers.cloudflare.com/data-localization/ | V |
| 3.19 | SLA | Business | "1.1 100% Uptime. The Service will serve Customer Content 100% of the time without qualification." | https://www.cloudflare.com/business-sla/ | V |
| 3.20 | SLA | Enterprise (policy date April 1, 2026) | "2.2. 100% Uptime. The Service will serve Customer Content globally 100% of the time." Remedy is a "Service Credit". Whether this covers Access and Tunnel specifically: not established ("or the relevant Service-Specific SLA"). | https://www.cloudflare.com/enterprise_support_sla/ | V |
| 3.21 | Status page | - | Page title "Cloudflare System Status"; active incidents were listed at read time | https://www.cloudflarestatus.com/ | V |

## 4. Teleport

Editions in the feature matrix: Enterprise (Cloud), Enterprise (Self-Hosted),
Community Edition. Cells below are in that order.

| # | Item | Plan / tier | Quote | URL | Check |
|---|---|---|---|---|---|
| 4.1 | SSO | Enterprise vs Community | Single Sign-On: "GitHub, Google Workspace, Microsoft Entra ID, Okta, SailPoint, OIDC, SAML, Teleport" (both Enterprise columns) / "GitHub" (Community) | https://goteleport.com/docs/feature-matrix/ | V |
| 4.2 | SCIM | Identity Governance (Enterprise) | "User & Group Provisioning & Deprovisioning (SCIM & Custom Protocols)...": "Available In Teleport Identity Governance" / same / "✖" | https://goteleport.com/docs/feature-matrix/ | V |
| 4.3 | SCIM (doc) | Enterprise | "Identity Governance is available only with Teleport Enterprise." | https://goteleport.com/docs/identity-governance/integrations/scim/ | V |
| 4.4 | Session recording, audit log | all editions | "Session Recording with Playback": ✔ ✔ ✔. "Structured Audit Logs": ✔ ✔ ✔. "Export to SIEM": ✔ ✔ ✔ | https://goteleport.com/docs/feature-matrix/ | V |
| 4.5 | Recording Proxy Mode | not on Cloud | "Recording Proxy Mode": ✖ (Cloud) ✔ (Self-Hosted) ✔ (Community) | https://goteleport.com/docs/feature-matrix/ | V |
| 4.6 | Same, Cloud FAQ | Cloud | "Recording proxy mode is disabled for Teleport Cloud customers." | https://goteleport.com/docs/cloud-faq/ | V |
| 4.7 | Record at node: why default | - | "By default, Teleport performs recording at the SSH node. This is because Teleport's Proxy Server cannot see the SSH traffic to the node. It is encrypted end-to-end (from the SSH client to the SSH server)" | https://goteleport.com/docs/reference/architecture/session-recording/ | V |
| 4.8 | Record at proxy: terminates SSH | - | "In Recording Proxy Mode, the Proxy Service terminates (decrypts) SSH connections by presenting the client with a trusted host certificate dynamically generated by the Auth Service and signed by the Teleport Host CA." | same URL as 4.7 | V |
| 4.9 | Proxy mode is less secure | - | "We consider Recording Proxy Mode to be less secure than recording at the server level for two reasons" / "When recording takes place at the Teleport SSH Service, the Proxy Service stores no secrets and cannot 'see' the decrypted data." | same URL as 4.7 | V |
| 4.10 | Proxy mode needs agent forwarding | - | "It requires the use of SSH Agent Forwarding (for Teleport Nodes and legacy OpenSSH server support)." | same URL as 4.7 | V |
| 4.11 | Four recording modes | - | "node-sync: synchronous recording performed by an SSH Service instance ... proxy: asynchronous recording performed on a Proxy Service instance" | same URL as 4.7 | V |
| 4.12 | Recording limits | - | "...users can conceal terminal commands by encoding them (e.g., using base64), running scripts from disk or the internet, or changing the terminal settings." | same URL as 4.7 | V |
| 4.13 | HSM / KMS for CA keys | Enterprise Self-Hosted | "Hardware Security Module support for encryption at rest": "✔ (External-connected HSM/KMS coming soon)" (Cloud) / ✔ (Self-Hosted) / ✖ (Community) | https://goteleport.com/docs/feature-matrix/ | V |
| 4.14 | HSM (doc) | not Cloud, not Community | "Teleport Cloud and Teleport Community Edition do not currently support HSMs or..." (sentence continues on the next line); tested with "AWS CloudHSM, YubiHSM2, and SoftHSM2" | https://goteleport.com/docs/installation/self-hosted/private-keys/hsm/ | V |
| 4.15 | Cloud key custody | Cloud | "We use AWS-managed keys. Currently there is no option to provide your own key." | https://goteleport.com/docs/cloud-faq/ | V |
| 4.16 | FedRAMP / FIPS | Enterprise Self-Hosted only | "FIPS-compliant binaries for FedRAMP (Low, Moderate, High)": ✖ ✔ ✖. Cloud FAQ: "FIPS is not currently an option for Teleport Enterprise Cloud clusters." | https://goteleport.com/docs/feature-matrix/ ; https://goteleport.com/docs/cloud-faq/ | V |
| 4.17 | FIPS mode (doc) | Enterprise | "...when Teleport Enterprise is in FedRAMP/FIPS mode, Teleport will only start and use FIPS 140 compliant cryptography." | https://goteleport.com/docs/zero-trust-access/compliance-frameworks/fedramp/ | V |
| 4.18 | Device Trust | Enterprise | "Device Trust is available only with Teleport Enterprise." Matrix: ✔ ✔ for the two Enterprise columns; the Community cell could not be read reliably from the extracted text. | https://goteleport.com/docs/zero-trust-access/device-trust/ | V |
| 4.19 | Dual authorization, session moderation | Enterprise | "Dual Authorization": ✔ ✔ ✖. "Session Sharing & Moderation": ✔ ✔ ✖ | https://goteleport.com/docs/feature-matrix/ | V |
| 4.20 | Data location | by edition | Cloud: "Data is stored in Teleport's AWS infrastructure with audit logs/sessions optionally in customer AWS accounts. Proxy Service instances are deployed across the world for low-latency access." Self-hosted: "Can store data anywhere in the world..." | https://goteleport.com/docs/feature-matrix/ | V |
| 4.21 | Cloud SLA | Enterprise Cloud | "Teleport Enterprise Cloud commits to an SLA of 99.9% of monthly uptime, a maximum of 44 minutes of downtime per month." | https://goteleport.com/docs/cloud-faq/ | V |
| 4.22 | Support | Enterprise | "24x7 (Severity 1) support with premium SLAs and account managers." Community: "Slack community" | https://goteleport.com/docs/feature-matrix/ | V |
| 4.23 | Community licence limit | Community | "Free usage for companies with <100 employees and <US$10M annual revenue. Code on GitHub distributed via AGPL-3.0" | https://goteleport.com/docs/feature-matrix/ | V |
| 4.24 | Compliance | - | "We maintain SOC 2 Type II, ISO 27001, and HIPAA Security Rule compliance for our cloud and self-hosted products, which can be provided under NDA." | https://goteleport.com/security/ | V |
| 4.25 | Audits | - | "We contract and publish third-party security audits of our products and platform annually." | https://goteleport.com/security/ | V |
| 4.26 | Pricing model | - | "Pay only for what you use: active users and protected resources." No prices on the page (a form). | https://goteleport.com/pricing/ | V |
| 4.27 | Tenant isolation | Cloud | "Teleport components communicate with themselves using mTLS, with a separate certificate authority for each tenant." | https://goteleport.com/docs/cloud-faq/ | V |

## 5. Dev-environment products

| # | Item | Plan / tier | Quote | URL | Check |
|---|---|---|---|---|---|
| 5.1 | Codespaces org policies | GitHub Team and Enterprise | "Organizations on GitHub Team and GitHub Enterprise plans can pay for members' and collaborators' use of GitHub Codespaces. These organizations can then access settings and policies to manage codespaces paid for by the organization." | https://docs.github.com/en/codespaces/managing-codespaces-for-your-organization/restricting-access-to-machine-types | V |
| 5.2 | Codespaces policy list | same | Sidebar: "Restrict machine types", "Restrict codespace creation", "Restrict base image", "Restrict port visibility", "Restrict timeout periods", "Restrict the retention period" | same URL as 5.1 | V |
| 5.3 | Codespaces audit log | organization | "When any member of your organization performs an action related to GitHub Codespaces, you can review the actions in the audit log." | https://docs.github.com/en/codespaces/managing-codespaces-for-your-organization/reviewing-your-organizations-audit-logs-for-github-codespaces | V |
| 5.4 | Audit log retention and streaming | GitHub Enterprise Cloud | "The audit log lists events triggered by activities that affect your enterprise within the last 180 days. The audit log retains Git events for seven days." / "You can stream audit and Git events data from GitHub to an external data management system." | https://docs.github.com/en/enterprise-cloud@latest/admin/monitoring-activity-in-your-enterprise/reviewing-audit-logs-for-your-enterprise/about-the-audit-log-for-your-enterprise | V |
| 5.5 | Data residency | GitHub Enterprise Cloud | "By default, GitHub stores data for GitHub.com in the USA. When you adopt GitHub Enterprise Cloud with data residency, you can choose where your company's code and data are stored." Regions: EU, Australia, US, Japan | https://docs.github.com/en/enterprise-cloud@latest/admin/data-residency/about-github-enterprise-cloud-with-data-residency | V |
| 5.6 | Codespaces under data residency | GitHub Enterprise Cloud | "GitHub Codespaces on GHE.com is available in all GitHub Enterprise Cloud with data residency regions." | https://docs.github.com/en/enterprise-cloud@latest/admin/data-residency/feature-overview-for-github-enterprise-cloud-with-data-residency | V |
| 5.7 | Codespaces forwarded ports | - | "All forwarded ports are private by default... Access to a codespace's private forwarded ports is controlled by authentication cookies with a 3-hour expiry period." | https://docs.github.com/en/codespaces/reference/security-in-github-codespaces | V |
| 5.8 | Coder plans | Community (free), Premium ("Annually per user"), AI Premium (custom) | No prices shown. Community: "SSO (OpenID Connect) Included". | https://coder.com/pricing | V |
| 5.9 | Coder Premium-only rows | Premium | "OIDC group & role sync - Not included / Included / Included"; "Audit logging - Not included / Included"; "Workspace proxies - Not included / Included"; "High availability - Not included / Included"; "SLA - Not included / Included"; "Workspace command logging - Not included / Included" | https://coder.com/pricing | V |
| 5.10 | Coder audit logs (doc) | Premium | "This feature is only available with a Premium license, and is automatically enabled." | https://coder.com/docs/admin/security/audit-logs | V |
| 5.11 | Coder workspace proxies (doc) | Premium | "Workspace proxies are a Coder Premium feature that allows you to provide low-latency browser experiences for geo-distributed teams." | https://coder.com/docs/admin/networking | V |
| 5.12 | Coder relays | all | "When NAT traversal fails, connections are relayed through the control plane. All user-workspace connections are end-to-end encrypted." | https://coder.com/docs/admin/networking | V |
| 5.13 | Coder built-in and custom DERP | all | "By default, your control plane also runs a built-in DERP relay..." / "If you want lower latency than what Tailscale offers or want additional DERP relays for air-gapped deployments, you may run custom DERP servers." | https://coder.com/docs/admin/networking | V |
| 5.14 | Coder SOC 2 | - | "Coder undergoes an annual SOC 2 Type II audit by an independent CPA firm. The report covers Coder's organization and software development practices, not your self-hosted deployment." | https://coder.com/pricing | V |
| 5.15 | Coder SCIM | plan not stated on the page read | Page covers "SCIM 2.0 handler"; "DELETE /scim/v2/Users/{id} and deactivation (active: false) both suspend the user." "IdP sync is a Premium feature." (second URL) | https://coder.com/docs/admin/users/oidc-auth ; https://coder.com/docs/admin/users/idp-sync | V |
| 5.16 | Ona (formerly Gitpod): runs in customer VPC | Enterprise page | "All Ona development environments and Ona AI agents operate entirely within your cloud infrastructure. Source code never leaves your perimeter..." | https://ona.com/enterprise | V |
| 5.17 | Ona: two planes | - | "Source code and SCM credentials stay on runners, not the management plane. With a runner in your VPC, sensitive assets never leave your infrastructure." | https://ona.com/docs/ona/runners/overview | V |
| 5.18 | Ona SSO | Enterprise | "Available on the Enterprise plan. Contact sales to learn more." (on the SSO page) | https://ona.com/docs/ona/sso/overview | V |
| 5.19 | Ona audit logs | Enterprise | "Available on the Enterprise plan. Contact sales to learn more." / "Export audit logs periodically to external storage for long-term retention" | https://ona.com/docs/ona/audit-logs/overview | V |
| 5.20 | Ona deployment choice and pricing | - | "Flexible deployment: Run Ona in our cloud or your VPC, whatever your compliance requires." The pricing URL is a contact-sales form; no prices. | https://ona.com/pricing | V |
| 5.21 | Ona trust centre | - | Lists "SOC 2", "GDPR", "REPORTS SOC 2 Report", "Audit Logging", "Subprocessors", "Customer Audit Rights" | https://ona.com/security | V |

## 6. Public security questionnaires

### 6a. CSA CCM / CAIQ v4.1

Source: the CSA bundle "CCM+CAIQv4.1 Bundle.zip", downloaded without an
account from https://cloudsecurityalliance.org/download/artifacts/cloud-controls-matrix-v4-1
(linked from https://cloudsecurityalliance.org/artifacts/cloud-controls-matrix-v4-1,
"Released: 01/27/2026"). File read:
`CAIQv4.1.0-star_security_questionnaire-generated_at_2026_10_02.xlsx`. It has
283 question rows. Domain code for infrastructure is `I&S` in this file (the
CSA web page labels the domain "IVS").

| # | Item | Quote | URL | Check |
|---|---|---|---|---|
| 6.1 | Size | "...a cybersecurity control framework made up of 207 controls across 17 security domains... (CAIQ) provides a set of 'yes/no' questions to assess security controls." | https://cloudsecurityalliance.org/artifacts/cloud-controls-matrix-v4-1 | V |
| 6.2 | Older figure on the CCM home page | "It is composed of 197 control objectives that are structured in 17 domains" (page not yet updated to the v4.1 count) | https://cloudsecurityalliance.org/research/cloud-controls-matrix | V |
| 6.3 | IAM-03.1 | "Is the inventory of identities managed, stored, and regularly reviewed, and is their level of access monitored?" | bundle | X |
| 6.4 | IAM-05.1 | "Is the least privilege principle employed when implementing information system access?" | bundle | X |
| 6.5 | IAM-07.1 | "Is a process in place to de-provision or modify identity access in a timely manner?" | bundle | X |
| 6.6 | IAM-08.1 | "Are reviews and revalidation of identity access for least privilege and separation of duties completed ... at least annually or upon significant changes?" | bundle | X |
| 6.7 | IAM-10.1 | "Is an access process defined and implemented to ensure privileged access roles and rights are granted for a limited period?" | bundle | X |
| 6.8 | IAM-11.1 | "Are processes and procedures for service customers to participate, where applicable, in granting access for agreed, high risk ... privileged access roles defined, implemented, and evaluated?" | bundle | X |
| 6.9 | IAM-12.1 | "Are processes, procedures, and technical measures that ensure identities' activities are identifiable through uniquely associated IDs defined, implemented, and evaluated?" | bundle | X |
| 6.10 | IAM-13.1 | "Are processes ... for authenticating access to systems, applications, and data assets including multifactor authentication for a least-privileged user and sensitive data access defined, implemented, and evaluated?" | bundle | X |
| 6.11 | IAM-13.2 | "Are digital certificates or alternatives that achieve an equivalent security level for system identities adopted?" | bundle | X |
| 6.12 | IAM-14.1 | "Are processes, procedures, and technical measures for the secure management of authentication credentials, including passwords, defined, implemented, and evaluated?" | bundle | X |
| 6.13 | LOG-02.1 | "Are processes, procedures, and technical measures defined, implemented, and evaluated to ensure audit log security and retention?" | bundle | X |
| 6.14 | LOG-03.1 / 03.2 | "Are security-related events identified and monitored within applications and the underlying infrastructure?" / "Is a system defined and implemented to generate alerts to responsible stakeholders based on security events...?" | bundle | X |
| 6.15 | LOG-04.1 | "Is audit log access restricted to authorized identities, and are records of that access maintained?" | bundle | X |
| 6.16 | LOG-05.1 | "Are capabilities implemented and maintained to correlate and monitor security audit logs for the detection of suspicious or anomalous activity...?" | bundle | X |
| 6.17 | LOG-08.1 | "Are technical measures defined, implemented, and evaluated to enable service customers to detect and scrub or tokenize sensitive data from logs...?" | bundle | X |
| 6.18 | LOG-09.1 / 10.1 | "Are audit records generated, and do they contain relevant security information?" / "Are audit records protected from unauthorized access, modification, and deletion?" | bundle | X |
| 6.19 | LOG-12.1 | "Are key lifecycle management events logged and monitored to enable auditing and reporting on cryptographic keys' usage?" | bundle | X |
| 6.20 | CEK-03.1 | "Are data protection at-rest and in-transit, and where applicable in use, provided using cryptographic libraries certified to approved standards?" | bundle | X |
| 6.21 | CEK-08.1 | "Are service providers providing service customers with the capacity to manage their own data encryption keys?" | bundle | X |
| 6.22 | CEK-10.1 | "Are cryptographic keys generated using industry-accepted and approved cryptographic libraries that specify algorithm strength and random number generator specifications?" | bundle | X |
| 6.23 | CEK-11.1 | "Are private keys provisioned for a unique purpose managed, and is cryptography secret?" | bundle | X |
| 6.24 | CEK-12.1 | "Are cryptographic keys rotated based on a cryptoperiod calculated while considering information disclosure risks and legal and regulatory requirements?" | bundle | X |
| 6.25 | CEK-13.1 | "Are cryptographic keys revoked and removed before the end of the established cryptoperiod (when a key is compromised, or an entity is no longer part of the organization)...?" | bundle | X |
| 6.26 | CEK-09.2 | "Are encryption and key management systems, policies, and processes audited (preferably continuously but at least annually)?" | bundle | X |
| 6.27 | BCR-06.1 | "Are the business continuity and operational resilience plans exercised and tested at least annually and when significant changes occur?" | bundle | X |
| 6.28 | BCR-08.1 / 08.3 | "Are backups performed periodically?" / "Can backups be restored appropriately for resiliency?" | bundle | X |
| 6.29 | BCR-10.1 | "Is the disaster response plan exercised annually or when significant changes occur?" | bundle | X |
| 6.30 | CCC-02.1 | "Is a defined quality change control, approval, and testing process, incorporating baselines, testing, and release standards, established, maintained, and implemented?" | bundle | X |
| 6.31 | CCC-05.1 | "Are provisions to limit changes directly impacting service customer-owned environments (tenants) to explicitly authorized requests included within service level agreements?" | bundle | X |
| 6.32 | CCC-07.1 | "Are detection measures implemented with proactive notification if changes deviate from established baselines?" | bundle | X |
| 6.33 | TVM-03.1 | "Are processes ... defined, implemented, and evaluated for vulnerability detection on organizationally managed assets at least monthly?" | bundle | X |
| 6.34 | TVM-07.1 | "Are processes ... defined, implemented, and evaluated for the periodic performance of penetration testing by independent third parties?" | bundle | X |
| 6.35 | TVM-06.1 | "...to identify updates for applications that use third-party or open-source libraries (according to the organization's vulnerability management policy)?" | bundle | X |
| 6.36 | DSP-19.1 | "Are processes, procedures, and technical measures defined and implemented to specify and document physical data locations, including locales where data is processed or backed up?" | bundle | X |
| 6.37 | DSP-16.1 | "Do data retention, archiving, and deletion practices follow business requirements, applicable laws, and regulations?" | bundle | X |
| 6.38 | DSP-02.1 | "Are industry-accepted methods applied for secure data disposal from storage media so information is not recoverable by any forensic means?" | bundle | X |
| 6.39 | DSP-13.1 / 14.1 | "...for the transfer and sub-processing of personal data within the service supply chain..." / "...to disclose details to the data owner of any personal or sensitive data access by sub-processors before processing initiation?" | bundle | X |
| 6.40 | SEF-03.1 | "Is a security incident response plan that includes a communication strategy for notifying relevant internal departments, impacted service customers, and other business-critical relationships ... established...?" | bundle | X |
| 6.41 | SEF-07.2 | "Are these processes and procedures reviewed, updated, and tested at least annually?" (incident response) | bundle | X |
| 6.42 | SEF-08.1 / 08.2 | "Are processes, procedures, and technical measures for security breach notifications defined and implemented?" / "Are material security breaches reported (including any relevant supply chain breaches) as per applicable SLAs, laws, and regulations?" | bundle | X |
| 6.43 | STA-04.1 | "Is the service customer given SSRM guidance detailing information about SSRM applicability throughout the supply chain?" (SSRM = shared security responsibility model) | bundle | X |
| 6.44 | STA-08.1 / 09.1 | "Is an inventory of all supply chain relationships developed and maintained?" / "Is a process defined, implemented, and enforced for establishing a Bill of Material for the service supply chain?" | bundle | X |
| 6.45 | STA-16.1 | "Is a process defined and implemented for conducting risk-based security assessments of the supply chain?" | bundle | X |
| 6.46 | I&S-03.2 / 03.3 | "Are communications between environments, services, and applications encrypted?" / "...restricted to only authenticated and authorized connections, as justified by the business?" | bundle | X |
| 6.47 | I&S-06.1 | "Are applications and infrastructures designed, developed, deployed, and configured such that service customer (tenant) access is appropriately segmented, segregated, monitored, and restricted?" | bundle | X |
| 6.48 | I&S-09.1 | "Are processes, procedures, and defense-in-depth techniques defined, implemented, and evaluated for protection, detection, and timely response to network-based attacks?" | bundle | X |
| 6.49 | I&S-02.1 | "Is resource availability, quality, and capacity planned and monitored in a way that delivers required system performance, as determined by the business?" | bundle | X |

### 6b. Shared Assessments SIG

| # | Item | Quote | URL | Check |
|---|---|---|---|---|
| 6.50 | Not public | "Products are provided to Members, Subscribers, and via a license (Licensee)." (answer starts "No.") | https://sharedassessments.org/sig-faq/ | V |
| 6.51 | Lite vs Core | "The SIG Lite provides a foundation of low-risk level questions for third parties, while the SIG Core provides a comprehensive set of questions for third-party service providers that pose a higher risk." | https://sharedassessments.org/sig-faq/ | V |
| 6.52 | No editing | "According to the Shared Assessments Terms of Use, questions may not be edited without written permission." Up to "100 custom questions" may be added. | https://sharedassessments.org/sig-faq/ | V |
| 6.53 | Question text, count, domain list | Not public / not established: the SIG product pages returned a sign-in interstitial (see last section). | - | - |

### 6c. Vendor Security Alliance (VSA)

| # | Item | Quote | URL | Check |
|---|---|---|---|---|
| 6.54 | Editions and size | "VSA Questionnaire 2027"; CORE "122 questions at most", FULL "278 questions at most", "Sections 21" for both | https://www.vendorsecurityalliance.org/ | V |
| 6.55 | Access | "Free to use for assessing your own vendors. Registration required." / "Your links are personal and work for 14 days" | https://www.vendorsecurityalliance.org/ | V |
| 6.56 | Section names relevant to a relay | "Identity & Access Management", "Data Protection & Cryptography", "Infrastructure, Cloud & Tenant Isolation", "Vulnerability Management & Security Testing", "Secure Development & Software Supply Chain", "Detection, Incident Response & Notification", "Resilience", "Sub-processors, Fourth Parties & Exit", "Assurance & Track Record" | https://www.vendorsecurityalliance.org/ | V |
| 6.57 | What changed | "Sub-processor lists and change notice, fourth-party visibility, and how data is returned and deleted when a contract ends." / "Business continuity, recovery objectives, immutable backups, restore testing and recovery from ransomware now have their own section." | https://www.vendorsecurityalliance.org/ | V |
| 6.58 | Question text | Not read: download needs registration with a name and work email, which this collector does not do. | - | - |

### 6d. Google VSAQ (public JSON)

Files: `questionnaires/webapp.json`, `infrastructure.json`,
`security_privacy_programs.json`, `physical_and_datacenter.json` in
https://github.com/google/vsaq, fetched from
`https://raw.githubusercontent.com/google/vsaq/master/questionnaires/<file>`.

| # | Question id | Quote | File | Check |
|---|---|---|---|---|
| 6.59 | choice `application_ssl_exclusively` | "The web application is reachable exclusively over HTTPS. Even if the user manually edits the URL to start with http://, it won't work..." | webapp.json | X |
| 6.60 | `application_ssl_configuration_keys` | "Are your SSL/TLS private keys appropriately protected on your web servers?" | webapp.json | X |
| 6.61 | choices `application_authentication_sso_*` | "Is your application integrated with any of the following single sign-on (SSO) mechanisms?" Choices: "SAML 2.0", "OpenID Connect / OAuth2 Login", "OpenID 2.0", "LDAP / Active Directory", "Other", "None of the above" | webapp.json | X |
| 6.62 | `application_ssl_cookies_secure` | "If your application supports authentication, are authentication cookies marked with the secure attribute?" | webapp.json | X |
| 6.63 | `warn_application_auth_cookies_no_invalidation` | "Unless sessions are invalidated on logout, an attacker who has stolen a session ID will have access to the user's data until the session expires." | webapp.json | X |
| 6.64 | `tip_application_auth2_self_secure` | "Be sure to ask your penetration testing provider to take a look at the OAuth2 implementation." | webapp.json | X |
| 6.65 | `network_encryption` | "Is encryption and integrity protection in place for all internal network traffic that potentially carries sensitive information (including passwords, emails, files, source code, management traffic, etc.)?" | infrastructure.json | X |
| 6.66 | `network_monitoring_logging` | "Do you retain logs produced by networking devices (such as firewalls, routers, DNS servers, DHCP servers, etc.) for at least six months, and do you monitor them regularly?" | infrastructure.json | X |
| 6.67 | `network_centrallogging` | "Are the logs produced by networking devices ... stored in a central location?" | infrastructure.json | X |
| 6.68 | `network_monitoring_availability` / `network_monitoring_security` | "Do you monitor the availability of your network and the devices on it?" / "Do you monitor your network for security events?" | infrastructure.json | X |
| 6.69 | `servers_logging` | "Are your systems configured to log security-relevant events, such as authentication, data access, etc.?" | infrastructure.json | X |
| 6.70 | `servers_patching` / `servers_patching_schedule_exceptions` | "Do you have a process for installing operating system and application updates and security patches on servers?" / "Do you also have an emergency process for installing patches outside of the regular patching schedule...?" | infrastructure.json | X |
| 6.71 | (id not captured) | "Do you have procedures in place for regularly auditing administrative access to your servers?" | infrastructure.json | X |
| 6.72 | (id not captured) | "Are the backups that are stored on removable media (e.g., disks, tapes, etc.) encrypted?" | infrastructure.json | X |
| 6.73 | `secprog_incidents_procedures` | "Are incident response procedures documented?" | security_privacy_programs.json | X |
| 6.74 | `secprog_incidents_knowhow` | "Do you have the resources to internally conduct incident investigations?" | security_privacy_programs.json | X |
| 6.75 | in `block_third_party_audits` | "How often does an independent third party perform audits of your security and privacy program? (Note: this should not include penetration tests or other technical assessments...)" | security_privacy_programs.json | X |
| 6.76 | `secprog_extaudits_sharereports` | "Are you willing to share a management summary of the most recent audit reports?" | security_privacy_programs.json | X |
| 6.77 | `secprog_vendorsec_owner` | "Has your company selected an individual or team to be responsible for reviewing service providers and subcontractors, to ensure that they sufficiently protect the security and privacy of sensitive information and systems?" | security_privacy_programs.json | X |
| 6.78 | `secprog_vendorsec_clauses` | "Do your written contracts with relevant third parties require them to adequately protect the privacy and security of all confidential information...?" | security_privacy_programs.json | X |
| 6.79 | `dc_howmany` / `dc_countries` | "How many data centers will (potentially) be used to store confidential data?" / "List all countries where data centers are located:" | physical_and_datacenter.json | X |
| 6.80 | `dc_outsourced` | "Do you use Google Cloud, Amazon Web Services, or a similar outsourced, virtual-machine-based data center?" | physical_and_datacenter.json | X |
| 6.81 | `dc_certifications` | "Are the data centers categorized in tiers or certified in some way (e.g., TIA-942, ISO 27001, SSAE-16, etc.)?" | physical_and_datacenter.json | X |

### 6e. Minimum Viable Secure Product (MVSP)

All from https://mvsp.dev/mvsp.en/ (current release page; older versions
linked as v2.0-20221012 and v1.0-20211007). Check: V for every row.

| # | Control | Quote |
|---|---|---|
| 6.82 | 2.1 Single Sign-On | "Implement single sign-on using modern, maintained, and industry-standard protocols for all customers at no additional cost" |
| 6.83 | 1.1 External vulnerability reports | "Publish a vulnerability disclosure policy that outlines the testing scope, provides a legal safe harbor, and gives contact details for security reports" |
| 6.84 | 1.2 Customer testing | "On request, enable your customers or their delegates to test the security of your application" |
| 6.85 | 1.3 Self-assessment | "Perform and make available security self-assessments for each qualifying product/service, using the latest MVSP release, at least annually" |
| 6.86 | 1.4 External testing | "Contract a security vendor to perform comprehensive penetration tests of your products, services, and dependent systems, at least annually" |
| 6.87 | 1.6 Compliance | "Ensure data localization requirements are implemented in line with local regulations and contractual obligations" |
| 6.88 | 1.7 Incident handling | "Notify relevant parties about any security breach that affects sensitive information no later than 72 hours upon discovery, and upon learning any additional details of the breach" |
| 6.89 | 2.7 Logging | "Logs must include user ID, IP address, valid timestamp, type of action performed, and object of this action. Logs must be stored for at least 30 days at no additional charge, and should not contain sensitive data or payloads." |
| 6.90 | 2.7 Logging (what) | "Authentication events (success and failure)" / "Security relevant configuration changes (including disabling logging)" / "Application owner access to customer data (access transparency)" |
| 6.91 | 2.8 Encryption | "Use modern, maintained, and industry-standard means of encryption to protect sensitive data in transit between systems, and at rest in online data storages and backups" |
| 6.92 | 3.4 Time to fix | "Produce and deploy patches to address application vulnerabilities that materially impact security within 90 days of discovery" |
| 6.93 | 3.5 Build and release | "Must use a version control system and consistent build process that generates provenance describing how the artifact was built (SLSA Build Level 1)" |
| 6.94 | 4.2 Logical access | "Ensure remote access to customer data or production systems requires the use of Multi-Factor Authentication" / "Perform regular reviews of access to validate need to know" |
| 6.95 | 4.3 Sub-processors | "Maintain a list of third-party companies with access to customer data, and make it available to clients and business partners upon request" |
| 6.96 | 4.4 Backup and Disaster recovery | "Securely backup all data to a different location than where the application is running" / "Maintain and test disaster recovery plans ... at least annually or after significant changes" |
| 6.97 | Scope ("enterprise") | "...a list of essential application security controls that should be implemented in enterprise-ready products and services." |

## 7. SOC 2 (AICPA)

| # | Item | Quote | URL | Check |
|---|---|---|---|---|
| 7.1 | Five categories | "The 2017 Trust Services Criteria for Security, Availability, Processing Integrity, Confidentiality, and Privacy (With Revised Points of Focus - 2022) (2017 TSC) presents control criteria established by the AICPA's Assurance Services Executive Committee (ASEC)..." | https://www.aicpa-cima.com/resources/download/2017-trust-services-criteria-with-revised-points-of-focus-2022 | V |
| 7.2 | The criteria text | The PDF ("Trust-services-criteria.pdf", "554.3 KB") sits behind "FREE ACCOUNT ACCESS"; not downloaded. The CC1-CC9, A1 series names are therefore **not established** from the AICPA here. | same URL | V (gate) |
| 7.3 | Update pending | Published "Oct 28, 2026": the working group "is seeking public comment on the exposure draft through Jan. 15, 2027"; "the proposed 2027 SOC 2 Trust Services Criteria would be effective for engagements beginning on or after Dec. 31, 2027" | https://www.aicpa-cima.com/news/article/aicpa-proposes-update-of-soc-2-r-trust-services-criteria-to-enhance-the-relevance-usability-and-value-of-cpas-reports | W |
| 7.4 | Which categories vendors claim | One vendor's own wording: "...meeting AICPA's Trust Services Criteria for security, availability, and confidentiality." | https://tailscale.com/security | V |

## 8. GDPR

Text read on gdpr-info.eu (a private reproduction of the regulation, not
the official journal). eur-lex.europa.eu could not be fetched (last section).

| # | Article | Quote | URL | Check |
|---|---|---|---|---|
| 8.1 | Art. 28(1) | "...the controller shall use only processors providing sufficient guarantees to implement appropriate technical and organisational measures..." | https://gdpr-info.eu/art-28-gdpr/ | V |
| 8.2 | Art. 28(2) sub-processors | "The processor shall not engage another processor without prior specific or general written authorisation of the controller." With general authorisation, the processor "shall inform the controller of any intended changes concerning the addition or replacement of other processors" | https://gdpr-info.eu/art-28-gdpr/ | V |
| 8.3 | Art. 28(3) contract (DPA) | "Processing by a processor shall be governed by a contract or other legal act under Union or Member State law, that is binding on the processor with regard to the controller..." | https://gdpr-info.eu/art-28-gdpr/ | V |
| 8.4 | Art. 28(4) flow-down | "...the same data protection obligations as set out in the contract ... shall be imposed on that other processor..." | https://gdpr-info.eu/art-28-gdpr/ | V |
| 8.5 | Art. 33(1) | "...the controller shall without undue delay and, where feasible, not later than 72 hours after having become aware of it, notify the personal data breach to the supervisory authority..." | https://gdpr-info.eu/art-33-gdpr/ | V |
| 8.6 | Art. 33(2) processor duty | "The processor shall notify the controller without undue delay after becoming aware of a personal data breach." | https://gdpr-info.eu/art-33-gdpr/ | V |

## Could not fetch / not established

- **Tailscale pricing compare table**: https://tailscale.com/pricing was
  fetched, but the per-plan check marks are icons. Not established from
  that table: which plans tick "SSO with any IdP", "Regional routing",
  "Custom authentication periods", "Access to Support SLAs". Tailnet lock
  and SSH session recording are not rows on the pricing page; their doc
  pages say "available for the Personal and Enterprise plans" (quoted as
  written; whether Standard and Premium are really excluded is not
  established).
- **Tailscale PAM**: where PAM session recordings are stored and what PAM
  costs: not established (pricing says "Contact sales").
- **Tailscale bug bounty**: not mentioned on https://tailscale.com/security.
  https://tailscale.com/kb/1183/compliance fetched but yielded no usable
  text for SOC/ISO terms.
- **ngrok**: https://ngrok.com/docs/iam/ip-restrictions/ returned 404 (the
  doc path has moved; IP restrictions are sourced from the pricing page
  only). A contractual uptime percentage: not found on the pages read.
  Enterprise prices: "Contact us". Trust-centre documents (SOC 2 report,
  pen test report, CAIQ Lite) need an access request; not read.
- **Cloudflare Zero Trust plan page**:
  https://www.cloudflare.com/plans/zero-trust-services/ is rendered by
  script; neither curl nor WebFetch returned plan names, prices, the free
  plan's user limit or its IdP support. Not established: free-plan seat
  limit, per-user price, whether the 100% uptime SLA text covers Access
  and Tunnel (the Enterprise SLA defers to "the relevant Service-Specific
  SLA"). The plan names Free / Standard / Enterprise come only from the
  log-retention table.
- **Cloudflare SSH**: no sentence on the page read says in words that
  Cloudflare "terminates" SSH; row 3.13 is an inference.
- **Teleport**: https://goteleport.com/pricing/ is a contact form, no
  prices. https://goteleport.com/legal/sla/ returned 404; the 99.9% figure
  is from the Cloud FAQ. Four doc URLs redirected and were read at their
  new paths (shown in the table).
- **Coder**: prices are not shown ("Annually per user"). Which plan
  includes SCIM is not stated on the page read;
  https://coder.com/docs/admin/users/oidc-auth/scim returned 404.
- **Ona (Gitpod)**: https://ona.com/pricing is a contact form; no tiers or
  prices. SCIM: not found on the pages read.
- **CSA CAIQ v4.0.x**: the v4.0 artifact page requires an account; the
  v4.1 bundle was used instead.
  https://cloudsecurityalliance.org/artifacts/consensus-assessments-initiative-questionnaire-v4-0-3
  returned 404. No filled CAIQ from the STAR registry was read.
- **Shared Assessments SIG**: https://sharedassessments.org/sig/ and
  https://sharedassessments.org/sig-lite/ returned a "Checking your
  sign-in..." interstitial to both curl and WebFetch. Question counts,
  the risk-domain list and prices: not established. The question text is
  licensed, not public.
- **VSA**: https://www.vendorsecurityalliance.org/questionnaire and
  /questionnaire2023.html returned 404. Question text needs registration;
  not read.
- **AICPA Trust Services Criteria PDF**: behind a free-account login; the
  names of the common criteria series (CC1-CC9), A1, C1, PI1, P-series were
  not read at the source and are not recorded here.
- **EUR-Lex**: https://eur-lex.europa.eu/legal-content/EN/TXT/HTML/?uri=CELEX:32016R0679
  and https://eur-lex.europa.eu/eli/reg/2016/679/oj/eng returned HTTP 202
  with an empty body to curl, and empty content to WebFetch. GDPR quotes
  are from gdpr-info.eu.
- **GitHub Codespaces**: no statement read about a Codespaces-specific SLA
  or about where the Codespaces connection relay runs.
