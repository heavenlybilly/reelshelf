package torrents

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/fileguard"
)

func (s *Service) Remove(ctx context.Context, id, revision int64, mode, confirmation string) error {
	release, err := s.Gate.Acquire(ctx)
	if err != nil {
		return err
	}
	t, err := s.get(id)
	if err == nil {
		if t.Operation == "removed" {
			release()
			return nil
		}
		if t.Revision != revision && !(t.Operation == "removal_pending" && t.Revision-1 == revision) {
			err = conflict("Задача изменилась.")
		} else if t.Operation == "removal_pending" {
			if mode != t.mode {
				err = conflict("Режим удаления уже зафиксирован.")
			} else {
				err = s.finishRemoval(ctx, t)
			}
		} else {
			err = s.beginRemoval(ctx, t, mode, confirmation, false)
		}
	}
	release()
	if err == nil && s.Scan != nil {
		return s.Scan()
	}
	return err
}
func (s *Service) beginRemoval(ctx context.Context, t Task, mode, confirmation string, automatic bool) error {
	if (t.Operation != "active" && t.Operation != "pending_add") || (mode != "keep_files" && mode != "delete_files") {
		return conflict("Недопустимое состояние или режим удаления.")
	}
	snapshot, err := s.snapshot(ctx)
	if err != nil {
		return err
	}
	remote := find(snapshot, t.Hash)
	if t.Operation == "pending_add" {
		if automatic {
			return nil
		}
		files, err := s.pendingManifest(ctx, t, snapshot)
		if err != nil {
			return err
		}
		if mode == "delete_files" && confirmation != token(t, files) {
			return conflict("Предпросмотр устарел.")
		}
		return s.persistRemoval(ctx, t, mode, files, nil)
	}
	if !matches(t, remote) {
		return conflict("Экземпляр задачи не подтверждён.")
	}
	if automatic && (!t.Auto || fileguard.TorrentCompleteness(*remote) != fileguard.CompletenessConfirmedComplete) {
		return nil
	}
	if _, err = s.taskRoot(ctx, t); err != nil {
		return err
	}
	if err = s.verifyExclusive(t, snapshot); err != nil {
		return err
	}
	if err = s.verifyFileList(t, remote); err != nil {
		return err
	}
	if mode == "delete_files" {
		preview, err := s.manifestFor(ctx, t, snapshot, remote, true)
		if err != nil {
			return err
		}
		if confirmation != token(t, preview) {
			return conflict("Предпросмотр устарел. Повторите подтверждение.")
		}
	}
	// Stop first; partial files must no longer change while the manifest is captured.
	if remote.Status != 0 {
		if err = s.RPC.ActionTask(ctx, remote.RPCID, "stop"); err != nil {
			return err
		}
		snapshot, err = s.waitForTaskState(ctx, t, remote.RPCID, false)
		if err != nil {
			return err
		}
		remote = find(snapshot, t.Hash)
	}
	files, err := s.manifestFor(ctx, t, snapshot, remote, mode == "delete_files")
	if err != nil {
		return err
	}
	if mode == "delete_files" {
		for _, f := range files {
			info, err := os.Lstat(filepath.Join(t.Directory, f.Path))
			if err != nil {
				return err
			}
			if !fileguard.SinglePhysicalLink(info) {
				return conflict("Файл имеет дополнительные жёсткие ссылки.")
			}
		}
	}
	if mode == "delete_files" && confirmation != token(t, files) {
		return conflict("Предпросмотр устарел. Повторите подтверждение.")
	}
	if automatic {
		for _, f := range remote.Files {
			if f.Wanted && !slices.ContainsFunc(files, func(m RemovalFile) bool {
				return m.Path == f.Name && m.Complete == fileguard.CompletenessConfirmedComplete
			}) {
				return conflict("Завершённый файл не подтверждён на диске.")
			}
		}
	}
	return s.persistRemoval(ctx, t, mode, files, remote)
}

// Transmission accepts stop/remove before the new state is visible in RPC.
// Poll fresh read-only snapshots, never repeat a mutation while waiting. A
// changed instance or missing stop target must leave its files untouched.
func (s *Service) waitForTaskState(ctx context.Context, t Task, rpcID int64, removed bool) (downloads.SafetySnapshot, error) {
	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	message := "Остановка задачи не подтверждена."
	if removed {
		message = "Удаление задачи не подтверждено."
	}
	for {
		snapshot, err := s.snapshot(waitCtx)
		if err != nil {
			if waitCtx.Err() != nil && ctx.Err() == nil {
				return snapshot, conflict(message)
			}
			return snapshot, err
		}
		remote := find(snapshot, t.Hash)
		if removed && remote == nil {
			return snapshot, nil
		}
		if !matches(t, remote) || remote.RPCID != rpcID {
			return snapshot, conflict("Экземпляр задачи изменился при подтверждении операции.")
		}
		if !removed && remote.Status == 0 {
			return snapshot, nil
		}
		select {
		case <-waitCtx.Done():
			if ctx.Err() != nil {
				return snapshot, ctx.Err()
			}
			return snapshot, conflict(message)
		case <-ticker.C:
		}
	}
}

