package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/klauspost/compress/zstd"
	_ "modernc.org/sqlite"
)

type Index struct {
	db             *sql.DB
	root           string
	mu             sync.RWMutex
	state          string
	watched        map[string]bool
	ledger         *Ledger
	ledgerRevision int64
	titles         sessionTitles
}

func openIndex(root, dir string) (*Index, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "usage.sqlite"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`PRAGMA busy_timeout=5000; PRAGMA journal_mode=WAL;
 CREATE TABLE IF NOT EXISTS files(k TEXT PRIMARY KEY, offset INTEGER, fingerprint TEXT, context BLOB);
 CREATE TABLE IF NOT EXISTS events(k TEXT, pos INTEGER, event BLOB, PRIMARY KEY(k,pos));
 CREATE TABLE IF NOT EXISTS action_files(k TEXT PRIMARY KEY, offset INTEGER, fingerprint TEXT, context BLOB);
 CREATE TABLE IF NOT EXISTS action_records(k TEXT, pos INTEGER, thread TEXT, turn TEXT, record BLOB, PRIMARY KEY(k,pos));
 CREATE INDEX IF NOT EXISTS action_records_by_turn ON action_records(thread,turn);
 CREATE TABLE IF NOT EXISTS version(id INTEGER PRIMARY KEY, revision INTEGER, updated TEXT);
 INSERT OR IGNORE INTO version VALUES(1,0,'');`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Index{db: db, root: root, state: "indexing", watched: map[string]bool{}}, nil
}

// Sample the beginning and the last indexed bytes to detect replacements
// without rereading the entire file on every append.
func fingerprint(f *os.File, n int64) string {
	h := sha256.New()
	size := min(n, 256)
	io.Copy(h, io.NewSectionReader(f, 0, size))
	io.Copy(h, io.NewSectionReader(f, n-size, size))
	return fmt.Sprintf("%x", h.Sum(nil))
}

func rolloutName(name string) string {
	name = strings.TrimSuffix(name, ".zst")
	if strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, ".jsonl") {
		return name
	}
	return ""
}

