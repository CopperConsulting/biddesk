// Package main — biddesk: business-grade, AI-powered bidding tool.
//
// The store is a local JSON file (data/bids.json) with atomic writes:
// every save writes a temp file in the same directory and renames it
// into place, so a crash mid-write never leaves a half-written file.
// Live data in data/ is gitignored and never committed.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Bid is one bid/target record, in the ops shape:
// {agency, due (RFC3339), file, id, kind, notes, status, title,
// optional priority (boolean)}.
type Bid struct {
	Agency   string `json:"agency"`
	Due      string `json:"due"`
	File     string `json:"file"`
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Notes    string `json:"notes"`
	Status   string `json:"status"`
	Title    string `json:"title"`
	Priority bool   `json:"priority,omitempty"`
}

// DaysLeft returns whole days from now to the due date (negative when
// past due). ok is false when the record has no parseable due date.
func (b Bid) DaysLeft(now time.Time) (int, bool) {
	if strings.TrimSpace(b.Due) == "" {
		return 0, false
	}
	t, err := time.Parse(time.RFC3339, b.Due)
	if err != nil {
		return 0, false
	}
	return int(t.Sub(now).Hours() / 24), true
}

// DueTime parses Due, or returns the zero time when unparseable.
func (b Bid) DueTime() time.Time {
	t, _ := time.Parse(time.RFC3339, b.Due)
	return t
}

// Store is the JSON-file bid store, guarded by a mutex.
type Store struct {
	mu   sync.RWMutex
	path string
	bids []Bid
	byID map[string]int
}

// LoadStore reads path (which must exist) into a Store.
func LoadStore(path string) (*Store, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read bids store %s: %w", path, err)
	}
	var bids []Bid
	if err := json.Unmarshal(raw, &bids); err != nil {
		return nil, fmt.Errorf("parse bids store %s: %w", path, err)
	}
	s := &Store{path: path, bids: bids, byID: map[string]int{}}
	for i, b := range bids {
		if strings.TrimSpace(b.ID) == "" {
			return nil, fmt.Errorf("bids store %s: entry %d has an empty id", path, i)
		}
		if _, dup := s.byID[b.ID]; dup {
			return nil, fmt.Errorf("bids store %s: duplicate id %q", path, b.ID)
		}
		s.byID[b.ID] = i
	}
	return s, nil
}

// All returns a copy of every bid, sorted by due date (earliest first;
// undated bids last), then by id.
func (s *Store) All() []Bid {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := append([]Bid(nil), s.bids...)
	sort.SliceStable(out, func(i, j int) bool {
		di, dj := out[i].DueTime(), out[j].DueTime()
		if di.IsZero() != dj.IsZero() {
			return !di.IsZero()
		}
		if !di.Equal(dj) {
			return di.Before(dj)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Get returns the bid with id, or false when absent.
func (s *Store) Get(id string) (Bid, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	i, ok := s.byID[id]
	if !ok {
		return Bid{}, false
	}
	return s.bids[i], true
}

// Count returns the number of bids in the store.
func (s *Store) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.bids)
}

// Add inserts b when its id is not already present. It returns true
// when the bid was added. Existing entries are never overwritten.
func (s *Store) Add(b Bid) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.byID[b.ID]; ok {
		return false, nil
	}
	s.bids = append(s.bids, b)
	s.byID[b.ID] = len(s.bids) - 1
	if err := s.saveLocked(); err != nil {
		// Roll back the in-memory insert so store and disk agree.
		delete(s.byID, b.ID)
		s.bids = s.bids[:len(s.bids)-1]
		return false, err
	}
	return true, nil
}

// AddMany inserts each bid whose id is new; returns added/skipped.
func (s *Store) AddMany(in []Bid) (added, skipped int, err error) {
	for _, b := range in {
		ok, err := s.Add(b)
		if err != nil {
			return added, skipped, err
		}
		if ok {
			added++
		} else {
			skipped++
		}
	}
	return added, skipped, nil
}

// saveLocked writes the store atomically (temp file + rename). Caller
// must hold s.mu.
func (s *Store) saveLocked() error {
	raw, err := json.MarshalIndent(s.bids, "", "  ")
	if err != nil {
		return fmt.Errorf("encode bids store: %w", err)
	}
	dir := filepath.Dir(s.path)
	tmp, err := os.CreateTemp(dir, ".bids-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp bids file: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("write temp bids file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("close temp bids file: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("rename bids file into place: %w", err)
	}
	return nil
}

// SyncState records one LaPAC sync run.
type SyncState struct {
	LastSync  string   `json:"lastSync"`
	Source    string   `json:"source"`
	Fetched   int      `json:"fetched"`
	Added     int      `json:"added"`
	Skipped   int      `json:"skipped"`
	Stale     int      `json:"stale"`
	NewIDs    []string `json:"newIds"`
	LastError string   `json:"lastError,omitempty"`
}

// loadSyncState reads data/sync-state.json; a missing file means
// "never synced" (zero value, no error).
func loadSyncState(path string) (SyncState, error) {
	var st SyncState
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return st, fmt.Errorf("read sync state %s: %w", path, err)
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return st, fmt.Errorf("parse sync state %s: %w", path, err)
	}
	return st, nil
}

// saveSyncState writes state atomically.
func saveSyncState(path string, st SyncState) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("encode sync state: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".sync-state-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp sync-state file: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("write temp sync-state file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("close temp sync-state file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("rename sync-state file into place: %w", err)
	}
	return nil
}

// appendSyncLog appends one timestamped line to data/sync.log.
func appendSyncLog(path, line string) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return // logging must never break a sync
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().Format(time.RFC3339), line)
}
