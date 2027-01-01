package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/pagename"
	"github.com/panphora/htmlclay/internal/session"
)

// maxTemplateNameTries is how many free names a new file tries:
// kanban.hyperclay, then kanban-2.hyperclay up to kanban-99.hyperclay.
const maxTemplateNameTries = 99

// newFileDir is ~/htmlclay, made if missing, and refused when it leads outside
// home, where Hyperclay Desktop could not open what it writes.
func (a *app) newFileDir() (string, *appcore.Refusal) {
	dir := a.appDataDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		a.rt.logger.Printf("Could not make %s for a new document: %v", dir, err)
		return "", &appcore.Refusal{Code: appcore.RefuseFailed}
	}
	// ~/htmlclay may be a link to another drive. Hyperclay Desktop only opens files
	// inside home, so refuse before writing a document it could not open.
	if real, err := resolveSymlinks(dir); err != nil {
		a.rt.logger.Printf("Could not resolve %s: %v", dir, err)
		return "", &appcore.Refusal{Code: appcore.RefuseFailed}
	} else if _, ok := session.ContainWithinHome(a.rt.home, real); !ok {
		a.rt.logger.Printf("Not creating a document in %s: it leads outside home to %s", dir, real)
		return "", &appcore.Refusal{Code: appcore.RefuseFileOutsideHome}
	}
	return dir, nil
}

// numberedName names the nth try at a free file name: base and ext, then base,
// sep and the number from 2 on.
func numberedName(base, sep, ext string) func(n int) string {
	return func(n int) string {
		if n == 1 {
			return base + ext
		}
		return fmt.Sprintf("%s%s%d%s", base, sep, n, ext)
	}
}

// createFreeDocument writes data to the first name in dir that name gives for
// 1, 2 and on, up to maxTemplateNameTries, and never replaces a file. A page
// with the same name and another ending counts as taken.
func createFreeDocument(dir string, name func(n int) string, data []byte) (string, error) {
	for n := 1; n <= maxTemplateNameTries; n++ {
		path := filepath.Join(dir, name(n))
		if slices.ContainsFunc(pagename.SameNames(path)[1:], fileExists) {
			continue
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, werr := f.Write(data)
		if err := errors.Join(werr, f.Close()); err != nil {
			_ = os.Remove(path)
			return "", err
		}
		return path, nil
	}
	return "", fmt.Errorf("every name from %s to %s is taken", name(1), name(maxTemplateNameTries))
}
