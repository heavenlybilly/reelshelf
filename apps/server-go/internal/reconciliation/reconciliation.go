// Package reconciliation applies a completed filesystem scan to the library database.
package reconciliation

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"reelshelf/server/internal/mediascan"
)

const scanErrorLimit = 100

type Input struct {
	ScanID int64               `json:"scanId"`
	Files  []mediascan.File    `json:"files"`
	Errors []mediascan.Failure `json:"failures"`
}

type indexedFile struct {
	id         int64
	size       int64
	modifiedAt float64
	movieID    sql.NullInt64
}

func OpenWithMode(databasePath, mode string) (*sql.DB, error) {
	path, err := filepath.Abs(databasePath)
	if err != nil {
		return nil, err
	}
	databaseURL := url.URL{
		Scheme:   "file",
		Path:     "/" + strings.TrimPrefix(filepath.ToSlash(path), "/"),
		RawQuery: "mode=" + mode + "&_foreign_keys=on&_busy_timeout=5000&_txlock=immediate",
	}
	return sql.Open("sqlite3", databaseURL.String())
}

func ApplyDB(db *sql.DB, input Input) error {
	if input.ScanID <= 0 || input.Files == nil || input.Errors == nil {
		return errors.New("incomplete scan result")
	}

	// Acquire the write lock before reading current rows on the shared database.
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := apply(tx, input); err != nil {
		return err
	}
	return tx.Commit()
}

func apply(tx *sql.Tx, input Input) error {
	existing, err := loadActiveFiles(tx)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	added, changed, removed := 0, 0, 0
	for _, file := range input.Files {
		canonicalID, err := canonicalMovie(tx, file, now)
		if err != nil {
			return err
		}
		previous, found := existing[file.RelativePath]
		if !found {
			if err := insertFile(tx, file, canonicalID, now.UnixMilli()); err != nil {
				return err
			}
			added++
			continue
		}
		if err := updateFile(tx, file, previous, canonicalID, now.UnixMilli()); err != nil {
			return err
		}
		if previous.size != file.SizeBytes || previous.modifiedAt != file.ModifiedAt {
			changed++
		}
		delete(existing, file.RelativePath)
	}

	// A partial walk cannot establish that an indexed file disappeared.
	if len(input.Errors) == 0 {
		for _, file := range existing {
			if _, err := tx.Exec("DELETE FROM media_files WHERE id = ?", file.id); err != nil {
				return err
			}
			removed++
		}
	}
	return completeScan(tx, input, now.UnixMilli(), added, changed, removed)
}

func loadActiveFiles(tx *sql.Tx) (map[string]indexedFile, error) {
	rows, err := tx.Query(`
		SELECT relative_path, id, size_bytes, modified_at, movie_id
		FROM media_files WHERE trashed_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	files := make(map[string]indexedFile)
	for rows.Next() {
		var path string
		var file indexedFile
		if err := rows.Scan(&path, &file.id, &file.size, &file.modifiedAt, &file.movieID); err != nil {
			return nil, err
		}
		files[path] = file
	}
	return files, rows.Err()
}

func canonicalMovie(tx *sql.Tx, file mediascan.File, now time.Time) (sql.NullInt64, error) {
	if file.StructureStatus != mediascan.Valid || file.CanonicalTitle == nil || file.CanonicalYear == nil {
		return sql.NullInt64{}, nil
	}
	title, year := *file.CanonicalTitle, *file.CanonicalYear
	if title == "" || title == "." || title == ".." || strings.ContainsAny(title, "/\\") ||
		strings.IndexFunc(title, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
		return sql.NullInt64{}, errors.New("invalid canonical movie title")
	}
	if year < 1888 || year > now.Year()+1 {
		return sql.NullInt64{}, errors.New("invalid canonical movie year")
	}

	var id int64
	err := tx.QueryRow(`
		SELECT id FROM movies
		WHERE original_title = ? COLLATE NOCASE AND release_year = ?`, title, year).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		result, err := tx.Exec(`
			INSERT INTO movies (original_title, release_year, tmdb_id, imdb_id, created_at, updated_at)
			VALUES (?, ?, NULL, NULL, ?, ?)`, title, year, now.UnixMilli(), now.UnixMilli())
		if err != nil {
			return sql.NullInt64{}, err
		}
		id, err = result.LastInsertId()
		return sql.NullInt64{Int64: id, Valid: err == nil}, err
	}
	return sql.NullInt64{Int64: id, Valid: err == nil}, err
}

func insertFile(tx *sql.Tx, file mediascan.File, movieID sql.NullInt64, now int64) error {
	_, err := tx.Exec(`
		INSERT INTO media_files
			(relative_path, display_name, original_file_name, extension, structure_status,
			movie_id, size_bytes, modified_at, discovered_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		file.RelativePath, file.DisplayName, file.OriginalFileName, file.Extension, file.StructureStatus,
		movieID, file.SizeBytes, file.ModifiedAt, now, now)
	return err
}

func updateFile(tx *sql.Tx, file mediascan.File, previous indexedFile, movieID sql.NullInt64, now int64) error {
	if previous.movieID.Valid {
		movieID = previous.movieID
	}
	_, err := tx.Exec(`
		UPDATE media_files
		SET display_name = ?, original_file_name = ?, extension = ?, structure_status = ?,
			movie_id = ?, size_bytes = ?, modified_at = ?, last_seen_at = ?
		WHERE id = ?`,
		file.DisplayName, file.OriginalFileName, file.Extension, file.StructureStatus,
		movieID, file.SizeBytes, file.ModifiedAt, now, previous.id)
	return err
}

func completeScan(tx *sql.Tx, input Input, now int64, added, changed, removed int) error {
	status := "completed"
	if len(input.Errors) != 0 {
		status = "completed_with_errors"
	}
	for _, failure := range input.Errors[:min(len(input.Errors), scanErrorLimit)] {
		if _, err := tx.Exec(`
			INSERT INTO library_scan_errors (scan_id, relative_path, code, message)
			VALUES (?, ?, ?, ?)`, input.ScanID, failure.RelativePath, failure.Code, failure.Message); err != nil {
			return err
		}
	}
	result, err := tx.Exec(`
		UPDATE library_scans SET status = ?, completed_at = ?, added_files = ?,
			changed_files = ?, removed_files = ?, discovered_files = ?, error_count = ?, error_message = NULL
		WHERE id = ? AND status = 'running'`,
		status, now, added, changed, removed, len(input.Files), len(input.Errors), input.ScanID)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("scan %d is not running", input.ScanID)
	}
	return nil
}
