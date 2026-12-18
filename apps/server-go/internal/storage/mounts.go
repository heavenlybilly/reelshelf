// Package storage verifies that configured media and download paths still
// belong to mandatory mount points.
package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var (
	// ErrNotMounted means the required mount point has no active mount entry.
	ErrNotMounted = errors.New("required mount point is not mounted")
	// ErrPathOutsideMount means the configured path is not inside the required mount.
	ErrPathOutsideMount = errors.New("path is outside required mount point")
	// ErrMountInfoUnavailable means mount information could not be read.
	ErrMountInfoUnavailable = errors.New("mount information unavailable")
	// ErrMountIdentityMismatch means the active filesystem differs from the expected storage.
	ErrMountIdentityMismatch = errors.New("mounted filesystem identity mismatch")
)

// MountEntry is one parsed /proc/self/mountinfo record.
type MountEntry struct {
	ID     int
	Target string
	Root   string
	Device string
	FSType string
	Source string
}

// MountInfoProvider returns current mount table entries.
type MountInfoProvider func() ([]MountEntry, error)

type mountIdentity struct {
	Device string `json:"device"`
	FSType string `json:"fstype"`
	Root   string `json:"root"`
	Source string `json:"source"`
	Target string `json:"target"`
}

// Identity returns the stable identity of a mount entry. Mount ID is
// intentionally excluded because it changes after a normal remount.
func (e MountEntry) Identity() string {
	raw, _ := json.Marshal(mountIdentity{
		Device: e.Device, FSType: e.FSType, Root: e.Root, Source: e.Source, Target: filepath.Clean(e.Target),
	})
	return string(raw)
}

func parseIdentity(raw string) (mountIdentity, error) {
	var identity mountIdentity
	if err := json.Unmarshal([]byte(raw), &identity); err != nil {
		return mountIdentity{}, err
	}
	return identity, nil
}

// Guard checks configured mandatory mount points for media and downloads.
type Guard struct {
	mediaMount            string
	downloadsMount        string
	expectedMediaIdentity string
	expectedDownloadsID   string
	mountInfo             MountInfoProvider
	identitySaver         func(mediaIdentity, downloadsIdentity string) error
	mu                    sync.Mutex
	saveMu                sync.Mutex
}

// New creates a guard using the system mount table reader.
func New(mediaMount, downloadsMount string) *Guard {
	return NewWithMountInfo(mediaMount, downloadsMount, readMountInfo)
}

// NewWithMountInfo creates a guard with an injectable mount table provider,
// which keeps tests independent from root privileges and the host mount table.
func NewWithMountInfo(mediaMount, downloadsMount string, provider MountInfoProvider) *Guard {
	return NewWithIdentity(mediaMount, downloadsMount, "", "", provider)
}

// NewWithIdentity creates a guard with persisted expected mount identities.
func NewWithIdentity(mediaMount, downloadsMount, mediaIdentity, downloadsIdentity string, provider MountInfoProvider) *Guard {
	if provider == nil {
		provider = readMountInfo
	}
	return &Guard{
		mediaMount:            normalizeMount(mediaMount),
		downloadsMount:        normalizeMount(downloadsMount),
		expectedMediaIdentity: mediaIdentity,
		expectedDownloadsID:   downloadsIdentity,
		mountInfo:             provider,
	}
}

// SetIdentitySaver registers a callback used to persist the first observed
// mount identity so it survives process restarts.
func (g *Guard) SetIdentitySaver(saver func(mediaIdentity, downloadsIdentity string) error) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.identitySaver = saver
	g.mu.Unlock()
}

