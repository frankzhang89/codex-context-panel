package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type sessionTitles struct {
	mu       sync.Mutex
	file     os.FileInfo
	byID     map[string]string
	revision int64
}

// Titles change independently of usage and stay outside the SQLite index.
func (t *sessionTitles) read(root string) (map[string]string, int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	path := filepath.Join(root, "session_index.jsonl")
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		t.update(nil, nil)
		return t.byID, t.revision
	}
	if err != nil || (t.file != nil && info.ModTime().Equal(t.file.ModTime()) && info.Size() == t.file.Size() && os.SameFile(info, t.file)) {
		return t.byID, t.revision
	}
	file, err := os.Open(path)
	if err != nil {
		return t.byID, t.revision
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil {
		return t.byID, t.revision
	}
	titles := make(map[string]string)
	lines := bufio.NewScanner(io.LimitReader(file, info.Size()))
	lines.Buffer(make([]byte, 4096), 1<<20)
	for lines.Scan() {
		var entry struct {
			ID   string `json:"id"`
			Name string `json:"thread_name"`
		}
		if json.Unmarshal(lines.Bytes(), &entry) == nil && entry.ID != "" {
			titles[entry.ID] = strings.TrimSpace(entry.Name)
		}
	}
	if lines.Err() == nil {
		t.update(info, titles)
	}
	return t.byID, t.revision
}

func (t *sessionTitles) update(file os.FileInfo, titles map[string]string) {
	t.file = file
	if !maps.Equal(t.byID, titles) {
		t.byID = titles
		t.revision++
	}
}
