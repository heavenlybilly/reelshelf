package webapp

import (
	"database/sql"
	"testing"
)

func testSetupSecret(t *testing.T, db *sql.DB) string {
	t.Helper()
	secret, err := GenerateSetupSecret(db)
	if err != nil {
		t.Fatal(err)
	}
	return secret
}
