package main

func init() {
	register(command{
		name:    "reopen",
		short:   "the same as cloudfield resume",
		usage:   "cloudfield reopen <session-id> [--account <member-id>] [--login <name>] [--on-its-own]",
		example: "cloudfield reopen run-d6ay38tj8j",
		flags:   true,
		run:     func(args []string) error { return runResume("reopen", args) },
	})
}
