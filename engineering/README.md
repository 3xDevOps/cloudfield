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

- [Check contributions](contributions/README.md).
- [Choose a test suite](testing.md#which-suite-to-run) and
  [capture PR screenshots](testing.md#pictures-for-a-pull-request).
- [Add an agent or an adapter](adapters.md).
- [Work on the dashboard](dashboard-frontend.md) and
  [follow the design system](design-system/README.md).
- [Build the VM helper](vm-guest.md).
- [Set and measure team limits on one machine](team-limits.md).

## Shared user and contributor guides

Keep these references in the user guides. Contributors use the same pages.

- [Dashboard gateways](../docs/local-gateway.md)
- [Session coordination](../docs/coordination.md)
- [MCP bridge](../docs/mcp-bridge.md)

## Maintain listings and examples

- [Prepare the ChatGPT plugin](chatgpt-plugin.md) or
  [the Claude connector listing](claude-connector.md).
- [Record the README demo](media/README.md).
- [Connector policy drafts](legal/) are for review only.

## Read design records

- Browse the [Assistant liaison research](plans/assistant-liaison/research/),
  [knowledge layer evidence](plans/knowledge-layer/) and
  [mobile screenshots](plans/mobile/).
- [Separating agents from execution](agent-execution-separation.md)
  describes a proposed change.
- [The certified worker link](certified-worker-link.md) records what
  crosses the link of a worker with no host record.
- [How a joined machine works](joined-machines.md) records the link of a
  joined host, when its VMs freeze, and the preview worker commands.
- [The controller-only server](controller-only.md) records what a server
  whose sessions all run on workers leaves out.
- [Knowledge](knowledge.md) describes an experimental store.
