package downloads

import (
	"context"
	"net/http"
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
	RPCID              int64
	DownloadRate       int64
	UploadRate         int64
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
