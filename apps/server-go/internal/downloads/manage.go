package downloads

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf16"
)

var recoveredTitle = regexp.MustCompile(`^(.+?) \(([0-9]{4})\)(\.[^.]+)?$`)

type AddDownload struct {
	Hash, Title string
	Year, Index int
	TMDB        *int64
	Torrent     []byte
}

func (s *Service) Add(ctx context.Context, input AddDownload) (Object, error) {
	preview, err := ParseTorrent(input.Torrent)
	if err != nil {
		return nil, err
	}
	if !safeTitle(input.Title) {
		return nil, &Error{"MOVIE_TITLE_INVALID", "Укажите корректное оригинальное название фильма.", 400}
	}
	if input.Year < 1888 || input.Year > 3000 {
		return nil, &Error{"MOVIE_YEAR_INVALID", "Укажите корректный год выпуска фильма.", 400}
	}
	if preview.Hash != input.Hash {
		return nil, &Error{"TORRENT_PREVIEW_MISMATCH", "Torrent-файл изменился после предварительного просмотра.", 400}
	}
	if input.Index < 0 || input.Index >= len(preview.Files) || !preview.Files[input.Index].Video {
		return nil, &Error{"TORRENT_FILE_SELECTION_INVALID", "Выберите видеофайл из содержимого торрента.", 400}
	}
	if input.TMDB != nil && *input.TMDB < 1 {
		return nil, &Error{"TMDB_ID_INVALID", "Укажите корректный TMDB ID.", 400}
	}
	paths, err := s.paths()
	if err != nil {
		return nil, err
	}
	torrent, err := s.Client.Add(ctx, paths.downloads, AddInput{input.Title, input.Year, input.Index, base64.StdEncoding.EncodeToString(input.Torrent)})
	if err != nil {
		return nil, err
	}
	hash, name := text(torrent, "hash"), text(torrent, "name")
	if err := markOwnedDirectory(paths.downloads, name, hash); err == nil {
		err = s.saveJob(hash, input, preview.Files, "downloading")
		if err == nil {
			return torrent, nil
		}
		_ = s.Client.Action(ctx, "remove", hash, false)
		_ = removeOwnedDirectory(paths.downloads, name, hash)
		return nil, err
	} else {
		_ = s.Client.Action(ctx, "remove", hash, false)
		return nil, err
	}
}

func safeTitle(title string) bool {
	return title != "" && len(utf16.Encode([]rune(title))) <= 200 &&
		strings.IndexFunc(title, func(r rune) bool { return r < 32 || r == 127 || r == '/' || r == '\\' }) < 0
}

func markOwnedDirectory(rootPath, name, hash string) error {
	if !localFileName(name) {
		return &Error{"DOWNLOAD_DIRECTORY_UNSAFE", "Каталог загрузки не прошёл проверку безопасности.", 500}
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := checkedDirectory(root, name, true); err != nil {
		return err
	}
	marker := filepath.Join(name, ownerMarker)
	file, err := root.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0666)
	if err == nil {
		_, writeErr := file.WriteString(hash + "\n")
		return errors.Join(writeErr, file.Close())
	}
	if !errors.Is(err, os.ErrExist) {
		return err
	}
	data, err := root.ReadFile(marker)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(data)) != hash {
		return &Error{"DOWNLOAD_DIRECTORY_CONFLICT", "Каталог загрузки уже принадлежит другой задаче.", 409}
	}
	return nil
}

func (s *Service) saveJob(hash string, input AddDownload, files []PreviewFile, status string) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	var selected string
	for _, file := range files {
		if file.Index == input.Index {
			selected = file.Name
			break
		}
	}
	if selected == "" {
		return invalidTorrent()
	}
	_, err = tx.Exec(`INSERT INTO download_jobs
		(hash,original_title,release_year,selected_file_index,selected_file_name,status,tmdb_id,created_at,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?)`, hash, input.Title, input.Year, input.Index, selected, status, input.TMDB, now, now)
	if err != nil {
		return err
	}
	for _, file := range files {
		_, err = tx.Exec(`INSERT INTO download_job_files (download_hash,file_index,name,size_bytes,wanted)
			VALUES (?,?,?,?,?)`, hash, file.Index, file.Name, file.Size, file.Index == input.Index)
		if err != nil {
			return err
		}
	}
	if input.TMDB != nil {
		var id int64
		err := tx.QueryRow("SELECT id FROM movies WHERE original_title = ? COLLATE NOCASE AND release_year = ?", input.Title, input.Year).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			_, err = tx.Exec(`INSERT INTO movies (original_title, release_year, tmdb_id, metadata_match_status,
				metadata_match_locked, created_at, updated_at) VALUES (?,?,?,'matched',1,?,?)`, input.Title, input.Year, input.TMDB, now, now)
		} else if err == nil {
			_, err = tx.Exec(`UPDATE movies SET tmdb_id=?, metadata_match_status='matched',
				metadata_match_locked=1, updated_at=? WHERE id=?`, input.TMDB, now, id)
		}
		if err != nil {
			return &Error{"MOVIE_CONFLICT", "Этот фильм или TMDB ID уже связан с другой карточкой.", 409}
		}
	}
	return tx.Commit()
}