func (s *Service) persistRemoval(ctx context.Context, t Task, mode string, files []RemovalFile, remote *downloads.SafetyTorrent) error {
	raw, err := json.Marshal(files)
	if err != nil {
		return err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	history, err := tx.Exec(`INSERT INTO operation_history(type,title,target,status,created_at,phase,source_path) VALUES('torrent_remove',?,?,'running',?,'prepared',?)`, t.Name, t.Directory, now(), filepath.Base(t.Directory))
	if err != nil {
		return err
	}
	historyID, err := history.LastInsertId()
	if err != nil {
		return err
	}
	if remote != nil {
		for _, f := range remote.Files {
			if _, err = tx.Exec(`UPDATE torrent_task_files SET downloaded_bytes=?,completeness_state=?,last_seen_at=?,updated_at=? WHERE task_id=? AND file_index=?`, f.Downloaded, fileguard.FileCompleteness(*remote, f), now(), now(), t.ID, f.Index); err != nil {
				return err
			}
		}
	}
	if _, err = tx.Exec(`UPDATE torrent_tasks SET operation_state='removal_pending',removal_mode=?,removal_manifest=?,removal_history_id=?,revision=revision+1,updated_at=? WHERE id=?`, mode, string(raw), historyID, now(), t.ID); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	t, err = s.get(t.ID)
	if err != nil {
		return err
	}
	return s.finishRemoval(ctx, t)
}
func (s *Service) finishRemoval(ctx context.Context, t Task) error {
	root, err := s.taskRoot(ctx, t)
	if err != nil {
		return err
	}
	snapshot, err := s.snapshot(ctx)
	if err != nil {
		return err
	}
	if err = s.verifyExclusive(t, snapshot); err != nil {
		return err
	}
	remote := find(snapshot, t.Hash)
	if remote != nil {
		if !matches(t, remote) || remote.Status != 0 {
			return conflict("Экземпляр изменился перед удалением.")
		}
		if err = s.verifyFileList(t, remote); err != nil {
			return err
		}
		if err = s.RPC.ActionTask(ctx, remote.RPCID, "remove"); err != nil {
			return err
		}
		snapshot, err = s.waitForTaskState(ctx, t, remote.RPCID, true)
		if err != nil {
			return err
		}
		if err = s.verifyExclusive(t, snapshot); err != nil {
			return err
		}
	}
	if root, err = s.taskRoot(ctx, t); err != nil {
		return err
	}
	var files []RemovalFile
	if err = json.Unmarshal([]byte(t.manifest), &files); err != nil {
		return err
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer r.Close()
	opened, err := r.Stat(".")
	if err != nil {
		return err
	}
	openedIdentity, err := fileguard.FileIdentity(opened)
	if err != nil {
		return err
	}
	if objectIdentity(openedIdentity) != t.root {
		return conflict("Корень загрузок изменился.")
	}
	directory := filepath.Base(t.Directory)
	owner, found, err := fileguard.ReadOwnerMarker(root, directory)
	if err != nil {
		return err
	}
	if found && owner != t.Hash {
		return conflict("Маркер каталога изменился.")
	}
	if t.mode == "delete_files" {
		for _, f := range files {
			rel := filepath.Join(directory, f.Path)
			info, err := r.Lstat(rel)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if !found || !info.Mode().IsRegular() || !fileguard.SinglePhysicalLink(info) {
				return conflict("Владение файлом не подтверждено.")
			}
			identity, err := fileguard.FileIdentity(info)
			if err != nil {
				return err
			}
			if identity != f.Identity {
				return conflict("Файл изменился после подтверждения.")
			}
			if _, err = fileguard.ResolvePath(root, rel); err != nil {
				return err
			}
			if err = r.Remove(rel); err != nil {
				return err
			}
		}
		// Remove only empty directories, never recursively delete data.
		rows, err := s.DB.Query(`SELECT coalesce(observed_relative_path,expected_relative_path) FROM torrent_task_files WHERE task_id=?`, t.ID)
		if err != nil {
			return err
		}
		var dirs []string
		for rows.Next() {
			var rel string
			if err = rows.Scan(&rel); err != nil {
				rows.Close()
				return err
			}
			if _, err = fileguard.ValidateRelativePath(rel); err != nil {
				rows.Close()
				return err
			}
			for p := filepath.Dir(filepath.Join(directory, rel)); p != directory && p != "."; p = filepath.Dir(p) {
				dirs = append(dirs, p)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		slices.SortFunc(dirs, func(a, b string) int { return len(b) - len(a) })
		for _, p := range dirs {
			if err = r.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	} else if t.mode == "keep_files" {
		// Preserve provenance and verified completeness before releasing ownership.
		for _, f := range files {
			rel := filepath.Join(directory, f.Path)
			info, err := r.Lstat(rel)
			if err != nil {
				return err
			}
			identity, err := fileguard.FileIdentity(info)
			if err != nil {
				return err
			}
			if _, err = fileguard.ResolvePath(root, rel); err != nil {
				return err
			}
			if !info.Mode().IsRegular() || identity != f.Identity {
				return conflict("Файл изменился после подтверждения.")
			}
			kind := "other"
			switch strings.ToLower(filepath.Ext(rel)) {
			case ".mkv", ".mp4", ".avi", ".mov", ".m4v", ".mpeg", ".mpg", ".webm", ".wmv":
				kind = "video"
			}
			n := now()
			_, err = s.DB.Exec(`INSERT INTO downloaded_files(relative_path,file_type,size_bytes,modified_at,file_identity,first_seen_at,last_seen_at,availability_state,completeness_state,download_comment,root_identity,updated_at) VALUES(?,?,?,?,?,?,?,'present',?,?,?,?) ON CONFLICT(root_kind,relative_path) WHERE trashed_at IS NULL DO UPDATE SET file_type=excluded.file_type,size_bytes=excluded.size_bytes,modified_at=excluded.modified_at,file_identity=excluded.file_identity,completeness_state=excluded.completeness_state,download_comment=coalesce(downloaded_files.download_comment,excluded.download_comment),availability_state='present',last_seen_at=excluded.last_seen_at,updated_at=excluded.updated_at,version=downloaded_files.version+1`, rel, kind, info.Size(), info.ModTime().UnixMilli(), identity, n, n, f.Complete, t.Comment, fileguard.StorageIdentity(s.Storage, fileguard.RootDownloads), n)
			if err != nil {
				return err
			}
			_, err = s.DB.Exec(`INSERT INTO torrent_file_links(task_id,task_file_id,downloaded_file_id,info_hash,task_name,file_index,root_kind,relative_path,file_identity,link_kind,confidence,observed_at)
            SELECT t.id,tf.id,df.id,t.info_hash,t.name,tf.file_index,'downloads',df.relative_path,df.file_identity,'path','confirmed',?
            FROM torrent_tasks t JOIN torrent_task_files tf ON tf.task_id=t.id JOIN downloaded_files df ON df.relative_path=? AND df.trashed_at IS NULL
            WHERE t.id=? AND (tf.observed_relative_path=? OR tf.observed_relative_path||'.part' = ?) AND NOT EXISTS(SELECT 1 FROM torrent_file_links l WHERE l.task_id=t.id AND l.task_file_id=tf.id AND l.downloaded_file_id=df.id AND l.confidence='confirmed')`, n, rel, t.ID, f.Path, f.Path)
			if err != nil {
				return err
			}
		}
	} else {
		return conflict("Неизвестный режим удаления.")
	}
	if t.mode == "delete_files" && found {
		entries, err := os.ReadDir(t.Directory)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if entry.Name() != marker {
				return conflict("Каталог содержит посторонние объекты.")
			}
		}
	}
	if found {
		if err = r.Remove(filepath.Join(directory, marker)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if t.mode == "delete_files" {
		if !found && t.directoryIdentity == "" {
			if _, err = r.Lstat(directory); err == nil {
				return conflict("Каталог не принадлежит задаче.")
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if err = r.Remove(directory); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE operation_history SET status='completed',completed_at=?,error_message=NULL,phase=NULL WHERE id=(SELECT removal_history_id FROM torrent_tasks WHERE id=?)`, now(), t.ID); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE torrent_tasks SET operation_state='removed',removed_at=?,updated_at=?,revision=revision+1,error_message=NULL,metainfo=NULL WHERE id=?`, now(), now(), t.ID); err != nil {
		return err
	}
	return tx.Commit()
}
