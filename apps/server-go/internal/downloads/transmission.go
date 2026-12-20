package downloads

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Status  int    `json:"status"`
}

func (e *Error) Error() string { return e.Message }

/*
 * torrentAddError различает этап добавления торрента. staged означает, что
 * Transmission вернул hash в torrent-added, то есть торрент создан именно этим
 * вызовом. removed подтверждает успешное компенсирующее удаление. Без такого
 * подтверждения отсутствие торрента не установлено и его нельзя удалять вслепую.
 */
type torrentAddError struct {
	cause   error
	staged  bool
	removed bool
}

func (e *torrentAddError) Error() string { return e.cause.Error() }
func (e *torrentAddError) Unwrap() error { return e.cause }

type Options struct {
	BaseURL   string `json:"baseUrl"`
	Username  string `json:"username"`
	Password  string `json:"password"`
	TimeoutMs int    `json:"timeoutMs"`
}

type Object = map[string]any

type protocolMode int

const (
	protocolUnknown protocolMode = iota
	protocolLegacy
	protocolJSONRPC
)

type Client struct {
	options Options
	http    *http.Client

	mu        sync.Mutex
	sessionID string
	revision  uint64
	nextID    uint64
	stateMu   sync.Mutex
	version   any
	versionAt time.Time
	cached    *State
	cachedAt  time.Time
	cachedRev uint64
	cachePath string

	protocolMu       sync.Mutex
	protocol         protocolMode
	protocolReady    bool
	rpcVersion       string
	rpcVersionNumber int
}

type State struct {
	Connection Object   `json:"connection"`
	Torrents   []Object `json:"torrents"`
}

type File struct {
	Downloaded int64   `json:"downloadedBytes"`
	Index      int     `json:"index"`
	Name       string  `json:"name"`
	Priority   int     `json:"priority"`
	Progress   float64 `json:"progress"`
	Size       int64   `json:"sizeBytes"`
}

/*
 * SafetyTorrentFile и SafetyTorrent описывают свежий полный снимок RPC для
 * проверок безопасности. В отличие от File здесь сохраняется признак выбора
 * файла (wanted) и известность этого признака: если Transmission не сообщил
 * fileStats, полнота файла остаётся непроверенной, а путь всё равно защищается.
 */
type SafetyTorrentFile struct {
	Downloaded  int64
	Index       int
	Name        string
	Priority    int
	Progress    float64
	Size        int64
	Wanted      bool
	WantedKnown bool
}

type SafetyTorrent struct {
	AddedAt            int64
	DownloadDir        string
	Error              int
	ErrorString        string
	Files              []SafetyTorrentFile
	Hash               string
	Labels             []string
	LeftUntilDoneBytes int64
	Name               string
	PercentDone        float64
	State              string
	Status             int
	TotalSize          int64
}

/*
 * SafetySnapshot содержит свежие данные Transmission для проверок
 * безопасности: все задачи и конфигурацию каталога незавершённых загрузок.
 * IncompleteDirKnown=false означает, что расположение незавершённых файлов
 * достоверно не подтверждено; вызывающая сторона обязана вернуть блокирующее
 * unknown, а не считать такие файлы свободными.
 */
type SafetySnapshot struct {
	IncompleteDir        string
	IncompleteDirEnabled bool
	IncompleteDirKnown   bool
	Torrents             []SafetyTorrent
}

type AddInput struct {
	OriginalTitle string `json:"originalTitle"`
	ReleaseYear   int    `json:"releaseYear"`
	SelectedIndex int    `json:"selectedFileIndex"`
	Metainfo      string `json:"metainfo"`
}

