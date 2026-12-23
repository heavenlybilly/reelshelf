package downloads

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

const ownerMarker = ".reelshelf-download"

var torrentHash = regexp.MustCompile(`^[a-f0-9]{40}([a-f0-9]{24})?$`)

func localFileName(name string) bool {
	return filepath.IsLocal(name) && name != "." && filepath.Base(name) == name
}

func checkedDirectory(root *os.Root, path string, create bool) error {
	if create {
		if err := root.MkdirAll(path, 0777); err != nil {
			return err
		}
	}
	canonicalRoot, err := filepath.EvalSymlinks(root.Name())
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(root.Name(), path))
	if err != nil {
		return err
	}
	if resolved != filepath.Join(canonicalRoot, path) {
		return &Error{"DOWNLOAD_TARGET_UNSAFE", "Каталог фильма перенаправлен.", 409}
	}
	return nil
}

func downloadsUnavailable(cause error) error {
	public := &Error{"DOWNLOADS_UNAVAILABLE", "Каталог загрузок временно недоступен.", 503}
	if cause != nil {
		return fmt.Errorf("%w: %w", public, cause)
	}
	return public
}

func openDownloadsRoot(rootPath string) (*os.Root, error) {
	if rootPath == "" {
		return nil, &Error{"DOWNLOADS_NOT_CONFIGURED", "Каталог загрузок не настроен. Укажите абсолютный путь в настройках.", 409}
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, downloadsUnavailable(err)
	}
	return root, nil
}

func validateOwnershipInput(name, hash string) error {
	if !localFileName(name) {
		return &Error{"DOWNLOAD_DIRECTORY_UNSAFE", "Каталог загрузки не прошёл проверку безопасности.", 500}
	}
	if !torrentHash.MatchString(hash) {
		return &Error{"TORRENT_HASH_INVALID", "Некорректный хеш торрента.", 400}
	}
	return nil
}

func validateOwnedDirectory(root *os.Root, name string) (bool, error) {
	entry, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if entry.Mode()&os.ModeSymlink != 0 || !entry.IsDir() {
		return false, &Error{"DOWNLOAD_DIRECTORY_UNSAFE", "Каталог загрузки не прошёл проверку безопасности.", 409}
	}
	if err := checkedDirectory(root, name, false); err != nil {
		var public *Error
		if errors.As(err, &public) {
			return false, &Error{"DOWNLOAD_DIRECTORY_UNSAFE", "Каталог загрузки не прошёл проверку безопасности.", 409}
		}
		return false, err
	}
	return true, nil
}

func readOwnerMarker(root *os.Root, name string) (string, bool, error) {
	marker := filepath.Join(name, ownerMarker)
	info, err := root.Lstat(marker)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() {
		return "", false, &Error{"DOWNLOAD_DIRECTORY_UNSAFE", "Маркер каталога загрузки повреждён.", 409}
	}
	data, err := root.ReadFile(marker)
	if err != nil {
		return "", false, err
	}
	return strings.TrimSpace(string(data)), true, nil
}

/*
 * Каталог загрузки резервируется до добавления торрента в Transmission.
 * Маркер с hash является единственным доказательством владения: нельзя
 * объявлять своим уже существующий непустой каталог, иначе последующая
 * рекурсивная очистка удалит пользовательские файлы. Повторный запрос с тем
 * же hash идемпотентно принимает уже подтверждённый каталог, а чужой hash
 * приводит к конфликту.
 */
type directoryReservation struct {
	rootPath      string
	name          string
	hash          string
	createdDir    bool
	createdMarker bool
}

func directoryEntries(root *os.Root, name string) ([]os.DirEntry, error) {
	dir, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return dir.ReadDir(-1)
}

func directoryEmptyBesideMarker(root *os.Root, name string) (bool, error) {
	entries, err := directoryEntries(root, name)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if entry.Name() != ownerMarker {
			return false, nil
		}
	}
	return true, nil
}

