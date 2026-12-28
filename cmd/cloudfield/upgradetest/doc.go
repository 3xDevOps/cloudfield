// Package upgradetest holds the client installation test apart from cmd/cloudfield,
// so the suite's root integration job runs it and not the CLI's unit tests.
// This file lets the package load on every system; the test is Linux only.
package upgradetest
