package edgestore

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
)

// write is one method's writes and their durability. The database runs at
// synchronous NORMAL, where a power loss or kernel crash can roll back the
// last commits; a full write commits at synchronous FULL, which fsyncs the
// WAL and with it every commit before. A write is full when rolling it
// back would give access back or change who owns or may reach a server.
// TestEveryWriteHasAClass keeps this list complete.
type write struct {
	name string
	full bool
}

var (
	wSignIn           = write{name: "SignIn", full: true}
	wAcceptTerms      = write{name: "AcceptTerms", full: true}
	wCreateSession    = write{name: "CreateSession"}
	wUseSession       = write{name: "UseSession"}
	wDeleteSession    = write{name: "DeleteSession", full: true}
	wCreateDeviceAuth = write{name: "CreateDeviceAuth"}
	// DecideDeviceAuth is full only when it denies: a pending request
	// grants nothing, and a rolled-back denial could be approved again.
	wDecideDeviceAuth = write{name: "DecideDeviceAuth", full: true}
	wPollDeviceAuth   = write{name: "PollDeviceAuth"}
	wDeleteDeviceAuth = write{name: "DeleteDeviceAuth"}
	// A rolled-back redeem would restore an approved, unspent code.
	wRedeemDeviceAuth = write{name: "RedeemDeviceAuth", full: true}
	wUseDevice        = write{name: "UseDevice"}
	wDeleteDevice     = write{name: "DeleteDevice", full: true}
	wRecordReach      = write{name: "RecordReach", full: true}
	wDeletionApplied  = write{name: "DeletionApplied", full: true}
	wAddEgress        = write{name: "AddEgress", full: true}
	wUseConnector     = write{name: "UseConnector"}
	wStopRecording    = write{name: "StopRecording"}
	wRefreshEnrolled  = write{name: "RefreshEnrolled"}
	// EnrollServer is full only when it changes the access policy.
	wEnrollServer     = write{name: "EnrollServer", full: true}
	wReplaceDirectory = write{name: "replaceDirectory"}
	wRecordClaim      = write{name: "RecordClaim", full: true}
	wInstallProvision = write{name: "InstallProvision", full: true}
	wProvisionServer  = write{name: "ProvisionServer", full: true}
	wTransferOwner    = write{name: "TransferOwner", full: true}
	wDropOwner        = write{name: "DropOwner", full: true}
	wDeleteServer     = write{name: "DeleteServer", full: true}
	wDeleteOwned      = write{name: "DeleteOwnedServer", full: true}
	wBlockServer      = write{name: "BlockServer", full: true}
	wUnblockServer    = write{name: "UnblockServer", full: true}
	wBlockAccount     = write{name: "BlockAccount", full: true}
	wUnblockAccount   = write{name: "UnblockAccount", full: true}
	wDeleteAccount    = write{name: "DeleteAccount", full: true}
	wRecordPairs      = write{name: "RecordPairs", full: true}
	wPrepare          = write{name: "prepare", full: true}
	// RecordSigning makes the edge refuse unsigned control messages from
	// the server, and AcceptUnsigned lifts that.
	wRecordSigning  = write{name: "RecordSigning", full: true}
	wAcceptUnsigned = write{name: "AcceptUnsigned", full: true}
)

// normalUnless is w, made ordinary when full is false.
func (w write) normalUnless(full bool) write {
	w.full = w.full && full
	return w
}

// syncFor sets c to commit at w's level. SQLite refuses the change inside
// a transaction, so it runs before BEGIN; release resets it.
func syncFor(ctx context.Context, c *sql.Conn, w write) error {
	if !w.full {
		return nil
	}
	if _, err := c.ExecContext(ctx, `PRAGMA synchronous = FULL`); err != nil {
		return fmt.Errorf("edgestore: %s: commit at synchronous FULL: %w", w.name, err)
	}
	return nil
}

// release returns c to the pool at synchronous NORMAL. A connection that
// cannot be reset is discarded, so the pool opens a new one at the
// level the connection string sets.
func release(ctx context.Context, c *sql.Conn, w write) {
	if w.full {
		if _, err := c.ExecContext(context.WithoutCancel(ctx), `PRAGMA synchronous = NORMAL`); err != nil {
			c.Raw(func(any) error { return driver.ErrBadConn }) //nolint:errcheck // the error discards the connection
		}
	}
	c.Close() //nolint:errcheck // returns the connection to the pool
}
