package webapp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestMigrationJournalPreservesExistingDatabase(t *testing.T) {
	migrations := "../../migrations"
	path := filepath.Join(t.TempDir(), "existing.sqlite")
	db, err := OpenDatabase(path, migrations)
	if err != nil {
		t.Fatal(err)
	}
	var journal struct {
		Entries []struct {
			Tag  string `json:"tag"`
			When int64  `json:"when"`
		} `json:"entries"`
	}
	data, err := os.ReadFile(filepath.Join(migrations, "meta", "_journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &journal); err != nil {
		t.Fatal(err)
	}
	for _, migration := range journal.Entries {
		source, err := os.ReadFile(filepath.Join(migrations, migration.Tag+".sql"))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(source)
		var recorded string
		if err := db.QueryRow("SELECT hash FROM __drizzle_migrations WHERE created_at=?", migration.When).Scan(&recorded); err != nil || recorded != hex.EncodeToString(sum[:]) {
			t.Fatalf("migration %s: %q, %v", migration.Tag, recorded, err)
		}
	}
	if _, err := db.Exec("UPDATE app_settings SET media_path='/data/media',revision=9 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = OpenDatabase(path, migrations)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count, revision int
	var media string
	if err := db.QueryRow("SELECT count(*) FROM __drizzle_migrations").Scan(&count); err != nil || count != len(journal.Entries) {
		t.Fatalf("migration count: %d, %v", count, err)
	}
	if err := db.QueryRow("SELECT media_path,revision FROM app_settings WHERE id=1").Scan(&media, &revision); err != nil || media != "/data/media" || revision != 9 {
		t.Fatalf("settings: %q %d %v", media, revision, err)
	}
}
