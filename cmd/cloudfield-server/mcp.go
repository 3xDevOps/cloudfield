package main

import (
	"context"
	"flag"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/cloudfield-ai/cloudfield/internal/mcpbridge"
)

// mcp runs the in-container MCP bridge. It is deliberately absent from the
// usage text: no operator runs it. The server stages this binary into a run
// container read-only and the agent's harness launches it there, on stdio,
// against the coordination socket mounted with it.
func mcp(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	socket := fs.String("socket", "", "socket to bridge (default: the session coordination socket, or the assistant socket with --assistant)")
	assistant := fs.Bool("assistant", false, "serve the member assistant's tools instead of the session coordination tools")
	methods := fs.String("methods", "", "with --assistant, comma-separated methods: serve only the tools that call nothing else")
	memory := fs.Bool("memory", false, "with --assistant, also serve the Assistant's memory tools")
	screens := fs.Bool("screens", false, "with --memory, offer every screen kind of cloudfield_present, not only rule")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var offered []string
	if *methods != "" {
		offered = strings.Split(*methods, ",")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return mcpbridge.Run(ctx, mcpbridge.Config{Socket: *socket, Assistant: *assistant, Methods: offered, Memory: *memory, Screens: *screens})
}
