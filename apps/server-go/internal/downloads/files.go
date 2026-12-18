package downloads

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

const stagingDirectory = ".reelshelf-torrents"
const ownerMarker = ".reelshelf-download"

var torrentHash = regexp.MustCompile(`^[a-f0-9]{40}([a-f0-9]{24})?$`)

type MoveInput struct {
	CanonicalName    string `json:"canonicalName"`
	Hash             string `json:"hash"`
	MediaPath        string `json:"mediaPath"`
	SelectedIndex    int    `json:"selectedFileIndex"`
	SelectedFileName string `json:"selectedFileName"`
}

func intersects(a, b string) bool {
	return a == b || inside(a, b) || inside(b, a)
}

func inside(root, target string) bool {
	path, err := filepath.Rel(root, target)
	return err == nil && path != "." && filepath.IsLocal(path)
}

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

func stagePath(root *os.Root, hash string, create bool) (string, error) {
	if !torrentHash.MatchString(hash) {
		return "", &Error{"TORRENT_HASH_INVALID", "Некорректный хеш торрента.", 400}
	}
	stage := filepath.Join(stagingDirectory, hash)
	for _, name := range []string{stagingDirectory, stage} {
		if err := checkedDirectory(root, name, create); err != nil {
			if !create && errors.Is(err, os.ErrNotExist) {
				return "", nil
			}
			var public *Error
			if errors.As(err, &public) {
				return "", &Error{"DOWNLOAD_STAGE_UNSAFE", "Временный каталог торрента не прошёл проверку безопасности.", 409}
			}
			return "", err
		}
	}
	return stage, nil
}

