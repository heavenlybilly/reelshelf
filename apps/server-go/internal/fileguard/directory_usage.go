package fileguard

import (
	"path/filepath"
)

// DirectoryReserved is used only for optional cleanup of empty download
// directories. A missing payload can still have a reserved destination.
// Unknown external state conservatively retains the directory.
func (r *UsageReader) DirectoryReserved(relative string, ownOperationID int64) (bool, error) {
	root := r.roots.Downloads
	absolute, err := ResolvePath(root, relative)
	if err != nil {
		return true, err
	}
	snapshot, err := r.readSnapshot()
	if err != nil {
		return true, err
	}
	rpc := snapshot.rpc
	if rpc == nil || rpc.unavailable || len(rpc.baseUnknown) > 0 {
		return true, nil
	}
	resolved := resolvedPathForCompare(absolute)
	contains := func(candidate string) bool {
		if candidate == "" {
			return false
		}
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(root, filepath.FromSlash(candidate))
		}
		return pathInsideOrEqualResolvedValues(resolved, resolvedPathForCompare(candidate))
	}
	for _, torrent := range rpc.torrents {
		if torrent.invalidDir || torrent.invalidPath || contains(torrent.downloadDirResolved) {
			return true, nil
		}
	}
	for candidate := range rpc.pathIndex {
		if contains(candidate) {
			return true, nil
		}
	}
	if rpc.incompleteResolved != "" && (contains(rpc.incompleteResolved) || pathInsideOrEqualResolvedValues(rpc.incompleteResolved, resolved)) {
		return true, nil
	}
	for _, task := range snapshot.activeTasks {
		if contains(task.dir) || pathMatchesDirectory(relative, task.dir) || pathMatchesDirectory(filepath.ToSlash(absolute), task.dir) {
			return true, nil
		}
	}
	for _, link := range snapshot.fileLinks {
		if link.rootKind == string(RootDownloads) && (link.active || link.taskID == 0 && link.confidence == "ambiguous") && contains(link.path) {
			return true, nil
		}
	}
	for _, job := range snapshot.jobs {
		if contains(job.canonical) || pathMatchesDirectory(relative, job.canonical) {
			return true, nil
		}
	}
	operations, err := r.pendingOperations()
	if err != nil {
		return true, err
	}
	for _, op := range operations {
		if op.Source == "operation_history" && op.ID == ownOperationID {
			continue
		}
		if op.SourceRoot == RootDownloads && contains(op.SourcePath) || op.TargetRoot == RootDownloads && contains(op.TargetPath) {
			return true, nil
		}
	}
	collector := newUsageCollector()
	collector.activeHashes = snapshot.activeHashes
	if err = collectOwnerMarkerUsage(root, Target{Root: RootDownloads}, filepath.ToSlash(filepath.Join(relative, "placeholder")), collector); err != nil {
		return true, err
	}
	return !collector.result().Free(), nil
}
