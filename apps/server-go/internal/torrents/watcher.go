package torrents

import (
	"context"
	"fmt"
	"os"
	"time"
	"unicode/utf8"

	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/fileguard"
)

func (s *Service) Edit(ctx context.Context, id, revision int64, comment string, auto bool) (Task, error) {
	if !utf8.ValidString(comment) || utf8.RuneCountInString(comment) > 500 {
		return Task{}, invalid("Комментарий слишком длинный.")
	}
	release, err := s.Gate.Acquire(ctx)
	if err != nil {
		return Task{}, err
	}
	defer release()
	t, err := s.get(id)
	if err != nil {
		return t, err
	}
	if t.Revision != revision || t.Operation != "active" {
		return t, conflict("Задача изменилась.")
	}
	_, err = s.DB.Exec(`UPDATE torrent_tasks SET comment=?,auto_remove_after_complete=?,revision=revision+1,updated_at=? WHERE id=?`, comment, auto, now(), id)
	if err != nil {
		return t, err
	}
	return s.get(id)
}
func (s *Service) Control(ctx context.Context, id, revision int64, action string) error {
	switch action {
	case "start", "stop", "verify", "reannounce":
	default:
		return invalid("Неизвестное действие.")
	}
	release, err := s.Gate.Acquire(ctx)
	if err != nil {
		return err
	}
	defer release()
	t, err := s.get(id)
	if err != nil {
		return err
	}
	if t.Revision != revision || t.Operation != "active" {
		return conflict("Задача изменилась.")
	}
	if _, err = s.taskRoot(ctx, t); err != nil {
		return err
	}
	snapshot, err := s.snapshot(ctx)
	if err != nil {
		return err
	}
	remote := find(snapshot, t.Hash)
	if !matches(t, remote) {
		return conflict("Экземпляр задачи не подтверждён.")
	}
	return s.RPC.ActionTask(ctx, remote.RPCID, action)
}
func technicalState(r *downloads.SafetyTorrent) string {
	if r.Error != 0 || r.ErrorString != "" {
		return "error"
	}
	switch r.Status {
	case 0:
		return "stopped"
	case 1, 2:
		return "verifying"
	case 3, 5:
		return "queued"
	case 4:
		return "downloading"
	case 6:
		return "seeding"
	}
	return "unknown"
}
func (s *Service) update(ctx context.Context, t Task, snapshot downloads.SafetySnapshot, snapshotErr error) (bool, error) {
	release, err := s.Gate.Acquire(ctx)
	if err != nil {
		return false, err
	}
	defer release()
	previousOperation := t.Operation
	t, err = s.get(t.ID)
	if err != nil {
		return false, err
	}
	if t.Operation != previousOperation {
		return false, nil
	}
	switch t.Operation {
	case "pending_add":
		return false, s.resumeAdd(ctx, t)
	case "removal_pending":
		return true, s.finishRemoval(ctx, t)
	case "active":
	default:
		return false, nil
	}
	if _, err = s.taskRoot(ctx, t); err != nil {
		return false, err
	}
	if snapshotErr != nil {
		return false, snapshotErr
	}
	r := find(snapshot, t.Hash)
	if !matches(t, r) {
		return false, conflict("Экземпляр задачи отсутствует или изменился.")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	for _, f := range r.Files {
		_, err = tx.Exec(`UPDATE torrent_task_files SET downloaded_bytes=?,completeness_state=?,priority=?,last_seen_at=?,updated_at=? WHERE task_id=? AND file_index=?`, f.Downloaded, fileguard.FileCompleteness(*r, f), f.Priority, now(), now(), t.ID, f.Index)
		if err != nil {
			return false, err
		}
	}
	_, err = tx.Exec(`UPDATE torrent_tasks SET technical_state=?,last_seen_at=?,error_message=?,updated_at=?,download_rate=?,upload_rate=? WHERE id=?`, technicalState(r), now(), r.ErrorString, now(), r.DownloadRate, r.UploadRate, t.ID)
	if err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	if t.Auto && fileguard.TorrentCompleteness(*r) == fileguard.CompletenessConfirmedComplete {
		return true, s.beginRemoval(ctx, t, "keep_files", "", true)
	}
	return false, nil
}
func (s *Service) Watch(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		tasks, err := s.List()
		if err == nil {
			var snapshot downloads.SafetySnapshot
			var snapshotErr error
			for _, t := range tasks {
				if t.Operation == "active" {
					snapshot, snapshotErr = s.snapshot(ctx)
					break
				}
			}
			needsScan := false
			for _, t := range tasks {
				if ctx.Err() != nil {
					return
				}
				scan, err := s.update(ctx, t, snapshot, snapshotErr)
				if err != nil {
					_, _ = s.DB.Exec(`UPDATE torrent_tasks SET error_message=?,technical_state='unknown',download_rate=0,upload_rate=0 WHERE id=? AND removed_at IS NULL`, err.Error(), t.ID)
					_, _ = s.DB.Exec(`UPDATE operation_history SET status='partial',error_message=? WHERE id=(SELECT removal_history_id FROM torrent_tasks WHERE id=? AND operation_state='removal_pending')`, err.Error(), t.ID)
				} else if scan {
					needsScan = true
				}
			}
			if needsScan && s.Scan != nil {
				if err = s.Scan(); err != nil {
					fmt.Fprintln(os.Stderr, "torrent scan:", err)
				}
			}
		} else {
			fmt.Fprintln(os.Stderr, "torrent watcher:", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
