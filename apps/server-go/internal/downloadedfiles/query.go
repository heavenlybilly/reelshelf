package downloadedfiles

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"reelshelf/server/internal/fileguard"
)

const (
	DefaultListLimit = 100
	MaxListLimit     = 500
)

type fileRow struct {
	id           int64
	relativePath string
	fileType     string
	sizeBytes    int64
	modifiedAt   int64
	fileIdentity string
	firstSeenAt  int64
	lastSeenAt   int64
	availability string
	completeness string
	hintTitle    sql.NullString
	hintYear     sql.NullInt64
	hintTMDBID   sql.NullInt64
	comment      sql.NullString
	version      int
	trashed      bool
}

const fileRowColumns = `id, relative_path, file_type, size_bytes, modified_at,
	coalesce(file_identity, ''), first_seen_at, last_seen_at, availability_state,
	completeness_state, movie_hint_title, movie_hint_year, movie_hint_tmdb_id,
	download_comment, version, trashed_at IS NOT NULL`

func scanFileRow(rows *sql.Rows) (fileRow, error) {
	var row fileRow
	err := rows.Scan(&row.id, &row.relativePath, &row.fileType, &row.sizeBytes, &row.modifiedAt, &row.fileIdentity, &row.firstSeenAt, &row.lastSeenAt, &row.availability, &row.completeness, &row.hintTitle, &row.hintYear, &row.hintTMDBID, &row.comment, &row.version, &row.trashed)
	return row, err
}

