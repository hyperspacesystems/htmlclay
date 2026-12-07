//go:build darwin

package browser

import "os/exec"

func OpenURL(url string) error {
	return exec.Command("open", url).Run()
}

// Reveal shows path in the Finder with the file itself selected.
func Reveal(path string) error {
	return exec.Command("open", "-R", path).Run()
}

// OpenFolder opens dir in the Finder. The caller has checked that dir is a
// folder and not a package, which open would launch.
func OpenFolder(dir string) error {
	return exec.Command("open", dir).Run()
}

// OpenDocument opens a document file in its default app.
func OpenDocument(path string) error {
	return exec.Command("open", path).Run()
}
