package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/joho/godotenv"
	"reelshelf/server/internal/webapp"
)

func rootDirectory() (string, error) {
	if root := os.Getenv("REELSHELF_ROOT"); root != "" {
		return filepath.Abs(root)
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "apps/server-go/migrations/meta/_journal.json")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("укажите каталог приложения в REELSHELF_ROOT")
		}
		dir = parent
	}
}

func run(args []string) error {
	root, err := rootDirectory()
	if err != nil {
		return err
	}
	if err := godotenv.Load(filepath.Join(root, ".env")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.New("не удалось прочитать .env")
	}
	config, err := webapp.ReadConfig(root)
	if err != nil {
		return err
	}
	if len(args) > 0 {
		switch args[0] {
		case "healthcheck":
			_, port, _ := net.SplitHostPort(config.Address)
			response, err := (&http.Client{Timeout: 2 * time.Second}).Get("http://127.0.0.1:" + port + "/api/health/live")
			if err != nil {
				return err
			}
			defer response.Body.Close()
			if response.StatusCode != 200 {
				return errors.New("приложение недоступно")
			}
			return nil
		case "migrate":
			db, err := webapp.OpenDatabase(config.Database, config.Migrations)
			if err != nil {
				return err
			}
			return db.Close()
		case "setup-secret":
			db, err := webapp.OpenDatabase(config.Database, config.Migrations)
			if err != nil {
				return err
			}
			secret, err := webapp.GenerateSetupSecret(db)
			closeErr := db.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
			fmt.Println(secret)
			return nil
		case "backup":
			return webapp.Backup(config.Database, os.Getenv("BACKUP_PATH"))
		case "restore":
			return webapp.Restore(os.Getenv("RESTORE_PATH"), config.Database)
		case "reset-admin-password":
			username := "admin"
			if len(args) > 1 {
				username = args[1]
			}
			password := os.Getenv("RESET_ADMIN_PASSWORD")
			if password == "" {
				return errors.New("задайте RESET_ADMIN_PASSWORD")
			}
			db, err := webapp.OpenDatabase(config.Database, config.Migrations)
			if err != nil {
				return err
			}
			defer db.Close()
			if err := webapp.ResetPassword(db, username, password); err != nil {
				return err
			}
			fmt.Println("Пароль администратора изменён. Все сессии отозваны.")
			return nil
		case "serve":
		default:
			return errors.New("неизвестная команда")
		}
	}
	return serve(config)
}

func serve(config webapp.Config) error {
	levels := map[string]slog.Level{
		"debug": slog.LevelDebug, "info": slog.LevelInfo, "warn": slog.LevelWarn,
		"error": slog.LevelError, "silent": slog.LevelError + 1,
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: levels[config.LogLevel]})))

	db, err := webapp.OpenDatabase(config.Database, config.Migrations)
	if err != nil {
		slog.Error("database initialization failed", "error", err)
		return errors.New("не удалось открыть SQLite или применить миграции")
	}
	app, err := webapp.New(config, db)
	if err != nil {
		db.Close()
		return err
	}
	// WriteTimeout намеренно не задан: импорт и завершение раздачи могут
	// выполняться длительное время, и штатный HTTP-запрос не должен
	// обрываться по общему короткому таймауту.
	server := &http.Server{Addr: config.Address, Handler: app, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 60 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: 1 << 20}
	result := make(chan error, 1)
	go func() { result <- server.ListenAndServe() }()
	slog.Info("Reel Shelf HTTP server starting", "address", config.Address)
	signalContext, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-result:
		app.Stop()
		app.Drain()
		db.Close()
		return err
	case <-signalContext.Done():
	}
	app.Stop()
	deadline, cancel := context.WithTimeout(context.Background(), config.Shutdown)
	defer cancel()
	if err := server.Shutdown(deadline); err != nil {
		server.Close()
		return err
	}
	drained := make(chan struct{})
	go func() { app.Drain(); close(drained) }()
	select {
	case <-drained:
		return db.Close()
	case <-deadline.Done():
		return deadline.Err()
	}
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
