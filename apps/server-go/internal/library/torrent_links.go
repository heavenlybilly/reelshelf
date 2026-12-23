package library

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const torrentStagingDirectory = ".reelshelf-torrents"

type linkedDownloadJob struct {
	hash         string
	title        string
	status       string
	year         int
	attempts     int
	mediaFileID  sql.NullInt64
	selectedSize int64
}

func (j linkedDownloadJob) canonicalName() string {
	return fmt.Sprintf("%s (%d)", j.title, j.year)
}

func torrentLinkError(status string) error {
	switch status {
	case "importing", "error":
		return &apiError{
			"MEDIA_IMPORT_INCOMPLETE",
			"Фильм связан с незавершённым импортом загрузки. Повторите или удалите задачу импорта в разделе «Загрузки», затем повторите операцию.",
			409,
		}
	case "completed":
		return &apiError{
			"MEDIA_TORRENT_LINKED",
			"Файл связан жёсткой ссылкой со служебным каталогом раздачи. Дождитесь очистки задачи в разделе «Загрузки» и повторите операцию.",
			409,
		}
	default:
		return &apiError{
			"MEDIA_TORRENT_ACTIVE",
			"Фильм связан с активной раздачей или импортом Transmission. Завершите раздачу действием «Завершить раздачу» в разделе «Загрузки» и повторите операцию.",
			409,
		}
	}
}

func operationPathCandidates(file operationFile) []string {
	paths := []string{file.path, file.original, file.trash}
	seen := make(map[string]bool, len(paths))
	result := make([]string, 0, len(paths))
	for _, path := range paths {
		if path == "" {
			continue
		}
		cleaned := filepath.ToSlash(filepath.Clean(filepath.FromSlash(path)))
		if seen[cleaned] {
			continue
		}
		seen[cleaned] = true
		result = append(result, cleaned)
	}
	return result
}

func pathMatchesCanonical(path, canonical string) bool {
	return path == canonical || strings.HasPrefix(path, canonical+"/")
}

/*
 * Медиафайл может быть связан с задачей Transmission напрямую (раздача идёт
 * из каталога медиатеки), через жёсткую ссылку из .reelshelf-torrents или
 * быть целью незавершённого/ошибочного импорта, который ещё можно повторить.
 * Переименование, корзина, восстановление и удаление такого файла меняют
 * путь или число ссылок, поэтому операция блокируется до штатного завершения
 * связанной раздачи. Автоматически удалять торрент или его данные нельзя.
 */
func (s *service) ensureMediaFileNotLinked(root string, fileID int64, file operationFile, sourcePath string, info os.FileInfo) error {
	for _, path := range operationPathCandidates(file) {
		if err := s.ensureImportAvailable(path, 0); err != nil {
			return err
		}
	}

	rows, err := s.db.Query(`SELECT j.hash, j.original_title, j.release_year, j.status,
		j.media_file_id, j.attempt_count,
		coalesce((SELECT f.size_bytes FROM download_job_files f
			WHERE f.download_hash = j.hash AND f.file_index = j.selected_file_index), 0)
		FROM download_jobs j`)
	if err != nil {
		return err
	}
	var jobs []linkedDownloadJob
	byHash := make(map[string]linkedDownloadJob)
	for rows.Next() {
		var job linkedDownloadJob
		if err := rows.Scan(&job.hash, &job.title, &job.year, &job.status,
			&job.mediaFileID, &job.attempts, &job.selectedSize); err != nil {
			rows.Close()
			return err
		}
		jobs = append(jobs, job)
		byHash[job.hash] = job
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	candidates := operationPathCandidates(file)
	for _, job := range jobs {
		if job.mediaFileID.Valid && job.mediaFileID.Int64 == fileID && job.status != "completed" {
			return torrentLinkError(job.status)
		}
		switch job.status {
		case "importing", "error", "seeding_library":
			canonical := job.canonicalName()
			for _, path := range candidates {
				if pathMatchesCanonical(path, canonical) {
					return torrentLinkError(job.status)
				}
			}
		}
	}

	// Жёсткая ссылка в служебном каталоге раздачи однозначно указывает на
	// управляемую ReelShelf копию того же inode. Проверяем без обхода
	// пользовательских каталогов и не изменяем найденные ссылки.
	stageRoot := filepath.Join(root, torrentStagingDirectory)
	err = filepath.WalkDir(stageRoot, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		candidate, err := os.Stat(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if !candidate.Mode().IsRegular() || !os.SameFile(info, candidate) {
			return nil
		}
		relative, err := filepath.Rel(stageRoot, path)
		if err != nil {
			return err
		}
		parts := strings.Split(filepath.ToSlash(relative), "/")
		job, found := byHash[parts[0]]
		if !found {
			return torrentLinkError("completed")
		}
		return torrentLinkError(job.status)
	})
	if err != nil {
		var public *apiError
		if errors.As(err, &public) {
			return err
		}
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return mapFileError(err)
	}
	return nil
}
