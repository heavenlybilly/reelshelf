package fileguard

import (
	"fmt"
	"os"
	"strings"

	"reelshelf/server/internal/storage"
)

// RootIdentity combines the guarded mount identity with the actual directory
// object. Directory size and modification time are intentionally excluded.
func RootIdentity(guard *storage.Guard, kind RootKind, canonicalRoot string) (string, error) {
	info, err := os.Stat(canonicalRoot)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("storage root is not a directory")
	}
	identity, err := FileIdentity(info)
	if err != nil {
		return "", err
	}
	parts := strings.SplitN(identity, ":", 3)
	if len(parts) < 3 || parts[0] == "" || parts[1] == "" {
		return "", fmt.Errorf("root identity unavailable")
	}
	object := parts[0] + ":" + parts[1]
	if mount := StorageIdentity(guard, kind); mount != "" {
		return mount + "|" + object, nil
	}
	return object, nil
}
