package torrents

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/fileguard"
)

func (s *Service) Add(ctx context.Context, input AddInput) (Task, error) {
	preview, err := downloads.ParseTorrent(input.Torrent)
	if err != nil {
		return Task{}, err
	}
	if _, err = fileguard.ValidateRelativePath(preview.Name); err != nil || strings.Contains(preview.Name, "/") || preview.Name == marker {
		return Task{}, invalid("Некорректное имя торрента.")
	}
	if preview.Hash != input.Hash || !utf8.ValidString(input.Comment) || utf8.RuneCountInString(input.Comment) > 500 {
		return Task{}, invalid("Некорректный hash или комментарий.")
	}
	wanted := map[int]bool{}
	for _, i := range input.Selected {
		if i < 0 || i >= len(preview.Files) || wanted[i] {
			return Task{}, invalid("Некорректный выбор файлов.")
		}
		wanted[i] = true
	}
	if len(wanted) == 0 {
		return Task{}, invalid("Выберите файлы.")
	}
	release, err := s.Gate.Acquire(ctx)
	if err != nil {
		return Task{}, err
	}
	defer release()
	root, identity, err := s.root(ctx)
	if err != nil {
		return Task{}, err
	}
	snapshot, err := s.snapshot(ctx)
	if err != nil {
		return Task{}, err
	}
	pending, err := scanTask(s.DB.QueryRow(selectTask+` AND info_hash=? AND operation_state='pending_add' AND removed_at IS NULL`, input.Hash))
	if err == nil {
		files, err := s.Files(pending.ID)
		if err != nil {
			return Task{}, err
		}
		if pending.Comment != input.Comment || pending.Auto != input.Auto || len(files) != len(preview.Files) {
			return Task{}, conflict("Параметры незавершённого добавления отличаются.")
		}
		for _, f := range files {
			if f.Wanted != wanted[f.Index] {
				return Task{}, conflict("Выбор незавершённого добавления отличается.")
			}
		}
		if err = s.resumeAdd(ctx, pending); err != nil {
			return pending, err
		}
		return s.get(pending.ID)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Task{}, err
	}
	if snapshot.IncompleteDirEnabled {
		return Task{}, conflict("Для независимых задач отключите отдельный incomplete-каталог Transmission.")
	}
	var legacy int
	if err = s.DB.QueryRow(`SELECT count(*) FROM legacy_download_jobs WHERE hash=? AND (status<>'completed' OR add_pending<>0)`, input.Hash).Scan(&legacy); err != nil {
		return Task{}, err
	}
	if legacy > 0 {
		return Task{}, conflict("Существует прежняя задача с этим hash. Проверьте историю операций.")
	}
	if find(snapshot, input.Hash) != nil {
		return Task{}, conflict("Торрент уже существует в Transmission.")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO torrent_tasks(info_hash,name,comment,auto_remove_after_complete,operation_state,root_identity,added_at,updated_at,metainfo) VALUES(?,?,?,?,'pending_add',?,?,?,?)`, input.Hash, preview.Name, input.Comment, input.Auto, identity, now(), now(), input.Torrent)
	if err != nil {
		return Task{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Task{}, err
	}
	nonce := make([]byte, 16)
	if _, err = rand.Read(nonce); err != nil {
		return Task{}, err
	}
	directory := filepath.Join(root, fmt.Sprintf("torrent-%d-%s", id, hex.EncodeToString(nonce)))
	if _, err = tx.Exec(`UPDATE torrent_tasks SET download_dir=? WHERE id=?`, directory, id); err != nil {
		return Task{}, err
	}
	seen := map[string]bool{}
	for _, f := range preview.Files {
		if seen[f.Name] || seen[f.Name+".part"] || seen[strings.TrimSuffix(f.Name, ".part")] || slices.Contains(strings.Split(f.Name, "/"), marker) {
			return Task{}, invalid("Некорректный путь файла.")
		}
		seen[f.Name] = true
		if _, err = fileguard.ValidateRelativePath(f.Name); err != nil {
			return Task{}, err
		}
		if _, err = tx.Exec(`INSERT INTO torrent_task_files(task_id,file_index,expected_relative_path,size_bytes,wanted,created_at,updated_at) VALUES(?,?,?,?,?,?,?)`, id, f.Index, f.Name, f.Size, wanted[f.Index], now(), now()); err != nil {
			return Task{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		return Task{}, err
	}
	t, err := s.get(id)
	if err != nil {
		return t, err
	}
	if err = s.resumeAdd(ctx, t); err != nil {
		return t, err
	}
	return s.get(id)
}

func (s *Service) resumeAdd(ctx context.Context, t Task) error {
	root, err := s.taskRoot(ctx, t)
	if err != nil {
		return err
	}
	name := filepath.Base(t.Directory)
	if err = downloads.ReserveTaskDirectory(root, name, t.Hash); err != nil {
		return err
	}
	identity, err := directoryIdentity(t.Directory)
	if err != nil {
		return err
	}
	if t.directoryIdentity != "" && identity != t.directoryIdentity {
		return conflict("Каталог задачи заменён.")
	}
	if t.directoryIdentity == "" {
		if _, err = s.DB.Exec(`UPDATE torrent_tasks SET directory_identity=? WHERE id=?`, identity, t.ID); err != nil {
			return err
		}
		t.directoryIdentity = identity
	}
	if _, err = s.taskRoot(ctx, t); err != nil {
		return err
	}
	snapshot, err := s.snapshot(ctx)
	if err != nil {
		return err
	}
	if snapshot.IncompleteDirEnabled {
		return conflict("Отдельный incomplete-каталог включён.")
	}
	remote := find(snapshot, t.Hash)
	if remote == nil {
		if t.rpcAdded != 0 {
			return conflict("Ранее подтверждённая задача исчезла.")
		}
		if err = s.RPC.AddTaskPaused(ctx, t.Directory, t.metainfo); err != nil {
			return err
		}
		snapshot, err = s.snapshot(ctx)
		if err != nil {
			return err
		}
		remote = find(snapshot, t.Hash)
	}
	if remote == nil || filepath.Clean(remote.DownloadDir) != t.Directory || remote.AddedAt <= 0 || remote.RPCID <= 0 || (t.rpcAdded != 0 && t.rpcAdded != remote.AddedAt) {
		return conflict("Transmission не подтвердил экземпляр задачи.")
	}
	files, err := s.Files(t.ID)
	if err != nil {
		return err
	}
	if len(files) != len(remote.Files) {
		return conflict("Список файлов задачи изменился.")
	}
	var wanted, unwanted []int
	for i, f := range files {
		rf := remote.Files[i]
		if f.Index != rf.Index || f.Size != rf.Size || (f.Path != rf.Name && filepath.Join(t.Name, f.Path) != rf.Name) {
			return conflict("Список файлов задачи изменился.")
		}
		if _, err = fileguard.ValidateRelativePath(rf.Name); err != nil {
			return err
		}
		if _, err = s.DB.Exec(`UPDATE torrent_task_files SET observed_relative_path=? WHERE task_id=? AND file_index=?`, rf.Name, t.ID, f.Index); err != nil {
			return err
		}
		if f.Wanted {
			wanted = append(wanted, f.Index)
		} else {
			unwanted = append(unwanted, f.Index)
		}
	}
	if _, err = s.DB.Exec(`UPDATE torrent_tasks SET rpc_added_at=? WHERE id=?`, remote.AddedAt, t.ID); err != nil {
		return err
	}
	t.rpcAdded = remote.AddedAt
	configured := matches(t, remote)
	for _, f := range remote.Files {
		if !f.WantedKnown || f.Wanted != slices.Contains(wanted, f.Index) {
			configured = false
		}
	}
	if !configured {
		if err = s.RPC.ConfigureTask(ctx, remote.RPCID, label(t.ID), wanted, unwanted); err != nil {
			return err
		}
	}
	snapshot, err = s.snapshot(ctx)
	if err != nil {
		return err
	}
	remote = find(snapshot, t.Hash)
	if !matches(t, remote) {
		return conflict("Экземпляр задачи не подтверждён.")
	}
	for _, f := range remote.Files {
		if !f.WantedKnown || f.Wanted != slices.Contains(wanted, f.Index) {
			return conflict("Выбор файлов не подтверждён.")
		}
	}
	if remote.Status == 0 {
		if err = s.RPC.ActionTask(ctx, remote.RPCID, "start"); err != nil {
			return err
		}
	}
	_, err = s.DB.Exec(`UPDATE torrent_tasks SET operation_state='active',metainfo=NULL,revision=revision+1,updated_at=? WHERE id=?`, now(), t.ID)
	return err
}
