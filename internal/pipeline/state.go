package pipeline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// BookStatus is the persisted state of one book/part.
type BookStatus string

const (
	StatusDone    BookStatus = "done"
	StatusFailed  BookStatus = "failed"
	StatusSkipped BookStatus = "skipped"
)

// BookState is the per-ASIN result.
type BookState struct {
	ASIN       string     `json:"asin"`
	ParentASIN string     `json:"parentAsin,omitempty"`
	Title      string     `json:"title"`
	Status     BookStatus `json:"status"`
	Mode       string     `json:"mode,omitempty"`
	Path       string     `json:"path,omitempty"`
	Bytes      int64      `json:"bytes,omitempty"`
	Duration   float64    `json:"duration,omitempty"`
	Chapters   int        `json:"chapters,omitempty"`
	HasCover   bool       `json:"hasCover,omitempty"`
	Error      string     `json:"error,omitempty"`
	UpdatedAt  time.Time  `json:"updatedAt"`
}

// State is the persisted pipeline state.
type State struct {
	Version int                   `json:"version"`
	LastRun time.Time             `json:"lastRun,omitempty"`
	Books   map[string]*BookState `json:"books"`
}

// LoadState reads a state file, returning an empty state if it does not exist.
func LoadState(path string) (*State, error) {
	st := &State{Version: 1, Books: map[string]*BookState{}}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(raw, st); err != nil {
		return nil, err
	}
	if st.Books == nil {
		st.Books = map[string]*BookState{}
	}
	return st, nil
}

// Save writes the state atomically with 0600 permissions.
func (s *State) Save(path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".audiliberate-state-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(raw); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// Set records a result.
func (s *State) Set(b *BookState) {
	b.UpdatedAt = time.Now().UTC()
	s.Books[b.ASIN] = b
}
