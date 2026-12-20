//go:build !linux && !darwin

package downloadedfiles

import (
	"errors"
	"strings"
	"testing"
)

func TestScanUnsupportedOnOtherPlatformsLeavesIndexUnchanged(t *testing.T) {
	env := newTestEnv(t, &fakeSource{}, nil)
	env.writeFile(t, "Manual/movie.mkv", "video")
	if err := env.svc.WaitForScan("manual"); !errors.Is(err, errScanUnsupported) {
		t.Fatalf("expected unsupported platform error, got %v", err)
	}
	if fileCount(t, env.db) != 0 {
		t.Fatalf("unsupported scan changed index: %d files", fileCount(t, env.db))
	}
	_, status, _, _, _, _, errorCount, message := latestScan(t, env.db)
	if status != "failed" || errorCount != 1 || !message.Valid ||
		!strings.Contains(message.String, "не поддерживается") {
		t.Fatalf("unsupported scan state: status=%q errors=%d message=%v", status, errorCount, message)
	}
	var code string
	if err := env.db.QueryRow(`SELECT code FROM download_scan_errors
		WHERE scan_id = (SELECT max(id) FROM download_scans) ORDER BY id DESC LIMIT 1`).Scan(&code); err != nil {
		t.Fatal(err)
	}
	if code != "DOWNLOADS_SCAN_UNSUPPORTED" {
		t.Fatalf("unsupported scan code: %q", code)
	}
}