func NewClient(options Options) *Client {
	return &Client{
		options: options,
		http: &http.Client{
			Timeout: time.Duration(options.TimeoutMs) * time.Millisecond,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (c *Client) call(ctx context.Context, method string, args Object) (Object, error) {
	if err := c.ensureProtocol(ctx); err != nil {
		return nil, err
	}
	c.protocolMu.Lock()
	mode := c.protocol
	c.protocolMu.Unlock()
	return c.execute(ctx, mode, method, args)
}

func (c *Client) execute(ctx context.Context, mode protocolMode, method string, args Object) (Object, error) {
	c.mu.Lock()
	switch method {
	case "free-space", "session-get", "torrent-get":
	default:
		c.revision++
	}
	var id uint64
	if mode == protocolJSONRPC {
		c.nextID++
		id = c.nextID
	}
	session := c.sessionID
	c.mu.Unlock()
	body, err := encodeRPCRequest(mode, method, args, id)
	if err != nil {
		return nil, err
	}
	for attempt := 0; attempt < 2; attempt++ {
		status, headers, response, err := c.exchange(ctx, body, session)
		if err != nil {
			return nil, err
		}
		if token := headers.Get("X-Transmission-Session-Id"); status == http.StatusConflict && attempt == 0 && token != "" {
			c.mu.Lock()
			c.sessionID = token
			c.mu.Unlock()
			session = token
			continue
		}
		if status < 200 || status >= 300 {
			switch status {
			case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
				return nil, unavailableTransmission()
			}
			return nil, &Error{"TRANSMISSION_REJECTED", "Transmission отклонил запрос. Проверьте подключение и пароль.", 503}
		}
		return decodeRPCResponse(mode, response)
	}
	return nil, &Error{"TRANSMISSION_REJECTED", "Transmission отклонил запрос. Проверьте подключение и пароль.", 503}
}

func encodeRPCRequest(mode protocolMode, method string, args Object, id uint64) ([]byte, error) {
	wireArgs := mapRPCArguments(mode, method, args)
	if mode == protocolJSONRPC {
		return json.Marshal(Object{
			"jsonrpc": "2.0",
			"method":  wireMethod(mode, method),
			"params":  wireArgs,
			"id":      id,
		})
	}
	return json.Marshal(Object{
		"method":    wireMethod(mode, method),
		"arguments": wireArgs,
	})
}

func wireMethod(mode protocolMode, method string) string {
	if mode == protocolJSONRPC {
		return strings.ReplaceAll(method, "-", "_")
	}
	return method
}

func mapRPCArguments(mode protocolMode, method string, args Object) Object {
	result := Object{}
	for key, value := range args {
		wireKey := key
		if mode == protocolLegacy {
			switch key {
			case "download_dir":
				wireKey = "download-dir"
			case "files_unwanted":
				wireKey = "files-unwanted"
			case "files_wanted":
				wireKey = "files-wanted"
			case "delete_local_data":
				wireKey = "delete-local-data"
			}
		}
		if key == "fields" && (method == "torrent-get" || method == "session-get") {
			result[wireKey] = mapRPCFields(mode, value)
			continue
		}
		result[wireKey] = value
	}
	return result
}

var legacyFieldNames = map[string]string{
	"activity_date":       "activityDate",
	"added_date":          "addedDate",
	"download_dir":        "downloadDir",
	"downloaded_ever":     "downloadedEver",
	"error_string":        "errorString",
	"eta":                 "eta",
	"file_stats":          "fileStats",
	"files":               "files",
	"hash_string":         "hashString",
	"is_stalled":          "isStalled",
	"labels":              "labels",
	"left_until_done":     "leftUntilDone",
	"name":                "name",
	"peers_connected":     "peersConnected",
	"peers_sending_to_us": "peersSendingToUs",
	"percent_done":        "percentDone",
	"queue_position":      "queuePosition",
	"rate_download":       "rateDownload",
	"rate_upload":         "rateUpload",
	"status":              "status",
	"total_size":          "totalSize",
	"tracker_stats":       "trackerStats",
	"upload_ratio":        "uploadRatio",
}

func mapRPCFields(mode protocolMode, value any) any {
	if mode != protocolLegacy {
		return value
	}
	rename := func(field string) string {
		if legacy, ok := legacyFieldNames[field]; ok {
			return legacy
		}
		return field
	}
	switch fields := value.(type) {
	case []string:
		result := make([]string, len(fields))
		for i, field := range fields {
			result[i] = rename(field)
		}
		return result
	case []any:
		result := make([]any, len(fields))
		for i, field := range fields {
			if text, ok := field.(string); ok {
				result[i] = rename(text)
			} else {
				result[i] = field
			}
		}
		return result
	default:
		return value
	}
}

func decodeRPCResponse(mode protocolMode, body []byte) (Object, error) {
	if mode == protocolJSONRPC {
		var payload struct {
			JSONRPC string          `json:"jsonrpc"`
			Result  json.RawMessage `json:"result"`
			Error   *struct {
				Code    int             `json:"code"`
				Message string          `json:"message"`
				Data    json.RawMessage `json:"data"`
			} `json:"error"`
		}
		if err := json.Unmarshal(body, &payload); err != nil || payload.JSONRPC != "2.0" {
			return nil, invalidTransmissionResponse()
		}
		if payload.Error != nil {
			return nil, invalidTransmissionResponse()
		}
		if len(payload.Result) == 0 || string(payload.Result) == "null" {
			return Object{}, nil
		}
		var arguments Object
		if err := json.Unmarshal(payload.Result, &arguments); err != nil || arguments == nil {
			return nil, invalidTransmissionResponse()
		}
		return arguments, nil
	}
	var payload struct {
		Arguments json.RawMessage `json:"arguments"`
		Result    string          `json:"result"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.Result != "success" {
		return nil, invalidTransmissionResponse()
	}
	if len(payload.Arguments) == 0 || string(payload.Arguments) == "null" {
		return Object{}, nil
	}
	var arguments Object
	if err := json.Unmarshal(payload.Arguments, &arguments); err != nil || arguments == nil {
		return nil, invalidTransmissionResponse()
	}
	return arguments, nil
}

func invalidTransmissionResponse() error {
	return &Error{"TRANSMISSION_RESPONSE_INVALID", "Transmission вернул ошибку выполнения запроса.", 503}
}

func (c *Client) exchange(ctx context.Context, body []byte, session string) (int, http.Header, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.options.BaseURL, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	if session != "" {
		req.Header.Set("X-Transmission-Session-Id", session)
	}
	if c.options.Username != "" && c.options.Password != "" {
		req.SetBasicAuth(c.options.Username, c.options.Password)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, nil, unavailableTransmission()
	}
	defer resp.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if readErr != nil {
		var transportErr net.Error
		if errors.As(readErr, &transportErr) || errors.Is(readErr, io.EOF) ||
			errors.Is(readErr, io.ErrUnexpectedEOF) || errors.Is(readErr, context.DeadlineExceeded) {
			return 0, nil, nil, unavailableTransmission()
		}
		return 0, nil, nil, invalidTransmissionResponse()
	}
	return resp.StatusCode, resp.Header, data, nil
}

func (c *Client) ensureProtocol(ctx context.Context) error {
	c.protocolMu.Lock()
	defer c.protocolMu.Unlock()
	if c.protocolReady {
		return nil
	}
	c.mu.Lock()
	session := c.sessionID
	c.mu.Unlock()
	body, err := encodeRPCRequest(protocolLegacy, "session-get", Object{}, 0)
	if err != nil {
		return err
	}
	for attempt := 0; attempt < 2; attempt++ {
		status, headers, response, err := c.exchange(ctx, body, session)
		if err != nil {
			return err
		}
		if token := headers.Get("X-Transmission-Session-Id"); status == http.StatusConflict && attempt == 0 && token != "" {
			c.mu.Lock()
			c.sessionID = token
			c.mu.Unlock()
			session = token
			if version := strings.TrimSpace(headers.Get("X-Transmission-Rpc-Version")); version != "" {
				c.setProtocolLocked(protocolForVersion(version, 0), version, 0)
				return nil
			}
			continue
		}
		if status == http.StatusBadRequest || status == http.StatusUnsupportedMediaType || status == http.StatusUnprocessableEntity {
			return c.probeModernLocked(ctx, session)
		}
		if status < 200 || status >= 300 {
			switch status {
			case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
				return unavailableTransmission()
			}
			return &Error{"TRANSMISSION_REJECTED", "Transmission отклонил запрос. Проверьте подключение и пароль.", 503}
		}
		if isJSONRPCResponse(response) {
			return c.probeModernLocked(ctx, session)
		}
		result, err := decodeRPCResponse(protocolLegacy, response)
		if err != nil {
			return err
		}
		version := text(result, "rpc-version-semver", "rpc_version_semver")
		number := int(count(result, "rpc-version", "rpc_version"))
		c.setProtocolLocked(protocolForVersion(version, number), version, number)
		return nil
	}
	return &Error{"TRANSMISSION_REJECTED", "Transmission отклонил запрос. Проверьте подключение и пароль.", 503}
}

func (c *Client) probeModernLocked(ctx context.Context, session string) error {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.mu.Unlock()
	body, err := encodeRPCRequest(protocolJSONRPC, "session-get", Object{}, id)
	if err != nil {
		return err
	}
	for attempt := 0; attempt < 2; attempt++ {
		status, headers, response, err := c.exchange(ctx, body, session)
		if err != nil {
			return err
		}
		if token := headers.Get("X-Transmission-Session-Id"); status == http.StatusConflict && attempt == 0 && token != "" {
			c.mu.Lock()
			c.sessionID = token
			c.mu.Unlock()
			session = token
			continue
		}
		if status < 200 || status >= 300 {
			switch status {
			case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
				return unavailableTransmission()
			}
			return &Error{"TRANSMISSION_REJECTED", "Transmission отклонил запрос. Проверьте подключение и пароль.", 503}
		}
		result, err := decodeRPCResponse(protocolJSONRPC, response)
		if err != nil {
			return err
		}
		version := text(result, "rpc_version_semver", "rpc-version-semver")
		number := int(count(result, "rpc_version", "rpc-version"))
		c.setProtocolLocked(protocolJSONRPC, version, number)
		return nil
	}
	return &Error{"TRANSMISSION_REJECTED", "Transmission отклонил запрос. Проверьте подключение и пароль.", 503}
}

func isJSONRPCResponse(body []byte) bool {
	var value map[string]json.RawMessage
	if err := json.Unmarshal(body, &value); err != nil {
		return false
	}
	raw, ok := value["jsonrpc"]
	return ok && strings.TrimSpace(string(raw)) == `"2.0"`
}

func protocolForVersion(semver string, number int) protocolMode {
	if semver != "" {
		major := semver
		if dot := strings.IndexByte(major, '.'); dot >= 0 {
			major = major[:dot]
		}
		if parsed, err := strconv.Atoi(major); err == nil {
			// Transmission 4.1.0-beta.2 reports RPC number 18 but
			// still uses the legacy 5.4.0 protocol.
			if parsed >= 6 {
				return protocolJSONRPC
			}
			return protocolLegacy
		}
	}
	if number >= 18 {
		return protocolJSONRPC
	}
	return protocolLegacy
}

func (c *Client) setProtocolLocked(mode protocolMode, version string, number int) {
	c.protocol = mode
	c.protocolReady = true
	if version != "" {
		c.rpcVersion = version
	}
	if number > 0 {
		c.rpcVersionNumber = number
	}
}

func unavailableTransmission() error {
	return &Error{"TRANSMISSION_UNAVAILABLE", "Не удалось подключиться к Transmission.", 503}
}

func transmissionUnavailable(err error) bool {
	var public *Error
	return errors.As(err, &public) && public.Code == "TRANSMISSION_UNAVAILABLE"
}

var torrentFields = []string{
	"activity_date", "added_date", "download_dir", "downloaded_ever", "eta", "hash_string", "labels",
	"is_stalled", "left_until_done", "name", "peers_connected", "peers_sending_to_us", "percent_done", "rate_download", "rate_upload", "queue_position", "status", "total_size", "tracker_stats",
	"error_string", "upload_ratio",
}

var safetyTorrentFields = []string{
	"added_date", "download_dir", "error", "error_string", "file_stats", "files",
	"hash_string", "labels", "left_until_done", "name", "percent_done", "status", "total_size",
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
		torrents = append(torrents, SafetyTorrent{
			AddedAt:            int64(max(0, number(row, "added_date", "addedDate"))),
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

func (c *Client) ReadFiles(ctx context.Context, hash string) ([]File, error) {
	row, err := c.torrent(ctx, hash, "files", "file_stats")
	if err != nil {
		return nil, err
	}
	if row == nil {
		return []File{}, nil
	}
	return parseTorrentFiles(row), nil
}

func (c *Client) inspectTorrent(ctx context.Context, hash string) (Object, error) {
	fields := append(slices.Clone(torrentFields), "files", "file_stats")
	return c.torrent(ctx, hash, fields...)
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

func (c *Client) torrent(ctx context.Context, hash string, fields ...string) (Object, error) {
	result, err := c.call(ctx, "torrent-get", Object{"fields": fields, "ids": []string{hash}})
	if err != nil {
		return nil, err
	}
	rows := array(result, "torrents")
	if len(rows) == 0 {
		return nil, nil
	}
	return object(rows[0]), nil
}

func selectedFile(files []File, index int) (File, bool) {
	for _, file := range files {
		if file.Index == index {
			return file, true
		}
	}
	return File{}, false
}

func (c *Client) addPaused(ctx context.Context, root string, input AddInput) (Object, error) {
	if root == "" {
		return nil, &Error{"DOWNLOADS_NOT_CONFIGURED", "Каталог загрузок не настроен. Укажите абсолютный путь в настройках.", 409}
	}
	name := fmt.Sprintf("%s (%d)", input.OriginalTitle, input.ReleaseYear)
	result, err := c.call(ctx, "torrent-add", Object{"download_dir": strings.TrimRight(root, "/") + "/" + name,
		"metainfo": input.Metainfo, "paused": true})
	if err != nil {
		return nil, &torrentAddError{cause: err}
	}
	added := object(result["torrent_added"])
	if added == nil {
		added = object(result["torrent-added"])
	}
	if added == nil {
		if result["torrent_duplicate"] != nil || result["torrent-duplicate"] != nil {
			return nil, &Error{"TORRENT_DUPLICATE", "Этот торрент уже добавлен.", 409}
		}
		return nil, &Error{"TORRENT_ADD_FAILED", "Transmission не подтвердил добавление торрента.", 503}
	}
	hash := text(added, "hash_string", "hashString")
	if hash == "" {
		return nil, &Error{"TORRENT_ADD_FAILED", "Transmission не подтвердил добавление торрента.", 503}
	}
	return Object{"hash": hash, "name": name}, nil
}

func (c *Client) Add(ctx context.Context, root string, input AddInput) (Object, error) {
	result, err := c.addPaused(ctx, root, input)
	if err != nil {
		return nil, err
	}
	hash, name := text(result, "hash"), text(result, "name")
	if err := c.configureTorrent(ctx, hash, name, input.SelectedIndex); err != nil {
		rollbackErr := c.Action(ctx, "remove", hash, false)
		if rollbackErr != nil {
			cause := errors.Join(err, fmt.Errorf("compensating torrent removal: %w", rollbackErr))
			return nil, &torrentAddError{cause: cause, staged: true}
		}
		return nil, &torrentAddError{cause: err, staged: true, removed: true}
	}
	return result, nil
}

func (c *Client) configureTorrent(ctx context.Context, hash, name string, index int) error {
	row, err := c.inspectTorrent(ctx, hash)
	if err != nil {
		return err
	}
	if row == nil {
		return &Error{"TORRENT_NOT_FOUND", "Задача не найдена в Transmission.", 404}
	}
	files := parseTorrentFiles(row)
	file, found := selectedFile(files, index)
	extension := fileExtension(file.Name)
	video := []string{".avi", ".m4v", ".mkv", ".mov", ".mp4", ".mpeg", ".mpg", ".webm", ".wmv"}
	if !found || !slices.Contains(video, extension) {
		return &Error{"TORRENT_FILE_SELECTION_INVALID", "Выбранный видеофайл не найден в торренте.", 400}
	}
	labels := stringValues(row, "labels")
	labelsConfigured := slices.Contains(labels, "reelshelf")
	stats := array(row, "file_stats", "fileStats")
	wantedConfigured := len(stats) == len(files)
	if wantedConfigured {
		for i := range files {
			wanted, ok := fileWanted(object(stats[i]))
			if !ok || wanted != (i == index) {
				wantedConfigured = false
				break
			}
		}
	}
	// Повторное добавление продолжает частично выполненную настройку:
	// изменяющий RPC отправляется только если фактическое состояние отличается.
	if !labelsConfigured || !wantedConfigured {
		setArgs := Object{"files_wanted": []int{index}, "labels": []string{"reelshelf"}, "ids": []string{hash}}
		var unwanted []int
		for _, other := range files {
			if other.Index != index {
				unwanted = append(unwanted, other.Index)
			}
		}
		if len(unwanted) != 0 {
			setArgs["files_unwanted"] = unwanted
		}
		if _, err := c.call(ctx, "torrent-set", setArgs); err != nil {
			return err
		}
	}
	canonical := name + extension
	if filepath.Base(file.Name) != canonical {
		if err := c.rename(ctx, hash, file.Name, canonical); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) rename(ctx context.Context, hash, path, name string) error {
	_, err := c.call(ctx, "torrent-rename-path", Object{"ids": []string{hash}, "path": path, "name": name})
	return err
}

func (c *Client) Action(ctx context.Context, action, hash string, deleteData bool) error {
	args := Object{"ids": []string{hash}}
	switch action {
	case "stop", "start", "verify", "reannounce":
	case "remove":
		args["delete_local_data"] = deleteData
	default:
		return fmt.Errorf("unknown Transmission action %q", action)
	}
	_, err := c.call(ctx, "torrent-"+action, args)
	return err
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
