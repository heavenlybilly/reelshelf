package webapp

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/fileguard"
	"reelshelf/server/internal/oplock"
	"reelshelf/server/internal/torrents"
)

type taskRPC struct {
	remote                 *downloads.SafetyTorrent
	hash                   string
	removed                bool
	loseResponse           bool
	loseAdd                bool
	failAdd                bool
	files                  []downloads.SafetyTorrentFile
	stopDelay, removeDelay int
	stopReads, removeReads int
	stopCalls, removeCalls int
	replaceOnStop          bool
}

func (r *taskRPC) ReadSafetySnapshot(context.Context) (downloads.SafetySnapshot, error) {
	if r.stopReads > 0 {
		r.stopReads--
		if r.stopReads == 0 && r.remote != nil {
			r.remote.Status = 0
		}
	}
	if r.removeReads > 0 {
		r.removeReads--
		if r.removeReads == 0 {
			r.remote = nil
			r.removed = true
		}
	}
	s := downloads.SafetySnapshot{IncompleteDirKnown: true}
	if r.remote != nil {
		s.Torrents = []downloads.SafetyTorrent{*r.remote}
	}
	return s, nil
}
func (r *taskRPC) ReadSafetyTorrents(ctx context.Context) ([]downloads.SafetyTorrent, error) {
	s, err := r.ReadSafetySnapshot(ctx)
	return s.Torrents, err
}
func (r *taskRPC) AddTaskPaused(_ context.Context, dir string, _ []byte) error {
	if r.failAdd {
		return context.DeadlineExceeded
	}
	r.remote = &downloads.SafetyTorrent{RPCID: 1, Hash: r.hash, DownloadDir: dir, AddedAt: 123, Files: []downloads.SafetyTorrentFile{{Name: "film.mkv", Size: 4, Index: 0, WantedKnown: true}}, Status: 0}
	if len(r.files) > 0 {
		r.remote.Files = slices.Clone(r.files)
	}
	if r.loseAdd {
		r.loseAdd = false
		return context.DeadlineExceeded
	}
	return nil
}
func (r *taskRPC) ConfigureTask(_ context.Context, id int64, label string, wanted, _ []int) error {
	if id != r.remote.RPCID {
		panic("wrong RPC instance")
	}
	r.remote.Labels = []string{label}
	for i := range r.remote.Files {
		r.remote.Files[i].WantedKnown = true
		r.remote.Files[i].Wanted = slices.Contains(wanted, i)
	}
	return nil
}
func (r *taskRPC) ActionTask(_ context.Context, id int64, action string) error {
	if id != r.remote.RPCID {
		panic("wrong RPC instance")
	}
	switch action {
	case "start":
		r.remote.Status = 4
	case "stop":
		r.stopCalls++
		if r.replaceOnStop {
			r.remote.RPCID++
		}
		if r.stopDelay > 0 {
			r.stopReads = r.stopDelay
		} else {
			r.remote.Status = 0
		}
	case "remove":
		r.removeCalls++
		if r.removeDelay > 0 {
			r.removeReads = r.removeDelay
		} else {
			r.remote = nil
			r.removed = true
		}
		if r.loseResponse {
			return context.DeadlineExceeded
		}
	}
	return nil
}

