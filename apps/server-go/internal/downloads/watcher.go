package downloads

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type trackedJob struct {
	hash  string
	state string
	index int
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
	state, err := s.Client.ReadState(ctx, paths.downloads, false)
	if err != nil {
		return err
	}
	torrents := make(map[string]Object, len(state.Torrents))
	for _, torrent := range state.Torrents {
		torrents[text(torrent, "hash")] = torrent
	}
	for _, job := range jobs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.updateJob(ctx, job, torrents[job.hash], paths.media); err != nil {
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
	rows, err := s.DB.Query(`SELECT hash, status, selected_file_index FROM download_jobs
		WHERE add_pending = 0 AND status IN ('downloading', 'ready', 'seeding', 'seeding_library', 'completed')
		ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []trackedJob
	for rows.Next() {
		var job trackedJob
		if err := rows.Scan(&job.hash, &job.state, &job.index); err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

func (s *Service) updateJob(ctx context.Context, job trackedJob, torrent Object, media string) error {
	switch {
	case job.state == "completed" && torrent != nil:
		if err := s.checkMediaTree(filepath.Join(media, stagingDirectory, job.hash)); err != nil {
			return err
		}
		if err := removeStage(media, job.hash); err != nil {
			return err
		}
		return s.Client.Action(ctx, "remove", job.hash, false)
	case job.state == "seeding_library" && torrent == nil:
		if err := s.checkMediaTree(filepath.Join(media, stagingDirectory, job.hash)); err != nil {
			return err
		}
		if err := removeStage(media, job.hash); err != nil {
			return err
		}
		_, err := s.DB.Exec(`UPDATE download_jobs SET status = 'completed', updated_at = ?
			WHERE hash = ? AND status = 'seeding_library'`, time.Now().UnixMilli(), job.hash)
		return err
	case torrent == nil:
		if job.state == "completed" {
			return nil
		}
		return s.failJob(job, "Задача не найдена в Transmission.")
	case job.state == "downloading" && count(torrent, "leftUntilDoneBytes") == 0:
		files, err := s.Client.ReadFiles(ctx, job.hash)
		if err != nil {
			return err
		}
		file, found := selectedFile(files, job.index)
		if !found {
			return s.failJob(job, "Выбранный видеофайл не найден в Transmission.")
		}
		if completeFile(file) {
			_, err := s.DB.Exec(`UPDATE download_jobs SET status = 'ready', error_message = NULL,
				next_attempt_at = NULL, updated_at = ? WHERE hash = ? AND status = 'downloading'`,
				time.Now().UnixMilli(), job.hash)
			return err
		}
	}
	return nil
}

func (s *Service) failJob(job trackedJob, message string) error {
	_, err := s.DB.Exec(`UPDATE download_jobs SET status = 'error', error_message = ?, next_attempt_at = NULL,
		updated_at = ? WHERE hash = ? AND status = ?`, message, time.Now().UnixMilli(), job.hash, job.state)
	return err
}
