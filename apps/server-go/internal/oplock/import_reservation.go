package oplock

import (
	"context"
	"database/sql"
	"strings"
)

// ImportReservation checks durable import intentions while the common gate is
// held. Paths may identify a file or a directory within their own domain.
// MovieID is used for operations that change a selected card's metadata.
type ImportReservation struct {
	MediaPath     string
	DownloadsPath string
	MovieID       int64
}

func ImportReserved(ctx context.Context, db *sql.DB, target ImportReservation) (bool, error) {
	media := strings.TrimSuffix(target.MediaPath, "/")
	downloads := strings.TrimSuffix(target.DownloadsPath, "/")
	var reserved bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM file_imports
 WHERE state IN ('queued','running','partial','recovery_required') AND (
 (?<>'' AND (target_relative_path=? COLLATE NOCASE OR substr(target_relative_path,1,length(?)+1)=(?||'/') COLLATE NOCASE)) OR
 (?<>'' AND (source_relative_path=? COLLATE NOCASE OR substr(source_relative_path,1,length(?)+1)=(?||'/') COLLATE NOCASE)) OR
 (? > 0 AND target_movie_id=?)))`, media, media, media, media, downloads, downloads, downloads, downloads, target.MovieID, target.MovieID).Scan(&reserved)
	return reserved, err
}