func TestStage4TorrentReleaseAndDelete(t *testing.T) {
	for _, mode := range []string{"keep_files", "delete_files"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			db, err := OpenDatabase(filepath.Join(t.TempDir(), "db.sqlite"), "../../migrations")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			root := t.TempDir()
			if _, err = db.Exec(`UPDATE app_settings SET downloads_path=? WHERE id=1`, root); err != nil {
				t.Fatal(err)
			}
			data := []byte("d4:infod6:lengthi4e4:name8:film.mkvee")
			preview, err := downloads.ParseTorrent(data)
			if err != nil {
				t.Fatal(err)
			}
			rpc := &taskRPC{hash: preview.Hash}
			s := &torrents.Service{DB: db, RPC: rpc, Gate: oplock.New()}
			task, err := s.Add(ctx, torrents.AddInput{Hash: preview.Hash, Comment: "movie", Selected: []int{0}, Torrent: data})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(task.Directory, "film.mkv")
			if err = os.WriteFile(path, []byte("film"), 0600); err != nil {
				t.Fatal(err)
			}
			rpc.remote.Files[0].Downloaded = 4
			rpc.remote.Files[0].Progress = 1
			rpc.remote.Status = 0
			p, err := s.Preview(ctx, task.ID)
			if err != nil {
				t.Fatal(err)
			}
			rpc.loseResponse = true
			if err = s.Remove(ctx, task.ID, task.Revision, mode, p.Token); err == nil {
				t.Fatal("expected lost response")
			}
			tasks, err := s.List()
			if err != nil || len(tasks) != 1 {
				t.Fatalf("pending task: %v %v", tasks, err)
			}
			if err = s.Remove(ctx, task.ID, tasks[0].Revision, mode, p.Token); err != nil {
				t.Fatal(err)
			}
			if !rpc.removed {
				t.Fatal("not removed")
			}
			_, err = os.Stat(path)
			if mode == "keep_files" {
				if err != nil {
					t.Fatal(err)
				}
				var comment, state string
				if err = db.QueryRow(`SELECT download_comment,completeness_state FROM downloaded_files`).Scan(&comment, &state); err != nil || comment != "movie" || state != "confirmed_complete" {
					t.Fatalf("provenance %q %q %v", comment, state, err)
				}
				relative, err := filepath.Rel(root, path)
				if err != nil {
					t.Fatal(err)
				}
				usage, err := fileguard.InspectFileUsage(ctx, db, rpc, fileguard.Roots{Downloads: root}, fileguard.Target{Root: fileguard.RootDownloads, RelativePath: relative})
				if err != nil || !usage.Free() {
					t.Fatalf("released file usage: %+v %v", usage, err)
				}
				var links int
				if err = db.QueryRow(`SELECT count(*) FROM torrent_file_links WHERE task_id=?`, task.ID).Scan(&links); err != nil || links != 1 {
					t.Fatalf("historical links=%d %v", links, err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatalf("expected removed file: %v", err)
			}
			var movies int
			if err = db.QueryRow(`SELECT count(*) FROM movies`).Scan(&movies); err != nil || movies != 0 {
				t.Fatalf("movies %d %v", movies, err)
			}
		})
	}
}

