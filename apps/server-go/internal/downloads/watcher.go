package downloads

import (
	"context"
	"fmt"
	"os"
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
	jobs, err := s.trackedJobs()
	if err != nil {
		return err
	}
	paths, err := s.paths()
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

func (s *Service) trackedJobs() ([]trackedJob, error) {
	rows, err := s.DB.Query(`SELECT hash, status, selected_file_index FROM download_jobs
		WHERE status IN ('downloading', 'ready', 'seeding', 'seeding_library', 'completed')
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
		if err := removeStage(media, job.hash); err != nil {
			return err
		}
		return s.Client.Action(ctx, "remove", job.hash, false)
	case job.state == "seeding_library" && torrent == nil:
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
