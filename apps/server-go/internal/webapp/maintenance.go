package webapp

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"reelshelf/server/internal/reconciliation"
)

func Backup(source, target string) error {
	if target == "" {
		target = filepath.Join(filepath.Dir(source), "backups", "reelshelf-"+time.Now().UTC().Format("2006-01-02T15-04-05Z")+".sqlite")
	}
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return err
	}
	if err := snapshot(source, target); err != nil {
		return err
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	fmt.Printf("Резервная копия создана: %s (%d байт)\n", target, info.Size())
	return nil
}

func Restore(source, target string) error {
	if source == "" {
		return errors.New("укажите RESTORE_PATH")
	}
	input, err := os.Stat(source)
	if err != nil {
		return err
	}
	current, err := os.Stat(target)
	if err == nil && os.SameFile(input, current) {
		return errors.New("копия и восстанавливаемая база должны быть разными файлами")
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return err
	}
	work, err := os.MkdirTemp(filepath.Dir(target), ".reelshelf-restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	copy := filepath.Join(work, "restore.sqlite")
	if err := snapshot(source, copy); err != nil {
		return err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(target + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.Rename(copy, target); err != nil {
		return err
	}
	fmt.Printf("База восстановлена из %s.\n", source)
	return nil
}

func snapshot(source, target string) error {
	db, err := reconciliation.OpenWithMode(source, "ro")
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec("VACUUM INTO ?", target); err != nil {
		return err
	}
	copy, err := reconciliation.OpenWithMode(target, "ro")
	if err != nil {
		return err
	}
	defer copy.Close()
	var integrity string
	if err := copy.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil {
		return err
	}
	if integrity != "ok" {
		return errors.New("проверка целостности копии не пройдена")
	}
	return nil
}