func TestStage4DeleteRejectsForeignFilesAndHardlinks(t *testing.T) {
	ctx := context.Background()
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "db.sqlite"), "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := t.TempDir()
	if _, err = db.Exec(`UPDATE app_settings SET downloads_path=? WHERE id=1`, root); err != nil {
		t.Fatal(err)
	}
	data := []byte("d4:infod6:lengthi4e4:name8:film.mkvee")
	preview, err := downloads.ParseTorrent(data)
	if err != nil {
		t.Fatal(err)
	}
	rpc := &taskRPC{hash: preview.Hash}
	s := &torrents.Service{DB: db, RPC: rpc, Gate: oplock.New()}
	task, err := s.Add(ctx, torrents.AddInput{Hash: preview.Hash, Selected: []int{0}, Torrent: data})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(task.Directory, "film.mkv.part")
	if err = os.WriteFile(path, []byte("fi"), 0600); err != nil {
		t.Fatal(err)
	}
	rpc.remote.Status = 0
	foreign := filepath.Join(task.Directory, "foreign.txt")
	if err = os.WriteFile(foreign, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Preview(ctx, task.ID); err == nil {
		t.Fatal("foreign file allowed")
	}
	if err = os.Remove(foreign); err != nil {
		t.Fatal(err)
	}
	hardlink := filepath.Join(root, "outside.mkv")
	if err = os.Link(path, hardlink); err != nil {
		t.Fatal(err)
	}
	p, err := s.Preview(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Remove(ctx, task.ID, task.Revision, "delete_files", p.Token); err == nil {
		t.Fatal("hardlink removal allowed")
	}
	if rpc.removed {
		t.Fatal("torrent removed despite conflict")
	}
	if _, err = os.Stat(hardlink); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(hardlink); err != nil {
		t.Fatal(err)
	}
	p, err = s.Preview(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.Remove(ctx, task.ID, task.Revision, "delete_files", p.Token); err == nil {
		t.Fatal("stale preview accepted")
	}
	if rpc.removed {
		t.Fatal("torrent removed despite stale preview")
	}
	p, err = s.Preview(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Remove(ctx, task.ID, task.Revision, "delete_files", p.Token); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(task.Directory); !os.IsNotExist(err) {
		t.Fatalf("directory not deleted: %v", err)
	}
}

func TestStage4AutomaticRemovalOnlyAfterComplete(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "db.sqlite"), "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := t.TempDir()
	if _, err = db.Exec(`UPDATE app_settings SET downloads_path=? WHERE id=1`, root); err != nil {
		t.Fatal(err)
	}
	data := []byte("d4:infod6:lengthi4e4:name8:film.mkvee")
	preview, err := downloads.ParseTorrent(data)
	if err != nil {
		t.Fatal(err)
	}
	rpc := &taskRPC{hash: preview.Hash}
	s := &torrents.Service{DB: db, RPC: rpc, Gate: oplock.New()}
	task, err := s.Add(ctx, torrents.AddInput{Hash: preview.Hash, Auto: true, Selected: []int{0}, Torrent: data})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(task.Directory, "film.mkv")
	if err = os.WriteFile(path, []byte("film"), 0600); err != nil {
		t.Fatal(err)
	}
	rpc.remote.Files[0].Downloaded = 4
	rpc.remote.Files[0].Progress = 1
	rpc.remote.Status = 6
	s.Scan = func() error { cancel(); return nil }
	done := make(chan struct{})
	go func() { defer close(done); s.Watch(ctx) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		cancel()
		<-done
		t.Fatal("automatic removal did not finish")
	}
	if !rpc.removed {
		t.Fatal("completed task still present")
	}
	if _, err = os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestStage4PendingAddRecovery(t *testing.T) {
	for _, cancelPending := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelPending), func(t *testing.T) {
			ctx := context.Background()
			db, err := OpenDatabase(filepath.Join(t.TempDir(), "db.sqlite"), "../../migrations")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			root := t.TempDir()
			if _, err = db.Exec(`UPDATE app_settings SET downloads_path=? WHERE id=1`, root); err != nil {
				t.Fatal(err)
			}
			data := []byte("d4:infod6:lengthi4e4:name8:film.mkvee")
			preview, err := downloads.ParseTorrent(data)
			if err != nil {
				t.Fatal(err)
			}
			rpc := &taskRPC{hash: preview.Hash, loseAdd: !cancelPending, failAdd: cancelPending}
			s := &torrents.Service{DB: db, RPC: rpc, Gate: oplock.New()}
			input := torrents.AddInput{Hash: preview.Hash, Selected: []int{0}, Torrent: data}
			task, err := s.Add(ctx, input)
			if err == nil || task.ID == 0 {
				t.Fatalf("expected persisted intent: %+v %v", task, err)
			}
			if cancelPending {
				p, err := s.Preview(ctx, task.ID)
				if err != nil {
					t.Fatal(err)
				}
				if err = s.Remove(ctx, task.ID, task.Revision, "delete_files", p.Token); err != nil {
					t.Fatal(err)
				}
				if _, err = os.Stat(task.Directory); !os.IsNotExist(err) {
					t.Fatalf("reservation retained: %v", err)
				}
			} else {
				result, err := s.Add(ctx, input)
				if err != nil {
					t.Fatal(err)
				}
				if result.ID != task.ID || result.Operation != "active" {
					t.Fatalf("duplicate or incomplete retry: %+v", result)
				}
			}
		})
	}
}