func reserveOwnedDirectory(rootPath, name, hash string) (directoryReservation, error) {
	reservation := directoryReservation{rootPath: rootPath, name: name, hash: hash}
	fail := func(err error) (directoryReservation, error) {
		_ = reservation.rollback()
		return directoryReservation{}, err
	}
	if err := validateOwnershipInput(name, hash); err != nil {
		return directoryReservation{}, err
	}
	root, err := openDownloadsRoot(rootPath)
	if err != nil {
		return directoryReservation{}, err
	}
	defer root.Close()
	exists, err := validateOwnedDirectory(root, name)
	if err != nil {
		return directoryReservation{}, err
	}
	if !exists {
		if err := root.Mkdir(name, 0777); err != nil {
			if errors.Is(err, os.ErrExist) {
				return directoryReservation{}, &Error{"DOWNLOAD_DIRECTORY_CONFLICT", "Каталог загрузки уже создан другой задачей.", 409}
			}
			return directoryReservation{}, err
		}
		reservation.createdDir = true
		if _, err := validateOwnedDirectory(root, name); err != nil {
			return fail(err)
		}
	}
	owner, found, err := readOwnerMarker(root, name)
	if err != nil {
		return fail(err)
	}
	if found {
		if owner != hash {
			return fail(&Error{"DOWNLOAD_DIRECTORY_CONFLICT", "Каталог загрузки уже принадлежит другой задаче.", 409})
		}
		return reservation, nil
	}
	empty, err := directoryEmptyBesideMarker(root, name)
	if err != nil {
		return fail(err)
	}
	if !empty {
		return fail(&Error{"DOWNLOAD_DIRECTORY_CONFLICT", "Каталог загрузки уже содержит файлы и не принадлежит этой задаче.", 409})
	}
	marker := filepath.Join(name, ownerMarker)
	file, err := root.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0666)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fail(&Error{"DOWNLOAD_DIRECTORY_CONFLICT", "Каталог загрузки уже изменён другой задачей.", 409})
		}
		return fail(err)
	}
	reservation.createdMarker = true
	_, writeErr := file.WriteString(hash + "\n")
	if err := errors.Join(writeErr, file.Close()); err != nil {
		if removeErr := root.Remove(marker); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
		reservation.createdMarker = false
		return fail(err)
	}
	// Повторная проверка закрывает окно между проверкой пустоты и созданием
	// маркера: если в каталоге появился посторонний файл, владение отменяется.
	empty, err = directoryEmptyBesideMarker(root, name)
	if err != nil {
		return fail(err)
	}
	if !empty {
		return fail(&Error{"DOWNLOAD_DIRECTORY_CONFLICT", "Каталог загрузки уже содержит файлы и не принадлежит этой задаче.", 409})
	}
	return reservation, nil
}

func (r directoryReservation) rollback() error {
	if !r.createdMarker && !r.createdDir {
		return nil
	}
	root, err := openDownloadsRoot(r.rootPath)
	if err != nil {
		return err
	}
	defer root.Close()
	var result error
	if r.createdMarker {
		marker := filepath.Join(r.name, ownerMarker)
		owner, found, readErr := readOwnerMarker(root, r.name)
		switch {
		case readErr != nil:
			result = errors.Join(result, readErr)
		case !found:
		case owner != r.hash:
			result = errors.Join(result, &Error{"DOWNLOAD_CLEANUP_OWNER_MISMATCH", "Маркер каталога загрузки не соответствует torrent hash.", 409})
		default:
			if err := root.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
				result = errors.Join(result, err)
			}
		}
	}
	if r.createdDir {
		// Удаляем только опустевший каталог, созданный этим запросом:
		// рекурсивное удаление при ошибке могло бы стереть чужие файлы.
		if err := root.Remove(r.name); err != nil && !errors.Is(err, os.ErrNotExist) &&
			!errors.Is(err, syscall.ENOTEMPTY) && !errors.Is(err, syscall.EEXIST) {
			result = errors.Join(result, err)
		}
	}
	return result
}
