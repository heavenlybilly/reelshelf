package downloadedfiles

import (
	"context"
	"database/sql"
	"os"

	"reelshelf/server/internal/fileguard"
	"reelshelf/server/internal/mediafiles"
)

const (
	downloadsTrashDirectory = ".reelshelf-trash"
	serviceDirectoryPrefix  = ".reelshelf-"
)

const (
	operationRename  = "rename"
	operationTrash   = "trash"
	operationRestore = "restore"
	operationDelete  = "delete"
)

// OperationPreview — read-only описание операции с подтверждающими
// идентичностями. Клиент обязан вернуть их в изменяющем запросе.
type OperationPreview struct {
	ID              int64   `json:"id"`
	Operation       string  `json:"operation"`
	SourcePath      string  `json:"sourcePath"`
	TargetPath      *string `json:"targetPath"`
	ExpectedVersion int     `json:"expectedVersion"`
	FileIdentity    string  `json:"fileIdentity"`
	RootIdentity    string  `json:"rootIdentity"`
}

// OperationConfirmation связывает изменяющий запрос с конкретным
// предпросмотром, версией записи и подтверждённой идентичностью корня.
type OperationConfirmation struct {
	ExpectedVersion int    `json:"expectedVersion"`
	FileIdentity    string `json:"fileIdentity"`
	RootIdentity    string `json:"rootIdentity"`
}

// RenameInput задаёт новое имя файла в его текущем родительском каталоге.
type RenameInput struct {
	Name            string `json:"name"`
	ExpectedVersion int    `json:"expectedVersion"`
	FileIdentity    string `json:"fileIdentity"`
	RootIdentity    string `json:"rootIdentity"`
}

// TrashEntryView — запись корзины скачанных файлов.
type TrashEntryView struct {
	ID                   int64   `json:"id"`
	OriginalRelativePath string  `json:"originalRelativePath"`
	TrashRelativePath    string  `json:"trashRelativePath"`
	Name                 string  `json:"name"`
	FileType             string  `json:"fileType"`
	Extension            string  `json:"extension"`
	SizeBytes            int64   `json:"sizeBytes"`
	Comment              *string `json:"comment"`
	Completeness         string  `json:"completeness"`
	Availability         string  `json:"availability"`
	TrashedAt            string  `json:"trashedAt"`
	Version              int     `json:"version"`
}

type TrashState struct {
	Files []TrashEntryView `json:"files"`
}

type DeletedResult struct {
	Deleted bool  `json:"deleted"`
	ID      int64 `json:"id"`
}

type operationFileRow struct {
	id                   int64
	relativePath         string
	fileType             string
	sizeBytes            int64
	modifiedAt           int64
	fileIdentity         string
	availability         string
	completeness         string
	comment              sql.NullString
	version              int
	rootIdentity         string
	originalRelativePath sql.NullString
	trashRelativePath    sql.NullString
	trashedAt            sql.NullInt64
}

func (r operationFileRow) trashed() bool {
	return r.trashedAt.Valid
}

type downloadsOperationContext struct {
	canonicalRoot     string
	rootIdentity      string
	indexRootIdentity string
	roots             fileguard.Roots
}

type operationPlan struct {
	operation      string
	row            operationFileRow
	opCtx          downloadsOperationContext
	sourceRelative string
	targetRelative string
	sourceAbsolute string
	targetAbsolute string
	sourceInfo     os.FileInfo
	sourceIdentity string
	preview        OperationPreview
}

