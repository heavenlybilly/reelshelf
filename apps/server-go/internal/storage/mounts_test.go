package storage

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestGuardRequiresConfiguredMount(t *testing.T) {
	root := t.TempDir()
	downloads := filepath.Join(root, "downloads")
	media := filepath.Join(root, "media")
	active := []MountEntry{{Target: root}}
	guard := NewWithMountInfo(root, root, func() ([]MountEntry, error) {
		return active, nil
	})
	if err := guard.CheckDownloads(downloads); err != nil {
		t.Fatalf("active mount rejected: %v", err)
	}
	if err := guard.CheckMedia(media); err != nil {
		t.Fatalf("active media mount rejected: %v", err)
	}
	active = nil
	if err := guard.CheckMedia(media); !errors.Is(err, ErrNotMounted) {
		t.Fatalf("missing mount not detected: %v", err)
	}
	active = []MountEntry{{Target: root}}
	if err := guard.CheckMedia(filepath.Join(t.TempDir(), "outside")); !errors.Is(err, ErrPathOutsideMount) {
		t.Fatalf("path outside mount not detected: %v", err)
	}
}

func TestGuardAllowsLocalDirectoriesWhenMountNotConfigured(t *testing.T) {
	root := t.TempDir()
	guard := NewWithMountInfo("", "none", func() ([]MountEntry, error) {
		return nil, errors.New("must not be called")
	})
	if err := guard.CheckMedia(root); err != nil {
		t.Fatalf("local media rejected: %v", err)
	}
	if err := guard.CheckDownloads(root); err != nil {
		t.Fatalf("local downloads rejected: %v", err)
	}
}