func TestStage4MultipleFiles(t *testing.T) {
	ctx := context.Background()
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "db.sqlite"), "../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := t.TempDir()
	if _, err = db.Exec(`UPDATE app_settings SET downloads_path=? WHERE id=1`, root); err != nil {
		t.Fatal(err)
	}
	data := []byte("d4:infod5:filesld6:lengthi4e4:pathl5:a.mkveed6:lengthi5e4:pathl5:b.mkveed6:lengthi3e4:pathl5:c.txteee4:name4:packee")
	preview, err := downloads.ParseTorrent(data)
	if err != nil {
		t.Fatal(err)
	}
	rpc := &taskRPC{hash: preview.Hash, files: []downloads.SafetyTorrentFile{{Index: 0, Name: "pack/a.mkv", Size: 4}, {Index: 1, Name: "pack/b.mkv", Size: 5}, {Index: 2, Name: "pack/c.txt", Size: 3}}}
	gate := oplock.New()
	s := &torrents.Service{DB: db, RPC: rpc, Gate: gate}
	input := torrents.AddInput{Hash: preview.Hash, Selected: []int{0, 0}, Torrent: data}
	if _, err = s.Add(ctx, input); err == nil {
		t.Fatal("duplicate selection accepted")
	}
	input.Selected = []int{0, 1}
	task, err := s.Add(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if task.TotalBytes != 9 || !rpc.remote.Files[0].Wanted || !rpc.remote.Files[1].Wanted || rpc.remote.Files[2].Wanted {
		t.Fatalf("wrong selection %+v %+v", task, rpc.remote.Files)
	}

}

func TestStage8CRemovalWaitsForRPCConfirmation(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprint(changed), func(t *testing.T) {
			ctx := context.Background()
			db, err := OpenDatabase(filepath.Join(t.TempDir(), "db.sqlite"), "../../migrations")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			root := t.TempDir()
			if _, err = db.Exec(`UPDATE app_settings SET downloads_path=? WHERE id=1`, root); err != nil {
				t.Fatal(err)
			}
			data := []byte("d4:infod6:lengthi4e4:name8:film.mkvee")
			preview, err := downloads.ParseTorrent(data)
			if err != nil {
				t.Fatal(err)
			}
			rpc := &taskRPC{hash: preview.Hash, stopDelay: 3, removeDelay: 3, replaceOnStop: changed}
			svc := &torrents.Service{DB: db, RPC: rpc, Gate: oplock.New()}
			task, err := svc.Add(ctx, torrents.AddInput{Hash: preview.Hash, Selected: []int{0}, Torrent: data})
			if err != nil {
				t.Fatal(err)
			}
			source := filepath.Join(task.Directory, "film.mkv")
			if err = os.WriteFile(source, []byte("film"), 0644); err != nil {
				t.Fatal(err)
			}
			rpc.remote.Files[0].Downloaded = 4
			rpc.remote.Files[0].Progress = 1
			rpc.remote.Status = 6
			confirmation, err := svc.Preview(ctx, task.ID)
			if err != nil {
				t.Fatal(err)
			}
			err = svc.Remove(ctx, task.ID, task.Revision, "keep_files", confirmation.Token)
			if changed {
				if err == nil || rpc.stopCalls != 1 || rpc.removeCalls != 0 || rpc.removed {
					t.Fatalf("changed RPC instance advanced removal: %v", err)
				}
				if content, readErr := os.ReadFile(source); readErr != nil || string(content) != "film" {
					t.Fatalf("changed instance modified source: %q %v", content, readErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if rpc.stopCalls != 1 || rpc.removeCalls != 1 || !rpc.removed {
				t.Fatalf("unexpected mutation calls: stop=%d remove=%d removed=%t", rpc.stopCalls, rpc.removeCalls, rpc.removed)
			}
			if content, err := os.ReadFile(source); err != nil || string(content) != "film" {
				t.Fatalf("released file changed: %q %v", content, err)
			}
		})
	}
}
