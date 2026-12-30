package config

import (
	"errors"
	"path/filepath"
	"time"
)

// SharedFolder is the shared folder switch for one folder that a sync service
// or a git remote shares with other computers or people (design 2.10). While
// it is on, your apps in the folder ask before new code they did not get from
// you runs. It follows the folder by identity, so a renamed folder keeps it.
type SharedFolder struct {
	Path     string    `json:"path"`
	Identity string    `json:"identity"`
	Service  string    `json:"service"`
	On       bool      `json:"on"`
	At       time.Time `json:"at"`
}

// ErrNoIdentity is returned when a folder's identity cannot be read, so its
// switch could not be found again.
var ErrNoIdentity = errors.New("config: the folder's identity cannot be read")

// SetShared turns the shared switch for dir on or off. identity reads a
// folder's identity (platform.DirIdentity).
func (c *Config) SetShared(dir, service string, on bool, identity func(string) string) error {
	id := identity(dir)
	if id == "" {
		return ErrNoIdentity
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := SharedFolder{Path: dir, Identity: id, Service: service, On: on, At: time.Now().UTC()}
	for i, f := range c.SharedFolders {
		if f.Identity == id {
			c.SharedFolders[i] = entry
			return nil
		}
	}
	c.SharedFolders = append(c.SharedFolders, entry)
	return nil
}

// SharedFolderFor is the switch recorded for dir itself, if any.
func (c *Config) SharedFolderFor(dir string, identity func(string) string) (SharedFolder, bool) {
	id := identity(dir)
	if id == "" {
		return SharedFolder{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, f := range c.SharedFolders {
		if f.Identity == id {
			return f, true
		}
	}
	return SharedFolder{}, false
}

// SharedFoldersOn is the last known path of every folder whose switch is on.
func (c *Config) SharedFoldersOn() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var on []string
	for _, f := range c.SharedFolders {
		if f.On {
			on = append(on, f.Path)
		}
	}
	return on
}

// SharedOn reports whether the nearest folder holding documentPath that has a
// switch has it on. A folder renamed since keeps its switch, and its recorded
// path follows it.
func (c *Config) SharedOn(documentPath string, identity func(string) string) bool {
	return c.SharedFolderOn(filepath.Dir(filepath.Clean(documentPath)), identity)
}

// SharedFolderOn is SharedOn for the folder dir itself: its own switch, or the
// nearest one above it.
func (c *Config) SharedFolderOn(dir string, identity func(string) string) bool {
	f, ok := c.NearestShared(dir, identity)
	return ok && f.On
}

// NearestShared is the switch that applies to the folder dir: its own, or the
// nearest one above it. Its recorded path follows a rename.
func (c *Config) NearestShared(dir string, identity func(string) string) (SharedFolder, bool) {
	c.mu.Lock()
	empty := len(c.SharedFolders) == 0
	c.mu.Unlock()
	if empty {
		return SharedFolder{}, false
	}
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		if id := identity(d); id != "" {
			c.mu.Lock()
			for i, f := range c.SharedFolders {
				if f.Identity == id {
					c.SharedFolders[i].Path = d
					f.Path = d
					c.mu.Unlock()
					return f, true
				}
			}
			c.mu.Unlock()
		}
		if filepath.Dir(d) == d {
			return SharedFolder{}, false
		}
	}
}
