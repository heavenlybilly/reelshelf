package downloadedfiles

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/mediascan"
)

func resolvedForCompare(value string) string {
	clean := filepath.Clean(value)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}
	if parent, err := filepath.EvalSymlinks(filepath.Dir(clean)); err == nil {
		return filepath.Join(parent, filepath.Base(clean))
	}
	return clean
}

/*
 * incompleteExclusion вычисляет относительный путь выделенного incomplete-каталога
 * Transmission, только если он действительно расположен внутри корня загрузок.
 * Каталог на одном уровне с корнем или равный корню не исключает сам корень.
 */
func incompleteExclusion(root string, snapshot downloads.SafetySnapshot) string {
	if !snapshot.IncompleteDirEnabled || !snapshot.IncompleteDirKnown {
		return ""
	}
	if strings.TrimSpace(snapshot.IncompleteDir) == "" || !filepath.IsAbs(snapshot.IncompleteDir) {
		return ""
	}
	rootResolved := resolvedForCompare(root)
	dirResolved := resolvedForCompare(snapshot.IncompleteDir)
	relative, err := filepath.Rel(rootResolved, dirResolved)
	if err != nil || relative == "." || !filepath.IsLocal(relative) {
		return ""
	}
	return filepath.ToSlash(relative)
}

func serviceEntry(name string) bool {
	// Пространство .reelshelf-* зарезервировано для служебных каталогов и
	// маркеров ReelShelf, включая будущий временный каталог импорта.
	return strings.HasPrefix(name, ".reelshelf-")
}

func isIncompleteName(relative string) bool {
	return strings.HasSuffix(strings.ToLower(path.Base(relative)), ".part")
}

// devInoFromIdentity возвращает краткую часть dev:ino для сравнения
// жёстких ссылок в пределах целевых Unix-платформ.
func devInoFromIdentity(identity string) string {
	parts := strings.SplitN(identity, ":", 3)
	if len(parts) < 3 || parts[0] == "" || parts[1] == "" {
		return identity
	}
	return parts[0] + ":" + parts[1]
}

func rootIdentitiesMatch(expected, current string) bool {
	if expected == "" || current == "" {
		return false
	}
	return devInoFromIdentity(expected) == devInoFromIdentity(current)
}

func directoryIdentitiesMatch(expected, current string) bool {
	return rootIdentitiesMatch(expected, current)
}

func rootObjectsMatch(expectedInfo, currentInfo os.FileInfo, expectedIdentity, currentIdentity string) bool {
	if expectedInfo != nil && currentInfo != nil {
		return os.SameFile(expectedInfo, currentInfo)
	}
	return rootIdentitiesMatch(expectedIdentity, currentIdentity)
}

func sortWalkFailures(failures []mediascan.Failure) {
	sort.Slice(failures, func(i, j int) bool {
		if failures[i].RelativePath != failures[j].RelativePath {
			return failures[i].RelativePath < failures[j].RelativePath
		}
		if failures[i].Code != failures[j].Code {
			return failures[i].Code < failures[j].Code
		}
		return failures[i].Message < failures[j].Message
	})
}

/*
 * safeDownloadFailure формирует безопасные для API описание ошибки и
 * машинный код без абсолютных путей сервера. Подробные системные ошибки
 * файловой системы не попадают в download_scan_errors и HTTP-ответ.
 */
func safeDownloadFailure(relative, operation string, err error) mediascan.Failure {
	code := "SCAN_FILE_UNAVAILABLE"
	action := "Не удалось обработать элемент каталога."
	switch operation {
	case "opendir", "readdir":
		action = "Не удалось прочитать каталог."
	case "stat", "realpath":
		action = "Не удалось получить сведения о файле."
	}
	var errno syscall.Errno
	if err != nil && errors.As(err, &errno) {
		message := "Ошибка файловой системы."
		switch errno {
		case syscall.ENOENT:
			code, message = "ENOENT", "Файл или каталог не найден."
		case syscall.ENOTDIR:
			code, message = "ENOTDIR", "Ожидался каталог."
		case syscall.EACCES:
			code, message = "EACCES", "Доступ запрещён."
		case syscall.EPERM:
			code, message = "EPERM", "Операция не разрешена."
		case syscall.ELOOP:
			code, message = "ELOOP", "Обнаружена недопустимая символическая ссылка."
		case syscall.ENAMETOOLONG:
			code, message = "ENAMETOOLONG", "Слишком длинное имя файла."
		case syscall.EIO:
			code, message = "EIO", "Ошибка ввода-вывода."
		case syscall.EMFILE, syscall.ENFILE:
			code, message = "EMFILE", "Слишком много открытых файлов."
		default:
			message = fmt.Sprintf("Ошибка файловой системы: %s.", errno.Error())
		}
		return mediascan.Failure{RelativePath: relative, Code: code, Message: action + " " + message}
	}
	return mediascan.Failure{RelativePath: relative, Code: code, Message: action}
}
