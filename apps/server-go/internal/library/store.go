package library

import (
	"database/sql"
	"encoding/json"
	"errors"
)

const mediaFileJSON = `SELECT json_object(
	'id', f.id, 'relativePath', f.relative_path,
	'displayName', coalesce(m.original_title, f.display_name),
	'originalFileName', f.original_file_name, 'extension', f.extension,
	'structureStatus', f.structure_status, 'sizeBytes', f.size_bytes,
	'modifiedAt', strftime('%Y-%m-%dT%H:%M:%fZ', CAST(f.modified_at AS INTEGER)/1000.0, 'unixepoch'),
	'movie', CASE WHEN m.id IS NOT NULL THEN json_object(
		'id', m.id, 'originalTitle', m.original_title, 'releaseYear', m.release_year,
		'tmdbId', m.tmdb_id, 'imdbId', m.imdb_id, 'localizedTitle', m.localized_title,
		'overview', m.overview, 'originalLanguage', m.original_language,
		'runtimeMinutes', m.runtime_minutes, 'posterPath', m.poster_path,
		'backdropPath', m.backdrop_path, 'voteAverage', m.vote_average,
		'metadataMatchStatus', coalesce(m.metadata_match_status, 'not_requested'),
		'metadataMatchLocked', json(CASE WHEN m.metadata_match_locked != 0 THEN 'true' ELSE 'false' END),
		'metadataCheckedAt', strftime('%Y-%m-%dT%H:%M:%fZ', m.metadata_checked_at/1000.0, 'unixepoch'),
		'metadataError', m.metadata_error
	) END) AS file
	FROM media_files f LEFT JOIN movies m ON m.id = f.movie_id
	WHERE f.trashed_at IS NULL`

func listJSON(db *sql.DB, query string, args ...any) ([]json.RawMessage, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []json.RawMessage{}
	for rows.Next() {
		var item string
		if err := rows.Scan(&item); err != nil {
			return nil, err
		}
		result = append(result, json.RawMessage(item))
	}
	return result, rows.Err()
}

func (s *service) readFile(id int64) (json.RawMessage, error) {
	var file string
	err := s.db.QueryRow(mediaFileJSON+" AND f.id = ?", id).Scan(&file)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fileNotFound()
	}
	return json.RawMessage(file), err
}

const latestScanJSON = `SELECT json_object(
		'id', id, 'status', status, 'trigger', trigger,
		'startedAt', strftime('%Y-%m-%dT%H:%M:%fZ', started_at/1000.0, 'unixepoch'),
		'completedAt', strftime('%Y-%m-%dT%H:%M:%fZ', completed_at/1000.0, 'unixepoch'),
		'addedFiles', added_files, 'changedFiles', changed_files, 'removedFiles', removed_files,
		'discoveredFiles', discovered_files, 'errorCount', error_count, 'errorMessage', error_message,
		'errors', json(coalesce((SELECT json_group_array(json_object(
			'relativePath', relative_path, 'code', code, 'message', message))
			FROM (SELECT relative_path, code, message FROM library_scan_errors
				WHERE scan_id = library_scans.id ORDER BY id LIMIT 100)), '[]')))
		FROM library_scans ORDER BY id DESC LIMIT 1`

func (s *service) state() (any, error) {
	// Read status and files from the same SQLite snapshot.
	var state string
	err := s.db.QueryRow(`SELECT json_object(
		'files', json((SELECT json_group_array(json(file))
			FROM (`+mediaFileJSON+`
				ORDER BY coalesce(m.original_title, f.display_name) COLLATE NOCASE,
					f.relative_path COLLATE NOCASE))),
		'mediaConfigured', json(CASE WHEN coalesce(media_path, '') <> '' THEN 'true' ELSE 'false' END),
		'tmdbConfigured', json(CASE WHEN ? THEN 'true' ELSE 'false' END),
		'scan', json((`+latestScanJSON+`)))
		FROM app_settings WHERE id = 1`, s.tmdb).Scan(&state)
	return json.RawMessage(state), err
}

func (s *service) trashState() (any, error) {
	files, err := listJSON(s.db, `SELECT json_object(
		'id', id, 'displayName', display_name, 'originalRelativePath', original_relative_path,
		'sizeBytes', size_bytes,
		'trashedAt', strftime('%Y-%m-%dT%H:%M:%fZ', trashed_at/1000.0, 'unixepoch'))
		FROM media_files WHERE trashed_at IS NOT NULL ORDER BY trashed_at DESC`)
	return map[string]any{"files": files}, err
}