func removeStage(mediaRoot, hash string) error {
	if mediaRoot == "" {
		return nil
	}
	root, err := os.OpenRoot(mediaRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	stage, err := stagePath(root, hash, false)
	if err != nil || stage == "" {
		return err
	}
	return root.RemoveAll(stage)
}

func nestedFile(file File, original string) bool {
	return strings.Contains(original, "/") || strings.Count(file.Name, "/") > 1
}

func (c *Client) Move(ctx context.Context, input MoveInput) (string, error) {
	files, err := c.ReadFiles(ctx, input.Hash)
	if err != nil {
		return "", err
	}
	file, found := selectedFile(files, input.SelectedIndex)
	if !found || file.Progress < 1 {
		return "", fileUnavailable()
	}
	if !localFileName(input.CanonicalName) {
		return "", &Error{"DOWNLOAD_TARGET_UNSAFE", "Некорректный путь к фильму.", 409}
	}
	mediaRoot, err := filepath.EvalSymlinks(input.MediaPath)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(mediaRoot)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := checkedDirectory(root, input.CanonicalName, true); err != nil {
		return "", err
	}
	name := input.CanonicalName + fileExtension(file.Name)
	relative := filepath.Join(input.CanonicalName, name)

	if nestedFile(file, input.SelectedFileName) {
		stage, err := stagePath(root, input.Hash, true)
		if err != nil {
			return "", err
		}
		source, err := c.moveAndWait(ctx, input.Hash, filepath.Join(mediaRoot, stage), file.Name, file.Size)
		if err != nil {
			return "", err
		}
		sourcePath, err := filepath.Rel(mediaRoot, source)
		if err != nil {
			return "", err
		}
		if err := root.Link(sourcePath, relative); errors.Is(err, os.ErrExist) {
			original, fromErr := root.Lstat(sourcePath)
			existing, toErr := root.Lstat(relative)
			if fromErr != nil || toErr != nil || !existing.Mode().IsRegular() || !os.SameFile(original, existing) {
				return "", targetConflict()
			}
		} else if err != nil {
			return "", err
		}
		return filepath.ToSlash(relative), nil
	}

	parts := strings.Split(file.Name, "/")
	if parts[len(parts)-1] != name {
		if err := c.rename(ctx, input.Hash, file.Name, name); err != nil {
			return "", err
		}
	}
	location, target := filepath.Join(mediaRoot, input.CanonicalName), name
	if len(parts) == 2 && parts[0] != "" {
		if parts[0] != input.CanonicalName {
			if err := c.rename(ctx, input.Hash, parts[0], input.CanonicalName); err != nil {
				return "", err
			}
		}
		location, target = mediaRoot, relative
	}
	_, err = c.moveAndWait(ctx, input.Hash, location, target, file.Size)
	return filepath.ToSlash(relative), err
}

func (c *Client) moveAndWait(ctx context.Context, hash, location, filename string, size int64) (string, error) {
	if !filepath.IsLocal(filepath.FromSlash(filename)) || filename == "." {
		return "", &Error{"DOWNLOAD_TARGET_UNSAFE", "Некорректный путь к файлу торрента.", 409}
	}
	// The RPC timeout applies to each request, not to the underlying copy.
	// Transmission can keep moving a file after the HTTP response is lost.
	moveCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()

	target := filepath.Join(location, filepath.FromSlash(filename))
	readLocation := func() (string, error) {
		row, err := c.torrent(moveCtx, hash, "download_dir")
		return text(row, "download_dir", "downloadDir"), err
	}
	current, err := readLocation()
	if err != nil {
		return "", err
	}
	if current != location {
		_, err := c.call(moveCtx, "torrent-set-location", Object{"ids": []string{hash}, "location": location, "move": true})
		if err != nil && !transmissionUnavailable(err) {
			return "", err
		}
		// With no reply, the outcome is unknown. Never send another
		// move request while the original one may still be running.
	}

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for moveCtx.Err() == nil {
		current, err := readLocation()
		if err != nil && !transmissionUnavailable(err) {
			return "", err
		}
		if err == nil && current == location {
			confirmed, err := confirmedFile(target, size)
			if err != nil {
				return "", err
			}
			if confirmed {
				return target, nil
			}
		}
		select {
		case <-moveCtx.Done():
		case <-ticker.C:
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return "", &Error{"DOWNLOAD_MOVE_UNCONFIRMED", "Transmission не подтвердил перенос файла за отведённое время. Проверьте состояние и повторите импорт.", 503}
}

func confirmedFile(target string, size int64) (bool, error) {
	info, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() != size {
		return false, nil
	}
	canonical, err := filepath.EvalSymlinks(target)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return canonical == target, err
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

func canonicalDownloadsRoot(rootPath string) (string, error) {
	if rootPath == "" {
		return "", &Error{"DOWNLOADS_NOT_CONFIGURED", "Каталог загрузок не настроен. Укажите абсолютный путь в настройках.", 409}
	}
	path, err := filepath.EvalSymlinks(rootPath)
	if err != nil {
		return "", downloadsUnavailable(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", downloadsUnavailable(err)
	}
	if !info.IsDir() {
		return "", downloadsUnavailable(fmt.Errorf("%s is not a directory", path))
	}
	return path, nil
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

/*
 * releaseOwnedReservation освобождает только пустую резервацию, созданную
 * конкретной задачей (маркер с её hash). Если в каталоге появились файлы или
 * владение не подтверждено, содержимое не удаляется.
 */
func releaseOwnedReservation(rootPath, name, hash string) error {
	if err := validateOwnershipInput(name, hash); err != nil {
		return err
	}
	root, err := openDownloadsRoot(rootPath)
	if err != nil {
		return err
	}
	defer root.Close()
	exists, err := validateOwnedDirectory(root, name)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	owner, found, err := readOwnerMarker(root, name)
	if err != nil {
		return err
	}
	if !found || owner != hash {
		return nil
	}
	empty, err := directoryEmptyBesideMarker(root, name)
	if err != nil {
		return err
	}
	if !empty {
		return &Error{"DOWNLOAD_CLEANUP_REQUIRED", "Каталог резервирования задачи содержит файлы и не будет удалён автоматически.", 409}
	}
	marker := filepath.Join(name, ownerMarker)
	if err := root.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) &&
		!errors.Is(err, syscall.ENOTEMPTY) && !errors.Is(err, syscall.EEXIST) {
		return err
	}
	return nil
}

func ownedDirectoryPresent(rootPath, name, hash string) (bool, error) {
	if !localFileName(name) || !torrentHash.MatchString(hash) {
		return false, nil
	}
	root, err := openDownloadsRoot(rootPath)
	if err != nil {
		return false, err
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false, nil
	}
	if err := checkedDirectory(root, name, false); err != nil {
		return false, err
	}
	owner, found, err := readOwnerMarker(root, name)
	if err != nil {
		return false, err
	}
	return found && owner == hash, nil
}

func verifyOwnedDirectory(rootPath, name, hash string) (bool, error) {
	if err := validateOwnershipInput(name, hash); err != nil {
		return false, err
	}
	root, err := openDownloadsRoot(rootPath)
	if err != nil {
		return false, err
	}
	defer root.Close()
	exists, err := validateOwnedDirectory(root, name)
	if err != nil || !exists {
		return false, err
	}
	owner, found, err := readOwnerMarker(root, name)
	if err != nil {
		return false, err
	}
	if !found {
		return false, &Error{"DOWNLOAD_DIRECTORY_CONFLICT", "Каталог загрузки уже существует и не принадлежит этой задаче.", 409}
	}
	if owner != hash {
		return false, &Error{"DOWNLOAD_DIRECTORY_CONFLICT", "Каталог загрузки уже принадлежит другой задаче.", 409}
	}
	return true, nil
}

func removeOwnedDirectory(downloadsRoot, name, hash string) error {
	if !localFileName(name) {
		return &Error{"DOWNLOAD_CLEANUP_UNSAFE", "Каталог загрузки не прошёл проверку безопасности.", 500}
	}
	root, err := openDownloadsRoot(downloadsRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	dir, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if dir.Mode()&os.ModeSymlink != 0 || !dir.IsDir() {
		return &Error{"DOWNLOAD_CLEANUP_UNSAFE", "Каталог загрузки не прошёл проверку безопасности.", 500}
	}
	if err := checkedDirectory(root, name, false); err != nil {
		var public *Error
		if errors.As(err, &public) {
			return &Error{"DOWNLOAD_CLEANUP_UNSAFE", "Каталог загрузки не прошёл проверку безопасности.", 500}
		}
		return err
	}
	owner, found, err := readOwnerMarker(root, name)
	if err != nil {
		return &Error{"DOWNLOAD_CLEANUP_UNSAFE", "Каталог загрузки не прошёл проверку безопасности.", 500}
	}
	if !found {
		return &Error{"DOWNLOAD_CLEANUP_UNOWNED", "Каталог загрузки не принадлежит ReelShelf и не был удалён.", 409}
	}
	if owner != hash {
		return &Error{"DOWNLOAD_CLEANUP_OWNER_MISMATCH", "Маркер каталога загрузки не соответствует torrent hash.", 409}
	}
	return root.RemoveAll(name)
}

func fileUnavailable() error {
	return &Error{"DOWNLOAD_FILE_UNAVAILABLE", "Выбранный видеофайл ещё не загружен полностью.", 409}
}

func targetConflict() error {
	return &Error{"DOWNLOAD_TARGET_CONFLICT", "Файл с таким названием уже существует в медиатеке.", 409}
}
