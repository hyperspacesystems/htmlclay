//go:build linux

package browser

import (
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
)

func OpenURL(url string) error {
	return exec.Command("xdg-open", url).Run()
}

// Reveal asks the freedesktop file manager to show path, selected, and falls back
// to opening its folder when no file manager answers that call.
func Reveal(path string) error {
	item := strings.ReplaceAll((&url.URL{Scheme: "file", Path: path}).String(), ",", "%2C")
	if err := exec.Command("dbus-send", "--session", "--dest=org.freedesktop.FileManager1", "--type=method_call", "/org/freedesktop/FileManager1", "org.freedesktop.FileManager1.ShowItems", "array:string:"+item, "string:").Run(); err == nil {
		return nil
	}
	return OpenURL(filepath.Dir(path))
}

// OpenFolder opens dir in the file manager.
func OpenFolder(dir string) error { return openFile(dir) }

// OpenDocument opens a document file in its default app.
func OpenDocument(path string) error { return openFile(path) }

// openFile hands path to the desktop's default handler as a file URL, through
// gio when it is there and xdg-open otherwise.
func openFile(path string) error {
	item := (&url.URL{Scheme: "file", Path: path}).String()
	if err := exec.Command("gio", "open", item).Run(); err == nil {
		return nil
	}
	return exec.Command("xdg-open", item).Run()
}
