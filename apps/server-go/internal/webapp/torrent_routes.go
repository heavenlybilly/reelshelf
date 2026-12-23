package webapp

import (
	"encoding/json"
	"net/http"
	"strconv"

	"reelshelf/server/internal/downloads"
	"reelshelf/server/internal/torrents"
)

func (s *Server) registerTorrents() {
	s.route("POST /api/torrents/preview", 200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		data, _, err := readTorrentForm(w, r)
		if err != nil {
			return nil, err
		}
		return downloads.ParseTorrent(data)
	})
	s.route("GET /api/torrents", 200, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		if s.torrents == nil {
			return object{"tasks": []any{}, "configured": false}, nil
		}
		tasks, err := s.torrents.List()
		return object{"tasks": tasks, "configured": true}, err
	})
	s.route("POST /api/torrents", 200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		if s.torrents == nil {
			return nil, transmissionNotConfigured()
		}
		data, fields, err := readTorrentForm(w, r)
		if err != nil {
			return nil, err
		}
		var indices []int
		if err = json.Unmarshal([]byte(fields["selectedFileIndices"]), &indices); err != nil {
			return nil, invalidRequest()
		}
		auto := false
		if v := fields["autoRemoveAfterComplete"]; v != "" {
			auto, err = strconv.ParseBool(v)
			if err != nil {
				return nil, invalidRequest()
			}
		}
		return s.torrents.Add(r.Context(), torrents.AddInput{Hash: fields["infoHash"], Comment: fields["comment"], Auto: auto, Selected: indices, Torrent: data})
	})
	s.route("GET /api/torrents/{id}/files", 200, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		if s.torrents == nil {
			return nil, transmissionNotConfigured()
		}
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		return s.torrents.Files(id)
	})
	s.route("GET /api/torrents/{id}/remove-preview", 200, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		if s.torrents == nil {
			return nil, transmissionNotConfigured()
		}
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		return s.torrents.Preview(r.Context(), id)
	})
	s.route("PATCH /api/torrents/{id}", 200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		if s.torrents == nil {
			return nil, transmissionNotConfigured()
		}
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		var body struct {
			Revision int64  `json:"revision"`
			Comment  string `json:"comment"`
			Auto     bool   `json:"autoRemoveAfterComplete"`
		}
		if err = decode(w, r, &body); err != nil {
			return nil, err
		}
		return s.torrents.Edit(r.Context(), id, body.Revision, body.Comment, body.Auto)
	})
	s.route("POST /api/torrents/{id}/remove", 200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		if s.torrents == nil {
			return nil, transmissionNotConfigured()
		}
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		var body struct {
			Revision int64  `json:"revision"`
			Mode     string `json:"mode"`
			Token    string `json:"token"`
		}
		if err = decode(w, r, &body); err != nil {
			return nil, err
		}
		return object{"accepted": true}, s.torrents.Remove(r.Context(), id, body.Revision, body.Mode, body.Token)
	})
	s.route("POST /api/torrents/{id}/control", 200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		if s.torrents == nil {
			return nil, transmissionNotConfigured()
		}
		id, err := positiveID(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		var body struct {
			Revision int64  `json:"revision"`
			Action   string `json:"action"`
		}
		if err = decode(w, r, &body); err != nil {
			return nil, err
		}
		return object{"accepted": true}, s.torrents.Control(r.Context(), id, body.Revision, body.Action)
	})
}
