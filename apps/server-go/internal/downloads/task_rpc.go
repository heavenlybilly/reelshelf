package downloads

import (
	"context"
	"encoding/base64"
)

func (c *Client) AddTaskPaused(ctx context.Context, directory string, metainfo []byte) error {
	_, err := c.call(ctx, "torrent-add", Object{"download_dir": directory, "metainfo": base64.StdEncoding.EncodeToString(metainfo), "paused": true})
	return err
}

func (c *Client) ConfigureTask(ctx context.Context, id int64, label string, wanted, unwanted []int) error {
	_, err := c.call(ctx, "torrent-set", Object{"ids": []int64{id}, "labels": []string{label}, "files_wanted": wanted, "files_unwanted": unwanted})
	return err
}

// ActionTask targets the current Transmission instance by numeric RPC ID,
// avoiding a hash lookup that could select a newly added torrent.
func (c *Client) ActionTask(ctx context.Context, id int64, action string) error {
	args := Object{"ids": []int64{id}}
	switch action {
	case "stop", "start", "verify", "reannounce":
	case "remove":
		args["delete_local_data"] = false
	default:
		return &Error{"TORRENT_TASK_INVALID", "Некорректное действие.", 400}
	}
	_, err := c.call(ctx, "torrent-"+action, args)
	return err
}

func (s *Service) rejectIndependentTask(hash string) error {
	var count int
	if err := s.DB.QueryRow(`SELECT count(*) FROM torrent_tasks WHERE info_hash=? AND removed_at IS NULL`, hash).Scan(&count); err != nil {
		return err
	}
	if count != 0 {
		return &Error{"TORRENT_TASK_INDEPENDENT", "Используйте API независимой задачи загрузки.", 409}
	}
	return nil
}

// ReserveTaskDirectory uses the existing ownership and shared-group policy.
func ReserveTaskDirectory(root, name, hash string) error {
	_, err := reserveOwnedDirectory(root, name, hash)
	return err
}
