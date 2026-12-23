package downloadedfiles

import (
	"context"
	"sync"
	"testing"
	"time"

	"reelshelf/server/internal/downloads"
)

// Only the first RPC snapshot waits. A concurrent scan must still be able
// to finish while the page is performing its external safety checks.
type delayedPageSource struct {
	*fakeSource
	once    sync.Once
	entered chan struct{}
	release chan struct{}
}

func (s *delayedPageSource) ReadSafetySnapshot(ctx context.Context) (downloads.SafetySnapshot, error) {
	wait := false
	s.once.Do(func() { wait = true; close(s.entered) })
	if wait {
		select {
		case <-s.release:
		case <-ctx.Done():
			return downloads.SafetySnapshot{}, ctx.Err()
		}
	}
	return s.fakeSource.ReadSafetySnapshot(ctx)
}

func (s *delayedPageSource) ReadSafetyTorrents(ctx context.Context) ([]downloads.SafetyTorrent, error) {
	snapshot, err := s.ReadSafetySnapshot(ctx)
	return snapshot.Torrents, err
}

func TestStatePageKeepsScanAndPaginationInOneSnapshot(t *testing.T) {
	base := &fakeSource{}
	env := newTestEnv(t, base, nil)
	env.writeFile(t, "first.mkv", "first")
	if err := env.svc.WaitForScan("manual"); err != nil {
		t.Fatal(err)
	}
	initial, err := env.svc.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if initial.Scan == nil || initial.Scan.Status != "completed" || initial.Total != 1 {
		t.Fatalf("initial page: %+v", initial)
	}
	source := &delayedPageSource{fakeSource: base, entered: make(chan struct{}), release: make(chan struct{})}
	env.svc.source = source
	released := false
	defer func() {
		if !released {
			close(source.release)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	type result struct {
		state State
		err   error
	}
	pageDone := make(chan result, 1)
	go func() { state, err := env.svc.State(ctx); pageDone <- result{state, err} }()
	select {
	case <-source.entered:
	case <-ctx.Done():
		t.Fatal("page did not reach RPC safety check")
	}
	env.writeFile(t, "second.mkv", "second")
	scanDone := make(chan error, 1)
	go func() { scanDone <- env.svc.WaitForScan("manual") }()
	select {
	case err := <-scanDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("scan was blocked by the page RPC check")
	}
	close(source.release)
	released = true
	select {
	case got := <-pageDone:
		if got.err != nil {
			t.Fatal(got.err)
		}
		if got.state.Total != 1 || len(got.state.Files) != 1 || got.state.HasMore || got.state.Scan == nil || got.state.Scan.ID != initial.Scan.ID || got.state.Scan.DiscoveredFiles != 1 {
			t.Fatalf("mixed scan and page snapshots: %+v", got.state)
		}
	case <-ctx.Done():
		t.Fatal("page did not finish")
	}
	current, err := env.svc.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if current.Total != 2 || len(current.Files) != 2 || current.Scan == nil || current.Scan.ID <= initial.Scan.ID || current.Scan.DiscoveredFiles != 2 {
		t.Fatalf("new scan was not visible: %+v", current)
	}
}
