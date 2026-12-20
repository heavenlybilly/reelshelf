package downloads

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"
)

func (c *Client) ReadState(ctx context.Context, downloadsPath string, fresh bool) (State, error) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.mu.Lock()
	revision := c.revision
	c.mu.Unlock()
	if !fresh && c.cached != nil && c.cachedRev == revision && c.cachePath == downloadsPath && time.Since(c.cachedAt) < 1500*time.Millisecond {
		return *c.cached, nil
	}
	if time.Since(c.versionAt) >= 5*time.Minute {
		session, err := c.call(ctx, "session-get", nil)
		if err != nil {
			return State{}, err
		}
		c.version = nil
		if version := text(session, "version"); version != "" {
			c.version = version
		}
		c.versionAt = time.Now()
	}

	free := make(chan any, 1)
	go func() {
		result, err := c.call(ctx, "free-space", Object{"path": downloadsPath})
		if err != nil {
			free <- nil
		} else {
			free <- count(result, "size_bytes", "size-bytes")
		}
	}()
	list, err := c.call(ctx, "torrent-get", Object{"fields": torrentFields})
	freeBytes := <-free
	if err != nil {
		return State{}, err
	}
	/*
	 * Свободное место показываем по фактической файловой системе каталога
	 * загрузок. Ответ Transmission free-space остаётся резервным на случай,
	 * если путь ещё недоступен локальному процессу.
	 */
	if downloadsPath != "" {
		if actual, actualErr := filesystemFreeSpace(downloadsPath); actualErr == nil {
			freeBytes = actual
		}
	}
	torrents := []Object{}
	for _, raw := range array(list, "torrents") {
		torrent := object(raw)
		if slices.Contains(array(torrent, "labels"), any("reelshelf")) &&
			text(torrent, "hash_string", "hashString") != "" && text(torrent, "name") != "" {
			torrents = append(torrents, parseTorrent(torrent))
		}
	}
	state := State{
		Connection: Object{"freeSpaceBytes": freeBytes, "message": "Transmission подключён.",
			"staleSince": nil, "status": "connected", "version": c.version},
		Torrents: torrents,
	}
	if !fresh {
		c.cached, c.cachedAt, c.cachedRev, c.cachePath = &state, time.Now(), revision, downloadsPath
	}
	return state, nil
}

func transmissionState(status float64) string {
	if status == math.Trunc(status) && status >= 0 && status < float64(len(transmissionStates)) {
		return transmissionStates[int(status)]
	}
	return "unknown"
}

func parseTorrent(row Object) Object {
	var seeds int64
	for _, tracker := range array(row, "tracker_stats", "trackerStats") {
		seeds = max(seeds, count(object(tracker), "seeder_count", "seederCount"))
	}
	stalled, ok := row["is_stalled"].(bool)
	if !ok {
		stalled, _ = row["isStalled"].(bool)
	}
	return Object{
		"activityAt": date(number(row, "activity_date", "activityDate")), "addedAt": date(number(row, "added_date", "addedDate")),
		"category": "reelshelf", "downloadSpeedBytes": count(row, "rate_download", "rateDownload"),
		"downloadedBytes": count(row, "downloaded_ever", "downloadedEver"), "etaSeconds": count(row, "eta"),
		"hash": text(row, "hash_string", "hashString"), "importError": nil, "importAttemptCount": 0, "importStatus": nil,
		"isStalled": stalled, "leftUntilDoneBytes": count(row, "left_until_done", "leftUntilDone"), "nextImportAttemptAt": nil,
		"name": text(row, "name"), "peersConnected": count(row, "peers_connected", "peersConnected"),
		"peersSendingToUs": count(row, "peers_sending_to_us", "peersSendingToUs"),
		"progress":         min(1, max(0, number(row, "percent_done", "percentDone", "percentComplete"))),
		"ratio":            max(0, number(row, "upload_ratio", "uploadRatio")), "queuePosition": count(row, "queue_position", "queuePosition"),
		"savePath": text(row, "download_dir", "downloadDir"), "seedsAvailable": seeds, "sizeBytes": count(row, "total_size", "totalSize"),
		"state": transmissionState(number(row, "status")), "transmissionError": text(row, "error_string", "errorString"), "uploadSpeedBytes": count(row, "rate_upload", "rateUpload"),
	}
}

func parseTorrentFiles(row Object) []File {
	stats := array(row, "file_stats", "fileStats")
	files := []File{}
	for index, raw := range array(row, "files") {
		entry := object(raw)
		if entry == nil {
			continue
		}
		var stat Object
		if index < len(stats) {
			stat = object(stats[index])
		}
		size, downloaded := count(entry, "length"), count(entry, "bytes_completed", "bytesCompleted")
		file := File{Downloaded: downloaded, Index: index, Name: text(entry, "name"),
			Priority: int(max(0, number(stat, "priority")+1)), Size: size}
		if size > 0 {
			file.Progress = min(1, float64(downloaded)/float64(size))
		}
		files = append(files, file)
	}
	return files
}
func object(value any) Object {
	row, _ := value.(Object)
	return row
}

func text(row Object, keys ...string) string {
	for _, key := range keys {
		if value, ok := row[key].(string); ok {
			return value
		}
	}
	return ""
}

func array(row Object, keys ...string) []any {
	for _, key := range keys {
		if value, ok := row[key].([]any); ok {
			return value
		}
	}
	return nil
}

func number(row Object, keys ...string) float64 {
	for _, key := range keys {
		switch value := row[key].(type) {
		case float64:
			return value
		case int64:
			return float64(value)
		}
	}
	return 0
}

func count(row Object, keys ...string) int64 {
	return int64(max(0, number(row, keys...)))
}

func date(seconds float64) any {
	if seconds <= 0 {
		return nil
	}
	return time.UnixMilli(int64(seconds * 1000)).UTC().Format("2006-01-02T15:04:05.000Z")
}

func fileExtension(name string) string {
	if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
		return strings.ToLower(name[dot:])
	}
	return ""
}
