package downloads

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"time"
)

type viewJob struct {
	hash, title, status string
	year, attempts      int
	pending             int
	errorText           sql.NullString
	nextAttempt         sql.NullInt64
}

func (s *Service) View(ctx context.Context) State {
	s.viewMu.Lock()
	defer s.viewMu.Unlock()

	state, err := s.view(ctx)
	if err == nil {
		s.lastView, s.staleSince = &state, nil
		return state
	}
	if s.lastView == nil {
		return State{Connection: Object{
			"freeSpaceBytes": nil, "message": "Transmission сейчас недоступен.",
			"staleSince": nil, "status": "unavailable", "version": nil,
		}, Torrents: []Object{}}
	}
	if s.staleSince == nil {
		s.staleSince = date(float64(time.Now().UnixMilli()) / 1000)
	}
	stale := *s.lastView
	stale.Connection = maps.Clone(stale.Connection)
	stale.Connection["message"] = "Transmission временно недоступен. Показано последнее успешное состояние."
	stale.Connection["status"] = "unavailable"
	stale.Connection["staleSince"] = s.staleSince
	return stale
}

func (s *Service) view(ctx context.Context) (State, error) {
	paths, err := s.paths()
	if err != nil {
		return State{}, err
	}
	rawState, err := s.Client.ReadState(ctx, paths.downloads, false)
	if err != nil {
		return State{}, err
	}
	rows, err := s.DB.Query(`SELECT hash, original_title, release_year, status, attempt_count,
		error_message, next_attempt_at, add_pending FROM download_jobs`)
	if err != nil {
		return State{}, err
	}
	defer rows.Close()
	tracked := make(map[string]viewJob)
	for rows.Next() {
		var job viewJob
		if err := rows.Scan(&job.hash, &job.title, &job.year, &job.status, &job.attempts, &job.errorText, &job.nextAttempt, &job.pending); err != nil {
			return State{}, err
		}
		tracked[job.hash] = job
	}
	if err := rows.Err(); err != nil {
		return State{}, err
	}

	state := State{Connection: rawState.Connection, Torrents: make([]Object, 0, len(rawState.Torrents)+len(tracked))}
	for _, row := range rawState.Torrents {
		torrent := maps.Clone(row)
		hash := text(row, "hash")
		torrent["importStatus"] = "orphaned"
		if job, ok := tracked[hash]; ok {
			torrent["importStatus"] = job.status
			torrent["importAttemptCount"] = job.attempts
			if job.errorText.Valid {
				torrent["importError"] = job.errorText.String
			}
			if job.nextAttempt.Valid {
				torrent["nextImportAttemptAt"] = date(float64(job.nextAttempt.Int64) / 1000)
			}
			delete(tracked, hash)
		}
		state.Torrents = append(state.Torrents, torrent)
	}

	for _, hash := range slices.Sorted(maps.Keys(tracked)) {
		job := tracked[hash]
		if job.status == "completed" {
			continue
		}
		torrent := parseTorrent(Object{"hash_string": hash, "name": fmt.Sprintf("%s (%d)", job.title, job.year)})
		message := "Задача не найдена в Transmission."
		if job.pending != 0 {
			message = "Добавление торрента не завершено. Повторите добавление или восстановление задачи."
		}
		torrent["isStalled"], torrent["state"] = true, "missing"
		torrent["transmissionError"], torrent["importError"] = message, message
		torrent["importAttemptCount"], torrent["importStatus"] = job.attempts, "error"
		if job.errorText.Valid {
			torrent["importError"] = job.errorText.String
		}
		state.Torrents = append(state.Torrents, torrent)
	}
	return state, nil
}
