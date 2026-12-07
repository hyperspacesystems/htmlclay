package appwindow

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// windowStore is what a window remembers between launches, in window.json in
// the app's own data folder, which Uninstall deletes.
type windowStore struct {
	path   string
	Zoom   float64 `json:"zoom,omitempty"`
	Width  int     `json:"width,omitempty"`
	Height int     `json:"height,omitempty"`
}

func openWindowStore(dir string) *windowStore {
	s := &windowStore{path: filepath.Join(dir, "window.json")}
	if data, err := os.ReadFile(s.path); err == nil {
		json.Unmarshal(data, s)
	}
	if s.Zoom < 0.5 || s.Zoom > 3 {
		s.Zoom = 0
	}
	if s.Width < 200 || s.Width > 20000 || s.Height < 200 || s.Height > 20000 {
		s.Width, s.Height = 0, 0
	}
	return s
}

func (s *windowStore) save() {
	data, err := json.Marshal(s)
	if err != nil {
		return
	}
	if os.MkdirAll(filepath.Dir(s.path), 0o700) != nil {
		return
	}
	tmp := s.path + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		os.Rename(tmp, s.path)
	}
}
