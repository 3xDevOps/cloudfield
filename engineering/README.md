# Engineering reference

Start with [Contributing](../CONTRIBUTING.md) to build and test Cloudfield.
Use this directory for contributor guides, design records and engineering
notes worth keeping. This is a public repository. Keep private plans,
credentials and session logs out of it.

For a change to how people use Cloudfield, update the relevant
[user guide](../docs/README.md) in the same pull request. The product
embeds top-level Markdown files from `docs/`.

Edit each existing reference at the linked path, including those still
under `docs/`. Put new contributor guides here and add them to this index.

## Build and test

- [Choose a test suite](../docs/testing.md#which-suite-to-run) and
  [capture PR screenshots](../docs/testing.md#pictures-for-a-pull-request).
- [Add an agent or an adapter](../docs/adapters.md).
- [Work on the dashboard](../docs/dashboard-frontend.md) and
  [follow the UI conventions](../docs/styles.md).
- [Build the VM helper](../docs/vm-guest.md).

## Shared user and contributor guides

Keep these references in the user guides. Contributors use the same pages.

- [Dashboard gateways](../docs/local-gateway.md)
- [Session coordination](../docs/coordination.md)
- [MCP bridge](../docs/mcp-bridge.md)

## Maintain listings and examples

- [Prepare the ChatGPT plugin](../docs/chatgpt-plugin.md) or
  [the Claude connector listing](../docs/claude-connector.md).
- [Record the README demo](../docs/media/README.md).
- [Connector policy drafts](../docs/legal/) are for review only.

## Read design records

- [Dated plans](../docs/plans/) record decisions at the time of writing.
- [Separating agents from execution](../docs/agent-execution-separation.md)
  describes a proposed change.
- [Knowledge](../docs/knowledge.md) describes an experimental store.
