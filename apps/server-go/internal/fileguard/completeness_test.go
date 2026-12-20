package fileguard

import (
	"testing"

	"reelshelf/server/internal/downloads"
)

func TestTorrentCompletenessRequiresConfirmation(t *testing.T) {
	complete := downloads.SafetyTorrentFile{Size: 100, Downloaded: 100, Progress: 1, Wanted: true, WantedKnown: true}
	partial := downloads.SafetyTorrentFile{Size: 100, Downloaded: 99, Progress: 0.99, Wanted: true, WantedKnown: true}
	unknownSelection := downloads.SafetyTorrentFile{Size: 100, Downloaded: 100, Progress: 1}
	unwanted := downloads.SafetyTorrentFile{Size: 100, Downloaded: 100, Progress: 1, Wanted: false, WantedKnown: true}
	torrent := downloads.SafetyTorrent{Hash: "abc", Status: 6, Files: []downloads.SafetyTorrentFile{complete, partial}}

	if got := FileCompleteness(torrent, complete); got != CompletenessConfirmedComplete {
		t.Fatalf("complete file: %q", got)
	}
	if got := FileCompleteness(torrent, partial); got != CompletenessKnownPartial {
		t.Fatalf("partial file: %q", got)
	}
	if got := FileCompleteness(torrent, unknownSelection); got != CompletenessUnverified {
		t.Fatalf("unknown selection: %q", got)
	}
	if got := FileCompleteness(torrent, unwanted); got != CompletenessUnverified {
		t.Fatalf("unwanted file: %q", got)
	}
	if got := FileCompleteness(downloads.SafetyTorrent{Status: 2}, complete); got != CompletenessUnverified {
		t.Fatalf("checking torrent: %q", got)
	}
	if got := FileCompleteness(downloads.SafetyTorrent{Status: 6, ErrorString: "tracker error"}, complete); got != CompletenessUnverified {
		t.Fatalf("error torrent: %q", got)
	}
	if got := FileCompleteness(torrent, downloads.SafetyTorrentFile{Size: 0, Wanted: true, WantedKnown: true}); got != CompletenessUnverified {
		t.Fatalf("zero-size file: %q", got)
	}

	if got := TorrentCompleteness(torrent); got != CompletenessKnownPartial {
		t.Fatalf("torrent with partial file: %q", got)
	}
	allComplete := downloads.SafetyTorrent{Status: 6, Files: []downloads.SafetyTorrentFile{complete, complete}}
	if got := TorrentCompleteness(allComplete); got != CompletenessConfirmedComplete {
		t.Fatalf("complete torrent: %q", got)
	}
	allComplete.LeftUntilDoneBytes = 1
	if got := TorrentCompleteness(allComplete); got != CompletenessKnownPartial {
		t.Fatalf("torrent with bytes left: %q", got)
	}
	if got := TorrentCompleteness(downloads.SafetyTorrent{Status: 6, Files: []downloads.SafetyTorrentFile{unknownSelection}}); got != CompletenessUnverified {
		t.Fatalf("torrent with unknown selection: %q", got)
	}
	if got := TorrentCompleteness(downloads.SafetyTorrent{Status: 6, Files: []downloads.SafetyTorrentFile{unwanted}}); got != CompletenessUnverified {
		t.Fatalf("torrent without wanted files: %q", got)
	}
	if got := TorrentCompleteness(downloads.SafetyTorrent{Status: 6}); got != CompletenessUnverified {
		t.Fatalf("empty torrent: %q", got)
	}
	for _, unknown := range []downloads.SafetyTorrent{
		{Status: 99, State: "unknown", Files: []downloads.SafetyTorrentFile{complete}},
		{Status: 6, State: "unknown", Files: []downloads.SafetyTorrentFile{complete}},
	} {
		if got := FileCompleteness(unknown, complete); got != CompletenessUnverified {
			t.Fatalf("unknown technical state confirmed file: %+v -> %q", unknown, got)
		}
		if got := TorrentCompleteness(unknown); got != CompletenessUnverified {
			t.Fatalf("unknown technical state confirmed torrent: %+v -> %q", unknown, got)
		}
	}
}
