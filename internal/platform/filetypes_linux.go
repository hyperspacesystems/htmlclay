package platform

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/panphora/htmlclay/internal/pagename"
	"github.com/panphora/htmlclay/packaging"
)

const desktopID = "htmlclay.desktop"

// oldGlob is the only ending in the file type that install.sh wrote up to 2.4.0.
const (
	oldGlob = `<glob pattern="*.htmlclay"/>`
	newGlob = `<glob pattern="*` + pagename.New + `"/>`
)

// oldAppName is what install.sh wrote before the app was called Hyperclay Desktop.
const oldAppName = "HTML Clay"

var mimeLine = regexp.MustCompile(`(?m)^MimeType=.*$`)

func readFileTypes() FileTypeState {
	state := FileTypeState{Default: "unknown"}
	if out, err := exec.Command("xdg-mime", "query", "default", "application/x-htmlclay").Output(); err == nil {
		if strings.TrimSpace(string(out)) == desktopID {
			state.Default = "htmlclay"
		} else {
			state.Default = "other"
		}
	}
	if data, err := os.ReadFile(desktopFilePath()); err == nil {
		state.HTMLOpenWith = strings.Contains(string(mimeLine.Find(data)), "text/html")
	}
	return state
}

func makeDefault(string) error {
	return exec.Command("xdg-mime", "default", desktopID, "application/x-htmlclay").Run()
}

func stopOpening() error {
	out, err := exec.Command("xdg-settings", "get", "default-web-browser").Output()
	if err != nil {
		return err
	}
	browser := strings.TrimSpace(string(out))
	if browser == "" || browser == desktopID {
		return os.ErrNotExist
	}
	return exec.Command("xdg-mime", "default", browser, "application/x-htmlclay").Run()
}

func setHTMLOpenWith(_ string, on bool) error {
	path := desktopFilePath()
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	line := "MimeType=application/x-htmlclay;"
	if on {
		line += "text/html;"
	}
	updated := data
	if mimeLine.Match(data) {
		updated = mimeLine.ReplaceAll(data, []byte(line))
	} else {
		updated = append(append(data, '\n'), line+"\n"...)
	}
	if err := os.WriteFile(path, updated, 0o644); err != nil {
		return err
	}
	_ = exec.Command("update-desktop-database", filepath.Dir(path)).Run()
	return nil
}

// registerFileTypes gives the menu entry and the file type of a copy installed
// under the old name the app's name now, adds the .hyperclay ending to the file type,
// and brings its uninstall.sh up to date, which up to 2.4.0 does not know the
// program's new name. install.sh wrote these
// files and still owns them, and an update replaces only the program.
func registerFileTypes(exePath string, _ FileTypeOptions) error {
	mime := filepath.Join(dataDir(), "mime")
	return errors.Join(
		pointMenuEntry(desktopFilePath(), exePath),
		updateInstalled(desktopFilePath(), func(text string) string {
			return strings.Replace(text, "\nName="+oldAppName+"\n", "\nName=Hyperclay Desktop\n", 1)
		}, "update-desktop-database", filepath.Dir(desktopFilePath())),
		updateInstalled(filepath.Join(mime, "packages", "htmlclay-mime.xml"), func(text string) string {
			text = strings.Replace(text, "<comment>"+oldAppName+" File</comment>", "<comment>Hyperclay Desktop File</comment>", 1)
			if strings.Contains(text, newGlob) {
				return text
			}
			return strings.Replace(text, oldGlob, newGlob+"\n    "+oldGlob, 1)
		}, "update-mime-database", mime),
		refreshUninstall(filepath.Join(dataDir(), "htmlclay", "release", "uninstall.sh")),
	)
}

// refreshUninstall replaces the uninstall.sh that the website's install command
// keeps at path with this version's.
func refreshUninstall(path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || bytes.Equal(data, packaging.Uninstall) {
		return err
	}
	return os.WriteFile(path, packaging.Uninstall, 0o755)
}

var execLine = regexp.MustCompile(`(?m)^Exec="([^"\n]+)" %f$`)

// pointMenuEntry names exe in the menu entry when the entry runs it by a link,
// which is what the program's old name becomes (internal/ownfile). An entry that
// runs something else is the person's own.
func pointMenuEntry(path, exe string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	line := execLine.FindSubmatch(data)
	if line == nil || string(line[1]) == exe {
		return nil
	}
	if real, err := filepath.EvalSymlinks(string(line[1])); err != nil || real != exe {
		return nil
	}
	if err := os.WriteFile(path, bytes.Replace(data, line[0], []byte(`Exec="`+exe+`" %f`), 1), 0o644); err != nil {
		return err
	}
	_ = exec.Command("update-desktop-database", filepath.Dir(path)).Run()
	return nil
}

// updateInstalled writes what change makes of the file at path and runs refresh on
// dir. A file that is missing, or that change leaves alone because the person
// changed it, stays as it is.
func updateInstalled(path string, change func(string) string, refresh, dir string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	updated := change(string(data))
	if updated == string(data) {
		return nil
	}
	if err := os.WriteFile(path, []byte(updated), 0o644); err != nil {
		return err
	}
	_ = exec.Command(refresh, dir).Run()
	return nil
}

func desktopFilePath() string { return filepath.Join(dataDir(), "applications", desktopID) }

func dataDir() string {
	if base := os.Getenv("XDG_DATA_HOME"); base != "" {
		return base
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share")
}
