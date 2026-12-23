package harness

import _ "embed"

// The CopyArgs scripts, which the agent's own runtime runs in its sandbox.
var (
	//go:embed copy_gemini.js
	geminiCopy string
	//go:embed copy_opencode.js
	openCodeCopy string
)

// ompCopy starts omp without tools, which leaves out MCP servers and
// extensions. When the conversation's model comes from an extension, omp then
// exits before it is ready, and starts again with them.
const ompCopy = `omp "$@" --no-tools; code=$?; [ $code = 1 ] || exit $code; exec omp "$@"`

var piCopyArgs = []string{"pi", "--mode", "rpc", "--session", SessionPlaceholder, "--no-tools", "--no-extensions", "--no-mcp",
	"--no-skills", "--no-prompt-templates", "--no-themes", "--no-context-files", "--no-approve", "--offline"}
