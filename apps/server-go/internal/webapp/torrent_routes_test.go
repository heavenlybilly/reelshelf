package webapp

import (
	"fmt"
	"net/http"
	"testing"
)

func TestStage7ATorrentConfigurationState(t *testing.T) {
	for _, configured := range []bool{false, true} {
		t.Run(fmt.Sprint(configured), func(t *testing.T) {
			var app *settingsTestApp
			if configured {
				app, _ = newDownloadsOperationApp(t)
			} else {
				app = newSettingsTestApp(t, nil)
			}
			app.downloadedRequest(t, http.MethodGet, "/api/torrents", "", false, false, http.StatusUnauthorized)
			result := app.downloadedRequest(t, http.MethodGet, "/api/torrents", "", true, false, http.StatusOK)
			if result["configured"] != configured || len(result["tasks"].([]any)) != 0 {
				t.Fatalf("torrent state: %v", result)
			}
		})
	}
}