func (s *Service) Prepare() error {
	if _, err := s.DB.Exec(`UPDATE download_jobs SET status='error', next_attempt_at=NULL,
		error_message=coalesce(error_message,'Импорт был прерван перезапуском. Проверьте состояние и повторите действие.'), updated_at=?
		WHERE status='importing'`, time.Now().UnixMilli()); err != nil {
		return err
	}
	paths, err := s.paths()
	if err != nil || paths.downloads == "" {
		return err
	}
	rows, err := s.DB.Query(`SELECT hash,original_title,release_year FROM download_jobs
		WHERE status NOT IN ('completed','seeding_library')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var hash, title string
		var year int
		if err := rows.Scan(&hash, &title, &year); err != nil {
			return err
		}
		name := fmt.Sprintf("%s (%d)", title, year)
		if !localFileName(name) {
			continue
		}
		info, err := os.Stat(filepath.Join(paths.downloads, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.IsDir() {
			if err := markOwnedDirectory(paths.downloads, name, hash); err != nil {
				return err
			}
		}
	}
	return rows.Err()
}

func (s *Service) Control(ctx context.Context, action, hash string) error {
	switch action {
	case "start", "stop", "verify", "reannounce", "remove":
		return s.Client.Action(ctx, action, hash, false)
	case "move-and-seed":
		return s.Import(ctx, hash, true)
	case "retry-import":
		var seed bool
		err := s.DB.QueryRow("SELECT import_keep_seeding FROM download_jobs WHERE hash=? AND status='error'", hash).Scan(&seed)
		if errors.Is(err, sql.ErrNoRows) {
			return &Error{"DOWNLOAD_RETRY_UNAVAILABLE", "Загрузка не найдена или не ожидает повторного импорта.", 404}
		}
		if err != nil {
			return err
		}
		return s.Import(ctx, hash, seed)
	case "finish", "keep-seeding":
		return s.seedingAction(ctx, action, hash)
	case "delete-download", "delete-orphan", "dismiss-missing", "recover-orphan":
		return s.manageJob(ctx, action, hash)
	default:
		return &Error{"NOT_FOUND", "Ресурс не найден.", 404}
	}
}

func (s *Service) seedingAction(ctx context.Context, action, hash string) error {
	var status string
	err := s.DB.QueryRow("SELECT status FROM download_jobs WHERE hash=?", hash).Scan(&status)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if action == "keep-seeding" {
		if status != "ready" {
			return &Error{"DOWNLOAD_NOT_READY", "Фильм ещё не готов.", 409}
		}
		if err := s.Client.Action(ctx, "start", hash, false); err != nil {
			return err
		}
		_, err = s.DB.Exec(`UPDATE download_jobs SET status='seeding',error_message=NULL,next_attempt_at=NULL,updated_at=?
			WHERE hash=? AND status='ready'`, time.Now().UnixMilli(), hash)
		return err
	}
	if status != "seeding_library" {
		return s.Import(ctx, hash, false)
	}
	paths, err := s.paths()
	if err != nil {
		return err
	}
	if err := s.Client.Action(ctx, "stop", hash, false); err != nil {
		return err
	}
	if _, err := s.DB.Exec("UPDATE download_jobs SET status='completed',updated_at=? WHERE hash=? AND status='seeding_library'",
		time.Now().UnixMilli(), hash); err != nil {
		return err
	}
	if err := removeStage(paths.media, hash); err != nil {
		return err
	}
	return s.Client.Action(ctx, "remove", hash, false)
}

func (s *Service) manageJob(ctx context.Context, action, hash string) error {
	var status, title string
	var attempts, year int
	err := s.DB.QueryRow("SELECT status,attempt_count,original_title,release_year FROM download_jobs WHERE hash=?", hash).
		Scan(&status, &attempts, &title, &year)
	tracked := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if (action == "recover-orphan" || action == "delete-orphan") && tracked {
		if action == "recover-orphan" {
			return &Error{"DOWNLOAD_ALREADY_TRACKED", "Загрузка уже связана с ReelShelf.", 409}
		}
		return &Error{"DOWNLOAD_ALREADY_TRACKED", "Загрузка связана с ReelShelf и должна удаляться штатным действием.", 409}
	}
	if action == "delete-download" && (!tracked || status == "seeding_library" || status == "completed" || attempts > 0) {
		return &Error{"DOWNLOAD_DELETE_UNAVAILABLE", "Эту загрузку нельзя удалить вместе с данными.", 409}
	}
	paths, err := s.paths()
	if err != nil {
		return err
	}
	if action == "delete-download" && paths.downloads == "" {
		return &Error{"DOWNLOADS_NOT_CONFIGURED", "Каталог загрузок не настроен.", 409}
	}
	state, err := s.Client.ReadState(ctx, paths.downloads, action != "recover-orphan")
	if err != nil {
		return err
	}
	var torrent Object
	for _, t := range state.Torrents {
		if text(t, "hash") == hash {
			torrent = t
			break
		}
	}
	switch action {
	case "dismiss-missing":
		if torrent != nil {
			return &Error{"DOWNLOAD_STILL_PRESENT", "Задача по-прежнему присутствует в Transmission.", 409}
		}
	case "recover-orphan":
		return s.recover(ctx, hash, torrent, paths.downloads)
	default:
		name := ""
		if action == "delete-download" {
			name = fmt.Sprintf("%s (%d)", title, year)
		}
		if err := verifyDelete(paths, text(torrent, "savePath"), name, hash); err != nil {
			return err
		}
		if err := s.Client.Action(ctx, "remove", hash, true); err != nil {
			return err
		}
		if action == "delete-orphan" {
			return nil
		}
		if err := removeOwnedDirectory(paths.downloads, name, hash); err != nil {
			return err
		}
	}
	_, err = s.DB.Exec("DELETE FROM download_jobs WHERE hash=?", hash)
	return err
}

func verifyDelete(paths directories, savePath, name, hash string) error {
	unsafe := &Error{"DOWNLOAD_DELETE_UNSAFE", "Удаление заблокировано: расположение данных загрузки не подтверждено.", 409}
	if paths.downloads == "" || savePath == "" {
		return unsafe
	}
	root, err := filepath.EvalSymlinks(paths.downloads)
	if err != nil {
		return err
	}
	actual, err := filepath.EvalSymlinks(savePath)
	if err != nil || !inside(root, actual) {
		return unsafe
	}
	if paths.media != "" {
		media, err := filepath.EvalSymlinks(paths.media)
		if err != nil {
			return err
		}
		if intersects(media, actual) {
			return unsafe
		}
	}
	if name != "" {
		if !localFileName(name) || actual != filepath.Join(root, name) {
			return unsafe
		}
		marker, err := os.Lstat(filepath.Join(actual, ownerMarker))
		if err != nil || !marker.Mode().IsRegular() {
			return unsafe
		}
		data, err := os.ReadFile(filepath.Join(actual, ownerMarker))
		if err != nil || strings.TrimSpace(string(data)) != hash {
			return unsafe
		}
	}
	return nil
}

func (s *Service) recover(ctx context.Context, hash string, torrent Object, root string) error {
	parts := recoveredTitle.FindStringSubmatch(text(torrent, "name"))
	if len(parts) == 0 || !safeTitle(parts[1]) {
		return &Error{"DOWNLOAD_RECOVERY_UNAVAILABLE", "Название осиротевшей задачи не соответствует формату Title (Year).", 409}
	}
	var year int
	fmt.Sscan(parts[2], &year)
	files, err := s.Client.ReadFiles(ctx, hash)
	if err != nil {
		return err
	}
	var candidates []File
	preview := make([]PreviewFile, 0, len(files))
	for _, file := range files {
		video := isVideo(file.Name)
		if video {
			candidates = append(candidates, file)
		}
		preview = append(preview, PreviewFile{file.Index, video, file.Name, file.Size})
	}
	if len(candidates) != 1 {
		return &Error{"DOWNLOAD_RECOVERY_AMBIGUOUS", "Для восстановления требуется ровно один видеофайл.", 409}
	}
	selected := candidates[0]
	if root != "" {
		if err := markOwnedDirectory(root, fmt.Sprintf("%s (%d)", parts[1], year), hash); err != nil {
			return err
		}
	}
	status := "downloading"
	if completeFile(selected) && count(torrent, "leftUntilDoneBytes") == 0 {
		status = "ready"
	}
	return s.saveJob(hash, AddDownload{Title: parts[1], Year: year, Index: selected.Index}, preview, status)
}