// MediaIdentity returns the persisted/observed identity of the media mount.
func (g *Guard) MediaIdentity() string {
	if g == nil {
		return ""
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.expectedMediaIdentity
}

// DownloadsIdentity returns the persisted/observed identity of the downloads mount.
func (g *Guard) DownloadsIdentity() string {
	if g == nil {
		return ""
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.expectedDownloadsID
}

// CaptureIdentities records identities for configured mounts that are active
// and have no baseline yet. Missing mounts are not fatal and are skipped.
func (g *Guard) CaptureIdentities() error {
	if g == nil {
		return nil
	}
	var firstErr error
	for _, media := range []bool{true, false} {
		if err := g.captureIdentity(media); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (g *Guard) captureIdentity(media bool) error {
	g.mu.Lock()
	mount := g.mediaMount
	expected := g.expectedMediaIdentity
	if !media {
		mount = g.downloadsMount
		expected = g.expectedDownloadsID
	}
	g.mu.Unlock()
	if mount == "" || expected != "" {
		return nil
	}
	identity, err := g.mountIdentity(mount)
	if err != nil {
		return err
	}
	return g.storeIdentity(media, mount, identity)
}

func normalizeMount(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || strings.EqualFold(value, "none") {
		return ""
	}
	return filepath.Clean(value)
}

// MediaMount returns the normalized required media mount point, if configured.
func (g *Guard) MediaMount() string {
	if g == nil {
		return ""
	}
	return g.mediaMount
}

// DownloadsMount returns the normalized required downloads mount point, if configured.
func (g *Guard) DownloadsMount() string {
	if g == nil {
		return ""
	}
	return g.downloadsMount
}

// CheckMedia verifies that path is served by the expected mandatory media mount.
func (g *Guard) CheckMedia(path string) error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	mount := g.mediaMount
	g.mu.Unlock()
	return g.check(mount, path, true)
}

// CheckDownloads verifies that path is served by the expected mandatory downloads mount.
func (g *Guard) CheckDownloads(path string) error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	mount := g.downloadsMount
	g.mu.Unlock()
	return g.check(mount, path, false)
}

// CheckMediaTree verifies the path and rejects any nested foreign mounts below it.
func (g *Guard) CheckMediaTree(path string) error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	mount := g.mediaMount
	g.mu.Unlock()
	return g.checkTree(mount, path, true)
}

// CheckDownloadsTree verifies the path and rejects any nested foreign mounts below it.
func (g *Guard) CheckDownloadsTree(path string) error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	mount := g.downloadsMount
	g.mu.Unlock()
	return g.checkTree(mount, path, false)
}

func (g *Guard) checkTree(required, path string, media bool) error {
	if err := g.check(required, path, media); err != nil {
		return err
	}
	if required == "" {
		return nil
	}
	canonical, err := canonicalPath(path)
	if err != nil {
		return err
	}
	mountPoint, err := canonicalPath(required)
	if err != nil {
		return err
	}
	entries, err := g.mountInfo()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrMountInfoUnavailable, err)
	}
	// Повторный снимок может уже описывать другое или отсутствующее
	// хранилище. Проверяем его целиком перед поиском вложенных монтирований.
	if err := g.checkMountEntries(required, canonical, mountPoint, media, entries); err != nil {
		return err
	}
	for _, entry := range entries {
		target, err := canonicalPath(entry.Target)
		if err != nil {
			target = filepath.Clean(entry.Target)
		}
		if target == mountPoint {
			continue
		}
		if within(canonical, target) {
			return fmt.Errorf("%w: nested mount %q inside %q", ErrMountIdentityMismatch, target, canonical)
		}
	}
	return nil
}

func (g *Guard) mountIdentity(required string) (string, error) {
	entries, err := g.mountInfo()
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrMountInfoUnavailable, err)
	}
	mountPoint, err := canonicalPath(required)
	if err != nil {
		return "", err
	}
	if !hasExactMount(entries, mountPoint, required) {
		return "", fmt.Errorf("%w: %q", ErrNotMounted, mountPoint)
	}
	effective, ok := effectiveMount(entries, mountPoint)
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrNotMounted, mountPoint)
	}
	if filepath.Clean(effective.Target) != mountPoint && filepath.Clean(effective.Target) != filepath.Clean(required) {
		return "", fmt.Errorf("%w: %q is served by nested mount %q", ErrMountIdentityMismatch, mountPoint, effective.Target)
	}
	effective.Target = mountPoint
	return effective.Identity(), nil
}

func (g *Guard) check(required, path string, media bool) error {
	if required == "" {
		return nil
	}
	if !filepath.IsAbs(required) {
		return fmt.Errorf("%w: mount point %q is not absolute", ErrPathOutsideMount, required)
	}
	if path == "" {
		return fmt.Errorf("%w: empty path", ErrPathOutsideMount)
	}
	canonical, err := canonicalPath(path)
	if err != nil {
		return err
	}
	mountPoint, err := canonicalPath(required)
	if err != nil {
		return err
	}
	entries, err := g.mountInfo()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrMountInfoUnavailable, err)
	}
	return g.checkMountEntries(required, canonical, mountPoint, media, entries)
}