func (s *Index) ingest(name string) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	// Keep the same key across archive moves and changes in compression format.
	base, compressed := strings.CutSuffix(filepath.Base(name), ".zst")
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(filepath.Join(s.root, base))))
	var sourceSig string
	if compressed {
		if st.Size() == 0 {
			return io.ErrUnexpectedEOF
		}
		sourceSig = fmt.Sprintf("zstd:%d:%d:%s", st.Size(), st.ModTime().UnixNano(), fingerprint(f, st.Size()))
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var offset int64
	var sig string
	var raw []byte
	var c Context
	var actions actionContext
	err = tx.QueryRow("SELECT offset,fingerprint,context FROM files WHERE k=?", key).Scan(&offset, &sig, &raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	unchangedArchive := compressed && sig == sourceSig
	previousOffset := offset
	// Compressed inputs are replayed from the start when their representation changes.
	reset := err == nil && !unchangedArchive && (compressed || st.Size() < offset || fingerprint(f, offset) != sig)
	if reset {
		if _, err = tx.Exec("DELETE FROM events WHERE k=?", key); err != nil {
			return err
		}
		if _, err = tx.Exec("DELETE FROM action_records WHERE k=?", key); err != nil {
			return err
		}
		offset = 0
	} else if raw != nil {
		if err = json.Unmarshal(raw, &c); err != nil {
			return err
		}
	}
	var actionRaw []byte
	var actionsOffset int64
	var actionsSig string
	backfill := false
	if !reset {
		err = tx.QueryRow("SELECT offset,fingerprint,context FROM action_files WHERE k=?", key).Scan(&actionsOffset, &actionsSig, &actionRaw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		// An older executable may have advanced or replaced the usage index.
		if actionRaw != nil && (actionsOffset != offset || actionsSig != sig) {
			if _, err = tx.Exec("DELETE FROM action_records WHERE k=?", key); err != nil {
				return err
			}
			actionRaw = nil
			backfill = true
		}
		if actionRaw != nil {
			if err := json.Unmarshal(actionRaw, &actions); err != nil {
				return err
			}
		}
	}
	backfill = backfill || offset > 0 && actionRaw == nil
	if backfill {
		indexed, err := replayActions(tx, key, f, st.Size(), offset, compressed, &actions)
		if err != nil {
			return err
		}
		if indexed != offset {
			return io.ErrUnexpectedEOF
		}
	}
	if unchangedArchive || !compressed && st.Size() == offset && !reset {
		if !backfill {
			return nil
		}
		return commitIndex(tx, key, offset, sig, actions)
	}

	start := offset
	var input io.Reader = io.NewSectionReader(f, offset, st.Size()-offset)
	if compressed {
		decoder, err := zstd.NewReader(input, zstd.WithDecoderConcurrency(1))
		if err != nil {
			return err
		}
		defer decoder.Close()
		input = decoder
	}
	offset, err = readRollout(input, start, func(pos int64, line []byte, oversized bool) error {
		e, keep, parseErr := parse(line, &c)
		if oversized || parseErr != nil {
			e = Event{Context: c, Kind: "bad"}
			keep = true
			line = nil
		}
		if keep {
			data, _ := json.Marshal(e)
			if _, err := tx.Exec("INSERT INTO events VALUES(?,?,?)", key, pos, data); err != nil {
				return err
			}
		}
		return indexAction(tx, key, pos, line, &actions)
	})
	if err != nil {
		return err
	}
	if reset && (compressed || strings.HasPrefix(sig, "zstd:")) && offset < previousOffset {
		return io.ErrUnexpectedEOF
	}
	if !compressed && offset == start && !reset && !backfill {
		return nil
	}
	// Commit the events, reader state, and revision together so retries resume safely.
	raw, _ = json.Marshal(c)
	if !compressed {
		sourceSig = fingerprint(f, offset)
	}
	if _, err = tx.Exec("INSERT OR REPLACE INTO files VALUES(?,?,?,?)", key, offset, sourceSig, raw); err != nil {
		return err
	}
	return commitIndex(tx, key, offset, sourceSig, actions)
}

func replayActions(tx *sql.Tx, key string, f *os.File, size, offset int64, compressed bool, actions *actionContext) (int64, error) {
	var input io.Reader = io.NewSectionReader(f, 0, size)
	if compressed {
		decoder, err := zstd.NewReader(input, zstd.WithDecoderConcurrency(1))
		if err != nil {
			return 0, err
		}
		defer decoder.Close()
		input = decoder
	}
	return readRollout(io.LimitReader(input, offset), 0, func(pos int64, line []byte, oversized bool) error {
		if oversized {
			line = nil
		}
		return indexAction(tx, key, pos, line, actions)
	})
}

func readRollout(input io.Reader, offset int64, consume func(int64, []byte, bool) error) (int64, error) {
	reader := bufio.NewReaderSize(input, 65536)
	for {
		var line bytes.Buffer
		var count int
		var oversized bool
		for {
			frag, readErr := reader.ReadSlice('\n')
			count += len(frag)
			if count <= 32<<20 {
				line.Write(frag)
			} else {
				oversized = true
			}
			if readErr == bufio.ErrBufferFull {
				continue
			}
			if readErr == io.EOF {
				// Leave an unterminated record for the next append.
				count = 0
			} else if readErr != nil {
				return offset, readErr
			}
			break
		}
		if count == 0 {
			return offset, nil
		}
		if err := consume(offset, line.Bytes(), oversized); err != nil {
			return offset, err
		}
		offset += int64(count)
	}
}

func commitIndex(tx *sql.Tx, key string, offset int64, signature string, actions actionContext) error {
	raw, err := json.Marshal(actions)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT OR REPLACE INTO action_files VALUES(?,?,?,?)", key, offset, signature, raw); err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE version SET revision=revision+1,updated=?", time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Index) setState(v string) { s.mu.Lock(); s.state = v; s.mu.Unlock() }
func (s *Index) scan(w *fsnotify.Watcher) {
	state := "ready"
	paths := map[string]string{}
	for _, sub := range []string{"sessions", "archived_sessions"} {
		root := filepath.Join(s.root, sub)
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if w != nil && !s.watched[p] {
					if w.Add(p) == nil {
						s.watched[p] = true
					}
				}
				return nil
			}
			if name := rolloutName(d.Name()); name != "" {
				previous := paths[name]
				if previous == "" || strings.HasSuffix(previous, ".zst") && strings.HasSuffix(p, ".jsonl") {
					paths[name] = p
				}
			}
			return nil
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			if errors.Is(err, fs.ErrPermission) {
				state = "permission"
			} else {
				state = "partial"
			}
		}
	}
	for _, p := range paths {
		if err := s.ingest(p); errors.Is(err, fs.ErrPermission) {
			state = "permission"
		} else if err != nil && state != "permission" {
			state = "partial"
		}
	}
	if len(paths) == 0 && state == "ready" {
		state = "waiting"
	}
	s.setState(state)
}
func (s *Index) run(ctx context.Context) {
	w, err := fsnotify.NewWatcher()
	var events <-chan fsnotify.Event
	var errs <-chan error
	if err == nil {
		defer w.Close()
		events = w.Events
		errs = w.Errors
	}
	s.scan(w)
	// A periodic scan recovers from missed watcher notifications.
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	pending := time.NewTicker(250 * time.Millisecond)
	defer pending.Stop()
	dirty := false
	changed := map[string]bool{}
	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			if event.Op&(fsnotify.Write|fsnotify.Create) != 0 && rolloutName(filepath.Base(event.Name)) != "" {
				if strings.HasSuffix(event.Name, ".jsonl") {
					changed[event.Name] = true
				} else {
					dirty = true
				}
			} else if event.Op&(fsnotify.Create|fsnotify.Remove|fsnotify.Rename) != 0 {
				delete(s.watched, event.Name)
				dirty = true
			}
		case _, ok := <-errs:
			if !ok {
				errs = nil
			}
			dirty = true
		case <-tick.C:
			s.scan(w)
		case <-pending.C:
			if dirty {
				s.scan(w)
				dirty = false
			} else {
				for p := range changed {
					if err := s.ingest(p); err != nil {
						s.setState("partial")
					} else {
						s.mu.Lock()
						if s.state == "waiting" {
							s.state = "ready"
						}
						s.mu.Unlock()
					}
				}
			}
			clear(changed)
		}
	}
}
