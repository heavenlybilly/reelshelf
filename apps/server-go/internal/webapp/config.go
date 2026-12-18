package webapp

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/storage"
)

type Config struct {
	Root, Address, Database, Assets, Migrations string
	SecureCookies                               bool
	SessionTTL                                  int
	Shutdown                                    time.Duration
	Transmission                                downloads.Options
	MediaMount, DownloadsMount                  string
	MountInfo                                   storage.MountInfoProvider
	TMDBToken, TMDBLanguage                     string
	TMDBTimeout                                 time.Duration
	LogLevel                                    string
}

func ReadConfig(root string) (Config, error) {
	value := func(key, fallback string) string {
		if v, ok := os.LookupEnv(key); ok {
			return strings.TrimSpace(v)
		}
		return fallback
	}
	values := map[string]int{}
	for _, entry := range []struct {
		key                string
		fallback, min, max int
	}{
		{"PORT", 3000, 1, 65535},
		{"SESSION_TTL_SECONDS", 604800, 300, 2592000},
		{"SHUTDOWN_TIMEOUT_MS", 10000, 100, 120000},
		{"TRANSMISSION_TIMEOUT_MS", 5000, 500, 30000},
		{"TMDB_TIMEOUT_MS", 5000, 500, 30000},
	} {
		n, err := strconv.Atoi(value(entry.key, strconv.Itoa(entry.fallback)))
		if err != nil || n < entry.min || n > entry.max {
			return Config{}, fmt.Errorf("некорректное значение %s", entry.key)
		}
		values[entry.key] = n
	}
	host := value("HOST", "127.0.0.1")
	if net.ParseIP(host) == nil && !regexp.MustCompile(`^[a-zA-Z0-9]+([.-][a-zA-Z0-9]+)*$`).MatchString(host) {
		return Config{}, fmt.Errorf("некорректное значение HOST")
	}
	cookies := value("AUTH_SECURE_COOKIES", "false")
	if cookies != "true" && cookies != "false" {
		return Config{}, fmt.Errorf("некорректное значение AUTH_SECURE_COOKIES")
	}
	logLevel := value("LOG_LEVEL", "info")
	switch logLevel {
	case "debug", "info", "warn", "error", "silent":
	default:
		return Config{}, fmt.Errorf("некорректное значение LOG_LEVEL")
	}
	database := value("DATABASE_PATH", "./data/reelshelf.sqlite")
	if database == "" {
		return Config{}, fmt.Errorf("некорректное значение DATABASE_PATH")
	}
	if !filepath.IsAbs(database) {
		database = filepath.Join(root, database)
	}
	address := value("TRANSMISSION_URL", "")
	if _, configured := os.LookupEnv("TRANSMISSION_URL"); configured {
		u, err := url.Parse(address)
		if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return Config{}, fmt.Errorf("некорректное значение TRANSMISSION_URL")
		}
	}
	mediaMount := value("MEDIA_MOUNT", "")
	downloadsMount := value("DOWNLOADS_MOUNT", "")
	for _, mount := range []struct {
		name, value string
	}{{"MEDIA_MOUNT", mediaMount}, {"DOWNLOADS_MOUNT", downloadsMount}} {
		if mount.value == "" || strings.EqualFold(mount.value, "none") {
			continue
		}
		if !filepath.IsAbs(mount.value) {
			return Config{}, fmt.Errorf("некорректное значение %s", mount.name)
		}
	}
	language := value("TMDB_LANGUAGE", "ru-RU")
	if !regexp.MustCompile(`^[a-z]{2}-[A-Z]{2}$`).MatchString(language) {
		return Config{}, fmt.Errorf("некорректное значение TMDB_LANGUAGE")
	}

	return Config{
		Root: root, LogLevel: logLevel, Address: net.JoinHostPort(host, strconv.Itoa(values["PORT"])), Database: database,
		Assets: filepath.Join(root, "apps/web/dist"), Migrations: filepath.Join(root, "apps/server-go/migrations"),
		SecureCookies: cookies == "true", SessionTTL: values["SESSION_TTL_SECONDS"],
		Shutdown: time.Duration(values["SHUTDOWN_TIMEOUT_MS"]) * time.Millisecond,
		Transmission: downloads.Options{BaseURL: address, Username: value("TRANSMISSION_USERNAME", ""),
			Password: value("TRANSMISSION_PASSWORD", ""), TimeoutMs: values["TRANSMISSION_TIMEOUT_MS"]},
		MediaMount: mediaMount, DownloadsMount: downloadsMount,
		TMDBToken: value("TMDB_API_TOKEN", ""), TMDBLanguage: language,
		TMDBTimeout: time.Duration(values["TMDB_TIMEOUT_MS"]) * time.Millisecond,
	}, nil
}
