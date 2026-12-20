package downloads

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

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