func scanFileRows(rows *sql.Rows) ([]fileRow, error) {
	result := []fileRow{}
	for rows.Next() {
		row, err := scanFileRow(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

func loadFileRows(ctx context.Context, db *sql.DB, id int64) ([]fileRow, error) {
	query := `SELECT ` + fileRowColumns + ` FROM downloaded_files`
	args := []any{}
	if id > 0 {
		query += ` WHERE id = ?`
		args = append(args, id)
	}
	query += ` ORDER BY relative_path COLLATE NOCASE, id`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanFileRows(rows)
}

// ListOptions filters indexed metadata before pagination. Usage checks still
// run only for the selected page, using the existing shared RPC snapshot.
type ListOptions struct {
	Query        string
	FileType     string
	Completeness string
	Sort         string
}

func (o ListOptions) validate() error {
	if !utf8.ValidString(o.Query) || utf8.RuneCountInString(o.Query) > 200 {
		return apiError("VALIDATION_ERROR", "Некорректный поисковый запрос.", 400)
	}
	switch o.FileType {
	case "", "video", "other", "directory":
	default:
		return apiError("VALIDATION_ERROR", "Некорректный тип файла.", 400)
	}
	switch o.Completeness {
	case "", "confirmed_complete", "known_partial", "unverified":
	default:
		return apiError("VALIDATION_ERROR", "Некорректное состояние полноты.", 400)
	}
	switch o.Sort {
	case "", "name", "name_desc", "size_asc", "size_desc", "modified_asc", "modified_desc":
	default:
		return apiError("VALIDATION_ERROR", "Некорректная сортировка файлов.", 400)
	}
	return nil
}

func (o ListOptions) orderBy() string {
	switch o.Sort {
	case "name_desc":
		return "relative_path COLLATE NOCASE DESC, id DESC"
	case "size_asc":
		return "size_bytes ASC, relative_path COLLATE NOCASE, id"
	case "size_desc":
		return "size_bytes DESC, relative_path COLLATE NOCASE, id"
	case "modified_asc":
		return "modified_at ASC, relative_path COLLATE NOCASE, id"
	case "modified_desc":
		return "modified_at DESC, relative_path COLLATE NOCASE, id"
	default:
		return "relative_path COLLATE NOCASE, id"
	}
}

// A page and its scan state are read from the same short SQLite snapshot.
// This also permits the single-file path to reuse the queries directly.
type indexQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func loadFileRowsPage(ctx context.Context, db indexQueryer, limit, offset int, options ListOptions) ([]fileRow, int, error) {
	where := " FROM downloaded_files WHERE trashed_at IS NULL AND availability_state != 'missing'"
	args := []any{}
	if options.FileType != "" {
		where += " AND file_type=?"
		args = append(args, options.FileType)
	}
	if options.Completeness != "" {
		where += " AND completeness_state=?"
		args = append(args, options.Completeness)
	}
	query := "SELECT " + fileRowColumns + where + " ORDER BY " + options.orderBy()
	search := strings.ToLower(strings.TrimSpace(options.Query))
	if search != "" {
		// SQLite's built-in NOCASE only folds ASCII. Stream metadata through Go
		// for Unicode filenames/comments, retaining at most one page in memory.
		rows, err := db.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, 0, err
		}
		defer rows.Close()
		result := []fileRow{}
		total := 0
		for rows.Next() {
			row, err := scanFileRow(rows)
			if err != nil {
				return nil, 0, err
			}
			if !strings.Contains(strings.ToLower(row.relativePath), search) && !strings.Contains(strings.ToLower(row.comment.String), search) && !strings.Contains(strings.ToLower(row.hintTitle.String), search) {
				continue
			}
			if total >= offset && len(result) < limit {
				result = append(result, row)
			}
			total++
		}
		return result, total, rows.Err()
	}
	var total int
	if err := db.QueryRowContext(ctx, "SELECT count(*)"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := db.QueryContext(ctx, query+" LIMIT ? OFFSET ?", append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	result, err := scanFileRows(rows)
	if err != nil {
		return nil, 0, err
	}
	return result, total, nil
}

func loadLinkedTorrents(ctx context.Context, db indexQueryer, fileIDs []int64) (map[int64][]LinkedTorrent, error) {
	query := `SELECT l.downloaded_file_id, l.task_id, l.info_hash, l.task_name, l.file_index,
		l.relative_path, l.link_kind, l.confidence, l.observed_at
		FROM torrent_file_links l
		LEFT JOIN torrent_tasks t ON t.id = l.task_id
		WHERE l.downloaded_file_id IS NOT NULL
			AND (l.task_id IS NULL OR (t.id IS NOT NULL AND t.removed_at IS NULL AND t.operation_state <> 'removed'))`
	args := []any{}
	if len(fileIDs) > 0 {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(fileIDs)), ",")
		query += ` AND l.downloaded_file_id IN (` + placeholders + `)`
		for _, id := range fileIDs {
			args = append(args, id)
		}
	} else if fileIDs != nil {
		return map[int64][]LinkedTorrent{}, nil
	}
	query += ` ORDER BY l.id`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[int64][]LinkedTorrent)
	for rows.Next() {
		var downloadedFileID int64
		var taskID, fileIndex sql.NullInt64
		var hash string
		var taskName sql.NullString
		var relativePath, linkKind, confidence string
		var observedAt int64
		if err := rows.Scan(&downloadedFileID, &taskID, &hash, &taskName, &fileIndex,
			&relativePath, &linkKind, &confidence, &observedAt); err != nil {
			return nil, err
		}
		item := LinkedTorrent{
			InfoHash: hash, RelativePath: relativePath, LinkKind: linkKind,
			Confidence: confidence, ObservedAt: formatMillis(observedAt),
		}
		if taskID.Valid {
			value := taskID.Int64
			item.TaskID = &value
		}
		if taskName.Valid {
			value := taskName.String
			item.TaskName = &value
		}
		if fileIndex.Valid {
			value := int(fileIndex.Int64)
			item.FileIndex = &value
		}
		result[downloadedFileID] = append(result[downloadedFileID], item)
	}
	return result, rows.Err()
}

func (s *Service) storageAvailable(root string) bool {
	if strings.TrimSpace(root) == "" {
		return false
	}
	if s.storage != nil {
		if err := fileguard.CheckStorageTree(s.storage, fileguard.RootDownloads, root); err != nil {
			return false
		}
	}
	info, err := os.Stat(root)
	return err == nil && info.IsDir()
}

func isNonFatalUsageError(err error) bool {
	if fileguard.IsStorageError(err) ||
		errors.Is(err, fileguard.ErrRootNotConfigured) ||
		errors.Is(err, fileguard.ErrPathOutsideRoot) ||
		errors.Is(err, fileguard.ErrInvalidRelativePath) {
		return true
	}
	var pathErr *os.PathError
	return errors.As(err, &pathErr)
}

func usageFailureReason(err error) string {
	if fileguard.IsStorageError(err) || errors.Is(err, fileguard.ErrRootNotConfigured) {
		return "storage_unavailable"
	}
	return "file_unavailable"
}

func appendUniqueReasons(list []string, values ...string) []string {
	for _, value := range values {
		if value == "" {
			continue
		}
		found := false
		for _, existing := range list {
			if existing == value {
				found = true
				break
			}
		}
		if !found {
			list = append(list, value)
		}
	}
	return list
}

func fileExtension(name string) string {
	extension := filepath.Ext(name)
	if extension == name {
		return ""
	}
	return strings.ToLower(extension)
}

func buildMovieHint(row fileRow) *MovieHint {
	if !row.hintTitle.Valid && !row.hintYear.Valid && !row.hintTMDBID.Valid {
		return nil
	}
	hint := &MovieHint{}
	if row.hintTitle.Valid {
		value := row.hintTitle.String
		hint.Title = &value
	}
	if row.hintYear.Valid {
		value := int(row.hintYear.Int64)
		hint.Year = &value
	}
	if row.hintTMDBID.Valid {
		value := row.hintTMDBID.Int64
		hint.TMDBID = &value
	}
	return hint
}

func (s *Service) buildViews(ctx context.Context, rows []fileRow, root string,
	roots fileguard.Roots, links map[int64][]LinkedTorrent) ([]FileView, error) {
	storageOK := s.storageAvailable(root)
	var usageSource fileguard.TorrentSource
	if s.source != nil {
		usageSource = &snapshotCache{source: s.source}
	}
	usageReader := fileguard.NewUsageReader(ctx, s.DB, usageSource, roots)
	views := make([]FileView, 0, len(rows))
	for _, row := range rows {
		availability := row.availability
		if row.trashed {
			availability = "trashed"
		} else if !storageOK {
			availability = "storage_unavailable"
		}
		view := FileView{
			ID:           row.id,
			RelativePath: row.relativePath,
			Name:         path.Base(row.relativePath),
			FileType:     row.fileType,
			Extension:    fileExtension(path.Base(row.relativePath)),
			SizeBytes:    row.sizeBytes,
			ModifiedAt:   formatMillis(row.modifiedAt),
			Availability: availability,
			Completeness: row.completeness,
			Usage:        "unknown",
			MovieHint:    buildMovieHint(row),
			FirstSeenAt:  formatMillis(row.firstSeenAt),
			LastSeenAt:   formatMillis(row.lastSeenAt),
			Version:      row.version,
		}
		if row.comment.Valid {
			value := row.comment.String
			view.Comment = &value
		}
		if items := links[row.id]; items != nil {
			view.LinkedTorrents = items
		} else {
			view.LinkedTorrents = []LinkedTorrent{}
		}
		reasons := []string{}
		operationsAvailable := false
		switch availability {
		case "trashed":
			reasons = appendUniqueReasons(reasons, "file_trashed")
		case "storage_unavailable":
			reasons = appendUniqueReasons(reasons, "storage_unavailable")
		default:
			target := fileguard.Target{
				Root: fileguard.RootDownloads, RelativePath: row.relativePath,
				DownloadedFileID: row.id, FileIdentity: row.fileIdentity,
			}
			result, err := usageReader.Inspect(target)
			if err != nil {
				if !isNonFatalUsageError(err) {
					return nil, err
				}
				reasons = appendUniqueReasons(reasons, usageFailureReason(err))
			} else {
				view.Usage = result.State
				reasons = appendUniqueReasons(reasons, result.Reasons...)
				if s.source == nil && result.State == fileguard.UsageFree {
					// Без настроенного источника Transmission нельзя доказать
					// отсутствие внешних задач: файл не объявляется свободным.
					view.Usage = fileguard.UsageUnknown
					reasons = appendUniqueReasons(reasons, "transmission_not_configured")
				}
				if view.Usage == fileguard.UsageFree && availability == "present" {
					if row.completeness == "known_partial" {
						reasons = appendUniqueReasons(reasons, "file_incomplete")
					} else {
						operationsAvailable = true
					}
				} else if availability != "present" && len(result.Reasons) == 0 {
					reasons = appendUniqueReasons(reasons, "availability_"+availability)
				}
			}
		}
		if row.completeness == "known_partial" {
			reasons = appendUniqueReasons(reasons, "file_incomplete")
		}
		if operationsAvailable {
			reasons = []string{}
		} else if len(reasons) == 0 {
			reasons = appendUniqueReasons(reasons, "operations_unavailable")
		}
		view.OperationsAvailable = operationsAvailable
		view.BlockingReasons = reasons
		views = append(views, view)
	}
	return views, nil
}

func latestDownloadScan(ctx context.Context, db indexQueryer) (*ScanView, error) {
	var view ScanView
	var startedAt int64
	var completedAt sql.NullInt64
	var errorMessage sql.NullString
	err := db.QueryRowContext(ctx, `SELECT id, status, trigger, started_at, completed_at,
		discovered_files, added_files, changed_files, missing_files, error_count, error_message
		FROM download_scans ORDER BY id DESC LIMIT 1`).Scan(
		&view.ID, &view.Status, &view.Trigger, &startedAt, &completedAt,
		&view.DiscoveredFiles, &view.AddedFiles, &view.ChangedFiles, &view.MissingFiles,
		&view.ErrorCount, &errorMessage)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	view.StartedAt = formatMillis(startedAt)
	if completedAt.Valid {
		value := formatMillis(completedAt.Int64)
		view.CompletedAt = &value
	}
	if errorMessage.Valid {
		value := errorMessage.String
		view.ErrorMessage = &value
	}
	view.Errors = []ScanError{}
	rows, err := db.QueryContext(ctx, `SELECT relative_path, code, message
		FROM download_scan_errors WHERE scan_id = ? ORDER BY id LIMIT 100`, view.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var item ScanError
		if err := rows.Scan(&item.RelativePath, &item.Code, &item.Message); err != nil {
			return nil, err
		}
		view.Errors = append(view.Errors, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &view, nil
}

// State возвращает первую страницу индекса скачанных файлов и последнее
// сканирование. Снимок Transmission запрашивается не более одного раза на ответ.
func (s *Service) State(ctx context.Context) (State, error) {
	return s.StatePage(ctx, DefaultListLimit, 0)
}

// StatePage возвращает ограниченную страницу индекса. Проверка использования
// выполняется только для файлов страницы, а не для всего индекса.
func (s *Service) StatePage(ctx context.Context, limit, offset int) (State, error) {
	return s.StatePageWithOptions(ctx, limit, offset, ListOptions{})
}

func (s *Service) StatePageWithOptions(ctx context.Context, limit, offset int, options ListOptions) (State, error) {
	if err := options.validate(); err != nil {
		return State{}, err
	}
	if limit <= 0 {
		limit = DefaultListLimit
	}
	if limit > MaxListLimit {
		limit = MaxListLimit
	}
	if offset < 0 {
		offset = 0
	}
	// The scan publishes index rows and completion together. Capture count,
	// page, links and scan metadata in the same transaction so the client
	// cannot observe a completed scan with a stale or mismatched page.
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return State{}, err
	}
	defer tx.Rollback()
	roots, err := fileguard.LoadRoots(ctx, tx)
	if err != nil {
		return State{}, err
	}
	rows, total, err := loadFileRowsPage(ctx, tx, limit, offset, options)
	if err != nil {
		return State{}, err
	}
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.id)
	}
	links, err := loadLinkedTorrents(ctx, tx, ids)
	if err != nil {
		return State{}, err
	}
	scan, err := latestDownloadScan(ctx, tx)
	if err != nil {
		return State{}, err
	}
	if err = tx.Commit(); err != nil {
		return State{}, err
	}
	// Filesystem and RPC checks are deliberately outside the transaction and
	// revalidate the captured identities without holding a SQLite lock.
	files, err := s.buildViews(ctx, rows, roots.Downloads, roots, links)
	if err != nil {
		return State{}, err
	}
	return State{
		Files:               files,
		DownloadsConfigured: strings.TrimSpace(roots.Downloads) != "",
		Scan:                scan,
		Limit:               limit,
		Offset:              offset,
		Total:               total,
		HasMore:             offset+len(files) < total,
	}, nil
}

// File возвращает подробные сведения об одном проиндексированном файле.
func (s *Service) File(ctx context.Context, id int64) (FileView, error) {
	roots, err := fileguard.LoadRoots(ctx, s.DB)
	if err != nil {
		return FileView{}, err
	}
	rows, err := loadFileRows(ctx, s.DB, id)
	if err != nil {
		return FileView{}, err
	}
	if len(rows) == 0 {
		return FileView{}, apiError("NOT_FOUND", "Ресурс не найден.", 404)
	}
	links, err := loadLinkedTorrents(ctx, s.DB, []int64{id})
	if err != nil {
		return FileView{}, err
	}
	views, err := s.buildViews(ctx, rows, roots.Downloads, roots, links)
	if err != nil {
		return FileView{}, err
	}
	return views[0], nil
}
