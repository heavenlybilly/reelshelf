package downloads

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
)

type PreviewFile struct {
	Index int    `json:"index"`
	Video bool   `json:"isVideo"`
	Name  string `json:"name"`
	Size  int64  `json:"sizeBytes"`
}

type Preview struct {
	Files     []PreviewFile `json:"files"`
	Hash      string        `json:"infoHash"`
	Name      string        `json:"name"`
	Suggested *int          `json:"suggestedFileIndex"`
	Total     int64         `json:"totalSizeBytes"`
}

type entry struct {
	key   string
	value any
}
type dictionary []entry

func (d dictionary) get(key string) any {
	for i := len(d) - 1; i >= 0; i-- {
		if d[i].key == key {
			return d[i].value
		}
	}
	return nil
}
func (d dictionary) preferred(first, second string) any {
	if v := d.get(first); v != nil {
		return v
	}
	return d.get(second)
}

type torrentDecoder struct {
	data                    []byte
	pos, infoStart, infoEnd int
}

var invalidEncoding = errors.New("invalid torrent encoding")

const maxSafeInteger = int64(9007199254740991)

func bencodeNumber(text []byte, signed bool) (int64, error) {
	if len(text) == 0 {
		return 0, invalidEncoding
	}
	n, err := strconv.ParseInt(string(text), 10, 64)
	if err != nil || n > maxSafeInteger || n < -maxSafeInteger || (!signed && n < 0) || strconv.FormatInt(n, 10) != string(text) {
		return 0, invalidEncoding
	}
	return n, nil
}

func (d *torrentDecoder) stringValue() ([]byte, error) {
	end := bytes.IndexByte(d.data[d.pos:], ':')
	if end < 0 {
		return nil, invalidEncoding
	}
	length, err := bencodeNumber(d.data[d.pos:d.pos+end], false)
	start := d.pos + end + 1
	if err != nil || length > int64(len(d.data)-start) {
		return nil, invalidEncoding
	}
	d.pos = start + int(length)
	return d.data[start:d.pos], nil
}

func (d *torrentDecoder) value(depth int) (any, error) {
	if depth > 64 || d.pos >= len(d.data) {
		return nil, invalidEncoding
	}
	switch d.data[d.pos] {
	case 'i':
		d.pos++
		end := bytes.IndexByte(d.data[d.pos:], 'e')
		if end < 0 {
			return nil, invalidEncoding
		}
		n, err := bencodeNumber(d.data[d.pos:d.pos+end], true)
		d.pos += end + 1
		return n, err
	case 'l':
		d.pos++
		list := []any{}
		for d.pos < len(d.data) && d.data[d.pos] != 'e' {
			value, err := d.value(depth + 1)
			if err != nil {
				return nil, err
			}
			list = append(list, value)
		}
		if d.pos >= len(d.data) {
			return nil, invalidEncoding
		}
		d.pos++
		return list, nil
	case 'd':
		d.pos++
		values := dictionary{}
		for d.pos < len(d.data) && d.data[d.pos] != 'e' {
			key, err := d.stringValue()
			if err != nil {
				return nil, err
			}
			start := d.pos
			value, err := d.value(depth + 1)
			if err != nil {
				return nil, err
			}
			if depth == 0 && string(key) == "info" {
				d.infoStart, d.infoEnd = start, d.pos
			}
			values = append(values, entry{string(key), value})
		}
		if d.pos >= len(d.data) {
			return nil, invalidEncoding
		}
		d.pos++
		return values, nil
	default:
		return d.stringValue()
	}
}

func ParseTorrent(data []byte) (Preview, error) {
	d := torrentDecoder{data: data}
	value, err := d.value(0)
	root, ok := value.(dictionary)
	if err != nil || !ok || d.pos != len(data) || d.infoEnd <= d.infoStart {
		return Preview{}, invalidTorrent()
	}
	info, ok := root.get("info").(dictionary)
	if !ok {
		return Preview{}, invalidTorrent()
	}
	name := btext(info.preferred("name.utf-8", "name"))
	if name == "" {
		return Preview{}, invalidTorrent()
	}
	preview := Preview{Files: []PreviewFile{}, Name: name}
	hash := sha1.Sum(data[d.infoStart:d.infoEnd])
	preview.Hash = hex.EncodeToString(hash[:])
	add := func(name string, length any) error {
		size, ok := length.(int64)
		if !ok || size < 0 || name == "" || preview.Total > maxSafeInteger-size {
			return invalidTorrent()
		}
		preview.Files = append(preview.Files, PreviewFile{len(preview.Files), isVideo(name), name, size})
		preview.Total += size
		return nil
	}
	if list, ok := info.get("files").([]any); ok {
		for _, raw := range list {
			item, ok := raw.(dictionary)
			if !ok {
				return Preview{}, invalidTorrent()
			}
			path, ok := item.preferred("path.utf-8", "path").([]any)
			if !ok || len(path) == 0 {
				return Preview{}, invalidTorrent()
			}
			parts := make([]string, len(path))
			for i, value := range path {
				parts[i] = btext(value)
				if parts[i] == "" {
					return Preview{}, invalidTorrent()
				}
			}
			if err := add(strings.Join(parts, "/"), item.get("length")); err != nil {
				return Preview{}, err
			}
		}
	} else if tree := info.get("file tree"); tree != nil {
		if err := walkTree(tree, "", add); err != nil {
			return Preview{}, err
		}
	} else if err := add(name, info.get("length")); err != nil {
		return Preview{}, err
	}
	videos := 0
	for _, file := range preview.Files {
		if file.Video {
			index := file.Index
			preview.Suggested = &index
			videos++
		}
	}
	if videos != 1 {
		preview.Suggested = nil
	}
	return preview, nil
}

func walkTree(value any, parent string, add func(string, any) error) error {
	children, ok := value.(dictionary)
	if !ok {
		return invalidTorrent()
	}
	for _, child := range children {
		if child.key == "" {
			attr, ok := child.value.(dictionary)
			if !ok {
				return invalidTorrent()
			}
			if err := add(parent, attr.get("length")); err != nil {
				return err
			}
			continue
		}
		name := child.key
		if parent != "" {
			name = parent + "/" + name
		}
		if err := walkTree(child.value, name, add); err != nil {
			return err
		}
	}
	return nil
}
func invalidTorrent() error {
	return &Error{"TORRENT_FILE_INVALID", "Не удалось прочитать содержимое .torrent-файла.", 400}
}
func btext(value any) string {
	b, _ := value.([]byte)
	return strings.TrimSpace(strings.ToValidUTF8(string(b), "�"))
}
func isVideo(name string) bool {
	return slices.Contains([]string{".avi", ".m4v", ".mkv", ".mov", ".mp4", ".mpeg", ".mpg", ".webm", ".wmv"}, fileExtension(name))
}
