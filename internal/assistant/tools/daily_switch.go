package tools

import "github.com/3xDevOps/cloudfield/internal/secretscreen"

// dailyMethods are the methods of accessTiers the socket serves only while
// the server's assistant-actions option is on as well. Each is confirmed.
var dailyMethods = map[string]bool{}

// DailyMethodForTest adds method to accessTiers as a confirmed method
// behind assistant-actions, with its shape, until restore.
func DailyMethodForTest(method string, shape secretscreen.Shape) (restore func()) {
	undo := AccessMethodForTest(method, true, shape)
	dailyMethods[method] = true
	return func() {
		delete(dailyMethods, method)
		undo()
	}
}
