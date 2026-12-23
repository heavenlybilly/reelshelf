package fileimports

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"reelshelf/server/internal/fileguard"
)

func (s *Service) ensurePublishedUsage(ctx context.Context, i intent, roots fileguard.Roots, sourceIdentity, targetIdentity string) error {
	if s.RPC == nil {
		return errors.New("torrent safety snapshot unavailable")
	}
	reader := fileguard.NewUsageReader(ctx, s.DB, s.RPC, roots)
	reader.ExcludeImportIntent(i.ID, i.HistoryID)
	targets := []fileguard.Target{{Root: fileguard.RootMedia, RelativePath: i.TargetPath, FileIdentity: targetIdentity}}
	if sourceIdentity != "" {
		targets = append(targets, fileguard.Target{Root: fileguard.RootDownloads, RelativePath: i.Preview.Source.RelativePath, FileIdentity: sourceIdentity, DownloadedFileID: i.Preview.Source.ID})
	}
	for _, target := range targets {
		usage, err := reader.InspectOperationPath(target, false, 0)
		if err != nil {
			return err
		}
		if !usage.Free() {
			return errors.New("published import file is reserved or ownership is uncertain")
		}
	}
	return nil
}

func (s *Service) finishPublished(ctx context.Context, i intent, roots fileguard.Roots) error {
	p := i.Preview
	checked, err := s.intentRoots(ctx, i)
	if err != nil {
		return err
	}
	if checked != roots {
		return errors.New("import roots changed")
	}
	targetInfo, targetIdentity, err := observed(roots.Media, p.TargetPath)
	if err != nil {
		return err
	}
	if targetIdentity == "" || targetIdentity != i.TargetIdentity || targetInfo.Size() != p.Source.SizeBytes {
		return errors.New("published import target changed")
	}
	_, sourceIdentity, err := observed(roots.Downloads, p.Source.RelativePath)
	if err != nil {
		return err
	}
	if sourceIdentity != "" && sourceIdentity != p.Source.FileIdentity {
		return errors.New("import source was replaced")
	}
	if err = s.ensurePublishedUsage(ctx, i, roots, sourceIdentity, targetIdentity); err != nil {
		return err
	}
	// Persist the publication before removing the source during recovery too.
	if _, err = s.DB.ExecContext(ctx, `UPDATE file_imports SET phase='published',progress_percent=99 WHERE id=?`, i.ID); err != nil {
		return err
	}
	// Sync both directory entries before completing the database transaction,
	// including recovery after an unlink that may not yet have been synced.
	sourceDir, sourceName, err := openImportParent(roots.Downloads, p.Source.RelativePath, false)
	if err != nil {
		return err
	}
	defer sourceDir.Close()
	targetDir, targetName, err := openImportParent(roots.Media, p.TargetPath, false)
	if err != nil {
		return err
	}
	defer targetDir.Close()
	if err = verifyParent(targetDir); err != nil {
		return err
	}
	if err = verifyAt(targetDir, targetName, targetIdentity); err != nil {
		return err
	}
	if err = targetDir.Sync(); err != nil {
		return err
	}
	if _, err = s.intentRoots(ctx, i); err != nil {
		return err
	}
	if sourceIdentity != "" {
		if err = removeVerified(sourceDir, sourceName, sourceIdentity); err != nil {
			return err
		}
	} else {
		if err = verifyParent(sourceDir); err != nil {
			return err
		}
		if _, err = identityAt(sourceDir, sourceName); !errors.Is(err, os.ErrNotExist) {
			return errors.New("import source reappeared during recovery")
		}
		if err = sourceDir.Sync(); err != nil {
			return err
		}
	}
	// Reconcile both indexes and the journal in one transaction. If a scan ran
	// after publication, reuse its verified target and existing canonical card.
	if err = s.applyPublished(ctx, i, targetInfo); err != nil {
		return err
	}
	// Cleanup is best-effort after commit: failure cannot invalidate the import.
	if s.Source != nil {
		p.Source.RootPath = roots.Downloads
		if err = s.Source.CleanupImportedParents(p.Source, i.HistoryID); err != nil {
			log.Printf("import %d empty parent cleanup: %v", i.ID, err)
		}
	}
	return nil
}

