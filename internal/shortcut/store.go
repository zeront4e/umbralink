package shortcut

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

type storeFile struct {
	Version   int        `json:"version"`
	Shortcuts []Shortcut `json:"shortcuts"`
}

// Store persists shortcuts in a private JSON file.
type Store struct {
	path string
	mu   sync.Mutex
}

// NewStore opens or creates the store at path. The file is created on the
// first save; a missing file is simply empty.
func NewStore(path string) *Store {
	return &Store{path: path}
}

func (s *Store) loadLocked() ([]Shortcut, error) {
	data, err := os.ReadFile(s.path)

	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("shortcut: read store: %w", err)
	}

	var f storeFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("shortcut: decode store: %w", err)
	}

	return f.Shortcuts, nil
}

func (s *Store) saveLocked(list []Shortcut) error {
	sort.SliceStable(list, func(i, j int) bool {
		return strings.ToLower(list[i].Label) < strings.ToLower(list[j].Label)
	})

	if list == nil {
		list = []Shortcut{}
	}

	data, err := json.MarshalIndent(storeFile{Version: 1, Shortcuts: list}, "", "  ")
	if err != nil {
		return fmt.Errorf("shortcut: encode store: %w", err)
	}

	data = append(data, '\n')

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("shortcut: create store directory: %w", err)
	}

	f, err := os.CreateTemp(dir, ".shortcuts-*.tmp")
	if err != nil {
		return fmt.Errorf("shortcut: create temporary store: %w", err)
	}

	tmp := f.Name()
	defer os.Remove(tmp)

	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return fmt.Errorf("shortcut: protect temporary store: %w", err)
	}

	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("shortcut: write temporary store: %w", err)
	}

	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("shortcut: sync temporary store: %w", err)
	}

	if err := f.Close(); err != nil {
		return fmt.Errorf("shortcut: close temporary store: %w", err)
	}

	if err := os.Rename(tmp, s.path); err != nil {
		return fmt.Errorf("shortcut: install store: %w", err)
	}

	return nil
}

// List returns all shortcuts.
func (s *Store) List() ([]Shortcut, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	list, err := s.loadLocked()
	if err != nil {
		return nil, err
	}

	return append([]Shortcut(nil), list...), nil
}

// Get returns one shortcut by id.
func (s *Store) Get(id string) (Shortcut, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	list, err := s.loadLocked()
	if err != nil {
		return Shortcut{}, err
	}

	for _, rec := range list {
		if rec.ID == id {
			return rec, nil
		}
	}

	return Shortcut{}, ErrNotFound
}

// Save inserts or replaces one shortcut. It enforces one shortcut per service.
func (s *Store) Save(rec Shortcut) (Shortcut, error) {
	if err := rec.Validate(); err != nil {
		return Shortcut{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	list, err := s.loadLocked()
	if err != nil {
		return Shortcut{}, err
	}

	key := rec.Service.Key()
	replaced := false
	out := make([]Shortcut, 0, len(list)+1)

	for _, existing := range list {
		if existing.ID == rec.ID {
			if rec.CreatedAt == 0 {
				rec.CreatedAt = existing.CreatedAt
			}

			out = append(out, rec)

			replaced = true

			continue
		}

		if existing.Service.Key() == key {
			return Shortcut{}, fmt.Errorf("%w: this service already has a shortcut", ErrInvalid)
		}

		out = append(out, existing)
	}

	if !replaced {
		out = append(out, rec)
	}

	if err := s.saveLocked(out); err != nil {
		return Shortcut{}, err
	}

	return rec, nil
}

// Delete removes a shortcut by id.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	list, err := s.loadLocked()
	if err != nil {
		return err
	}

	out := make([]Shortcut, 0, len(list))
	found := false

	for _, rec := range list {
		if rec.ID == id {
			found = true
			continue
		}

		out = append(out, rec)
	}

	if !found {
		return ErrNotFound
	}

	return s.saveLocked(out)
}

// FindByService returns the shortcut for a service, if any.
func (s *Store) FindByService(ref ServiceRef) (Shortcut, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	list, err := s.loadLocked()
	if err != nil {
		return Shortcut{}, false, err
	}

	key := ref.Key()

	for _, rec := range list {
		if rec.Service.Key() == key {
			return rec, true, nil
		}
	}

	return Shortcut{}, false, nil
}