func TestGuardDetectsDifferentDiskAtSameMountPoint(t *testing.T) {
	root := t.TempDir()
	media := filepath.Join(root, "media")
	correct := []MountEntry{{ID: 10, Target: root, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"}}
	var entries = correct
	guard := NewWithIdentity(root, "", "", "", func() ([]MountEntry, error) { return entries, nil })
	var saved string
	guard.SetIdentitySaver(func(mediaIdentity, _ string) error {
		saved = mediaIdentity
		return nil
	})
	if err := guard.CheckMedia(media); err != nil {
		t.Fatalf("correct disk rejected: %v", err)
	}
	if saved == "" || guard.MediaIdentity() == "" {
		t.Fatal("mount identity was not persisted")
	}
	// Штатное перемонтирование меняет mount ID, но не идентичность диска.
	entries = []MountEntry{{ID: 99, Target: root, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"}}
	if err := guard.CheckMedia(media); err != nil {
		t.Fatalf("remounted correct disk rejected: %v", err)
	}
	// Другой диск в той же точке монтирования должен блокироваться.
	wrong := []MountEntry{{ID: 12, Target: root, Device: "8:17", Root: "/", FSType: "ext4", Source: "/dev/sdb1"}}
	entries = wrong
	if err := guard.CheckMedia(media); !errors.Is(err, ErrMountIdentityMismatch) {
		t.Fatalf("different disk was accepted: %v", err)
	}
	// Идентичность сохраняется между перезапусками.
	restarted := NewWithIdentity(root, "", saved, "", func() ([]MountEntry, error) { return entries, nil })
	if err := restarted.CheckMedia(media); !errors.Is(err, ErrMountIdentityMismatch) {
		t.Fatalf("restarted guard accepted different disk: %v", err)
	}
	entries = []MountEntry{{ID: 200, Target: root, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"}}
	if err := restarted.CheckMedia(media); err != nil {
		t.Fatalf("restarted guard did not recover correct disk: %v", err)
	}
}

func TestGuardRejectsNestedMountInsideExpectedStorage(t *testing.T) {
	root := t.TempDir()
	media := filepath.Join(root, "media")
	if err := os.MkdirAll(media, 0755); err != nil {
		t.Fatal(err)
	}
	entries := []MountEntry{
		{ID: 10, Target: root, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"},
		{ID: 11, Target: media, Device: "8:17", Root: "/", FSType: "ext4", Source: "/dev/sdb1"},
	}
	guard := NewWithIdentity(root, "", "", "", func() ([]MountEntry, error) { return entries, nil })
	if err := guard.CheckMedia(media); !errors.Is(err, ErrMountIdentityMismatch) {
		t.Fatalf("nested separate volume was accepted: %v", err)
	}
	if err := guard.CheckMedia(root); err != nil {
		t.Fatalf("expected parent storage itself rejected: %v", err)
	}
}

func TestGuardRejectsStorageChangesBetweenTreeChecks(t *testing.T) {
	root := t.TempDir()
	correct := MountEntry{ID: 10, Target: root, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"}
	foreign := MountEntry{ID: 11, Target: root, Device: "8:17", Root: "/", FSType: "ext4", Source: "/dev/sdb1"}
	for _, test := range []struct {
		name    string
		entries []MountEntry
		want    error
	}{
		{name: "lost mount", want: ErrNotMounted},
		{name: "replaced mount", entries: []MountEntry{foreign}, want: ErrMountIdentityMismatch},
		{name: "unchanged mount", entries: []MountEntry{correct}},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			guard := NewWithMountInfo(root, "", func() ([]MountEntry, error) {
				calls++
				if calls == 1 {
					return []MountEntry{correct}, nil
				}
				return test.entries, nil
			})
			if err := guard.CheckMediaTree(root); !errors.Is(err, test.want) {
				t.Fatalf("expected %v, got %v", test.want, err)
			}
		})
	}
}

func TestIdentitySaveFailureKeepsBaselineUnpublishedAndRetries(t *testing.T) {
	root := t.TempDir()
	media := filepath.Join(root, "media")
	entries := []MountEntry{{ID: 10, Target: root, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"}}
	guard := NewWithIdentity(root, "", "", "", func() ([]MountEntry, error) { return entries, nil })
	attempts := 0
	fail := true
	var saved string
	guard.SetIdentitySaver(func(mediaIdentity, _ string) error {
		attempts++
		if fail {
			return errors.New("sqlite unavailable")
		}
		saved = mediaIdentity
		return nil
	})
	if err := guard.CheckMedia(media); err == nil {
		t.Fatal("operation allowed despite identity persistence failure")
	}
	if guard.MediaIdentity() != "" || saved != "" {
		t.Fatal("failed identity write was published in memory")
	}
	if err := guard.CheckMedia(media); err == nil || attempts != 2 {
		t.Fatalf("second check did not retry saving: attempts=%d err=%v", attempts, err)
	}
	if guard.MediaIdentity() != "" {
		t.Fatal("identity published after second failed save")
	}
	fail = false
	if err := guard.CheckMedia(media); err != nil {
		t.Fatalf("check failed after saver recovery: %v", err)
	}
	if attempts != 3 || saved == "" || guard.MediaIdentity() != saved {
		t.Fatalf("identity not published after successful save: attempts=%d saved=%q memory=%q", attempts, saved, guard.MediaIdentity())
	}
}

func TestConcurrentIdentityInitializationPreservesBothSaves(t *testing.T) {
	root := t.TempDir()
	media := filepath.Join(root, "media")
	downloads := filepath.Join(root, "downloads")
	entries := []MountEntry{
		{ID: 10, Target: root, Device: "8:1", Root: "/", FSType: "ext4", Source: "/dev/sda1"},
	}
	guard := NewWithIdentity(root, root, "", "", func() ([]MountEntry, error) { return entries, nil })
	var mu sync.Mutex
	var mediaSaved, downloadsSaved string
	guard.SetIdentitySaver(func(mediaIdentity, downloadsIdentity string) error {
		mu.Lock()
		mediaSaved, downloadsSaved = mediaIdentity, downloadsIdentity
		mu.Unlock()
		return nil
	})
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		errs <- guard.CheckMedia(media)
	}()
	go func() {
		defer wg.Done()
		errs <- guard.CheckDownloads(downloads)
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent identity check: %v", err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if mediaSaved == "" || downloadsSaved == "" || guard.MediaIdentity() == "" || guard.DownloadsIdentity() == "" {
		t.Fatalf("concurrent identities lost: saved media=%q downloads=%q memory media=%q downloads=%q",
			mediaSaved, downloadsSaved, guard.MediaIdentity(), guard.DownloadsIdentity())
	}
}