func (s *Service) applyPublished(ctx context.Context, i intent, info os.FileInfo) error {
	p := i.Preview
	choice := i.Choice
	proposed := p.Movie
	if p.Movie.ID != nil {
		choice = MovieSelection{Mode: "existing", MovieID: p.Movie.ID}
	}
	movie, err := s.resolveMovie(ctx, choice, proposed)
	if err != nil {
		return err
	}
	path, err := canonicalTarget(movie, p.Source.RelativePath)
	if err != nil {
		return err
	}
	if path != p.TargetPath {
		return errors.New("published import movie changed")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	var movieID int64
	if movie.ID != nil {
		movieID = *movie.ID
		if p.Movie.ID == nil && (proposed.TMDBID != nil || proposed.IMDbID != nil) {
			// A scanner may have created the canonical card while recovering. Fill
			// missing selected metadata without overwriting fields already present.
			if _, err = tx.ExecContext(ctx, `UPDATE movies SET tmdb_id=coalesce(tmdb_id,?),imdb_id=coalesce(imdb_id,?),localized_title=coalesce(localized_title,?),original_language=coalesce(original_language,?),overview=coalesce(overview,?),poster_path=coalesce(poster_path,?),backdrop_path=coalesce(backdrop_path,?),runtime_minutes=coalesce(runtime_minutes,?),vote_average=coalesce(vote_average,?),metadata_match_status='matched',metadata_match_locked=1,metadata_checked_at=coalesce(metadata_checked_at,?),updated_at=? WHERE id=?`, proposed.TMDBID, proposed.IMDbID, proposed.LocalizedTitle, proposed.OriginalLanguage, proposed.Overview, proposed.PosterPath, proposed.BackdropPath, proposed.RuntimeMinutes, proposed.VoteAverage, now, now, movieID); err != nil {
				return err
			}
		}
	} else {
		status := "not_requested"
		locked := false
		var checked any
		if movie.TMDBID != nil || movie.IMDbID != nil {
			status = "matched"
			locked = true
			checked = now
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO movies(original_title,release_year,tmdb_id,imdb_id,localized_title,original_language,overview,poster_path,backdrop_path,runtime_minutes,vote_average,metadata_match_status,metadata_match_locked,metadata_checked_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, movie.OriginalTitle, movie.ReleaseYear, movie.TMDBID, movie.IMDbID, movie.LocalizedTitle, movie.OriginalLanguage, movie.Overview, movie.PosterPath, movie.BackdropPath, movie.RuntimeMinutes, movie.VoteAverage, status, locked, checked, now, now)
		if err != nil {
			return err
		}
		movieID, err = result.LastInsertId()
		if err != nil {
			return err
		}
	}
	var mediaID int64
	var indexedMovie sql.NullInt64
	var indexedPath string
	var size int64
	var modified float64
	var trash sql.NullInt64
	mod := info.ModTime()
	mtime := float64(mod.Unix()*1000) + float64(mod.Nanosecond())/1e6
	err = tx.QueryRowContext(ctx, `SELECT id,movie_id,relative_path,size_bytes,modified_at,trashed_at FROM media_files WHERE relative_path=? COLLATE NOCASE`, p.TargetPath).Scan(&mediaID, &indexedMovie, &indexedPath, &size, &modified, &trash)
	name := filepath.Base(p.TargetPath)
	ext := strings.ToLower(filepath.Ext(name))
	if errors.Is(err, sql.ErrNoRows) {
		result, err := tx.ExecContext(ctx, `INSERT INTO media_files(relative_path,display_name,original_file_name,extension,structure_status,movie_id,size_bytes,modified_at,discovered_at,last_seen_at) VALUES(?,?,?,?,'valid',?,?,?,?,?)`, p.TargetPath, strings.TrimSuffix(name, ext), name, ext, movieID, info.Size(), mtime, now, now)
		if err != nil {
			return err
		}
		mediaID, err = result.LastInsertId()
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		if indexedPath != p.TargetPath || trash.Valid || size != info.Size() || modified != mtime || (indexedMovie.Valid && indexedMovie.Int64 != movieID) {
			return errors.New("published import conflicts with media index")
		}
		if _, err = tx.ExecContext(ctx, `UPDATE media_files SET movie_id=?,last_seen_at=? WHERE id=?`, movieID, now, mediaID); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM downloaded_files WHERE id=? AND relative_path=? AND file_identity=? AND version=? AND trashed_at IS NULL`, p.Source.ID, p.Source.RelativePath, p.Source.FileIdentity, p.Source.Version); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE file_imports SET target_movie_id=?,target_media_file_id=?,state='completed',phase='db_applied',progress_percent=100,error_message=NULL,temporary_path=NULL,temporary_identity=NULL,completed_at=?,updated_at=? WHERE id=?`, movieID, mediaID, now, now, i.ID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE operation_history SET media_file_id=?,status='completed',phase='db_applied',completed_at=?,error_message=NULL WHERE id=?`, mediaID, now, i.HistoryID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE file_import_attempts SET status='completed',completed_at=? WHERE import_id=? AND attempt=?`, now, i.ID, i.Attempts); err != nil {
		return err
	}
	return tx.Commit()
}
