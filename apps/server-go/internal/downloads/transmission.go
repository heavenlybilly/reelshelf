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
	"slices"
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

type Options struct {
	BaseURL   string `json:"baseUrl"`
	Username  string `json:"username"`
	Password  string `json:"password"`
	TimeoutMs int    `json:"timeoutMs"`
}

type Object = map[string]any

type Client struct {
	options Options
	http    *http.Client

	mu        sync.Mutex
	sessionID string
	revision  uint64
	stateMu   sync.Mutex
	version   any
	versionAt time.Time
	cached    *State
	cachedAt  time.Time
	cachedRev uint64
	cachePath string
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
	c.mu.Lock()
	switch method {
	case "free-space", "session-get", "torrent-get":
	default:
		c.revision++
	}
	session := c.sessionID
	c.mu.Unlock()

	if args == nil {
		args = Object{}
	}
	body, err := json.Marshal(Object{"method": method, "arguments": args})
	if err != nil {
		return nil, err
	}
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.options.BaseURL, bytes.NewReader(body))
		if err != nil {
			return nil, err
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
			return nil, unavailableTransmission()
		}
		if token := resp.Header.Get("X-Transmission-Session-Id"); resp.StatusCode == 409 && attempt == 0 && token != "" {
			resp.Body.Close()
			c.mu.Lock()
			c.sessionID = token
			c.mu.Unlock()
			session = token
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			resp.Body.Close()
			switch resp.StatusCode {
			case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
				return nil, unavailableTransmission()
			}
			return nil, &Error{"TRANSMISSION_REJECTED", "Transmission отклонил запрос. Проверьте подключение и пароль.", 503}
		}
		var payload struct {
			Arguments Object `json:"arguments"`
			Result    string `json:"result"`
		}
		err = json.NewDecoder(resp.Body).Decode(&payload)
		resp.Body.Close()
		var transportErr net.Error
		if errors.As(err, &transportErr) || errors.Is(err, io.EOF) ||
			errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.DeadlineExceeded) {
			return nil, unavailableTransmission()
		}
		if err != nil || payload.Result != "success" || payload.Arguments == nil {
			return nil, &Error{"TRANSMISSION_RESPONSE_INVALID", "Transmission вернул ошибку выполнения запроса.", 503}
		}
		return payload.Arguments, nil
	}
	return nil, &Error{"TRANSMISSION_REJECTED", "Transmission отклонил запрос. Проверьте подключение и пароль.", 503}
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
	"is_stalled", "left_until_done", "name", "peers_connected", "peers_sending_to_us", "percent_complete",
	"percent_done", "rate_download", "rate_upload", "queue_position", "status", "total_size", "tracker_stats",
	"error_string", "upload_ratio",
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

func parseTorrent(row Object) Object {
	var seeds int64
	for _, tracker := range array(row, "tracker_stats", "trackerStats") {
		seeds = max(seeds, count(object(tracker), "seeder_count", "seederCount"))
	}
	states := []string{"stopped", "checkingQueued", "checking", "downloadQueued", "downloading", "seedQueued", "uploading"}
	state := "unknown"
	status := number(row, "status")
	if status == math.Trunc(status) && status >= 0 && status < float64(len(states)) {
		state = states[int(status)]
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
		"progress":         min(1, max(0, number(row, "percent_done", "percentDone", "percent_complete", "percentComplete"))),
		"ratio":            max(0, number(row, "upload_ratio", "uploadRatio")), "queuePosition": count(row, "queue_position", "queuePosition"),
		"savePath": text(row, "download_dir", "downloadDir"), "seedsAvailable": seeds, "sizeBytes": count(row, "total_size", "totalSize"),
		"state": state, "transmissionError": text(row, "error_string", "errorString"), "uploadSpeedBytes": count(row, "rate_upload", "rateUpload"),
	}
}

func (c *Client) ReadFiles(ctx context.Context, hash string) ([]File, error) {
	row, err := c.torrent(ctx, hash, "files", "file_stats")
	if err != nil {
		return nil, err
	}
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
	return files, nil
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

func (c *Client) Add(ctx context.Context, root string, input AddInput) (Object, error) {
	if root == "" {
		return nil, &Error{"DOWNLOADS_NOT_CONFIGURED", "Каталог загрузок не настроен. Укажите абсолютный путь в настройках.", 409}
	}
	name := fmt.Sprintf("%s (%d)", input.OriginalTitle, input.ReleaseYear)
	result, err := c.call(ctx, "torrent-add", Object{"download_dir": strings.TrimRight(root, "/") + "/" + name,
		"labels": []string{"reelshelf"}, "metainfo": input.Metainfo, "paused": true})
	if err != nil {
		return nil, err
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
	if err := c.configureTorrent(ctx, hash, name, input.SelectedIndex); err != nil {
		if rollback := c.Action(ctx, "remove", hash, false); rollback != nil {
			return nil, rollback
		}
		return nil, err
	}
	return Object{"hash": hash, "name": name}, nil
}

func (c *Client) configureTorrent(ctx context.Context, hash, name string, index int) error {
	files, err := c.ReadFiles(ctx, hash)
	if err != nil {
		return err
	}
	file, found := selectedFile(files, index)
	extension := fileExtension(file.Name)
	video := []string{".avi", ".m4v", ".mkv", ".mov", ".mp4", ".mpeg", ".mpg", ".webm", ".wmv"}
	if !found || !slices.Contains(video, extension) {
		return &Error{"TORRENT_FILE_SELECTION_INVALID", "Выбранный видеофайл не найден в торренте.", 400}
	}
	var unwanted []int
	for _, other := range files {
		if other.Index != index {
			unwanted = append(unwanted, other.Index)
		}
	}
	if len(unwanted) != 0 {
		if _, err := c.call(ctx, "torrent-set", Object{"files_unwanted": unwanted, "ids": []string{hash}}); err != nil {
			return err
		}
	}
	if err := c.rename(ctx, hash, file.Name, name+extension); err != nil {
		return err
	}
	return c.Action(ctx, "start", hash, false)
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
