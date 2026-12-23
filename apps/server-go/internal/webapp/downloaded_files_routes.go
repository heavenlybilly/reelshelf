package webapp

import (
	"net/http"
	"strconv"

	"reelshelf/server/internal/downloadedfiles"
)

const maxDownloadedFilesOffset = 2147483647

func parseDownloadedFilesPagination(r *http.Request) (int, int, error) {
	limit := downloadedfiles.DefaultListLimit
	offset := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > downloadedfiles.MaxListLimit {
			return 0, 0, invalidRequest()
		}
		limit = value
	}
	if raw := r.URL.Query().Get("offset"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 0 || value > maxDownloadedFilesOffset {
			return 0, 0, invalidRequest()
		}
		offset = value
	}
	return limit, offset, nil
}

func (s *Server) registerDownloadedFiles() {
	s.route("GET /api/downloaded-files", 200, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		limit, offset, err := parseDownloadedFilesPagination(r)
		if err != nil {
			return nil, err
		}
		query := r.URL.Query()
		return s.downloaded.StatePageWithOptions(r.Context(), limit, offset, downloadedfiles.ListOptions{Query: query.Get("query"), FileType: query.Get("fileType"), Completeness: query.Get("completeness"), Sort: query.Get("sort")})
	})
	s.route("GET /api/downloaded-files/trash", 200, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return s.downloaded.Trash(r.Context())
	})
	s.route("GET /api/downloaded-files/{id}", 200, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		return s.downloaded.File(r.Context(), id)
	})
	s.route("POST /api/downloaded-files/scan", 202, func(_ http.ResponseWriter, _ *http.Request) (any, error) {
		scanID, err := s.downloaded.StartScan("manual")
		if err != nil {
			return nil, err
		}
		return object{"accepted": true, "scanId": scanID}, nil
	})
	s.route("POST /api/downloaded-files/{id}/rename-preview", 200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		var body struct {
			Name string `json:"name"`
		}
		if err := decode(w, r, &body); err != nil {
			return nil, err
		}
		return s.downloaded.PreviewRename(r.Context(), id, body.Name)
	})
	s.route("POST /api/downloaded-files/{id}/rename", 200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		var body downloadedfiles.RenameInput
		if err := decode(w, r, &body); err != nil {
			return nil, err
		}
		return s.downloaded.Rename(r.Context(), id, body)
	})
	s.route("POST /api/downloaded-files/{id}/trash-preview", 200, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		return s.downloaded.PreviewTrash(r.Context(), id)
	})
	s.route("POST /api/downloaded-files/{id}/trash", 200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		var body downloadedfiles.OperationConfirmation
		if err := decode(w, r, &body); err != nil {
			return nil, err
		}
		return s.downloaded.TrashFile(r.Context(), id, body)
	})
	s.route("POST /api/downloaded-files/{id}/restore-preview", 200, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		return s.downloaded.PreviewRestore(r.Context(), id)
	})
	s.route("POST /api/downloaded-files/{id}/restore", 200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		var body downloadedfiles.OperationConfirmation
		if err := decode(w, r, &body); err != nil {
			return nil, err
		}
		return s.downloaded.Restore(r.Context(), id, body)
	})
	s.route("POST /api/downloaded-files/{id}/delete-preview", 200, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		return s.downloaded.PreviewDelete(r.Context(), id)
	})
	s.route("POST /api/downloaded-files/{id}/delete", 200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		var body downloadedfiles.OperationConfirmation
		if err := decode(w, r, &body); err != nil {
			return nil, err
		}
		return s.downloaded.Delete(r.Context(), id, body)
	})
}
