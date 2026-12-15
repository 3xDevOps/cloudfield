//go:build integration

package store

import "database/sql"

// MigrateForIntegration builds a fresh database at a past schema version
// for server upgrade tests.
func MigrateForIntegration(db *sql.DB, version int) error {
	return migrateTo(db, version)
}
