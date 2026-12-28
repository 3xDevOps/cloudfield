// Package serverunit names the server's systemd unit. It is apart from
// serversetup so the CLI, which runs on every platform, can print restart
// lines without importing the server's setup code.
package serverunit

// Name is the server's unit, without the .service suffix.
const Name = "cloudfield-server"

// RestartName returns the unit name for restart instructions.
func RestartName() string { return Name }
