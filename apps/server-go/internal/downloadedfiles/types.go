// Package downloadedfiles реализует независимый read-only индекс файлов в
// настроенном каталоге загрузок: безопасный обход, согласование с SQLite,
// состояния наличия/полноты/использования, ручное и периодическое сканирование
// и чтение результатов без изменения физических файлов.
package downloadedfiles

import (
	"time"
)

// Error — публичная ошибка API скачанных файлов в общем формате приложения.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Status  int    `json:"status"`
}

func (e *Error) Error() string { return e.Message }

func apiError(code, message string, status int) error {
	return &Error{Code: code, Message: message, Status: status}
}

type ScanError struct {
	RelativePath string `json:"relativePath"`
	Code         string `json:"code"`
	Message      string `json:"message"`
}

type ScanView struct {
	ID              int64       `json:"id"`
	Status          string      `json:"status"`
	Trigger         string      `json:"trigger"`
	StartedAt       string      `json:"startedAt"`
	CompletedAt     *string     `json:"completedAt"`
	DiscoveredFiles int         `json:"discoveredFiles"`
	AddedFiles      int         `json:"addedFiles"`
	ChangedFiles    int         `json:"changedFiles"`
	MissingFiles    int         `json:"missingFiles"`
	ErrorCount      int         `json:"errorCount"`
	ErrorMessage    *string     `json:"errorMessage"`
	Errors          []ScanError `json:"errors"`
}

type LinkedTorrent struct {
	TaskID       *int64  `json:"taskId"`
	InfoHash     string  `json:"infoHash"`
	TaskName     *string `json:"taskName"`
	FileIndex    *int    `json:"fileIndex"`
	RelativePath string  `json:"relativePath"`
	LinkKind     string  `json:"linkKind"`
	Confidence   string  `json:"confidence"`
	ObservedAt   string  `json:"observedAt"`
}

type MovieHint struct {
	Title  *string `json:"title"`
	Year   *int    `json:"year"`
	TMDBID *int64  `json:"tmdbId"`
}

type FileView struct {
	ID                  int64           `json:"id"`
	RelativePath        string          `json:"relativePath"`
	Name                string          `json:"name"`
	FileType            string          `json:"fileType"`
	Extension           string          `json:"extension"`
	SizeBytes           int64           `json:"sizeBytes"`
	ModifiedAt          string          `json:"modifiedAt"`
	Comment             *string         `json:"comment"`
	Availability        string          `json:"availability"`
	Completeness        string          `json:"completeness"`
	Usage               string          `json:"usage"`
	OperationsAvailable bool            `json:"operationsAvailable"`
	BlockingReasons     []string        `json:"blockingReasons"`
	LinkedTorrents      []LinkedTorrent `json:"linkedTorrents"`
	MovieHint           *MovieHint      `json:"movieHint"`
	FirstSeenAt         string          `json:"firstSeenAt"`
	LastSeenAt          string          `json:"lastSeenAt"`
	Version             int             `json:"version"`
}

type State struct {
	Files               []FileView `json:"files"`
	DownloadsConfigured bool       `json:"downloadsConfigured"`
	Scan                *ScanView  `json:"scan"`
	Limit               int        `json:"limit"`
	Offset              int        `json:"offset"`
	Total               int        `json:"total"`
	HasMore             bool       `json:"hasMore"`
}

func formatMillis(value int64) string {
	return time.UnixMilli(value).UTC().Format("2006-01-02T15:04:05.000Z")
}
