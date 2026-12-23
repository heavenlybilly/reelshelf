package downloads

import (
	"errors"
	"os"
	"syscall"
	"testing"
)

func TestDownloadFileErrorsAreTranslatedClearly(t *testing.T) {
	cases := []struct {
		err    error
		code   string
		status int
	}{
		{&os.PathError{Op: "link", Path: "film.mkv", Err: syscall.ENOSPC}, "DOWNLOADS_NO_SPACE", 507},
		{&os.PathError{Op: "mkdir", Path: "film", Err: syscall.EDQUOT}, "DOWNLOADS_NO_SPACE", 507},
		{&os.PathError{Op: "open", Path: "film", Err: syscall.EACCES}, "DOWNLOADS_ACCESS_DENIED", 403},
		{&os.PathError{Op: "link", Path: "film.mkv", Err: syscall.EPERM}, "DOWNLOADS_ACCESS_DENIED", 403},
	}
	for _, tc := range cases {
		var public *Error
		err := mapFileError(tc.err)
		if !errors.As(err, &public) || public.Code != tc.code || public.Status != tc.status || public.Message == "" {
			t.Errorf("%v -> %v", tc.err, err)
		}
	}
	known := &Error{"KNOWN", "known", 409}
	if mapped := mapFileError(known); mapped != known {
		t.Fatalf("existing public error was replaced: %v", mapped)
	}
}
