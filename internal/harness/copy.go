package harness

import _ "embed"

// The CopyArgs scripts, which the agent's own runtime runs in its sandbox.
var (
	//go:embed copy_gemini.js
	geminiCopy string
	//go:embed copy_opencode.js
	openCodeCopy string
)

var piCopyArgs = []string{"pi", "--mode", "rpc", "--session", SessionPlaceholder, "--no-tools", "--no-extensions", "--no-mcp",
	"--no-skills", "--no-prompt-templates", "--no-themes", "--no-context-files", "--no-approve", "--offline"}
