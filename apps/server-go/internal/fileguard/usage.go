package fileguard

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"

	"reelshelf/server/internal/downloads"
)

const (
	UsageFree                = "free"
	UsageTorrentLinked       = "torrent_linked"
	UsageUnknown             = "unknown"
	UsageOperationInProgress = "operation_in_progress"
	UsageRecoveryRequired    = "recovery_required"
)

type UsageResult struct {
	State   string
	Reasons []string
}

func (r UsageResult) Free() bool {
	return r.State == UsageFree
}

type Target struct {
	Root             RootKind
	RelativePath     string
	MediaFileID      int64
	DownloadedFileID int64
	FileIdentity     string
}

// TorrentSource предоставляет свежий снимок всех задач Transmission.
// Метод ReadSafetyTorrents у downloads.Client не использует кеш отображения и
// возвращает задачи без фильтра по метке ReelShelf.
type TorrentSource interface {
	ReadSafetyTorrents(context.Context) ([]downloads.SafetyTorrent, error)
}

// SafetySnapshotSource расширяет TorrentSource сведениями о конфигурации
// incomplete-каталога. Если источник их не предоставляет, расположение
// незавершённых файлов считается неподтверждённым и операциями блокируется.
type SafetySnapshotSource interface {
	ReadSafetySnapshot(context.Context) (downloads.SafetySnapshot, error)
}

func readSafetySnapshot(ctx context.Context, source TorrentSource) (downloads.SafetySnapshot, error) {
	if snapshotSource, ok := source.(SafetySnapshotSource); ok {
		return snapshotSource.ReadSafetySnapshot(ctx)
	}
	torrents, err := source.ReadSafetyTorrents(ctx)
	if err != nil {
		return downloads.SafetySnapshot{}, err
	}
	return downloads.SafetySnapshot{Torrents: torrents, IncompleteDirKnown: false}, nil
}

type usageCollector struct {
	reasons       []string
	unknown       []string
	linked        bool
	activeHashes  map[string]bool
	activeTorrent int
}

func newUsageCollector() *usageCollector {
	return &usageCollector{activeHashes: make(map[string]bool)}
}

func addUnique(list *[]string, value string) {
	for _, existing := range *list {
		if existing == value {
			return
		}
	}
	*list = append(*list, value)
}

func (c *usageCollector) link(reason string) {
	c.linked = true
	addUnique(&c.reasons, reason)
}

func (c *usageCollector) markUnknown(reason string) {
	addUnique(&c.unknown, reason)
}

func (c *usageCollector) result() UsageResult {
	if c.linked {
		return UsageResult{
			State:   UsageTorrentLinked,
			Reasons: append(append([]string{}, c.reasons...), c.unknown...),
		}
	}
	if len(c.unknown) > 0 {
		return UsageResult{State: UsageUnknown, Reasons: append([]string{}, c.unknown...)}
	}
	return UsageResult{State: UsageFree, Reasons: []string{}}
}

/*
 * InspectFileUsage проверяет, можно ли считать файл свободным от торрент-задач
 * и незавершённых операций. Механизм объединяет:
 *  - актуальный снимок всех задач Transmission, включая внешние без метки;
 *  - новые таблицы torrent_tasks/torrent_task_files/torrent_file_links;
 *  - архив legacy_download_jobs до подтверждения освобождения;
 *  - жёсткие ссылки в служебном .reelshelf-torrents и маркеры владения;
 *  - записи незавершённых операций и импортов.
 * При недоступном RPC или неоднозначных данных файл не объявляется свободным:
 * возвращается unknown, который обязан блокировать изменяющие операции.
 *
 * Каждый вызов создаёт новый UsageReader и читает свежие данные, поэтому
 * будущие изменяющие операции не используют какой-либо долгоживущий кеш.
 */
func InspectFileUsage(ctx context.Context, db *sql.DB, source TorrentSource, roots Roots, target Target) (UsageResult, error) {
	return NewUsageReader(ctx, db, source, roots).Inspect(target)
}

/*
 * resolveTargetDownloadedFileID находит стабильный ID скачанного файла по
 * текущему относительному пути, если вызывающий код не передал его явно.
 * Незавершённый импорт может хранить прежний путь в снимке, поэтому проверка
 * незавершённых операций должна уметь сопоставить файл и по ID.
 */
func resolveTargetDownloadedFileID(ctx context.Context, db *sql.DB, target Target, relative string) (int64, error) {
	if target.DownloadedFileID != 0 || target.Root != RootDownloads {
		return target.DownloadedFileID, nil
	}
	var id int64
	err := db.QueryRowContext(ctx, `SELECT id FROM downloaded_files
		WHERE root_kind = ? AND relative_path = ? AND trashed_at IS NULL
		ORDER BY id LIMIT 1`, string(target.Root), relative).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return id, nil
}

func pathMatchesDirectory(relative, directory string) bool {
	return relative == directory || strings.HasPrefix(relative, directory+"/")
}

func linkMatchesTarget(rootKind, linkPath, linkIdentity string, linkDownloadedFileID int64,
	targetRoot RootKind, targetDownloadedFileID int64, relative, identity string) bool {
	if rootKind == string(targetRoot) && normalizeOperationPath(linkPath) == relative {
		return true
	}
	if linkIdentity != "" && identity != "" && linkIdentity == identity {
		return true
	}
	return linkDownloadedFileID != 0 && targetDownloadedFileID != 0 &&
		linkDownloadedFileID == targetDownloadedFileID
}

func resolvedPathForCompare(path string) string {
	clean := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}
	if parent, err := filepath.EvalSymlinks(filepath.Dir(clean)); err == nil {
		return filepath.Join(parent, filepath.Base(clean))
	}
	return clean
}

func collectOwnerMarkerUsage(rootPath string, target Target, relative string, collector *usageCollector) error {
	if target.Root != RootDownloads {
		return nil
	}
	directory := filepath.ToSlash(filepath.Dir(filepath.FromSlash(relative)))
	for directory != "" && directory != "." && directory != "/" {
		hash, found, err := ReadOwnerMarker(rootPath, directory)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		} else if found {
			if collector.activeHashes[hash] {
				collector.link("owner_marker:" + hash)
			} else {
				collector.markUnknown("owner_marker_unconfirmed:" + hash)
			}
		}
		// Проверяем все родительские каталоги до границы корня: вложенный
		// файл может находиться в подкаталоге каталога задачи с маркером.
		parent := path.Dir(directory)
		if parent == directory {
			break
		}
		directory = parent
	}
	return nil
}
