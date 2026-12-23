package fileimports

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type ImportRequest struct {
	Selection           MovieSelection `json:"selection"`
	Token               string         `json:"token"`
	ConfirmCompleteness bool           `json:"confirmCompleteness"`
}

type Job struct {
	ID          int64   `json:"id"`
	SourceID    *int64  `json:"sourceId"`
	TargetPath  string  `json:"targetPath"`
	State       string  `json:"state"`
	Phase       string  `json:"phase"`
	Progress    int     `json:"progressPercent"`
	Attempts    int     `json:"attemptCount"`
	Error       *string `json:"errorMessage"`
	HistoryID   int64   `json:"operationHistoryId"`
	CreatedAt   int64   `json:"createdAt"`
	UpdatedAt   int64   `json:"updatedAt"`
	CompletedAt *int64  `json:"completedAt"`
}

type intent struct {
	Job
	Preview                                          Preview
	Choice                                           MovieSelection
	TargetIdentity, TemporaryPath, TemporaryIdentity string
}

const jobColumns = `id,coalesce(source_file_id,json_extract(preview_json,'$.preview.source.id')),target_relative_path,state,coalesce(phase,''),progress_percent,attempt_count,error_message,coalesce(operation_history_id,0),created_at,updated_at,completed_at`

func scanJob(row interface{ Scan(...any) error }) (Job, error) {
	var j Job
	err := row.Scan(&j.ID, &j.SourceID, &j.TargetPath, &j.State, &j.Phase, &j.Progress, &j.Attempts, &j.Error, &j.HistoryID, &j.CreatedAt, &j.UpdatedAt, &j.CompletedAt)
	return j, err
}
func (s *Service) GetJob(ctx context.Context, id int64) (Job, error) {
	j, err := scanJob(s.DB.QueryRowContext(ctx, "SELECT "+jobColumns+" FROM file_imports WHERE id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return j, apiError("IMPORT_NOT_FOUND", "Импорт не найден.", 404)
	}
	return j, err
}
func (s *Service) ListJobs(ctx context.Context) ([]Job, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT "+jobColumns+" FROM file_imports WHERE state IN ('queued','running','partial','recovery_required') OR id IN (SELECT id FROM file_imports ORDER BY id DESC LIMIT 100) ORDER BY id DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

func (s *Service) Enqueue(ctx context.Context, id int64, request ImportRequest) (Job, error) {
	if request.Token == "" {
		return Job{}, apiError("IMPORT_CONFIRMATION_REQUIRED", "Требуется подтверждённый предпросмотр.", 400)
	}
	// A repeated HTTP request for the exact same preview returns its prior job.
	if j, found, err := s.findJob(ctx, id, request.Token); err != nil || found {
		return j, err
	}
	proposed, err := s.candidateMovie(ctx, request.Selection)
	if err != nil {
		return Job{}, err
	}
	release, err := s.Gate.Acquire(ctx)
	if err != nil {
		return Job{}, err
	}
	defer release()
	if j, found, err := s.findJob(ctx, id, request.Token); err != nil || found {
		return j, err
	}
	p, err := s.prepareLocked(ctx, id, request.Selection, proposed)
	if err != nil {
		return Job{}, err
	}
	if p.Token != request.Token {
		return Job{}, apiError("IMPORT_PREVIEW_CHANGED", "Предпросмотр устарел.", 409)
	}
	if p.RequiresCompletenessConfirmation && !request.ConfirmCompleteness {
		return Job{}, apiError("IMPORT_COMPLETENESS_REQUIRED", "Подтвердите полноту скачанного файла.", 409)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return Job{}, err
	}
	choice, err := json.Marshal(request.Selection)
	if err != nil {
		return Job{}, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Job{}, err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	result, err := tx.ExecContext(ctx, `INSERT INTO operation_history(type,title,target,status,created_at,phase,downloaded_file_id,root_kind,expected_version,root_identity,file_identity,source_path,target_path) VALUES('downloaded_import','Импорт скачанного файла',?,'running',?,'prepared',?,'downloads',?,?,?,?,?)`, p.TargetPath, now, id, p.Source.Version, p.Source.RootIdentity, p.Source.FileIdentity, p.Source.RelativePath, p.TargetPath)
	if err != nil {
		return Job{}, err
	}
	history, err := result.LastInsertId()
	if err != nil {
		return Job{}, err
	}
	result, err = tx.ExecContext(ctx, `INSERT INTO file_imports(source_file_id,source_relative_path,source_file_identity,source_size_bytes,source_version,source_root_identity,target_movie_id,target_relative_path,target_root_identity,state,phase,operation_history_id,created_at,updated_at,preview_json) VALUES(?,?,?,?,?,?,?,?,?,'queued','prepared',?,?,?,?)`, id, p.Source.RelativePath, p.Source.FileIdentity, p.Source.SizeBytes, p.Source.Version, p.Source.RootIdentity, p.Movie.ID, p.TargetPath, p.TargetRootIdentity, history, now, now, `{"preview":`+string(raw)+`,"choice":`+string(choice)+`}`)
	if err != nil {
		return Job{}, err
	}
	jobID, err := result.LastInsertId()
	if err != nil {
		return Job{}, err
	}
	if err = tx.Commit(); err != nil {
		return Job{}, err
	}
	return s.GetJob(ctx, jobID)
}
func (s *Service) findJob(ctx context.Context, id int64, token string) (Job, bool, error) {
	j, err := scanJob(s.DB.QueryRowContext(ctx, "SELECT "+jobColumns+` FROM file_imports WHERE json_extract(preview_json,'$.preview.source.id')=? AND json_extract(preview_json,'$.preview.token')=? AND state <> 'error' ORDER BY id DESC LIMIT 1`, id, token))
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, false, nil
	}
	return j, err == nil, err
}
func (s *Service) loadIntent(ctx context.Context, id int64) (intent, error) {
	var i intent
	var raw string
	err := s.DB.QueryRowContext(ctx, "SELECT "+jobColumns+`,coalesce(preview_json,''),coalesce(target_file_identity,''),coalesce(temporary_path,''),coalesce(temporary_identity,'') FROM file_imports WHERE id=?`, id).Scan(&i.ID, &i.SourceID, &i.TargetPath, &i.State, &i.Phase, &i.Progress, &i.Attempts, &i.Error, &i.HistoryID, &i.CreatedAt, &i.UpdatedAt, &i.CompletedAt, &raw, &i.TargetIdentity, &i.TemporaryPath, &i.TemporaryIdentity)
	if err != nil {
		return i, err
	}
	var payload struct {
		Preview Preview        `json:"preview"`
		Choice  MovieSelection `json:"choice"`
	}
	if err = json.Unmarshal([]byte(raw), &payload); err != nil {
		return i, err
	}
	i.Preview = payload.Preview
	i.Choice = payload.Choice
	return i, nil
}

type Attempt struct {
	Number      int     `json:"attempt"`
	StartedAt   int64   `json:"startedAt"`
	CompletedAt *int64  `json:"completedAt"`
	State       string  `json:"state"`
	Error       *string `json:"errorMessage"`
}

func (s *Service) Attempts(ctx context.Context, id int64) ([]Attempt, error) {
	if _, err := s.GetJob(ctx, id); err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT attempt,started_at,completed_at,status,error_message FROM file_import_attempts WHERE import_id=? ORDER BY attempt`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	attempts := []Attempt{}
	for rows.Next() {
		var a Attempt
		if err = rows.Scan(&a.Number, &a.StartedAt, &a.CompletedAt, &a.State, &a.Error); err != nil {
			return nil, err
		}
		attempts = append(attempts, a)
	}
	return attempts, rows.Err()
}

func (s *Service) Retry(ctx context.Context, id int64) (Job, error) {
	release, err := s.Gate.Acquire(ctx)
	if err != nil {
		return Job{}, err
	}
	defer release()
	job, err := s.GetJob(ctx, id)
	if err != nil {
		return job, err
	}
	if job.State == "partial" || job.State == "recovery_required" {
		if _, err = s.DB.ExecContext(ctx, `UPDATE file_imports SET state='queued',updated_at=? WHERE id=? AND preview_json IS NOT NULL`, time.Now().UnixMilli(), id); err != nil {
			return job, err
		}
		return s.GetJob(ctx, id)
	}
	if job.State == "error" {
		return job, apiError("IMPORT_PREVIEW_CHANGED", "Повторите предпросмотр импорта.", 409)
	}
	return job, nil
}
