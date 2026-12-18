package downloads

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type trackedJob struct {
	hash      string
	state     string
	index     int
	createdAt int64
}

func (s *Service) Watch(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := s.poll(ctx); err != nil && ctx.Err() == nil {
			fmt.Fprintln(os.Stderr, "download watcher:", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) poll(ctx context.Context) error {
	paths, err := s.paths()
	if err != nil {
		return err
	}
	if err := s.resumePendingAdds(ctx); err != nil {
		return err
	}
	jobs, err := s.trackedJobs()
	if err != nil {
		return err
	}
	// Снимок poll используется только как список кандидатов. Актуальное
	// состояние задачи и Transmission перепроверяется внутри updateJob после
	// захвата jobLock и общего Gate, поэтому этот вызов оставлен для проверки
	// доступности Transmission и обновления кэша состояния.
	if _, err := s.Client.ReadState(ctx, paths.downloads, false); err != nil {
		return err
	}
	for _, job := range jobs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.updateJob(ctx, job, paths.media); err != nil {
			fmt.Fprintln(os.Stderr, "download watcher:", err)
		}
	}
	return nil
}

func (s *Service) resumePendingAdds(ctx context.Context) error {
	rows, err := s.DB.Query("SELECT hash FROM download_jobs WHERE add_pending <> 0 ORDER BY created_at")
	if err != nil {
		return err
	}
	var hashes []string
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			rows.Close()
			return err
		}
		hashes = append(hashes, hash)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, hash := range hashes {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := s.resumeAdd(ctx, hash, nil); err != nil {
			var public *Error
			// Если торрент ещё не дошёл до Transmission, нужен повторный Add
			// с torrent-файлом; не считаем это ошибкой фонового цикла.
			if errors.As(err, &public) && public.Code == "DOWNLOAD_ADD_INCOMPLETE" {
				continue
			}
			fmt.Fprintln(os.Stderr, "download watcher:", err)
		}
	}
	return nil
}

func (s *Service) trackedJobs() ([]trackedJob, error) {
	rows, err := s.DB.Query(`SELECT hash, status, selected_file_index, created_at FROM download_jobs
		WHERE add_pending = 0 AND status IN ('downloading', 'ready', 'seeding', 'seeding_library', 'completed')
		ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []trackedJob
	for rows.Next() {
		var job trackedJob
		if err := rows.Scan(&job.hash, &job.state, &job.index, &job.createdAt); err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

func (s *Service) currentTrackedJob(hash string) (trackedJob, bool, error) {
	var job trackedJob
	err := s.DB.QueryRow(`SELECT hash, status, selected_file_index, created_at FROM download_jobs
		WHERE hash = ? AND add_pending = 0`, hash).Scan(&job.hash, &job.state, &job.index, &job.createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return trackedJob{}, false, nil
	}
	if err != nil {
		return trackedJob{}, false, err
	}
	return job, true, nil
}

func (s *Service) actualTorrentState(ctx context.Context, hash string) (Object, error) {
	row, err := s.Client.inspectTorrent(ctx, hash)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, nil
	}
	return parseTorrent(row), nil
}

func (s *Service) cleanupCompletedStage(media, hash string) error {
	if !torrentHash.MatchString(hash) {
		return nil
	}
	stage := filepath.Join(media, stagingDirectory, hash)
	if media == "" {
		return nil
	}
	if _, err := os.Lstat(stage); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := s.checkMediaTree(stage); err != nil {
		return err
	}
	return removeStage(media, hash)
}

/*
 * updateJob повторно читает задачу и фактическое состояние Transmission уже
 * после захвата jobLock и общего Gate. Снимок из trackedJobs/ReadState мог
 * устареть: например, пользователь удалил задачу и повторно добавил торрент с
 * тем же hash. Сравнение createdAt не позволяет применить старый снимок к
 * новой задаче, а остановленные торренты, сохранённые в Transmission, и
 * неопределённые результаты RPC оставляют защиту медиафайла включённой.
 */
func (s *Service) updateJob(ctx context.Context, snapshot trackedJob, media string) error {
	unlock := s.lockJob(snapshot.hash)
	defer unlock()
	release, err := s.acquireGate(ctx)
	if err != nil {
		return err
	}
	defer release()

	current, found, err := s.currentTrackedJob(snapshot.hash)
	if err != nil {
		return err
	}
	if !found || current.createdAt != snapshot.createdAt || current.state != snapshot.state || current.index != snapshot.index {
		return nil
	}
	torrent, err := s.actualTorrentState(ctx, current.hash)
	if err != nil {
		return err
	}
	switch {
	case current.state == "completed":
		// Сначала подтверждаем удаление из Transmission; только затем можно
		// очищать служебную жёсткую ссылку, которую мог использовать торрент.
		if torrent != nil {
			if err := s.Client.Action(ctx, "remove", current.hash, false); err != nil {
				return err
			}
		}
		return s.cleanupCompletedStage(media, current.hash)
	case current.state == "seeding_library":
		if torrent != nil {
			// Торрент ещё сохранён в Transmission (в том числе остановленный):
			// задача и жёсткие ссылки остаются под защитой до finish/удаления.
			return nil
		}
		if err := s.checkMediaTree(filepath.Join(media, stagingDirectory, current.hash)); err != nil {
			return err
		}
		if err := removeStage(media, current.hash); err != nil {
			return err
		}
		_, err := s.DB.Exec(`UPDATE download_jobs SET status = 'completed', updated_at = ?
			WHERE hash = ? AND status = 'seeding_library' AND created_at = ?`,
			time.Now().UnixMilli(), current.hash, current.createdAt)
		return err
	case torrent == nil:
		return s.failJob(current, "Задача не найдена в Transmission.")
	case current.state == "downloading" && count(torrent, "leftUntilDoneBytes") == 0:
		files, err := s.Client.ReadFiles(ctx, current.hash)
		if err != nil {
			return err
		}
		file, found := selectedFile(files, current.index)
		if !found {
			return s.failJob(current, "Выбранный видеофайл не найден в Transmission.")
		}
		if completeFile(file) {
			_, err := s.DB.Exec(`UPDATE download_jobs SET status = 'ready', error_message = NULL,
				next_attempt_at = NULL, updated_at = ? WHERE hash = ? AND status = 'downloading' AND created_at = ?`,
				time.Now().UnixMilli(), current.hash, current.createdAt)
			return err
		}
	}
	return nil
}

func (s *Service) failJob(job trackedJob, message string) error {
	_, err := s.DB.Exec(`UPDATE download_jobs SET status = 'error', error_message = ?, next_attempt_at = NULL,
		updated_at = ? WHERE hash = ? AND status = ? AND created_at = ?`,
		message, time.Now().UnixMilli(), job.hash, job.state, job.createdAt)
	return err
}
