package downloads

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"testing"
)

func TestPreviewMultiFileTorrent(t *testing.T) {
	info := "d5:filesld6:lengthi12e4:pathl8:film.mkveed6:lengthi3e4:pathl10:readme.txteee4:name6:Bundlee"
	preview, err := ParseTorrent([]byte("d4:info" + info + "e"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha1.Sum([]byte(info))
	if preview.Hash != hex.EncodeToString(sum[:]) || preview.Name != "Bundle" || preview.Total != 15 ||
		len(preview.Files) != 2 || preview.Suggested == nil || *preview.Suggested != 0 ||
		!preview.Files[0].Video || preview.Files[1].Video || preview.Files[0].Name != "film.mkv" {
		t.Fatalf("unexpected preview: %+v", preview)
	}
}
func TestRejectMalformedTorrentMetainfo(t *testing.T) {
	for _, raw := range []string{"", "d4:info", "d4:infod4:name1:x6:lengthi-1eee", "d4:infod4:name1:x6:lengthi01eee"} {
		_, err := ParseTorrent([]byte(raw))
		var public *Error
		if !errors.As(err, &public) || public.Code != "TORRENT_FILE_INVALID" {
			t.Errorf("malformed torrent %q: %v", raw, err)
		}
	}
}
