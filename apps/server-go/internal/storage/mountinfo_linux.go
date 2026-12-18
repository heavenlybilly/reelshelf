//go:build linux

package storage

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

func readMountInfo() ([]MountEntry, error) {
	file, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var entries []MountEntry
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		entry, err := parseMountInfoLine(scanner.Text())
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, scanner.Err()
}

func parseMountInfoLine(line string) (MountEntry, error) {
	before, after, ok := strings.Cut(line, " - ")
	if !ok {
		return MountEntry{}, fmt.Errorf("invalid mountinfo line")
	}
	fields := strings.Fields(before)
	if len(fields) < 6 {
		return MountEntry{}, fmt.Errorf("invalid mountinfo fields")
	}
	afterFields := strings.Fields(after)
	if len(afterFields) < 2 {
		return MountEntry{}, fmt.Errorf("invalid mountinfo superblock")
	}
	id, _ := strconv.Atoi(fields[0])
	return MountEntry{
		ID:     id,
		Device: fields[2],
		Root:   unescapeMountPath(fields[3]),
		Target: unescapeMountPath(fields[4]),
		FSType: unescapeMountPath(afterFields[0]),
		Source: unescapeMountPath(afterFields[1]),
	}, nil
}

func unescapeMountPath(value string) string {
	if !strings.Contains(value, `\`) {
		return value
	}
	var result strings.Builder
	for i := 0; i < len(value); i++ {
		if value[i] == '\\' && i+3 < len(value) {
			if code, err := strconv.ParseUint(value[i+1:i+4], 8, 8); err == nil {
				result.WriteByte(byte(code))
				i += 3
				continue
			}
		}
		result.WriteByte(value[i])
	}
	return result.String()
}
