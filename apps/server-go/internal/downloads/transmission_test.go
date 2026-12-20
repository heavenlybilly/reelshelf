package downloads

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

type rpcTestFile struct {
	name    string
	length  int64
	wanted  bool
	started bool
}

type rpcTestTorrent struct {
	id          int64
	hash        string
	name        string
	downloadDir string
	labels      []string
	files       []rpcTestFile
	started     bool
}

type rpcTestServer struct {
	mu              sync.Mutex
	t               *testing.T
	version         string
	modern          bool
	token           string
	authorized      bool
	rotateAt        int
	successes       int
	incompleteDir   string
	incompleteDirOn bool
	torrents        map[string]*rpcTestTorrent
	methods         []string
}

func newRPCTestServer(t *testing.T, version string) *rpcTestServer {
	t.Helper()
	return &rpcTestServer{
		t: t, version: version, modern: version == "4.1",
		token: "initial-token", torrents: make(map[string]*rpcTestTorrent),
	}
}

var legacyMethods = map[string]bool{
	"session-get": true, "free-space": true, "torrent-get": true, "torrent-add": true,
	"torrent-set": true, "torrent-rename-path": true, "torrent-set-location": true,
	"torrent-start": true, "torrent-stop": true, "torrent-remove": true,
	"torrent-verify": true, "torrent-reannounce": true,
}

var modernMethods = map[string]bool{
	"session_get": true, "free_space": true, "torrent_get": true, "torrent_add": true,
	"torrent_set": true, "torrent_rename_path": true, "torrent_set_location": true,
	"torrent_start": true, "torrent_stop": true, "torrent_remove": true,
	"torrent_verify": true, "torrent_reannounce": true,
}

var legacyFields = map[string]bool{
	"id":           true,
	"activityDate": true, "addedDate": true, "downloadDir": true, "downloadedEver": true,
	"eta": true, "hashString": true, "labels": true, "isStalled": true, "leftUntilDone": true,
	"name": true, "peersConnected": true, "peersSendingToUs": true, "percentDone": true,
	"rateDownload": true, "rateUpload": true, "queuePosition": true, "status": true,
	"totalSize": true, "trackerStats": true, "error": true, "errorString": true, "uploadRatio": true,
	"files": true, "fileStats": true,
}

var modernFields = map[string]bool{
	"id":            true,
	"activity_date": true, "added_date": true, "download_dir": true, "downloaded_ever": true,
	"eta": true, "hash_string": true, "labels": true, "is_stalled": true, "left_until_done": true,
	"name": true, "peers_connected": true, "peers_sending_to_us": true, "percent_done": true,
	"rate_download": true, "rate_upload": true, "queue_position": true, "status": true,
	"total_size": true, "tracker_stats": true, "error": true, "error_string": true, "upload_ratio": true,
	"files": true, "file_stats": true,
}

