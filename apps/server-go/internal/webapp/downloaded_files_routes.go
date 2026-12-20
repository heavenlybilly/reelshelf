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
		return s.downloaded.StatePage(r.Context(), limit, offset)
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
}
