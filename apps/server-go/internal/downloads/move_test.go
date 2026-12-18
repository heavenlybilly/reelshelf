package downloads

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMoveConfirmsFileAfterLostReplyAndPollingFailure(t *testing.T) {
	location, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	filename := "film.mkv"
	target := filepath.Join(location, filename)
	c := NewClient(Options{BaseURL: "http://transmission.invalid", TimeoutMs: 100})
	moves, reads := 0, 0
	c.http.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var rpc struct{ Method string }
		if err := json.NewDecoder(req.Body).Decode(&rpc); err != nil {
			t.Fatal(err)
		}
		switch rpc.Method {
		case "session-get":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"result":"success","arguments":{"version":"3.00"}}`))}, nil
		case "torrent-set-location":
			moves++
			// The daemon accepted the move, but its RPC response timed out.
			return nil, context.DeadlineExceeded
		case "torrent-get":
			reads++
			switch reads {
			case 1:
				return rpcLocation("/downloads"), nil
			case 2:
				return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader(""))}, nil
			case 3:
				// Seeing the new path alone is insufficient.
				return rpcLocation(location), nil
			default:
				if err := os.WriteFile(target, []byte("movie"), 0600); err != nil {
					t.Fatal(err)
				}
				return rpcLocation(location), nil
			}
		default:
			t.Fatalf("unexpected RPC %s", rpc.Method)
			return nil, nil
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	got, err := c.moveAndWait(ctx, "hash", location, filename, 5)
	if err != nil || got != target || moves != 1 || reads != 4 {
		t.Fatalf("move returned path=%q error=%v moves=%d reads=%d", got, err, moves, reads)
	}
}

func TestMoveReturnsDefinitiveTransmissionRejection(t *testing.T) {
	c := NewClient(Options{BaseURL: "http://transmission.invalid", TimeoutMs: 100})
	calls := 0
	c.http.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"result":"success","arguments":{"version":"3.00"}}`))}, nil
		}
		return &http.Response{StatusCode: 401, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	_, err := c.moveAndWait(context.Background(), "hash", t.TempDir(), "film.mkv", 5)
	var public *Error
	if !errors.As(err, &public) || public.Code != "TRANSMISSION_REJECTED" || calls != 2 {
		t.Fatalf("expected definitive rejection, got %v after %d calls", err, calls)
	}
}

func rpcLocation(path string) *http.Response {
	payload, _ := json.Marshal(Object{"result": "success", "arguments": Object{
		"torrents": []Object{{"downloadDir": path}},
	}})
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(payload)))}
}
