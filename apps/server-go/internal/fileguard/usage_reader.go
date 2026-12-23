package fileguard

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sync"
)

/*
 * UsageReader выполняет проверки использования файлов в пределах одного
 * read-only запроса. Незавершённые операции, таблицы SQLite, staging-каталоги,
 * снимок Transmission и индексы путей/физических идентичностей читаются не
 * более одного раза и переиспользуются для всех файлов запроса.
 *
 * UsageReader не является долгоживущим кешем: он создаётся на один запрос или
 * обход и не сохраняется в Service. Перед изменяющими операциями используется
 * отдельный свежий InspectFileUsage.
 */
type UsageReader struct {
	ctx    context.Context
	db     *sql.DB
	source TorrentSource
	roots  Roots

	ownImportID, ownImportHistoryID int64
	pendingOnce                     sync.Once
	pending                         []PendingOperation
	pendingErr                      error

	snapshotOnce sync.Once
	snapshot     *usageSnapshot
	snapshotErr  error
}

func NewUsageReader(ctx context.Context, db *sql.DB, source TorrentSource, roots Roots) *UsageReader {
	return &UsageReader{ctx: ctx, db: db, source: source, roots: roots}
}

// ExcludeImportIntent excludes only the two records belonging to the current import.
func (r *UsageReader) ExcludeImportIntent(id, historyID int64) {
	r.ownImportID = id
	r.ownImportHistoryID = historyID
}

func (r *UsageReader) pendingOperations() ([]PendingOperation, error) {
	r.pendingOnce.Do(func() {
		r.pending, r.pendingErr = ListPendingOperations(r.ctx, r.db)
	})
	return r.pending, r.pendingErr
}

func (r *UsageReader) readSnapshot() (*usageSnapshot, error) {
	r.snapshotOnce.Do(func() {
		r.snapshot, r.snapshotErr = loadUsageSnapshot(r.ctx, r.db, r.source, r.roots)
	})
	return r.snapshot, r.snapshotErr
}

func (r *UsageReader) Inspect(target Target) (UsageResult, error) {
	return r.inspect(target, false, 0)
}

// InspectOperationPath checks an existing source or a prospective destination.
// A missing destination has no physical identity, but its path can still be
// reserved by a torrent, owner marker or another operation. The caller may
// exclude its own persisted operation_history intent during recovery.
func (r *UsageReader) InspectOperationPath(target Target, allowMissing bool, ownOperationID int64) (UsageResult, error) {
	return r.inspect(target, allowMissing, ownOperationID)
}

func (r *UsageReader) inspect(target Target, allowMissing bool, ownOperationID int64) (UsageResult, error) {
	if !target.Root.Valid() {
		return UsageResult{}, fmt.Errorf("%w: unknown root %q", ErrRootNotConfigured, target.Root)
	}
	relative, err := ValidateRelativePath(target.RelativePath)
	if err != nil {
		return UsageResult{}, err
	}
	rootPath := r.roots.Path(target.Root)
	if rootPath == "" {
		return UsageResult{}, ErrRootNotConfigured
	}
	absolutePath, err := ResolvePath(rootPath, relative)
	if err != nil {
		return UsageResult{}, err
	}
	info, statErr := os.Lstat(absolutePath)
	identity := ""
	if statErr != nil {
		if !allowMissing || !errors.Is(statErr, os.ErrNotExist) || target.FileIdentity != "" {
			reason := "file_unavailable"
			if errors.Is(statErr, os.ErrNotExist) {
				reason = "file_missing"
			}
			return UsageResult{State: UsageUnknown, Reasons: []string{reason}}, nil
		}
	} else {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return UsageResult{State: UsageUnknown, Reasons: []string{"file_not_regular"}}, nil
		}
		actualIdentity, identityErr := FileIdentity(info)
		if identityErr != nil {
			return UsageResult{State: UsageUnknown, Reasons: []string{"file_identity_unavailable"}}, nil
		}
		if target.FileIdentity != "" && target.FileIdentity != actualIdentity {
			return UsageResult{State: UsageUnknown, Reasons: []string{"file_identity_mismatch"}}, nil
		}
		identity = actualIdentity
	}
	targetInfo := info
	downloadedFileID, err := resolveTargetDownloadedFileID(r.ctx, r.db, target, relative)
	if err != nil {
		return UsageResult{}, err
	}
	target.DownloadedFileID = downloadedFileID

	operations, err := r.pendingOperations()
	if err != nil {
		return UsageResult{}, err
	}
	pendingReasons := []string{}
	recoveryRequired := false
	for _, operation := range operations {
		if (ownOperationID > 0 && operation.Source == "operation_history" && operation.ID == ownOperationID) ||
			(r.ownImportID > 0 && operation.Source == "file_imports" && operation.ID == r.ownImportID) ||
			(r.ownImportHistoryID > 0 && operation.Source == "operation_history" && operation.ID == r.ownImportHistoryID && operation.Type == "downloaded_import") {
			continue
		}
		if !operationMatchesTarget(operation, target, relative, absolutePath, identity, downloadedFileID) {
			continue
		}
		addUnique(&pendingReasons, fmt.Sprintf("%s:%d:%s", operation.Source, operation.ID, operation.Status))
		if operation.Status == "partial" || operation.Status == "recovery_required" || operation.Phase == "ambiguous" {
			recoveryRequired = true
		}
	}
	if len(pendingReasons) > 0 {
		state := UsageOperationInProgress
		if recoveryRequired {
			state = UsageRecoveryRequired
		}
		return UsageResult{State: state, Reasons: pendingReasons}, nil
	}

	snapshot, err := r.readSnapshot()
	if err != nil {
		return UsageResult{}, err
	}
	collector := newUsageCollector()
	collector.activeHashes = snapshot.activeHashes
	collector.activeTorrent = snapshot.activeTorrent
	snapshot.collectDatabaseUsage(target, relative, absolutePath, identity, collector)
	snapshot.collectHardlinkUsage(identity, targetInfo, collector)
	if err := collectOwnerMarkerUsage(rootPath, target, relative, collector); err != nil {
		return UsageResult{}, err
	}
	snapshot.collectRPCSafetyUsage(absolutePath, targetInfo, collector)
	if r.source == nil && collector.activeTorrent > 0 {
		collector.markUnknown("transmission_not_configured")
	}
	return collector.result(), nil
}
