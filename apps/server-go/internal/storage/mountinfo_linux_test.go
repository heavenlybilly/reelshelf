//go:build linux

package storage

import "testing"

func TestParseMountInfoBindMount(t *testing.T) {
	line := `42 24 8:1 /host/media /mnt/media rw,relatime shared:5 master:2 - ext4 /dev/sda1 rw,errors=remount-ro`
	entry, err := parseMountInfoLine(line)
	if err != nil {
		t.Fatal(err)
	}
	if entry.ID != 42 || entry.Target != "/mnt/media" || entry.Root != "/host/media" ||
		entry.FSType != "ext4" || entry.Source != "/dev/sda1" {
		t.Fatalf("unexpected mount entry: %+v", entry)
	}
}