func (s *rpcTestServer) RoundTrip(req *http.Request) (*http.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	user, pass, ok := req.BasicAuth()
	if s.authorized && (!ok || user != "reelshelf" || pass != "secret") {
		return &http.Response{StatusCode: http.StatusUnauthorized, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	if req.Header.Get("X-Transmission-Session-Id") != s.token {
		headers := http.Header{"X-Transmission-Session-Id": []string{s.token}}
		if s.modern {
			headers.Set("X-Transmission-Rpc-Version", "6.0.0")
		}
		return &http.Response{StatusCode: http.StatusConflict, Header: headers, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	raw, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(raw, &payload); err != nil {
		s.t.Errorf("%s: invalid JSON request: %v", s.version, err)
		return rpcErrorResponse(s.modern, 0), nil
	}
	id := any(0)
	var method string
	var args map[string]any
	if s.modern {
		if _, ok := payload["arguments"]; ok {
			s.t.Errorf("%s: modern server received legacy arguments envelope", s.version)
		}
		if string(payload["jsonrpc"]) != `"2.0"` {
			s.t.Errorf("%s: missing jsonrpc 2.0: %s", s.version, raw)
		}
		_ = json.Unmarshal(payload["id"], &id)
		_ = json.Unmarshal(payload["params"], &args)
		_ = json.Unmarshal(payload["method"], &method)
		if !modernMethods[method] {
			s.t.Errorf("%s: unsupported modern method %q", s.version, method)
			return rpcErrorResponse(true, id), nil
		}
	} else {
		if _, ok := payload["jsonrpc"]; ok {
			s.t.Errorf("%s: legacy server received jsonrpc envelope", s.version)
		}
		if _, ok := payload["params"]; ok {
			s.t.Errorf("%s: legacy server received params instead of arguments", s.version)
		}
		_ = json.Unmarshal(payload["arguments"], &args)
		_ = json.Unmarshal(payload["method"], &method)
		if !legacyMethods[method] {
			s.t.Errorf("%s: unsupported legacy method %q", s.version, method)
			return rpcErrorResponse(false, id), nil
		}
	}
	if args == nil {
		args = map[string]any{}
	}
	if err := s.validate(method, args); err != nil {
		s.t.Errorf("%s: %s: %v", s.version, method, err)
		return rpcErrorResponse(s.modern, id), nil
	}
	result := s.dispatch(method, args)
	s.methods = append(s.methods, method)
	s.successes++
	if s.rotateAt > 0 && s.successes == s.rotateAt {
		s.token = "rotated-token"
	}
	if s.modern {
		body, _ := json.Marshal(Object{"jsonrpc": "2.0", "id": id, "result": result})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	}
	body, _ := json.Marshal(Object{"result": "success", "arguments": result})
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
}

func rpcErrorResponse(modern bool, id any) *http.Response {
	var body []byte
	if modern {
		body, _ = json.Marshal(Object{"jsonrpc": "2.0", "id": id, "error": Object{"code": -32601, "message": "unsupported"}})
	} else {
		body = []byte(`{"result":"unsupported"}`)
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body)))}
}

func (s *rpcTestServer) validate(method string, args map[string]any) error {
	legacy := !s.modern
	switch method {
	case "session-get", "session_get":
		return onlyKeys(args, "fields")
	case "free-space", "free_space":
		if args["path"] == nil {
			return errors.New("path missing")
		}
		return onlyKeys(args, "path")
	case "torrent-get", "torrent_get":
		fields, ok := args["fields"].([]any)
		if !ok || len(fields) == 0 {
			return errors.New("fields missing")
		}
		for _, raw := range fields {
			field, ok := raw.(string)
			if !ok {
				return errors.New("field is not string")
			}
			valid := modernFields
			if legacy {
				valid = legacyFields
			}
			if !valid[field] {
				return &unsupportedFieldError{field}
			}
		}
		if ids, ok := args["ids"]; ok {
			if _, ok := ids.([]any); !ok {
				return errors.New("ids is not array")
			}
		}
		return onlyKeys(args, "ids", "fields", "format")
	case "torrent-add", "torrent_add":
		dir := "download-dir"
		if s.modern {
			dir = "download_dir"
		}
		if args[dir] == nil {
			return errors.New("download dir missing")
		}
		return onlyKeys(args, dir, "metainfo", "paused")
	case "torrent-set", "torrent_set":
		if legacy {
			return onlyKeys(args, "ids", "labels", "files-wanted", "files-unwanted")
		}
		return onlyKeys(args, "ids", "labels", "files_wanted", "files_unwanted")
	case "torrent-rename-path", "torrent_rename_path":
		return onlyKeys(args, "ids", "path", "name")
	case "torrent-set-location", "torrent_set_location":
		return onlyKeys(args, "ids", "location", "move")
	case "torrent-remove", "torrent_remove":
		if legacy {
			return onlyKeys(args, "ids", "delete-local-data")
		}
		return onlyKeys(args, "ids", "delete_local_data")
	case "torrent-start", "torrent_stop", "torrent-stop", "torrent-verify", "torrent_verify", "torrent-reannounce", "torrent_reannounce":
		return onlyKeys(args, "ids")
	}
	return nil
}

type unsupportedFieldError struct{ field string }

func (e *unsupportedFieldError) Error() string { return "unsupported field " + e.field }

func onlyKeys(args map[string]any, allowed ...string) error {
	set := make(map[string]bool, len(allowed))
	for _, key := range allowed {
		set[key] = true
	}
	for key := range args {
		if !set[key] {
			return &unsupportedFieldError{key}
		}
	}
	return nil
}

func (s *rpcTestServer) dispatch(method string, args map[string]any) Object {
	base := func(name string) string { return name }
	if s.modern {
		base = func(name string) string { return strings.ReplaceAll(name, "-", "_") }
	}
	switch method {
	case "session-get", "session_get":
		if s.modern {
			return Object{
				"version": "4.1.0 (test)", "rpc_version_semver": "6.0.0", "rpc_version": 18,
				"incomplete_dir_enabled": s.incompleteDirOn, "incomplete_dir": s.incompleteDir,
			}
		}
		number := 16
		semver := "5.2.0"
		version := "3.00 (test)"
		if s.version == "4.0" {
			number, semver, version = 17, "5.3.0", "4.0.6 (test)"
		}
		if s.version == "4.1-beta.2" {
			number, semver, version = 18, "5.4.0", "4.1.0-beta.2 (test)"
		}
		return Object{
			"version": version, "rpc-version": number, "rpc-version-semver": semver,
			"incomplete-dir-enabled": s.incompleteDirOn, "incomplete-dir": s.incompleteDir,
		}
	case "free-space", "free_space":
		if s.modern {
			return Object{"path": args["path"], "size_bytes": 1 << 30, "total_size": 2 << 30}
		}
		return Object{"path": args["path"], "size-bytes": 1 << 30}
	case "torrent-get", "torrent_get":
		ids, byID := args["ids"].([]any)
		rows := []any{}
		for hash, torrent := range s.torrents {
			if byID {
				if len(ids) == 0 || (ids[0] != hash && ids[0] != float64(torrent.id)) {
					continue
				}
			}
			rows = append(rows, s.torrentRow(torrent))
		}
		return Object{"torrents": rows}
	case "torrent-add", "torrent_add":
		encoded, _ := args["metainfo"].(string)
		data, _ := base64.StdEncoding.DecodeString(encoded)
		preview, _ := ParseTorrent(data)
		if _, exists := s.torrents[preview.Hash]; exists {
			if s.modern {
				return Object{"torrent_duplicate": s.torrentInfo(s.torrents[preview.Hash])}
			}
			return Object{"torrent-duplicate": s.torrentInfo(s.torrents[preview.Hash])}
		}
		dirKey := "download-dir"
		if s.modern {
			dirKey = "download_dir"
		}
		dir, _ := args[dirKey].(string)
		torrent := &rpcTestTorrent{id: int64(len(s.torrents) + 1), hash: preview.Hash, name: "Film (2016)", downloadDir: dir}
		for _, file := range preview.Files {
			torrent.files = append(torrent.files, rpcTestFile{name: file.Name, length: file.Size, wanted: true})
		}
		s.torrents[preview.Hash] = torrent
		addedKey := "torrent-added"
		if s.modern {
			addedKey = "torrent_added"
		}
		return Object{addedKey: s.torrentInfo(torrent)}
	case "torrent-set", "torrent_set":
		ids, _ := args["ids"].([]any)
		for _, raw := range ids {
			torrent := s.lookupRPC(raw)
			if torrent == nil {
				continue
			}
			if labels, ok := args["labels"].([]any); ok {
				torrent.labels = anyStrings(labels)
			}
			wantedKey, unwantedKey := "files-wanted", "files-unwanted"
			if s.modern {
				wantedKey, unwantedKey = "files_wanted", "files_unwanted"
			}
			if wanted, ok := args[wantedKey]; ok {
				applyWantedRPC(torrent.files, wanted, true)
			}
			if unwanted, ok := args[unwantedKey]; ok {
				applyWantedRPC(torrent.files, unwanted, false)
			}
		}
		return Object{}
	case "torrent-rename-path", "torrent_rename_path":
		ids, _ := args["ids"].([]any)
		path, _ := args["path"].(string)
		name, _ := args["name"].(string)
		for _, raw := range ids {
			torrent := s.lookupRPC(raw)
			if torrent == nil {
				continue
			}
			for i := range torrent.files {
				if torrent.files[i].name == path {
					torrent.files[i].name = name
				}
			}
		}
		return Object{"path": path, "name": name, "id": 1}
	case "torrent-set-location", "torrent_set_location":
		ids, _ := args["ids"].([]any)
		location, _ := args["location"].(string)
		for _, raw := range ids {
			if torrent := s.lookupRPC(raw); torrent != nil {
				torrent.downloadDir = location
			}
		}
		return Object{}
	case "torrent-start", "torrent_start":
		ids, _ := args["ids"].([]any)
		for _, raw := range ids {
			if torrent := s.lookupRPC(raw); torrent != nil {
				torrent.started = true
			}
		}
		return Object{}
	case "torrent-stop", "torrent_stop":
		ids, _ := args["ids"].([]any)
		for _, raw := range ids {
			if torrent := s.lookupRPC(raw); torrent != nil {
				torrent.started = false
			}
		}
		return Object{}
	case "torrent-remove", "torrent_remove":
		ids, _ := args["ids"].([]any)
		for _, raw := range ids {
			if torrent := s.lookupRPC(raw); torrent != nil {
				delete(s.torrents, torrent.hash)
			}
		}
		return Object{}
	case "torrent-verify", "torrent_verify", "torrent-reannounce", "torrent_reannounce":
		return Object{}
	}
	_ = base
	return Object{}
}

func (s *rpcTestServer) lookupRPC(raw any) *rpcTestTorrent {
	switch id := raw.(type) {
	case string:
		return s.torrents[id]
	case float64:
		for _, torrent := range s.torrents {
			if float64(torrent.id) == id {
				return torrent
			}
		}
	}
	return nil
}

func (s *rpcTestServer) torrentInfo(torrent *rpcTestTorrent) Object {
	if s.modern {
		return Object{"hash_string": torrent.hash, "name": torrent.name}
	}
	return Object{"hashString": torrent.hash, "name": torrent.name}
}

func (s *rpcTestServer) torrentRow(torrent *rpcTestTorrent) Object {
	files := make([]any, len(torrent.files))
	stats := make([]any, len(torrent.files))
	var total int64
	for i, file := range torrent.files {
		completed := int64(0)
		if torrent.started {
			completed = file.length
		}
		total += file.length
		if s.modern {
			files[i] = Object{"name": file.name, "length": file.length, "bytes_completed": completed}
			stats[i] = Object{"priority": 1, "wanted": file.wanted}
		} else {
			files[i] = Object{"name": file.name, "length": file.length, "bytesCompleted": completed}
			var wanted any = file.wanted
			if s.version == "4.0" {
				if file.wanted {
					wanted = 1
				} else {
					wanted = 0
				}
			}
			stats[i] = Object{"priority": 1, "wanted": wanted}
		}
	}
	progress := 0.0
	if torrent.started {
		progress = 1
	}
	labels := stringSliceAny(torrent.labels)
	status := 0
	if torrent.started {
		status = 6
	}
	if s.modern {
		return Object{
			"id": torrent.id, "activity_date": 1, "added_date": 1, "download_dir": torrent.downloadDir,
			"downloaded_ever": total, "eta": 0, "hash_string": torrent.hash, "labels": labels,
			"is_stalled": false, "left_until_done": 0, "name": torrent.name,
			"peers_connected": 0, "peers_sending_to_us": 0, "percent_done": progress,
			"rate_download": 0, "rate_upload": 0, "queue_position": 0, "status": status,
			"total_size": total, "tracker_stats": []any{}, "error": 0, "error_string": "",
			"upload_ratio": 0, "files": files, "file_stats": stats,
		}
	}
	return Object{
		"id": torrent.id, "activityDate": 1, "addedDate": 1, "downloadDir": torrent.downloadDir,
		"downloadedEver": total, "eta": 0, "hashString": torrent.hash, "labels": labels,
		"isStalled": false, "leftUntilDone": 0, "name": torrent.name,
		"peersConnected": 0, "peersSendingToUs": 0, "percentDone": progress,
		"rateDownload": 0, "rateUpload": 0, "queuePosition": 0, "status": status,
		"totalSize": total, "trackerStats": []any{}, "error": 0, "errorString": "",
		"uploadRatio": 0, "files": files, "fileStats": stats,
	}
}

func applyWantedRPC(files []rpcTestFile, raw any, wanted bool) {
	values, ok := raw.([]any)
	if !ok {
		return
	}
	for _, value := range values {
		if index, ok := value.(float64); ok && int(index) >= 0 && int(index) < len(files) {
			files[int(index)].wanted = wanted
		}
	}
}

func TestRPCProtocolCompatibility(t *testing.T) {
	for _, version := range []string{"3.0", "4.0", "4.1-beta.2", "4.1"} {
		t.Run(version, func(t *testing.T) {
			server := newRPCTestServer(t, version)
			server.rotateAt = 3
			client := NewClient(Options{
				BaseURL: "http://transmission.invalid", Username: "reelshelf", Password: "secret", TimeoutMs: 1000,
			})
			server.authorized = true
			client.http.Transport = server
			ctx := context.Background()
			state, err := client.ReadState(ctx, "/downloads", true)
			if err != nil || state.Connection["status"] != "connected" {
				t.Fatalf("ReadState: %v, %v", state, err)
			}
			torrent, hash := makeMultiTestTorrent(t, []string{"a.mkv", "b.mkv"}, []int{5, 7})
			added, err := client.Add(ctx, "/downloads", AddInput{
				OriginalTitle: "Film", ReleaseYear: 2016, SelectedIndex: 1,
				Metainfo: base64.StdEncoding.EncodeToString(torrent),
			})
			if err != nil || added["hash"] != hash {
				t.Fatalf("Add: %v, %v", added, err)
			}
			files, err := client.ReadFiles(ctx, hash)
			if err != nil || len(files) != 2 || files[1].Name != "Film (2016).mkv" {
				t.Fatalf("ReadFiles: %+v, %v", files, err)
			}
			for _, action := range []string{"start", "stop", "verify", "reannounce"} {
				if err := client.Action(ctx, action, hash, false); err != nil {
					t.Fatalf("Action %s: %v", action, err)
				}
			}
			if _, err := client.call(ctx, "torrent-set-location", Object{
				"ids": []string{hash}, "location": "/media/Film (2016)", "move": true,
			}); err != nil {
				t.Fatalf("set-location: %v", err)
			}
			if err := client.Action(ctx, "remove", hash, true); err != nil {
				t.Fatalf("remove: %v", err)
			}
			state, err = client.ReadState(ctx, "/downloads", true)
			if err != nil || len(state.Torrents) != 0 {
				t.Fatalf("state after remove: %v, %v", state.Torrents, err)
			}
		})
	}
}

func TestSafetyTorrentsReturnsFreshUnfilteredReadOnlySnapshot(t *testing.T) {
	for _, version := range []string{"3.0", "4.1"} {
		t.Run(version, func(t *testing.T) {
			server := newRPCTestServer(t, version)
			client := NewClient(Options{BaseURL: "http://transmission.invalid", TimeoutMs: 1000})
			client.http.Transport = server
			labeledHash := strings.Repeat("a", 40)
			externalHash := strings.Repeat("b", 40)
			server.torrents[labeledHash] = &rpcTestTorrent{
				hash: labeledHash, name: "Labeled (2016)", downloadDir: "/downloads/Labeled (2016)",
				labels: []string{"reelshelf"},
				files: []rpcTestFile{
					{name: "film.mkv", length: 100, wanted: true},
					{name: "sample.mkv", length: 10, wanted: false},
				},
				started: true,
			}
			server.torrents[externalHash] = &rpcTestTorrent{
				hash: externalHash, name: "External (2017)", downloadDir: "/downloads/shared",
				files:   []rpcTestFile{{name: "External (2017)/movie.mkv", length: 200, wanted: true}},
				started: false,
			}

			display, err := client.ReadState(context.Background(), "/downloads", false)
			if err != nil || len(display.Torrents) != 1 || display.Torrents[0]["hash"] != labeledHash {
				t.Fatalf("display state should stay filtered by label: %+v, %v", display.Torrents, err)
			}
			server.methods = nil
			first, err := client.ReadSafetyTorrents(context.Background())
			if err != nil || len(first) != 2 {
				t.Fatalf("safety snapshot: %+v, %v", first, err)
			}
			byHash := make(map[string]SafetyTorrent)
			for _, torrent := range first {
				byHash[torrent.Hash] = torrent
			}
			external, found := byHash[externalHash]
			if !found || external.Name != "External (2017)" || len(external.Labels) != 0 ||
				len(external.Files) != 1 || !external.Files[0].WantedKnown || !external.Files[0].Wanted ||
				external.Files[0].Name != "External (2017)/movie.mkv" || external.State != "stopped" {
				t.Fatalf("external torrent missing or incomplete: %+v", external)
			}
			labeled := byHash[labeledHash]
			if len(labeled.Files) != 2 || !labeled.Files[0].WantedKnown || !labeled.Files[0].Wanted ||
				!labeled.Files[1].WantedKnown || labeled.Files[1].Wanted {
				t.Fatalf("wanted flags were not preserved: %+v", labeled.Files)
			}

			// Кеш отображения не должен влиять на свежий снимок безопасности.
			addedHash := strings.Repeat("c", 40)
			server.torrents[addedHash] = &rpcTestTorrent{
				hash: addedHash, name: "Added (2018)", downloadDir: "/downloads/Added (2018)",
				files: []rpcTestFile{{name: "movie.mkv", length: 1, wanted: true}},
			}
			second, err := client.ReadSafetyTorrents(context.Background())
			if err != nil || len(second) != 3 {
				t.Fatalf("second fresh safety snapshot: %+v, %v", second, err)
			}
			for _, method := range server.methods {
				switch method {
				case "session-get", "session_get", "torrent-get", "torrent_get":
				default:
					t.Fatalf("safety snapshot called non-read-only method %q", method)
				}
			}
		})
	}
}

func TestSafetyTorrentsRejectsIncompleteResponse(t *testing.T) {
	for name, response := range map[string]string{
		"missing torrents": `{"result":"success","arguments":{}}`,
		"missing hash":     `{"result":"success","arguments":{"torrents":[{"name":"x","downloadDir":"/downloads","files":[]}]}}`,
		"missing dir":      `{"result":"success","arguments":{"torrents":[{"hashString":"abc","name":"x","files":[]}]}}`,
		"missing files":    `{"result":"success","arguments":{"torrents":[{"hashString":"abc","name":"x","downloadDir":"/downloads"}]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			client := NewClient(Options{BaseURL: "http://transmission.invalid", TimeoutMs: 1000})
			client.http.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				var rpc struct {
					Method string
				}
				if err := json.NewDecoder(req.Body).Decode(&rpc); err != nil {
					t.Fatal(err)
				}
				body := `{"result":"success","arguments":{"version":"3.00","rpc-version":16}}`
				if rpc.Method == "torrent-get" {
					body = response
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			_, err := client.ReadSafetyTorrents(context.Background())
			var public *Error
			if !errors.As(err, &public) || public.Code != "TRANSMISSION_RESPONSE_INVALID" {
				t.Fatalf("incomplete response must be rejected, got %v", err)
			}
		})
	}
}

func TestSafetyTorrentsRejectsMissingOrInvalidCompletenessFields(t *testing.T) {
	newRow := func() map[string]any {
		return map[string]any{
			"hashString": strings.Repeat("a", 40), "name": "Film (2016)", "downloadDir": "/downloads/Film (2016)",
			"status": 6, "error": 0, "errorString": "", "leftUntilDone": 0, "totalSize": 100, "percentDone": 1,
			"files":     []any{map[string]any{"name": "Film (2016).mkv", "length": 100, "bytesCompleted": 100}},
			"fileStats": []any{map[string]any{"priority": 1, "wanted": true}},
		}
	}
	fileOf := func(row map[string]any) map[string]any {
		return row["files"].([]any)[0].(map[string]any)
	}
	mutations := map[string]func(map[string]any){
		"missing status":          func(row map[string]any) { delete(row, "status") },
		"text status":             func(row map[string]any) { row["status"] = "seeding" },
		"fractional status":       func(row map[string]any) { row["status"] = 4.5 },
		"unknown status":          func(row map[string]any) { row["status"] = 99 },
		"missing error":           func(row map[string]any) { delete(row, "error") },
		"negative error":          func(row map[string]any) { row["error"] = -1 },
		"unknown error":           func(row map[string]any) { row["error"] = 9 },
		"invalid error string":    func(row map[string]any) { row["errorString"] = 7 },
		"missing left until done": func(row map[string]any) { delete(row, "leftUntilDone") },
		"negative left":           func(row map[string]any) { row["leftUntilDone"] = -1 },
		"text left":               func(row map[string]any) { row["leftUntilDone"] = "0" },
		"missing file length":     func(row map[string]any) { delete(fileOf(row), "length") },
		"negative file length":    func(row map[string]any) { fileOf(row)["length"] = -1 },
		"missing bytes completed": func(row map[string]any) { delete(fileOf(row), "bytesCompleted") },
		"negative completed":      func(row map[string]any) { fileOf(row)["bytesCompleted"] = -3 },
		"text completed":          func(row map[string]any) { fileOf(row)["bytesCompleted"] = "100" },
		"completed over length": func(row map[string]any) {
			fileOf(row)["bytesCompleted"] = 101
		},
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			row := newRow()
			mutate(row)
			body, err := json.Marshal(Object{
				"result":    "success",
				"arguments": Object{"torrents": []any{row}},
			})
			if err != nil {
				t.Fatal(err)
			}
			client := NewClient(Options{BaseURL: "http://transmission.invalid", TimeoutMs: 1000})
			client.http.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				var rpc struct {
					Method string
				}
				if err := json.NewDecoder(req.Body).Decode(&rpc); err != nil {
					t.Fatal(err)
				}
				response := `{"result":"success","arguments":{"version":"3.00","rpc-version":16}}`
				if rpc.Method == "torrent-get" {
					response = string(body)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
			})
			_, err = client.ReadSafetyTorrents(context.Background())
			var public *Error
			if !errors.As(err, &public) || public.Code != "TRANSMISSION_RESPONSE_INVALID" {
				t.Fatalf("invalid completeness field accepted: %v", err)
			}
		})
	}

	row := newRow()
	body, err := json.Marshal(Object{"result": "success", "arguments": Object{"torrents": []any{row}}})
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(Options{BaseURL: "http://transmission.invalid", TimeoutMs: 1000})
	client.http.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var rpc struct {
			Method string
		}
		if err := json.NewDecoder(req.Body).Decode(&rpc); err != nil {
			t.Fatal(err)
		}
		response := `{"result":"success","arguments":{"version":"3.00","rpc-version":16}}`
		if rpc.Method == "torrent-get" {
			response = string(body)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	torrents, err := client.ReadSafetyTorrents(context.Background())
	if err != nil || len(torrents) != 1 || torrents[0].Status != 6 || torrents[0].Error != 0 ||
		torrents[0].LeftUntilDoneBytes != 0 || len(torrents[0].Files) != 1 ||
		torrents[0].Files[0].Size != 100 || torrents[0].Files[0].Downloaded != 100 {
		t.Fatalf("valid response rejected: %+v, %v", torrents, err)
	}
}

func TestSafetySnapshotReadsIncompleteDirectoryConfiguration(t *testing.T) {
	for _, version := range []string{"3.0", "4.1"} {
		t.Run(version, func(t *testing.T) {
			server := newRPCTestServer(t, version)
			server.incompleteDirOn = true
			server.incompleteDir = "/downloads/.incomplete"
			client := NewClient(Options{BaseURL: "http://transmission.invalid", TimeoutMs: 1000})
			client.http.Transport = server
			snapshot, err := client.ReadSafetySnapshot(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if !snapshot.IncompleteDirKnown || !snapshot.IncompleteDirEnabled || snapshot.IncompleteDir != "/downloads/.incomplete" {
				t.Fatalf("incomplete settings not parsed: %+v", snapshot)
			}
			if len(snapshot.Torrents) != 0 {
				t.Fatalf("unexpected torrents: %+v", snapshot.Torrents)
			}
			for _, method := range server.methods {
				switch method {
				case "session-get", "session_get", "torrent-get", "torrent_get":
				default:
					t.Fatalf("safety snapshot called non-read-only method %q", method)
				}
			}
		})
	}

	client := NewClient(Options{BaseURL: "http://transmission.invalid", TimeoutMs: 1000})
	client.http.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var rpc struct {
			Method string
		}
		if err := json.NewDecoder(req.Body).Decode(&rpc); err != nil {
			t.Fatal(err)
		}
		response := `{"result":"success","arguments":{"version":"3.00","rpc-version":16}}`
		if rpc.Method == "torrent-get" {
			response = `{"result":"success","arguments":{"torrents":[]}}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	snapshot, err := client.ReadSafetySnapshot(context.Background())
	if err != nil || snapshot.IncompleteDirKnown {
		t.Fatalf("missing incomplete configuration must be unknown: %+v, %v", snapshot, err)
	}
}

func TestMutatingRPCTimeoutIsNotRetried(t *testing.T) {
	for _, method := range []string{"torrent-add", "torrent-set-location", "torrent-remove"} {
		t.Run(method, func(t *testing.T) {
			client := NewClient(Options{BaseURL: "http://transmission.invalid", TimeoutMs: 1000})
			calls := 0
			client.http.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				var rpc struct{ Method string }
				if err := json.NewDecoder(req.Body).Decode(&rpc); err != nil {
					t.Fatal(err)
				}
				if rpc.Method == "session-get" {
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(
						`{"result":"success","arguments":{"version":"3.00","rpc-version":16}}`))}, nil
				}
				if rpc.Method == method {
					calls++
					return nil, context.DeadlineExceeded
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"result":"success","arguments":{}}`))}, nil
			})
			_, err := client.call(context.Background(), method, Object{})
			var public *Error
			if !errors.As(err, &public) || public.Code != "TRANSMISSION_UNAVAILABLE" {
				t.Fatalf("expected unavailable, got %v", err)
			}
			if calls != 1 {
				t.Fatalf("mutating RPC %s retried %d times", method, calls)
			}
		})
	}
}

func TestWatcherOnlyAcceptsFullyDownloadedFiles(t *testing.T) {
	for _, file := range []File{{Size: 0, Progress: 1}, {Size: 10, Downloaded: 9, Progress: 1}, {Size: 10, Downloaded: 10, Progress: 0.5}} {
		if completeFile(file) {
			t.Errorf("incomplete file accepted: %+v", file)
		}
	}
	if !completeFile(File{Size: 10, Downloaded: 10, Progress: 1}) {
		t.Fatal("complete file was rejected")
	}
	var err *Error
	if !errors.As(targetConflict(), &err) || err.Code != "DOWNLOAD_TARGET_CONFLICT" {
		t.Fatal("wrong error for occupied target")
	}
}

// Keep the timeout helper imported in case race tests adjust deadlines.
var _ = time.Second

func TestIndependentTaskRPCUsesNumericInstanceID(t *testing.T) {
	for _, version := range []string{"3.0", "4.0", "4.1-beta.2", "4.1"} {
		t.Run(version, func(t *testing.T) {
			ctx := context.Background()
			server := newRPCTestServer(t, version)
			client := NewClient(Options{BaseURL: "http://transmission.invalid", TimeoutMs: 1000})
			client.http.Transport = server
			data, hash := makeTestTorrent(t, "film.mkv", 4)
			if err := client.AddTaskPaused(ctx, "/downloads/task", data); err != nil {
				t.Fatal(err)
			}
			snapshot, err := client.ReadSafetySnapshot(ctx)
			if err != nil || len(snapshot.Torrents) != 1 || snapshot.Torrents[0].RPCID <= 0 {
				t.Fatalf("snapshot %+v %v", snapshot, err)
			}
			id := snapshot.Torrents[0].RPCID
			if err = client.ConfigureTask(ctx, id, "reelshelf-task-1", []int{0}, []int{}); err != nil {
				t.Fatal(err)
			}
			if err = client.ActionTask(ctx, id, "start"); err != nil {
				t.Fatal(err)
			}
			if !server.torrents[hash].started {
				t.Fatal("wrong instance started")
			}
			if err = client.ActionTask(ctx, id, "stop"); err != nil {
				t.Fatal(err)
			}
			if err = client.ActionTask(ctx, id, "remove"); err != nil {
				t.Fatal(err)
			}
			if len(server.torrents) != 0 {
				t.Fatal("torrent not removed")
			}
		})
	}
}
