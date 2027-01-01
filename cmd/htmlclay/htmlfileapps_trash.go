package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// trashedApp is an app forgotten because its launcher went to the Trash. Its
// window's stored data and its folder wait here until the Trash no longer
// holds the launcher (David, 2026-12-02).
type trashedApp struct {
	ID       string    `json:"id"`
	Launcher string    `json:"launcher"`
	Since    time.Time `json:"since"`
	Paths    []string  `json:"paths"`
}

// trashKeep is the longest the data waits: Finder and the Linux desktops can
// empty items older than 30 days by themselves, and it bounds a Trash this
// computer will not let Hyperclay Desktop look into.
const trashKeep = 30 * 24 * time.Hour

// stillTrashed reports whether t's launcher is still where it went in the
// Trash. A launcher Hyperclay Desktop may not look at counts as still there.
func stillTrashed(t trashedApp, now time.Time) bool {
	if now.Sub(t.Since) > trashKeep {
		return false
	}
	_, err := os.Lstat(t.Launcher)
	return !os.IsNotExist(err)
}

func (a *app) trashedAppsPath() string {
	return filepath.Join(a.rt.configDir, "apps", "trashed.json")
}

func (a *app) readTrashedApps() []trashedApp {
	data, err := os.ReadFile(a.trashedAppsPath())
	if err != nil {
		return nil
	}
	var list []trashedApp
	if json.Unmarshal(data, &list) != nil {
		return nil
	}
	return list
}

func (a *app) writeTrashedApps(list []trashedApp) error {
	path := a.trashedAppsPath()
	if len(list) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	data, err := json.Marshal(list)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// holdTrashedData keeps t's data until its launcher leaves the Trash.
func (a *app) holdTrashedData(t trashedApp) error {
	a.htmlFileApps.trashMu.Lock()
	defer a.htmlFileApps.trashMu.Unlock()
	return a.writeTrashedApps(append(a.readTrashedApps(), t))
}

// emptyTrashedApps deletes what each held app stored once the Trash no longer
// holds its launcher: the Trash was emptied, or the launcher was put back
// (with its record gone it cannot open; installing the file again makes a new
// app), or trashKeep passed.
func (a *app) emptyTrashedApps(now time.Time) {
	a.htmlFileApps.trashMu.Lock()
	defer a.htmlFileApps.trashMu.Unlock()
	list := a.readTrashedApps()
	if len(list) == 0 {
		return
	}
	keep := list[:0]
	for _, t := range list {
		if stillTrashed(t, now) {
			keep = append(keep, t)
			continue
		}
		for _, p := range t.Paths {
			_ = os.RemoveAll(p)
		}
	}
	if err := a.writeTrashedApps(keep); err != nil {
		a.rt.logger.Printf("HTML file apps: could not update the apps waiting in the Trash: %v", err)
	}
}