func (s *Service) acquireFileOperation() (func(), error) {
	release, err := s.acquireOperation()
	if err != nil {
		return nil, err
	}
	if err := s.recoverPendingLocked(false); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func (s *Service) executeOperation(ctx context.Context, id int64, operation, name string,
	confirmation OperationConfirmation, run func(operationID int64, plan operationPlan) error) error {
	release, err := s.acquireFileOperation()
	if err != nil {
		return err
	}
	defer release()
	plan, err := s.prepareOperation(ctx, id, operation, name, true, &confirmation)
	if err != nil {
		return err
	}
	operationID, err := beginDownloadedOperation(ctx, s.DB, operationIntent{
		Operation: operation, DownloadedFileID: plan.row.id,
		ExpectedVersion: plan.row.version, RootIdentity: plan.opCtx.rootIdentity,
		FileIdentity: plan.sourceIdentity, SourcePath: plan.sourceRelative,
		TargetPath: plan.targetRelative,
	})
	if err != nil {
		return err
	}
	if err = s.revalidateOperation(ctx, operationID, plan); err != nil {
		s.markDownloadedOperationError(operationID, "interrupted", err.Error())
		return err
	}
	return run(operationID, plan)
}

// revalidateOperation uses a fresh snapshot after persisting the intent and before modifying disk.
func (s *Service) revalidateOperation(ctx context.Context, operationID int64, plan operationPlan) error {
	current, err := s.operationContext(ctx)
	if err != nil {
		return err
	}
	if current.rootIdentity != plan.opCtx.rootIdentity || current.canonicalRoot != plan.opCtx.canonicalRoot {
		return apiError("DOWNLOADS_STORAGE_MISMATCH", "Корень загрузок изменился.", 503)
	}
	_, _, identity, err := s.inspectOperationSource(current.canonicalRoot, plan.sourceRelative, plan.row)
	if err != nil {
		return err
	}
	reader := fileguard.NewUsageReader(ctx, s.DB, s.source, current.roots)
	if err = s.checkOperationUsage(reader, plan.row, plan.sourceRelative, identity, false, operationID); err != nil {
		return err
	}
	if plan.targetRelative != "" {
		if _, err = s.checkTargetAbsent(current.canonicalRoot, plan.targetRelative); err != nil {
			return err
		}
		if err = s.checkOperationUsage(reader, plan.row, plan.targetRelative, "", true, operationID); err != nil {
			return err
		}
	}
	return nil
}

// Rename переименовывает свободный обычный файл в его текущем каталоге.
func (s *Service) Rename(ctx context.Context, id int64, input RenameInput) (FileView, error) {
	err := s.executeOperation(ctx, id, operationRename, input.Name, OperationConfirmation{
		ExpectedVersion: input.ExpectedVersion, FileIdentity: input.FileIdentity,
		RootIdentity: input.RootIdentity,
	}, func(operationID int64, plan operationPlan) error {
		if err := mediafiles.Move(plan.opCtx.canonicalRoot, plan.sourceAbsolute, plan.targetAbsolute); err != nil {
			return s.handleMoveError(operationID, plan, err)
		}
		return s.applyOperation(ctx, operationID, plan)
	})
	if err != nil {
		return FileView{}, err
	}
	return s.File(ctx, id)
}

// TrashFile перемещает свободный файл в корзину скачанных файлов.
func (s *Service) TrashFile(ctx context.Context, id int64, confirmation OperationConfirmation) (FileView, error) {
	err := s.executeOperation(ctx, id, operationTrash, "", confirmation,
		func(operationID int64, plan operationPlan) error {
			if err := mediafiles.Move(plan.opCtx.canonicalRoot, plan.sourceAbsolute, plan.targetAbsolute); err != nil {
				return s.handleMoveError(operationID, plan, err)
			}
			return s.applyOperation(ctx, operationID, plan)
		})
	if err != nil {
		return FileView{}, err
	}
	return s.File(ctx, id)
}

// Restore возвращает файл из корзины на исходный путь без перезаписи.
func (s *Service) Restore(ctx context.Context, id int64, confirmation OperationConfirmation) (FileView, error) {
	err := s.executeOperation(ctx, id, operationRestore, "", confirmation,
		func(operationID int64, plan operationPlan) error {
			if err := mediafiles.Move(plan.opCtx.canonicalRoot, plan.sourceAbsolute, plan.targetAbsolute); err != nil {
				return s.handleMoveError(operationID, plan, err)
			}
			return s.applyOperation(ctx, operationID, plan)
		})
	if err != nil {
		return FileView{}, err
	}
	return s.File(ctx, id)
}

// Delete окончательно удаляет подтверждённый обычный файл из корзины.
func (s *Service) Delete(ctx context.Context, id int64, confirmation OperationConfirmation) (DeletedResult, error) {
	err := s.executeOperation(ctx, id, operationDelete, "", confirmation,
		func(operationID int64, plan operationPlan) error {
			if err := mediafiles.Delete(plan.opCtx.canonicalRoot, plan.sourceAbsolute); err != nil {
				return s.handleDeleteError(operationID, plan, err)
			}
			return s.applyOperation(ctx, operationID, plan)
		})
	if err != nil {
		return DeletedResult{}, err
	}
	return DeletedResult{Deleted: true, ID: id}, nil
}
