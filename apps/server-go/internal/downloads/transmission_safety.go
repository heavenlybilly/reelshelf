package downloads

import (
	"context"
	"math"
	"path/filepath"
	"strings"
)

var torrentFields = []string{
	"activity_date", "added_date", "download_dir", "downloaded_ever", "eta", "hash_string", "labels",
	"is_stalled", "left_until_done", "name", "peers_connected", "peers_sending_to_us", "percent_done", "rate_download", "rate_upload", "queue_position", "status", "total_size", "tracker_stats",
	"error_string", "upload_ratio",
}

var safetyTorrentFields = []string{
	"added_date", "download_dir", "error", "error_string", "file_stats", "files",
	"hash_string", "id", "labels", "left_until_done", "name", "percent_done", "status", "total_size", "rate_download", "rate_upload",
}

var transmissionStates = []string{
	"stopped", "checkingQueued", "checking", "downloadQueued",
	"downloading", "seedQueued", "uploading",
}

func requiredJSONNumber(row Object, keys ...string) (float64, bool) {
	for _, key := range keys {
		raw, exists := row[key]
		if !exists {
			continue
		}
		switch value := raw.(type) {
		case float64:
			return value, true
		case int64:
			return float64(value), true
		case int:
			return float64(value), true
		default:
			return 0, false
		}
	}
	return 0, false
}

func requiredNonNegativeInteger(row Object, keys ...string) (int64, bool) {
	value, ok := requiredJSONNumber(row, keys...)
	if !ok || math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) ||
		value < 0 || value > float64(maxSafeInteger) {
		return 0, false
	}
	return int64(value), true
}

func requiredString(row Object, keys ...string) (string, bool) {
	for _, key := range keys {
		raw, exists := row[key]
		if !exists {
			continue
		}
		value, ok := raw.(string)
		return value, ok
	}
	return "", false
}

/*
 * incompleteSettings разбирает конфигурацию каталога незавершённых загрузок
 * из session-get. Поддерживаются имена полей Transmission legacy (kebab-case)
 * и JSON-RPC (snake_case). Если состояние или путь не подтверждены, known
 * остаётся false, чтобы проверка безопасности не освобождала потенциально
 * незавершённые файлы.
 */
func incompleteSettings(session Object) (enabled bool, directory string, known bool) {
	rawEnabled, ok := objectValue(session,
		"incomplete-dir-enabled", "incomplete_dir_enabled", "incompleteDirEnabled")
	if !ok {
		return false, "", false
	}
	value, ok := rawEnabled.(bool)
	if !ok {
		return false, "", false
	}
	if !value {
		return false, "", true
	}
	rawDirectory, ok := objectValue(session,
		"incomplete-dir", "incomplete_dir", "incompleteDir")
	if !ok {
		return true, "", false
	}
	textValue, ok := rawDirectory.(string)
	if !ok || strings.TrimSpace(textValue) == "" || !filepath.IsAbs(textValue) {
		return true, textValue, false
	}
	return true, filepath.Clean(textValue), true
}

func objectValue(row Object, keys ...string) (any, bool) {
	for _, key := range keys {
		if value, exists := row[key]; exists {
			return value, true
		}
	}
	return nil, false
}

/*
 * ReadSafetySnapshot объединяет свежий список всех задач Transmission с
 * конфигурацией incomplete-каталога. Оба запроса read-only. Если ответ
 * session-get не содержит достоверных сведений о каталоге незавершённых
 * файлов, снимок всё равно возвращает задачи, но IncompleteDirKnown=false:
 * решение о блокировке принимает fileguard.
 */
func (c *Client) ReadSafetySnapshot(ctx context.Context) (SafetySnapshot, error) {
	session, err := c.call(ctx, "session-get", nil)
	if err != nil {
		return SafetySnapshot{}, err
	}
	torrents, err := c.ReadSafetyTorrents(ctx)
	if err != nil {
		return SafetySnapshot{}, err
	}
	snapshot := SafetySnapshot{Torrents: torrents}
	snapshot.IncompleteDirEnabled, snapshot.IncompleteDir, snapshot.IncompleteDirKnown = incompleteSettings(session)
	return snapshot, nil
}

/*
 * ReadSafetyTorrents всегда запрашивает свежий снимок всех задач Transmission,
 * включая задачи без метки ReelShelf. Кеш ReadState предназначен только для
 * отображения и здесь не используется: устаревший или отфильтрованный список
 * мог бы освободить файл, который ещё использует сторонняя задача. Метод
 * выполняет только read-only RPC (torrent-get) и не отправляет изменяющих
 * команд. Обязательные поля, влияющие на полноту и техническое состояние,
 * проверяются строго: отсутствующее или некорректное значение не должно
 * превращаться в ноль и ложное подтверждение завершённости.
 */
