package htmlfileapps

import (
	"os"
	"path/filepath"
	"strings"
)

// LaunchersIn lists the launchers directly in folder whose install id is id,
// whatever the person renamed them to: app bundles on a Mac, Start menu
// shortcuts on Windows and desktop files on Linux. A folder that is gone lists none.
func LaunchersIn(folder, id string) []string {
	if folder == "" || !ValidID(id) {
		return nil
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		switch strings.ToLower(filepath.Ext(e.Name())) {
		case ".lnk", ".desktop":
			if !e.Type().IsRegular() {
				continue
			}
		case ".app":
			if !e.IsDir() {
				continue
			}
		default:
			continue
		}
		if p := filepath.Join(folder, e.Name()); InstallIDOf(p) == id {
			out = append(out, p)
		}
	}
	return out
}
