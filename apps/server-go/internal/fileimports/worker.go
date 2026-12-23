package fileimports

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"reelshelf/server/internal/fileguard"
)

// Watch is a single worker bound to the server lifetime, never to an HTTP request.
func (s *Service) Watch(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if err := s.RunOne(ctx); err != nil && ctx.Err() == nil {
			log.Printf("file import worker: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) RunOne(ctx context.Context) error {
	const pending = `SELECT id FROM file_imports WHERE preview_json IS NOT NULL AND (state IN ('queued','running') OR (state IN ('partial','recovery_required') AND updated_at<=? - min(300000,5000*max(attempt_count,1)))) ORDER BY updated_at,id LIMIT 1`
	var id int64
	if err := s.DB.QueryRowContext(ctx, pending, time.Now().UnixMilli()).Scan(&id); errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	release, err := s.Gate.Acquire(ctx)
	if err != nil {
		return err
	}
	defer release()
	err = s.DB.QueryRowContext(ctx, pending, time.Now().UnixMilli()).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	i, err := s.loadIntent(ctx, id)
	if err != nil {
		return err
	}
	if err = s.beginAttempt(ctx, &i); err != nil {
		return err
	}
	if err = s.executeIntent(ctx, i); err != nil {
		// Only an explicitly verified pre-publication conflict is terminal. Any
		// uncertain filesystem or database state retains both reservations.
		state := "recovery_required"
		var terminal *terminalImportError
		if errors.As(err, &terminal) {
			state = "error"
		}
		if updateErr := s.setFailure(i, state, err); updateErr != nil {
			return errors.Join(err, updateErr)
		}
	}
	return nil
}

func (s *Service) beginAttempt(ctx context.Context, i *intent) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	if _, err = tx.ExecContext(ctx, `UPDATE file_import_attempts SET status='interrupted',completed_at=?,error_message='Server stopped before attempt completed' WHERE import_id=? AND status='running'`, now, i.ID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE file_imports SET state='running',attempt_count=attempt_count+1,started_at=coalesce(started_at,?),updated_at=?,error_message=NULL WHERE id=?`, now, now, i.ID); err != nil {
		return err
	}
	i.Attempts++
	if _, err = tx.ExecContext(ctx, `INSERT INTO file_import_attempts(import_id,attempt,started_at,status) VALUES(?,?,?,'running')`, i.ID, i.Attempts, now); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE operation_history SET status='running',phase='prepared',error_message=NULL,completed_at=NULL WHERE id=?`, i.HistoryID); err != nil {
		return err
	}
	return tx.Commit()
}

type terminalImportError struct{ error }

func (s *Service) setFailure(i intent, state string, cause error) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	historyStatus := "partial"
	var completed any
	if state == "error" {
		historyStatus = "error"
		completed = now
	}
	if _, err = tx.Exec(`UPDATE file_imports SET state=?,error_message=?,updated_at=?,completed_at=? WHERE id=?`, state, cause.Error(), now, completed, i.ID); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE operation_history SET status=?,phase='ambiguous',error_message=?,completed_at=? WHERE id=?`, historyStatus, cause.Error(), completed, i.HistoryID); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE file_import_attempts SET status='error',completed_at=?,error_message=? WHERE import_id=? AND attempt=?`, now, cause.Error(), i.ID, i.Attempts); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) intentRoots(ctx context.Context, i intent) (fileguard.Roots, error) {
	roots, err := fileguard.LoadRoots(ctx, s.DB)
	if err != nil {
		return roots, err
	}
	for _, kind := range []fileguard.RootKind{fileguard.RootDownloads, fileguard.RootMedia} {
		path := roots.Path(kind)
		if !filepath.IsAbs(path) {
			return roots, errors.New("import root is not configured")
		}
		if err = fileguard.CheckStorageTree(s.Storage, kind, path); err != nil {
			return roots, err
		}
		canonical, err := filepath.EvalSymlinks(path)
		if err != nil {
			return roots, err
		}
		expected := i.Preview.TargetRootIdentity
		if kind == fileguard.RootDownloads {
			expected = i.Preview.Source.RootIdentity
			roots.Downloads = canonical
		} else {
			roots.Media = canonical
		}
		actual, err := fileguard.RootIdentity(s.Storage, kind, canonical)
		if err != nil {
			return roots, err
		}
		if actual != expected {
			return roots, errors.New("import storage root changed")
		}
	}
	if pathsOverlap(roots.Downloads, roots.Media) {
		return roots, errors.New("import roots overlap")
	}
	return roots, nil
}

func observed(root, relative string) (os.FileInfo, string, error) {
	absolute, err := fileguard.ResolvePath(root, relative)
	if err != nil {
		return nil, "", err
	}
	info, err := os.Lstat(absolute)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	if !info.Mode().IsRegular() {
		return nil, "", errors.New("import path is not a regular file")
	}
	identity, err := fileguard.FileIdentity(info)
	return info, identity, err
}

