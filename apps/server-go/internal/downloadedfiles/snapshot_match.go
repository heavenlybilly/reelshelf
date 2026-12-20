package downloadedfiles

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/fileguard"
)

type LinkObservation struct {
	InfoHash   string
	TaskName   string
	FileIndex  int
	LinkKind   string
	Confidence string
}

type ScannedFile struct {
	RelativePath        string
	FileType            string
	SizeBytes           int64
	ModifiedAt          int64
	FileIdentity        string
	Incomplete          bool
	TorrentCompleteness string
	Links               []LinkObservation
}

type snapshotCandidate struct {
	torrent downloads.SafetyTorrent
	file    downloads.SafetyTorrentFile
}

type snapshotCandidateRef struct {
	owner     int
	candidate int
}

/*
 * snapshotFileIndex один раз индексирует допустимые пути-кандидаты снимка
 * Transmission, их разрешённые пути и надёжные dev:ino. Сопоставление
 * нескольких найденных файлов затем не повторяет Lstat/EvalSymlinks одного
 * и того же кандидата для каждого файла.
 */
type snapshotFileIndex struct {
	candidates []snapshotCandidate
	paths      map[string][]snapshotCandidateRef
	resolved   map[string][]snapshotCandidateRef
	hardlinks  map[string][]snapshotCandidateRef
}

func buildSnapshotFileIndex(snapshot downloads.SafetySnapshot) *snapshotFileIndex {
	index := &snapshotFileIndex{
		paths:     make(map[string][]snapshotCandidateRef),
		resolved:  make(map[string][]snapshotCandidateRef),
		hardlinks: make(map[string][]snapshotCandidateRef),
	}
	incompleteDir := ""
	if snapshot.IncompleteDirKnown && snapshot.IncompleteDirEnabled &&
		strings.TrimSpace(snapshot.IncompleteDir) != "" && filepath.IsAbs(snapshot.IncompleteDir) {
		incompleteDir = filepath.Clean(snapshot.IncompleteDir)
	}
	for _, torrent := range snapshot.Torrents {
		if strings.TrimSpace(torrent.DownloadDir) == "" || !filepath.IsAbs(torrent.DownloadDir) {
			continue
		}
		downloadDir := filepath.Clean(torrent.DownloadDir)
		for _, torrentFile := range torrent.Files {
			if _, err := fileguard.ValidateRelativePath(torrentFile.Name); err != nil {
				continue
			}
			relativeName := filepath.FromSlash(torrentFile.Name)
			candidates := []string{
				filepath.Join(downloadDir, relativeName),
				filepath.Join(downloadDir, relativeName+".part"),
			}
			if incompleteDir != "" {
				candidates = append(candidates,
					filepath.Join(incompleteDir, relativeName),
					filepath.Join(incompleteDir, relativeName+".part"))
			}
			owner := len(index.candidates)
			index.candidates = append(index.candidates, snapshotCandidate{torrent: torrent, file: torrentFile})
			for candidateIndex, candidate := range candidates {
				clean := filepath.Clean(candidate)
				info, statErr := os.Lstat(clean)
				if statErr == nil && info.Mode()&os.ModeSymlink != 0 {
					// Символическая ссылка не считается путём физического файла.
					continue
				}
				ref := snapshotCandidateRef{owner: owner, candidate: candidateIndex}
				index.paths[clean] = append(index.paths[clean], ref)
				if resolved, err := filepath.EvalSymlinks(clean); err == nil {
					index.resolved[resolved] = append(index.resolved[resolved], ref)
				}
				if statErr == nil && info.Mode().IsRegular() {
					if identity, err := fileguard.FileIdentity(info); err == nil {
						if key := devInoFromIdentity(identity); key != "" {
							index.hardlinks[key] = append(index.hardlinks[key], ref)
						}
					}
				}
			}
		}
	}
	return index
}

type snapshotCandidateMatch struct {
	candidate int
	kind      string
}

