package coordtransport

import "github.com/cloudfield-ai/cloudfield/internal/protocol"

const MethodEnvironmentInstall = "environment.install.v1"

func init() {
	ConfirmedMethods = append(ConfirmedMethods, protocol.MethodDailyEnvironment, MethodEnvironmentInstall)
}
