package downloadedfiles

import (
	"context"
	"sync"

	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/fileguard"
)

/*
 * snapshotCache выполняет не более одного свежего read-only снимка Transmission
 * на один обход или HTTP-чтение. Все проверки fileguard для файлов получают
 * один и тот же снимок и не делают отдельный RPC-запрос на каждый файл.
 */
type snapshotCache struct {
	source   fileguard.TorrentSource
	once     sync.Once
	snapshot downloads.SafetySnapshot
	err      error
}

func (c *snapshotCache) load(ctx context.Context) (downloads.SafetySnapshot, error) {
	c.once.Do(func() {
		if c.source == nil {
			c.snapshot = downloads.SafetySnapshot{IncompleteDirKnown: false}
			return
		}
		if source, ok := c.source.(fileguard.SafetySnapshotSource); ok {
			c.snapshot, c.err = source.ReadSafetySnapshot(ctx)
			return
		}
		torrents, err := c.source.ReadSafetyTorrents(ctx)
		if err != nil {
			c.err = err
			return
		}
		c.snapshot = downloads.SafetySnapshot{Torrents: torrents, IncompleteDirKnown: false}
	})
	return c.snapshot, c.err
}

func (c *snapshotCache) ReadSafetySnapshot(ctx context.Context) (downloads.SafetySnapshot, error) {
	return c.load(ctx)
}

func (c *snapshotCache) ReadSafetyTorrents(ctx context.Context) ([]downloads.SafetyTorrent, error) {
	snapshot, err := c.load(ctx)
	if err != nil {
		return nil, err
	}
	return snapshot.Torrents, nil
}