func addSnapshotCandidateMatch(matches map[int]snapshotCandidateMatch, ref snapshotCandidateRef, kind string) {
	existing, found := matches[ref.owner]
	if found {
		if ref.candidate > existing.candidate {
			return
		}
		if ref.candidate == existing.candidate && existing.kind == "path" {
			return
		}
	}
	matches[ref.owner] = snapshotCandidateMatch{candidate: ref.candidate, kind: kind}
}

func (index *snapshotFileIndex) match(actualPath, actualIdentity string) map[int]snapshotCandidateMatch {
	matches := make(map[int]snapshotCandidateMatch)
	for _, ref := range index.paths[actualPath] {
		addSnapshotCandidateMatch(matches, ref, "path")
	}
	for _, ref := range index.resolved[actualPath] {
		addSnapshotCandidateMatch(matches, ref, "path")
	}
	if actualDevIno := devInoFromIdentity(actualIdentity); actualDevIno != "" {
		for _, ref := range index.hardlinks[actualDevIno] {
			addSnapshotCandidateMatch(matches, ref, "hardlink")
		}
	}
	return matches
}

/*
 * matchSnapshotFiles объединяет физические файлы со свежим снимком Transmission.
 * Полнота подтверждается только данными Transmission и совпадением фактического
 * размера; размер или расширение сами по себе никогда не считаются подтверждением.
 */
func matchSnapshotFiles(root string, walked []walkedFile, snapshot downloads.SafetySnapshot, available bool) []ScannedFile {
	result := make([]ScannedFile, 0, len(walked))
	var index *snapshotFileIndex
	if available && len(walked) > 0 {
		index = buildSnapshotFileIndex(snapshot)
	}
	for _, file := range walked {
		actualPath := filepath.Join(root, filepath.FromSlash(file.relativePath))
		scanned := ScannedFile{
			RelativePath: file.relativePath,
			FileType:     file.fileType,
			SizeBytes:    file.sizeBytes,
			ModifiedAt:   file.modifiedAt,
			FileIdentity: file.fileIdentity,
			Incomplete:   isIncompleteName(file.relativePath),
		}
		if index != nil {
			matches := index.match(actualPath, file.fileIdentity)
			if len(matches) > 0 {
				owners := make([]int, 0, len(matches))
				for owner := range matches {
					owners = append(owners, owner)
				}
				sort.Ints(owners)
				links := make([]LinkObservation, 0, len(owners))
				var pairs []snapshotCandidate
				for _, owner := range owners {
					pair := index.candidates[owner]
					kind := matches[owner].kind
					pairs = append(pairs, pair)
					links = append(links, LinkObservation{
						InfoHash:   pair.torrent.Hash,
						TaskName:   pair.torrent.Name,
						FileIndex:  pair.file.Index,
						LinkKind:   kind,
						Confidence: "confirmed",
					})
				}
				sort.Slice(links, func(i, j int) bool {
					if links[i].InfoHash != links[j].InfoHash {
						return links[i].InfoHash < links[j].InfoHash
					}
					if links[i].FileIndex != links[j].FileIndex {
						return links[i].FileIndex < links[j].FileIndex
					}
					return links[i].LinkKind < links[j].LinkKind
				})
				scanned.Links = links
				partial, confirmed, unverified := false, false, false
				for _, pair := range pairs {
					completeness := fileguard.FileCompleteness(pair.torrent, pair.file)
					if completeness == fileguard.CompletenessConfirmedComplete && pair.file.Size != file.sizeBytes {
						completeness = fileguard.CompletenessUnverified
					}
					switch completeness {
					case fileguard.CompletenessKnownPartial:
						partial = true
					case fileguard.CompletenessConfirmedComplete:
						confirmed = true
					default:
						unverified = true
					}
				}
				switch {
				case partial:
					scanned.TorrentCompleteness = string(fileguard.CompletenessKnownPartial)
				case confirmed && !unverified:
					scanned.TorrentCompleteness = string(fileguard.CompletenessConfirmedComplete)
				default:
					scanned.TorrentCompleteness = string(fileguard.CompletenessUnverified)
				}
			}
		}
		result = append(result, scanned)
	}
	return result
}