func (g *Guard) checkMountEntries(required, canonical, mountPoint string, media bool, entries []MountEntry) error {
	if !within(mountPoint, canonical) {
		return fmt.Errorf("%w: %q is not inside %q", ErrPathOutsideMount, canonical, mountPoint)
	}
	if !hasExactMount(entries, mountPoint, required) {
		return fmt.Errorf("%w: %q", ErrNotMounted, mountPoint)
	}
	effective, ok := effectiveMount(entries, canonical)
	if !ok {
		return fmt.Errorf("%w: %q", ErrNotMounted, mountPoint)
	}
	if filepath.Clean(effective.Target) != mountPoint && filepath.Clean(effective.Target) != filepath.Clean(required) {
		return fmt.Errorf("%w: %q is served by nested mount %q", ErrMountIdentityMismatch, canonical, effective.Target)
	}
	effective.Target = mountPoint
	current := effective.Identity()
	currentParsed, err := parseIdentity(current)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrMountIdentityMismatch, err)
	}
	return g.verifyIdentity(media, mountPoint, current, currentParsed)
}

func (g *Guard) verifyIdentity(media bool, mountPoint, current string, currentParsed mountIdentity) error {
	g.mu.Lock()
	expected := g.expectedMediaIdentity
	if !media {
		expected = g.expectedDownloadsID
	}
	g.mu.Unlock()
	if expected == "" {
		return g.storeIdentity(media, mountPoint, current)
	}
	expectedParsed, err := parseIdentity(expected)
	if err != nil {
		return fmt.Errorf("%w: invalid stored identity", ErrMountIdentityMismatch)
	}
	if expectedParsed.Target != "" && filepath.Clean(expectedParsed.Target) != mountPoint {
		// Mandatory mountpoint was reconfigured: establish a baseline for the new path.
		return g.storeIdentity(media, mountPoint, current)
	}
	expectedParsed.Target = mountPoint
	if expectedParsed != currentParsed {
		return fmt.Errorf("%w: expected %s, got %s", ErrMountIdentityMismatch, expected, current)
	}
	return nil
}

/*
 * Идентичность публикуется в памяти только после успешной записи через saver.
 * При ошибке сохранения прежнее пустое/старое значение остаётся активным,
 * поэтому следующая проверка снова попытается сохранить новую идентичность
 * и опасные операции остаются заблокированными до подтверждения записи.
 * saveMu сериализует конкурентную инициализацию медиатеки и загрузок, чтобы
 * saver не перезаписал одну идентичность устаревшей копией второй.
 */
func (g *Guard) storeIdentity(media bool, mountPoint, identity string) error {
	_ = mountPoint
	g.saveMu.Lock()
	defer g.saveMu.Unlock()
	g.mu.Lock()
	mediaID := g.expectedMediaIdentity
	downloadsID := g.expectedDownloadsID
	saver := g.identitySaver
	g.mu.Unlock()
	if media {
		mediaID = identity
	} else {
		downloadsID = identity
	}
	if saver != nil {
		if err := saver(mediaID, downloadsID); err != nil {
			return fmt.Errorf("persist mount identity: %w", err)
		}
	}
	g.mu.Lock()
	if media {
		g.expectedMediaIdentity = identity
	} else {
		g.expectedDownloadsID = identity
	}
	g.mu.Unlock()
	return nil
}

func hasExactMount(entries []MountEntry, mountPoint, required string) bool {
	for _, entry := range entries {
		target, err := canonicalPath(entry.Target)
		if err != nil {
			target = filepath.Clean(entry.Target)
		}
		if target == mountPoint || filepath.Clean(entry.Target) == filepath.Clean(required) {
			return true
		}
	}
	return false
}

func effectiveMount(entries []MountEntry, path string) (MountEntry, bool) {
	path = filepath.Clean(path)
	var best MountEntry
	bestLength := -1
	found := false
	for _, entry := range entries {
		target, err := canonicalPath(entry.Target)
		if err != nil {
			target = filepath.Clean(entry.Target)
		}
		if target == "" || !within(target, path) {
			continue
		}
		if len(target) > bestLength || (len(target) == bestLength && entry.ID > best.ID) {
			entry.Target = target
			best = entry
			bestLength = len(target)
			found = true
		}
	}
	return best, found
}

func canonicalPath(path string) (string, error) {
	path = filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return path, nil
	}
	return filepath.Join(parent, filepath.Base(path)), nil
}

func within(mount, path string) bool {
	rel, err := filepath.Rel(mount, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
