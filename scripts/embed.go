// Package scripts embeds the host scripts the cloudfield-server binary runs.
package scripts

import _ "embed"

// InstallSysbox is install-sysbox.sh, the pinned Sysbox installer.
//
//go:embed install-sysbox.sh
var InstallSysbox string
