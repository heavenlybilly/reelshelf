package downloads

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestReadFilesRefreshesTransmissionSession(t *testing.T) {
	client := NewClient(Options{BaseURL: "http://transmission.invalid", Username: "reelshelf", Password: "test", TimeoutMs: 1000})
	calls := 0
	client.http.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		user, password, ok := req.BasicAuth()
		if !ok || user != "reelshelf" || password != "test" {
			t.Error("missing Transmission credentials")
		}
		var payload struct {
			Method    string
			Arguments map[string]json.RawMessage
		}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload.Method != "torrent-get" || string(payload.Arguments["ids"]) != `["test-hash"]` {
			t.Errorf("unexpected RPC request: %+v", payload)
		}
		if calls == 1 {
			return &http.Response{StatusCode: 409, Header: http.Header{
				"X-Transmission-Session-Id": []string{"new-session"},
			}, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		if req.Header.Get("X-Transmission-Session-Id") != "new-session" {
			t.Error("session ID was not reused")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{
			"result": "success", "arguments": {"torrents": [{
				"files": [{"length": 10, "bytesCompleted": 4, "name": "film.mkv"}],
				"fileStats": [{"priority": 1}]
			}]}
		}`))}, nil
	})
	files, err := client.ReadFiles(context.Background(), "test-hash")
	if err != nil || len(files) != 1 || files[0].Progress != 0.4 || files[0].Priority != 2 || calls != 2 {
		t.Fatalf("read files: %v, %v, %d calls", files, err, calls)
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

func TestAddSelectsOnlyRequestedVideoThenStartsTorrent(t *testing.T) {
	client := NewClient(Options{BaseURL: "http://transmission.invalid", TimeoutMs: 1000})
	var methods []string
	client.http.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var rpc struct {
			Method    string
			Arguments Object
		}
		if err := json.NewDecoder(req.Body).Decode(&rpc); err != nil {
			t.Fatal(err)
		}
		methods = append(methods, rpc.Method)
		arguments := Object{}
		switch rpc.Method {
		case "torrent-add":
			if rpc.Arguments["paused"] != true || rpc.Arguments["download_dir"] != "/downloads/Film (2016)" {
				t.Errorf("unexpected add arguments: %v", rpc.Arguments)
			}
			arguments = Object{"torrent_added": Object{"hash_string": "hash"}}
		case "torrent-get":
			arguments = Object{"torrents": []any{Object{"files": []any{
				Object{"name": "readme.txt", "length": 1}, Object{"name": "bundle/movie.mkv", "length": 8},
			}}}}
		case "torrent-set":
			files, ok := rpc.Arguments["files_unwanted"].([]any)
			if !ok || len(files) != 1 || files[0] != float64(0) {
				t.Errorf("wrong unwanted files %v", rpc.Arguments)
			}
		case "torrent-rename-path":
			if rpc.Arguments["name"] != "Film (2016).mkv" || rpc.Arguments["path"] != "bundle/movie.mkv" {
				t.Errorf("unexpected rename %v", rpc.Arguments)
			}
		case "torrent-start":
		default:
			t.Errorf("unexpected method %s", rpc.Method)
		}
		body, err := json.Marshal(Object{"result": "success", "arguments": arguments})
		if err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})
	value, err := client.Add(context.Background(), "/downloads", AddInput{OriginalTitle: "Film", ReleaseYear: 2016, SelectedIndex: 1, Metainfo: "fixture"})
	if err != nil || value["hash"] != "hash" {
		t.Fatalf("add result: %v, %v", value, err)
	}
	if got := strings.Join(methods, ","); got != "torrent-add,torrent-get,torrent-set,torrent-rename-path,torrent-start" {
		t.Fatalf("RPC order: %s", got)
	}
}
