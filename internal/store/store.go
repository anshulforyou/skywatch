// Package store persists the last snapshot per target.
//
// Persistence is what makes the diff survive a restart. A monitor that keeps its
// baseline only in memory silently re-baselines on every deploy, which means a
// change made during a restart window is never reported by anyone.
package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/anshulforyou/skywatch/internal/watch"
)

type Store struct {
	dir string
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create state dir %s: %w", dir, err)
	}
	return &Store{dir: dir}, nil
}

// Load returns the last stored snapshot for a target. A missing file is not an
// error: it means this is the first observation, and the caller establishes a
// baseline instead of reporting every field as new.
func (s *Store) Load(target string) (watch.Snapshot, error) {
	var snap watch.Snapshot
	b, err := os.ReadFile(s.path(target))
	if os.IsNotExist(err) {
		return watch.Snapshot{}, nil
	}
	if err != nil {
		return snap, fmt.Errorf("read snapshot for %s: %w", target, err)
	}
	if err := json.Unmarshal(b, &snap); err != nil {
		return watch.Snapshot{}, fmt.Errorf("parse stored snapshot for %s: %w", target, err)
	}
	return snap, nil
}

// Save writes atomically. A half-written snapshot file would be parsed as a
// corrupt baseline on the next run and produce a burst of false changes.
func (s *Store) Save(snap watch.Snapshot) error {
	b, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return fmt.Errorf("encode snapshot for %s: %w", snap.Target, err)
	}

	final := s.path(snap.Target)
	tmp, err := os.CreateTemp(s.dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp snapshot: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return fmt.Errorf("write temp snapshot: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("sync temp snapshot: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp snapshot: %w", err)
	}
	if err := os.Rename(tmpName, final); err != nil {
		return fmt.Errorf("commit snapshot for %s: %w", snap.Target, err)
	}
	return nil
}

func (s *Store) path(target string) string {
	return filepath.Join(s.dir, sanitise(target)+".json")
}

func sanitise(name string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		default:
			return '_'
		}
	}, name)
}