func (c *Client) ReadSafetyTorrents(ctx context.Context) ([]SafetyTorrent, error) {
	result, err := c.call(ctx, "torrent-get", Object{"fields": safetyTorrentFields})
	if err != nil {
		return nil, err
	}
	rawTorrents, ok := result["torrents"].([]any)
	if !ok {
		return nil, invalidTransmissionResponse()
	}
	torrents := make([]SafetyTorrent, 0, len(rawTorrents))
	for _, raw := range rawTorrents {
		row := object(raw)
		if row == nil {
			return nil, invalidTransmissionResponse()
		}
		hash := text(row, "hash_string", "hashString")
		if hash == "" {
			return nil, invalidTransmissionResponse()
		}
		downloadDir := text(row, "download_dir", "downloadDir")
		if downloadDir == "" {
			return nil, invalidTransmissionResponse()
		}
		status, ok := requiredNonNegativeInteger(row, "status")
		if !ok || status >= int64(len(transmissionStates)) {
			return nil, invalidTransmissionResponse()
		}
		errorCode, ok := requiredNonNegativeInteger(row, "error")
		if !ok || errorCode > 3 {
			return nil, invalidTransmissionResponse()
		}
		errorString := ""
		if errorStringValue, present := objectValue(row, "error_string", "errorString"); present {
			value, isString := errorStringValue.(string)
			if !isString {
				return nil, invalidTransmissionResponse()
			}
			errorString = value
		}
		leftUntilDone, ok := requiredNonNegativeInteger(row, "left_until_done", "leftUntilDone")
		if !ok {
			return nil, invalidTransmissionResponse()
		}
		rawFiles, ok := row["files"].([]any)
		if !ok {
			return nil, invalidTransmissionResponse()
		}
		rawStats, statsKnown := row["file_stats"].([]any)
		if !statsKnown {
			rawStats, statsKnown = row["fileStats"].([]any)
		}
		statsKnown = statsKnown && len(rawStats) == len(rawFiles)
		files := make([]SafetyTorrentFile, 0, len(rawFiles))
		for index, rawFile := range rawFiles {
			entry := object(rawFile)
			if entry == nil {
				return nil, invalidTransmissionResponse()
			}
			name := text(entry, "name")
			size, ok := requiredNonNegativeInteger(entry, "length")
			if name == "" || !ok {
				return nil, invalidTransmissionResponse()
			}
			downloaded, ok := requiredNonNegativeInteger(entry, "bytes_completed", "bytesCompleted")
			if !ok || downloaded > size {
				return nil, invalidTransmissionResponse()
			}
			file := SafetyTorrentFile{
				Downloaded: downloaded,
				Index:      index,
				Name:       name,
				Size:       size,
			}
			if size > 0 {
				file.Progress = min(1, max(0, float64(downloaded)/float64(size)))
			}
			if statsKnown {
				stat := object(rawStats[index])
				if stat != nil {
					file.Priority = int(max(0, number(stat, "priority")+1))
					if wanted, known := fileWanted(stat); known {
						file.Wanted, file.WantedKnown = wanted, true
					}
				}
			}
			files = append(files, file)
		}
		labels := stringValues(row, "labels")
		if labels == nil {
			labels = []string{}
		}
		addedAt, _ := requiredNonNegativeInteger(row, "added_date", "addedDate")
		rpcID, _ := requiredNonNegativeInteger(row, "id")
		downloadRate, _ := requiredNonNegativeInteger(row, "rate_download", "rateDownload")
		uploadRate, _ := requiredNonNegativeInteger(row, "rate_upload", "rateUpload")
		torrents = append(torrents, SafetyTorrent{
			RPCID:        rpcID,
			DownloadRate: downloadRate, UploadRate: uploadRate,
			AddedAt:            addedAt,
			DownloadDir:        downloadDir,
			Error:              int(errorCode),
			ErrorString:        errorString,
			Files:              files,
			Hash:               hash,
			Labels:             labels,
			LeftUntilDoneBytes: leftUntilDone,
			Name:               text(row, "name"),
			PercentDone:        min(1, max(0, number(row, "percent_done", "percentDone"))),
			State:              transmissionStates[status],
			Status:             int(status),
			TotalSize:          count(row, "total_size", "totalSize"),
		})
	}
	return torrents, nil
}
func stringValues(row Object, keys ...string) []string {
	var values []string
	for _, raw := range array(row, keys...) {
		if value, ok := raw.(string); ok {
			values = append(values, value)
		}
	}
	return values
}

func fileWanted(stat Object) (bool, bool) {
	value, ok := stat["wanted"]
	if !ok {
		return false, false
	}
	switch typed := value.(type) {
	case bool:
		return typed, true
	case float64:
		return typed != 0, true
	case int64:
		return typed != 0, true
	default:
		return false, false
	}
}

func torrentStarted(row Object) bool {
	return number(row, "status") != 0
}