func (s *Service) executeIntent(ctx context.Context, i intent) error {
	roots, err := s.intentRoots(ctx, i)
	if err != nil {
		return err
	}
	p := i.Preview
	p.Source.RootPath = roots.Downloads
	p.Source.Roots = roots
	_, target, err := observed(roots.Media, p.TargetPath)
	if err != nil {
		return err
	}
	_, source, err := observed(roots.Downloads, p.Source.RelativePath)
	if err != nil {
		return err
	}
	if target != "" {
		if i.TargetIdentity == "" || target != i.TargetIdentity {
			return errors.New("import destination identity is uncertain")
		}
		if source != "" && source != p.Source.FileIdentity {
			return errors.New("import source was replaced after publication")
		}
		if err = s.cleanupTemporary(ctx, roots, i); err != nil {
			return err
		}
		return s.finishPublished(ctx, i, roots)
	}
	if source != p.Source.FileIdentity {
		return errors.New("original import source is unavailable or changed")
	}
	if i.Phase == "published" {
		return errors.New("previously published import destination disappeared")
	}
	if err = s.cleanupTemporary(ctx, roots, i); err != nil {
		return err
	}
	proposed := p.Movie
	if p.SelectedTMDB != nil {
		proposed = *p.SelectedTMDB
	}
	prepare := func() (Preview, error) {
		return s.prepareIntentLocked(ctx, p.Source.ID, i.Choice, proposed, i.ID, i.HistoryID)
	}
	fresh, err := prepare()
	if err != nil {
		return err
	}
	if fresh.Token != p.Token {
		return &terminalImportError{errors.New("confirmed import preview changed")}
	}
	tmpName := fmt.Sprintf(".reelshelf-import-%d-%s.part", i.ID, rand.Text())
	tmpPath := filepath.ToSlash(filepath.Join(filepath.Dir(p.TargetPath), tmpName))
	if _, err = s.DB.ExecContext(ctx, `UPDATE file_imports SET phase='prepared',temporary_path=?,temporary_identity=NULL,target_file_identity=NULL,progress_percent=0 WHERE id=?`, tmpPath, i.ID); err != nil {
		return err
	}
	journal := transferJournal{temporaryName: tmpName, temporaryCreated: func(identity string) error {
		_, err := s.DB.ExecContext(ctx, `UPDATE file_imports SET phase='copying',temporary_identity=? WHERE id=?`, identity, i.ID)
		return err
	}, beforePublication: func(r TransferReceipt) error {
		_, err := s.DB.ExecContext(ctx, `UPDATE file_imports SET phase='publishing',target_file_identity=? WHERE id=?`, r.TargetIdentity, i.ID)
		return err
	}}
	check := func() error { _, err := s.intentRoots(ctx, i); return err }
	recheck := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		current, err := prepare()
		if err != nil {
			return err
		}
		if current.Token != p.Token {
			return errors.New("confirmed import preview changed")
		}
		return nil
	}
	lastProgress := -1
	var progressErr error
	progress := func(bytes int64) {
		percent := int(float64(bytes) * 99 / float64(p.Source.SizeBytes))
		if percent > lastProgress && progressErr == nil {
			lastProgress = percent
			_, progressErr = s.DB.ExecContext(ctx, `UPDATE file_imports SET progress_percent=?,updated_at=? WHERE id=?`, percent, time.Now().UnixMilli(), i.ID)
		}
	}
	commit := func(r TransferReceipt) error {
		if progressErr != nil {
			return progressErr
		}
		if err := s.ensurePublishedUsage(ctx, i, roots, p.Source.FileIdentity, r.TargetIdentity); err != nil {
			return err
		}
		_, err := s.DB.ExecContext(ctx, `UPDATE file_imports SET phase='published',target_file_identity=?,progress_percent=99,updated_at=? WHERE id=?`, r.TargetIdentity, time.Now().UnixMilli(), i.ID)
		return err
	}
	receipt, err := transferFiles(ctx, fresh, roots.Media, check, recheck, progress, commit, journal)
	if err != nil {
		return err
	}
	i.TargetIdentity = receipt.TargetIdentity
	i.Phase = "published"
	return s.finishPublished(ctx, i, roots)
}

// A temporary inode is recorded before writing. A name with unknown ownership
// is retained for diagnosis, never removed just because its name looks familiar.
func (s *Service) cleanupTemporary(ctx context.Context, roots fileguard.Roots, i intent) error {
	if i.TemporaryPath == "" {
		return nil
	}
	_, identity, err := observed(roots.Media, i.TemporaryPath)
	if err != nil {
		return err
	}
	if identity == "" {
		return nil
	}
	inode := func(value string) string {
		parts := strings.SplitN(value, ":", 3)
		if len(parts) != 3 {
			return ""
		}
		return parts[0] + ":" + parts[1]
	}
	if inode(i.TemporaryIdentity) == "" || inode(identity) != inode(i.TemporaryIdentity) {
		return errors.New("temporary import file identity is uncertain")
	}
	if s.RPC == nil {
		return errors.New("torrent safety snapshot unavailable")
	}
	reader := fileguard.NewUsageReader(ctx, s.DB, s.RPC, roots)
	reader.ExcludeImportIntent(i.ID, i.HistoryID)
	usage, err := reader.InspectOperationPath(fileguard.Target{Root: fileguard.RootMedia, RelativePath: i.TemporaryPath, FileIdentity: identity}, false, 0)
	if err != nil {
		return err
	}
	if !usage.Free() {
		return errors.New("temporary import file is reserved or ownership is uncertain")
	}
	if _, err = s.intentRoots(ctx, i); err != nil {
		return err
	}
	parent, name, err := openImportParent(roots.Media, i.TemporaryPath, false)
	if err != nil {
		return err
	}
	defer parent.Close()
	return removeVerified(parent, name, identity)
}
