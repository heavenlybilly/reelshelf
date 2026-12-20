package torrents

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/fileguard"
)

type RemovalFile struct {
	Path     string                 `json:"relativePath"`
	Identity string                 `json:"identity"`
	Size     int64                  `json:"sizeBytes"`
	Complete fileguard.Completeness `json:"completeness"`
}
type RemovalPreview struct {
	Files    []RemovalFile `json:"files"`
	Token    string        `json:"token"`
	Revision int64         `json:"revision"`
}

func overlaps(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if a == b {
		return true
	}
	return strings.HasPrefix(a, b+string(filepath.Separator)) || strings.HasPrefix(b, a+string(filepath.Separator))
}
func (s *Service) verifyExclusive(t Task, snapshot downloads.SafetySnapshot) error {
	if snapshot.IncompleteDirEnabled {
		return conflict("Отдельный incomplete-каталог включён.")
	}
	for _, other := range snapshot.Torrents {
		if other.Hash == t.Hash && matches(t, &other) {
			continue
		}
		if resolved, err := filepath.EvalSymlinks(other.DownloadDir); err == nil {
			if filepath.Clean(resolved) == t.Directory || strings.HasPrefix(filepath.Clean(resolved), t.Directory+string(filepath.Separator)) {
				return conflict("Обнаружена другая задача в этом каталоге.")
			}
		}
		if !filepath.IsAbs(other.DownloadDir) {
			return conflict("Путь другой задачи неизвестен.")
		}
		if filepath.Clean(other.DownloadDir) == t.Directory || strings.HasPrefix(filepath.Clean(other.DownloadDir), t.Directory+string(filepath.Separator)) {
			return conflict("Обнаружена другая задача в этом каталоге.")
		}
		for _, f := range other.Files {
			rel, err := fileguard.ValidateRelativePath(f.Name)
			if err != nil {
				return conflict("Путь другой задачи неизвестен.")
			}
			candidate := filepath.Join(other.DownloadDir, rel)
			resolved, err := filepath.EvalSymlinks(candidate)
			if overlaps(t.Directory, candidate) || (err == nil && overlaps(t.Directory, resolved)) {
				return conflict("Обнаружена другая задача в этом каталоге.")
			}
		}
	}
	return nil
}
func (s *Service) verifyFileList(t Task, remote *downloads.SafetyTorrent) error {
	rows, err := s.DB.Query(`SELECT file_index,coalesce(observed_relative_path,expected_relative_path),size_bytes,wanted FROM torrent_task_files WHERE task_id=? ORDER BY file_index`, t.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	i := 0
	for rows.Next() {
		var index int
		var path string
		var size int64
		var wanted bool
		if err = rows.Scan(&index, &path, &size, &wanted); err != nil {
			return err
		}
		if i >= len(remote.Files) || remote.Files[i].Index != index || remote.Files[i].Name != path || remote.Files[i].Size != size || !remote.Files[i].WantedKnown || remote.Files[i].Wanted != wanted {
			return conflict("Список файлов задачи изменился.")
		}
		i++
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if i != len(remote.Files) {
		return conflict("Список файлов задачи изменился.")
	}
	return nil
}

func (s *Service) manifestFor(ctx context.Context, t Task, snapshot downloads.SafetySnapshot, remote *downloads.SafetyTorrent, strict bool) ([]RemovalFile, error) {
	root, err := s.taskRoot(ctx, t)
	if err != nil {
		return nil, err
	}
	if err = s.verifyExclusive(t, snapshot); err != nil {
		return nil, err
	}
	if !matches(t, remote) {
		return nil, conflict("Экземпляр задачи не подтверждён.")
	}
	if err = s.verifyFileList(t, remote); err != nil {
		return nil, err
	}
	owner, found, err := fileguard.ReadOwnerMarker(root, filepath.Base(t.Directory))
	if err != nil {
		return nil, err
	}
	if !found || owner != t.Hash {
		return nil, conflict("Маркер владения отсутствует или изменён.")
	}
	expected := map[string]fileguard.Completeness{}
	expectedDirs := map[string]bool{}
	for _, f := range remote.Files {
		name, err := fileguard.ValidateRelativePath(f.Name)
		if err != nil {
			return nil, err
		}
		if _, ok := expected[name]; ok {
			return nil, conflict("Пути файлов задачи пересекаются.")
		}
		if _, ok := expected[name+".part"]; ok {
			return nil, conflict("Пути файлов задачи пересекаются.")
		}
		expected[name] = fileguard.FileCompleteness(*remote, f)
		expected[name+".part"] = fileguard.CompletenessKnownPartial
		for p := filepath.Dir(name); p != "."; p = filepath.Dir(p) {
			expectedDirs[p] = true
		}
	}
	actual := []RemovalFile{}
	err = filepath.WalkDir(t.Directory, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == t.Directory {
			return nil
		}
		rel, err := filepath.Rel(t.Directory, path)
		if err != nil {
			return err
		}
		if rel == marker {
			return nil
		}
		if d.IsDir() {
			if !expectedDirs[rel] {
				if strict {
					return conflict("В каталоге обнаружен посторонний подкаталог.")
				}
				return filepath.SkipDir
			}
			return nil
		}
		complete, ok := expected[rel]
		if !ok {
			if strict {
				return conflict("В каталоге обнаружены посторонние файлы.")
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return conflict("Тип файла задачи изменился.")
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		id, err := fileguard.FileIdentity(info)
		if err != nil {
			return err
		}
		if complete == fileguard.CompletenessConfirmedComplete {
			var previous, previousState string
			err := s.DB.QueryRow(`SELECT coalesce(file_identity,''),completeness_state FROM downloaded_files WHERE relative_path=? AND trashed_at IS NULL`, filepath.Join(filepath.Base(t.Directory), rel)).Scan(&previous, &previousState)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if previous != "" && previous != id && (objectIdentity(previous) != objectIdentity(id) || previousState == "confirmed_complete") {
				complete = fileguard.CompletenessUnverified
			}
			for _, f := range remote.Files {
				if f.Name == rel && f.Size != info.Size() {
					complete = fileguard.CompletenessUnverified
				}
			}
		}
		actual = append(actual, RemovalFile{rel, id, info.Size(), complete})
		return nil
	})
	return actual, err
}

// A failed add can be cancelled once a fresh snapshot proves that no RPC
// task exists and the reservation has no payload.
func (s *Service) pendingManifest(ctx context.Context, t Task, snapshot downloads.SafetySnapshot) ([]RemovalFile, error) {
	if t.Operation != "pending_add" || find(snapshot, t.Hash) != nil {
		return nil, conflict("Добавление ещё не согласовано с Transmission.")
	}
	root, identity, err := s.root(ctx)
	if err != nil {
		return nil, err
	}
	if identity != t.root || filepath.Dir(t.Directory) != root {
		return nil, conflict("Хранилище задачи изменилось.")
	}
	if err = s.verifyExclusive(t, snapshot); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(t.Directory)
	if errors.Is(err, os.ErrNotExist) {
		return []RemovalFile{}, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err = s.taskRoot(ctx, t); err != nil {
		return nil, err
	}
	owner, found, err := fileguard.ReadOwnerMarker(root, filepath.Base(t.Directory))
	if err != nil {
		return nil, err
	}
	if !found || owner != t.Hash || len(entries) != 1 || entries[0].Name() != marker {
		return nil, conflict("Резервирование содержит данные или не подтверждено.")
	}
	return []RemovalFile{}, nil
}

func token(t Task, files []RemovalFile) string {
	raw, _ := json.Marshal(struct {
		ID, Revision int64
		Files        []RemovalFile
	}{t.ID, t.Revision, files})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func (s *Service) Preview(ctx context.Context, id int64) (RemovalPreview, error) {
	release, err := s.Gate.Acquire(ctx)
	if err != nil {
		return RemovalPreview{}, err
	}
	defer release()
	t, err := s.get(id)
	if err != nil {
		return RemovalPreview{}, err
	}
	snapshot, err := s.snapshot(ctx)
	if err != nil {
		return RemovalPreview{}, err
	}
	var files []RemovalFile
	if t.Operation == "pending_add" {
		files, err = s.pendingManifest(ctx, t, snapshot)
	} else {
		files, err = s.manifestFor(ctx, t, snapshot, find(snapshot, t.Hash), true)
	}
	if err != nil {
		return RemovalPreview{}, err
	}
	return RemovalPreview{files, token(t, files), t.Revision}, nil
}
