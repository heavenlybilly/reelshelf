package fileguard

import (
	"strings"

	"reelshelf/server/internal/downloads"
)

type Completeness string

const (
	CompletenessConfirmedComplete Completeness = "confirmed_complete"
	CompletenessKnownPartial      Completeness = "known_partial"
	CompletenessUnverified        Completeness = "unverified"
)

var knownTechnicalStates = map[string]bool{
	"stopped":        true,
	"checkingQueued": true,
	"checking":       true,
	"downloadQueued": true,
	"downloading":    true,
	"seedQueued":     true,
	"uploading":      true,
}

func torrentBlockingForConfirmation(torrent downloads.SafetyTorrent) bool {
	// Transmission status 1 — ожидание проверки, 2 — проверка. Пока проверка
	// не завершена, сохранённые байты нельзя считать подтверждёнными.
	if torrent.Status == 1 || torrent.Status == 2 {
		return true
	}
	// Неизвестный числовой код или неизвестное техническое состояние также
	// блокируют подтверждение: иначе отсутствие поля превратилось бы в
	// нулевой status "stopped" и ложную завершённость.
	if torrent.Status < 0 || torrent.Status > 6 {
		return true
	}
	if torrent.State != "" {
		if !knownTechnicalStates[torrent.State] {
			return true
		}
		if torrent.State == "checking" || torrent.State == "checkingQueued" {
			return true
		}
	}
	// Ошибка Transmission или непустой errorString означает, что клиент не
	// подтверждает целостность данных без дополнительной сверки.
	return torrent.Error != 0 || strings.TrimSpace(torrent.ErrorString) != ""
}

/*
 * FileCompleteness определяет полноту одного файла только по данным
 * Transmission: размер, полученные байты, прогресс и признак выбора файла.
 * Неизвестный wanted и незавершённая проверка дают unverified, а не ложное
 * подтверждение. Размер сам по себе не используется как доказательство.
 */
func FileCompleteness(torrent downloads.SafetyTorrent, file downloads.SafetyTorrentFile) Completeness {
	if torrentBlockingForConfirmation(torrent) {
		return CompletenessUnverified
	}
	if !file.WantedKnown || !file.Wanted {
		return CompletenessUnverified
	}
	if file.Size <= 0 {
		return CompletenessUnverified
	}
	if file.Downloaded < file.Size || file.Progress < 1 {
		return CompletenessKnownPartial
	}
	return CompletenessConfirmedComplete
}

/*
 * TorrentCompleteness подтверждает завершение всех выбранных файлов задачи.
 * Это отдельная проверка от полноты конкретного файла: она нужна для
 * политики автоудаления и других решений по всей задаче.
 */
func TorrentCompleteness(torrent downloads.SafetyTorrent) Completeness {
	if torrentBlockingForConfirmation(torrent) {
		return CompletenessUnverified
	}
	if len(torrent.Files) == 0 {
		return CompletenessUnverified
	}
	wanted := 0
	partial := false
	for _, file := range torrent.Files {
		if !file.WantedKnown {
			return CompletenessUnverified
		}
		if !file.Wanted {
			continue
		}
		wanted++
		switch FileCompleteness(torrent, file) {
		case CompletenessUnverified:
			return CompletenessUnverified
		case CompletenessKnownPartial:
			partial = true
		case CompletenessConfirmedComplete:
		}
	}
	if wanted == 0 {
		return CompletenessUnverified
	}
	if partial || torrent.LeftUntilDoneBytes > 0 {
		return CompletenessKnownPartial
	}
	return CompletenessConfirmedComplete
}
