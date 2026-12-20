package torrents

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/fileguard"
	"reelshelf/server/internal/oplock"
	"reelshelf/server/internal/storage"
)

type RPC interface {
	ReadSafetySnapshot(context.Context) (downloads.SafetySnapshot, error)
	AddTaskPaused(context.Context, string, []byte) error
	ConfigureTask(context.Context, int64, string, []int, []int) error
	ActionTask(context.Context, int64, string) error
}

type Service struct {
	DB      *sql.DB
	RPC     RPC
	Gate    *oplock.Gate
	Storage *storage.Guard
	Scan    func() error
}

type Task struct {
	ID                int64  `json:"id"`
	Hash              string `json:"infoHash"`
	Name              string `json:"name"`
	Directory         string `json:"downloadDir"`
	Comment           string `json:"comment"`
	Auto              bool   `json:"autoRemoveAfterComplete"`
	State             string `json:"technicalState"`
	Operation         string `json:"operationState"`
	Revision          int64  `json:"revision"`
	Error             string `json:"errorMessage"`
	DownloadRate      int64  `json:"downloadSpeedBytes"`
	UploadRate        int64  `json:"uploadSpeedBytes"`
	TotalBytes        int64  `json:"totalSizeBytes"`
	DownloadedBytes   int64  `json:"downloadedBytes"`
	root              string
	directoryIdentity string
	rpcAdded          int64
	mode              string
	manifest          string
	metainfo          []byte
}

type AddInput struct {
	Hash, Comment string
	Auto          bool
	Selected      []int
	Torrent       []byte
}

type TaskFile struct {
	Index        int    `json:"index"`
	Path         string `json:"relativePath"`
	Size         int64  `json:"sizeBytes"`
	Wanted       bool   `json:"wanted"`
	Downloaded   int64  `json:"downloadedBytes"`
	Completeness string `json:"completeness"`
}

const selectTask = `SELECT id,info_hash,name,download_dir,coalesce(comment,''),auto_remove_after_complete,technical_state,operation_state,revision,coalesce(error_message,''),download_rate,upload_rate,coalesce((SELECT sum(size_bytes) FROM torrent_task_files WHERE task_id=torrent_tasks.id AND wanted=1),0),coalesce((SELECT sum(downloaded_bytes) FROM torrent_task_files WHERE task_id=torrent_tasks.id AND wanted=1),0),coalesce(root_identity,''),coalesce(directory_identity,''),coalesce(rpc_added_at,0),coalesce(removal_mode,''),coalesce(removal_manifest,''),metainfo FROM torrent_tasks WHERE managed=1`
const marker = fileguard.OwnerMarker

func conflict(message string) error {
	return &downloads.Error{Code: "TORRENT_TASK_CONFLICT", Message: message, Status: 409}
}
func invalid(message string) error {
	return &downloads.Error{Code: "TORRENT_TASK_INVALID", Message: message, Status: 400}
}
func now() int64            { return time.Now().UnixMilli() }
func label(id int64) string { return fmt.Sprintf("reelshelf-task-%d", id) }
func scanTask(row interface{ Scan(...any) error }) (Task, error) {
	var t Task
	err := row.Scan(&t.ID, &t.Hash, &t.Name, &t.Directory, &t.Comment, &t.Auto, &t.State, &t.Operation, &t.Revision, &t.Error, &t.DownloadRate, &t.UploadRate, &t.TotalBytes, &t.DownloadedBytes, &t.root, &t.directoryIdentity, &t.rpcAdded, &t.mode, &t.manifest, &t.metainfo)
	return t, err
}
func (s *Service) get(id int64) (Task, error) {
	t, err := scanTask(s.DB.QueryRow(selectTask+` AND id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return t, &downloads.Error{Code: "TORRENT_NOT_FOUND", Message: "Задача не найдена.", Status: 404}
	}
	return t, err
}
func (s *Service) List() ([]Task, error) {
	rows, err := s.DB.Query(selectTask + ` AND removed_at IS NULL ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Task{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, t)
	}
	return result, rows.Err()
}
func (s *Service) Files(id int64) ([]TaskFile, error) {
	rows, err := s.DB.Query(`SELECT file_index,expected_relative_path,size_bytes,wanted,downloaded_bytes,completeness_state FROM torrent_task_files WHERE task_id=? ORDER BY file_index`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []TaskFile{}
	for rows.Next() {
		var f TaskFile
		if err := rows.Scan(&f.Index, &f.Path, &f.Size, &f.Wanted, &f.Downloaded, &f.Completeness); err != nil {
			return nil, err
		}
		result = append(result, f)
	}
	return result, rows.Err()
}
func (s *Service) root(ctx context.Context) (string, string, error) {
	root, err := fileguard.CheckConfiguredStorage(ctx, s.DB, s.Storage, fileguard.RootDownloads)
	if err != nil {
		return "", "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", err
	}
	info, err := os.Stat(root)
	if err != nil {
		return "", "", err
	}
	identity, err := fileguard.FileIdentity(info)
	if err != nil {
		return "", "", err
	}
	return root, objectIdentity(identity), nil
}
func objectIdentity(identity string) string {
	parts := strings.Split(identity, ":")
	if len(parts) < 2 {
		return ""
	}
	return strings.Join(parts[:2], ":")
}

func directoryIdentity(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", conflict("Каталог задачи изменился.")
	}
	identity, err := fileguard.FileIdentity(info)
	if err != nil {
		return "", err
	}
	return objectIdentity(identity), nil
}

func (s *Service) taskRoot(ctx context.Context, t Task) (string, error) {
	root, identity, err := s.root(ctx)
	if err != nil {
		return "", err
	}
	if identity != t.root || filepath.Dir(t.Directory) != root {
		return "", conflict("Хранилище задачи изменилось.")
	}
	if t.directoryIdentity != "" {
		actual, err := directoryIdentity(t.Directory)
		if err != nil && !(errors.Is(err, os.ErrNotExist) && t.Operation == "removal_pending" && t.mode == "delete_files") {
			return "", err
		}
		if err == nil && actual != t.directoryIdentity {
			return "", conflict("Каталог задачи заменён.")
		}
	}
	if err := fileguard.CheckStorageTree(s.Storage, fileguard.RootDownloads, t.Directory); err != nil {
		return "", err
	}
	return root, nil
}
func (s *Service) snapshot(ctx context.Context) (downloads.SafetySnapshot, error) {
	snapshot, err := s.RPC.ReadSafetySnapshot(ctx)
	if err != nil {
		return snapshot, err
	}
	if !snapshot.IncompleteDirKnown {
		return snapshot, conflict("Расположение незавершённых загрузок неизвестно.")
	}
	return snapshot, nil
}
func find(snapshot downloads.SafetySnapshot, hash string) *downloads.SafetyTorrent {
	for i := range snapshot.Torrents {
		if snapshot.Torrents[i].Hash == hash {
			return &snapshot.Torrents[i]
		}
	}
	return nil
}
func matches(t Task, r *downloads.SafetyTorrent) bool {
	return r != nil && r.RPCID > 0 && r.Hash == t.Hash && filepath.Clean(r.DownloadDir) == t.Directory && slices.Contains(r.Labels, label(t.ID)) && t.rpcAdded > 0 && r.AddedAt == t.rpcAdded
}
