package downloads

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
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
	resolved, err := filepath.EvalSymlinks(filepath.Join(root.Name(), path))
	if err != nil {
		return err
	}
	if resolved != filepath.Join(root.Name(), path) {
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

func removeOwnedDirectory(downloadsRoot, name, hash string) error {
	if !localFileName(name) {
		return &Error{"DOWNLOAD_CLEANUP_UNSAFE", "Каталог загрузки не прошёл проверку безопасности.", 500}
	}
	root, err := os.OpenRoot(downloadsRoot)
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
	if !dir.IsDir() {
		return &Error{"DOWNLOAD_CLEANUP_UNSAFE", "Каталог загрузки не прошёл проверку безопасности.", 500}
	}
	marker := filepath.Join(name, ownerMarker)
	info, err := root.Lstat(marker)
	if err != nil || !info.Mode().IsRegular() {
		return &Error{"DOWNLOAD_CLEANUP_UNOWNED", "Каталог загрузки не принадлежит ReelShelf и не был удалён.", 409}
	}
	owner, err := root.ReadFile(marker)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(owner)) != hash {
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
