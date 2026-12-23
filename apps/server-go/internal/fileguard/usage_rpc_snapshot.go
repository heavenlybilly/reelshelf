package fileguard

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

type rpcUsageSnapshot struct {
	unavailable        bool
	baseUnknown        []string
	incompleteDir      string
	incompleteResolved string
	torrents           []rpcUsageTorrent
	pathIndex          map[string][]int
	identityIndex      map[string][]int
	candidates         []rpcUsageCandidate
}

type rpcUsageTorrent struct {
	hash                string
	invalidDir          bool
	emptyFiles          bool
	invalidPath         bool
	downloadDirResolved string
	separateIncomplete  bool
}

type rpcUsageCandidate struct {
	torrentIndex int
	info         os.FileInfo
}

/*
 * loadRPCUsageSnapshot читает свежий снимок Transmission один раз на запрос и
 * строит индексы разрешённых путей и физических идентичностей кандидатов.
 * Недоступность RPC или неизвестный incomplete-каталог не приводят к ошибке:
 * снимок сохраняет причину unknown, чтобы файлы не были объявлены свободными.
 */
func loadRPCUsageSnapshot(ctx context.Context, source TorrentSource) *rpcUsageSnapshot {
	snapshot, err := readSafetySnapshot(ctx, source)
	if err != nil {
		return &rpcUsageSnapshot{unavailable: true}
	}
	result := &rpcUsageSnapshot{
		pathIndex:     make(map[string][]int),
		identityIndex: make(map[string][]int),
	}
	if !snapshot.IncompleteDirKnown {
		addUnique(&result.baseUnknown, "transmission_incomplete_dir_unknown")
	} else if snapshot.IncompleteDirEnabled {
		if strings.TrimSpace(snapshot.IncompleteDir) == "" || !filepath.IsAbs(snapshot.IncompleteDir) {
			addUnique(&result.baseUnknown, "transmission_incomplete_dir_invalid")
		} else {
			result.incompleteDir = filepath.Clean(snapshot.IncompleteDir)
			result.incompleteResolved = resolvedPathForCompare(result.incompleteDir)
		}
	}
	for _, torrent := range snapshot.Torrents {
		torrentIndex := len(result.torrents)
		entry := rpcUsageTorrent{hash: torrent.Hash}
		if strings.TrimSpace(torrent.DownloadDir) == "" || !filepath.IsAbs(torrent.DownloadDir) {
			entry.invalidDir = true
			result.torrents = append(result.torrents, entry)
			continue
		}
		downloadDir := filepath.Clean(torrent.DownloadDir)
		entry.downloadDirResolved = resolvedPathForCompare(downloadDir)
		entry.separateIncomplete = result.incompleteDir != "" &&
			result.incompleteResolved != entry.downloadDirResolved
		entry.emptyFiles = len(torrent.Files) == 0
		result.torrents = append(result.torrents, entry)
		if entry.emptyFiles {
			continue
		}
		for _, file := range torrent.Files {
			if _, err := ValidateRelativePath(file.Name); err != nil {
				result.torrents[torrentIndex].invalidPath = true
				continue
			}
			relativeName := filepath.FromSlash(file.Name)
			candidates := []string{
				filepath.Join(downloadDir, relativeName),
				filepath.Join(downloadDir, relativeName+".part"),
			}
			if result.incompleteDir != "" {
				candidates = append(candidates,
					filepath.Join(result.incompleteDir, relativeName),
					filepath.Join(result.incompleteDir, relativeName+".part"))
			}
			for _, candidate := range candidates {
				resolved := resolvedPathForCompare(candidate)
				result.pathIndex[resolved] = append(result.pathIndex[resolved], torrentIndex)
				info, statErr := os.Stat(candidate)
				if statErr != nil {
					continue
				}
				if key := physicalIdentityKey(info); key != "" {
					result.identityIndex[key] = append(result.identityIndex[key], torrentIndex)
				}
				result.candidates = append(result.candidates, rpcUsageCandidate{torrentIndex: torrentIndex, info: info})
			}
		}
	}
	return result
}

func pathInsideResolvedValues(rootResolved, targetResolved string) bool {
	relative, err := filepath.Rel(rootResolved, targetResolved)
	if err != nil || relative == "." || !filepath.IsLocal(relative) {
		return false
	}
	return true
}

func pathInsideOrEqualResolvedValues(rootResolved, targetResolved string) bool {
	return rootResolved == targetResolved ||
		pathInsideResolvedValues(rootResolved, targetResolved)
}

func (s *usageSnapshot) collectRPCSafetyUsage(targetPath string, targetInfo os.FileInfo, collector *usageCollector) {
	rpc := s.rpc
	if rpc == nil {
		return
	}
	if rpc.unavailable {
		collector.markUnknown("transmission_snapshot_unavailable")
		return
	}
	for _, reason := range rpc.baseUnknown {
		collector.markUnknown(reason)
	}
	targetResolved := resolvedPathForCompare(targetPath)
	matchedTorrents := make(map[int]bool)
	for _, torrentIndex := range rpc.pathIndex[targetResolved] {
		matchedTorrents[torrentIndex] = true
	}
	if targetInfo != nil {
		if key := physicalIdentityKey(targetInfo); key != "" {
			for _, torrentIndex := range rpc.identityIndex[key] {
				matchedTorrents[torrentIndex] = true
			}
		} else {
			for _, candidate := range rpc.candidates {
				if candidate.info != nil && os.SameFile(targetInfo, candidate.info) {
					matchedTorrents[candidate.torrentIndex] = true
				}
			}
		}
	}
	hasPartSuffix := strings.HasSuffix(strings.ToLower(targetPath), ".part")
	insideIncomplete := rpc.incompleteDir != "" &&
		pathInsideResolvedValues(rpc.incompleteResolved, targetResolved)
	for torrentIndex, torrent := range rpc.torrents {
		if torrent.invalidDir {
			collector.markUnknown("torrent_download_dir_unknown:" + torrent.hash)
			continue
		}
		if torrent.separateIncomplete && insideIncomplete {
			// incomplete-каталог Transmission может содержать файлы с именами,
			// изменёнными клиентом, поэтому защищаем весь выделенный каталог.
			collector.link("torrent_incomplete_dir:" + torrent.hash)
		}
		if torrent.emptyFiles {
			if pathInsideOrEqualResolvedValues(torrent.downloadDirResolved, targetResolved) ||
				(rpc.incompleteDir != "" && pathInsideOrEqualResolvedValues(rpc.incompleteResolved, targetResolved)) {
				collector.markUnknown("torrent_files_unknown:" + torrent.hash)
			}
			continue
		}
		if torrent.invalidPath {
			collector.markUnknown("torrent_file_path_invalid:" + torrent.hash)
		}
		if matchedTorrents[torrentIndex] {
			collector.link("torrent:" + torrent.hash)
		}
		// Файл с суффиксом .part внутри каталога задачи может быть временным
		// файлом Transmission даже при нестандартном имени.
		if hasPartSuffix && pathInsideResolvedValues(torrent.downloadDirResolved, targetResolved) {
			collector.link("torrent:" + torrent.hash)
		}
	}
}
