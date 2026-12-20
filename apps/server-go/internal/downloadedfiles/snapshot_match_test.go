package downloadedfiles

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestSnapshotFetchedOncePerScanAndStateNotPerFile(t *testing.T) {
	source := &fakeSource{}
	env := newTestEnv(t, source, nil)
	for index := 0; index < 6; index++ {
		env.writeFile(t, fmt.Sprintf("Dir/file-%d.mkv", index), "video")
	}
	source.set(healthySnapshot(), nil)
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	if source.callCount() != 1 {
		t.Fatalf("scan made %d RPC snapshots instead of one", source.callCount())
	}
	before := source.callCount()
	state, err := env.svc.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Files) != 6 {
		t.Fatalf("files in state: %d", len(state.Files))
	}
	if source.callCount() != before+1 {
		t.Fatalf("state API made %d extra snapshot calls", source.callCount()-before)
	}
}

func TestSnapshotMatchingIndexUsesPathHardlinkAndRejectsSymlink(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "downloads")
	for _, relative := range []string{"Film/movie.mkv", "Alias/movie.mkv", "Link"} {
		target := filepath.Join(root, filepath.FromSlash(relative))
		if relative == "Link" {
			if err := os.MkdirAll(target, 0755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			t.Fatal(err)
		}
		if relative == "Film/movie.mkv" {
			if err := os.WriteFile(target, []byte("video"), 0644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Link(filepath.Join(root, "Film", "movie.mkv"), filepath.Join(root, "Alias", "movie.mkv")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "Film", "movie.mkv"), filepath.Join(root, "Link", "movie.mkv")); err != nil {
		t.Fatal(err)
	}
	walked, err := walkDownloads(context.Background(), root, walkOptions{})
	if err != nil {
		t.Fatal(err)
	}
	hashPath := testHash(501)
	hashAlias := testHash(502)
	hashSymlink := testHash(503)
	snapshot := healthySnapshot(
		testTorrent(hashPath, "Path", root, 0, testFile(0, "Film/movie.mkv", 5, 5)),
		testTorrent(hashAlias, "Alias", root, 0, testFile(1, "Alias/movie.mkv", 5, 5)),
		testTorrent(hashSymlink, "Symlink", root, 0, testFile(2, "Link/movie.mkv", 5, 5)),
	)
	matched := matchSnapshotFiles(root, walked.files, snapshot, true)
	byPath := make(map[string]ScannedFile)
	for _, file := range matched {
		byPath[file.RelativePath] = file
	}
	film, ok := byPath["Film/movie.mkv"]
	if !ok {
		t.Fatalf("Film file missing from matched result: %+v", matched)
	}
	filmLinks := make(map[string]LinkObservation)
	for _, link := range film.Links {
		filmLinks[link.InfoHash] = link
	}
	if link, ok := filmLinks[hashPath]; !ok || link.LinkKind != "path" {
		t.Fatalf("path match missing: %+v", film.Links)
	}
	if link, ok := filmLinks[hashAlias]; !ok || link.LinkKind != "hardlink" {
		t.Fatalf("hardlink match missing: %+v", film.Links)
	}
	if _, found := filmLinks[hashSymlink]; found {
		t.Fatalf("symlink candidate was matched: %+v", film.Links)
	}
	alias, ok := byPath["Alias/movie.mkv"]
	if !ok {
		t.Fatalf("Alias file missing from matched result: %+v", matched)
	}
	aliasLinks := make(map[string]LinkObservation)
	for _, link := range alias.Links {
		aliasLinks[link.InfoHash] = link
	}
	if link, ok := aliasLinks[hashAlias]; !ok || link.LinkKind != "path" {
		t.Fatalf("alias path match missing: %+v", alias.Links)
	}
	if link, ok := aliasLinks[hashPath]; !ok || link.LinkKind != "hardlink" {
		t.Fatalf("alias hardlink match missing: %+v", alias.Links)
	}
	if _, found := aliasLinks[hashSymlink]; found {
		t.Fatalf("symlink candidate matched alias file: %+v", alias.Links)
	}
}
