// Package pageopen holds the rules for the three things any page may ask HTML
// Clay to do with a path, with no question: show it in the file manager, open a
// folder, open a document in its default app. ParseKind, Lexical and CheckKind
// decide from the request's text alone, so the answer a page gets never says
// whether a file exists. Real checks what only the disk can say; its errors are
// for the log, never for the page.
package pageopen

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Kind is what the page asks for.
type Kind string

const (
	Reveal   Kind = "reveal"
	Folder   Kind = "folder"
	Document Kind = "document"
)

const maxPath = 4096

// The sentences a page gets back when its request is refused.
var (
	ErrKind        = errors.New("Unknown action.")
	ErrPath        = errors.New("No usable path named.")
	ErrOutside     = errors.New("Only paths in your home folder can be opened.")
	ErrHidden      = errors.New("Paths in hidden folders cannot be opened.")
	ErrNotDocument = errors.New("Only documents can be opened, never apps, scripts, installers, shortcuts or HTML files.")
	ErrBusy        = errors.New("Too many requests. Try again in a few seconds.")
)

// documents are the extensions that open as a document. Everything else is
// refused, including HTML, scripts, apps, installers, archives, disk images,
// shortcuts and documents with macros.
var documents = map[string]bool{
	"pdf": true, "txt": true, "md": true, "markdown": true, "rtf": true, "csv": true, "tsv": true, "json": true, "log": true,
	"png": true, "jpg": true, "jpeg": true, "gif": true, "webp": true, "heic": true, "heif": true, "tif": true, "tiff": true, "bmp": true, "ico": true, "avif": true,
	"doc": true, "docx": true, "xls": true, "xlsx": true, "ppt": true, "pptx": true, "odt": true, "ods": true, "odp": true,
	"pages": true, "numbers": true, "key": true, "epub": true,
	"mp3": true, "m4a": true, "wav": true, "aac": true, "flac": true, "ogg": true,
	"mp4": true, "m4v": true, "mov": true, "webm": true, "mkv": true, "avi": true,
}

// ParseKind refuses anything but the three kinds.
func ParseKind(s string) (Kind, error) {
	switch k := Kind(s); k {
	case Reveal, Folder, Document:
		return k, nil
	}
	return "", ErrKind
}

// Lexical turns what a page sent into a clean absolute path. A path may be
// absolute, "~", "~/..." ("~\..." on Windows too) or relative to the page's own
// folder. It refuses a path outside home, or with a component below home that
// starts with a dot, by its text alone.
func Lexical(home, pageDir, raw string) (string, error) {
	if raw == "" || len(raw) > maxPath || strings.ContainsRune(raw, 0) {
		return "", ErrPath
	}
	var p string
	switch {
	case raw == "~":
		p = home
	case strings.HasPrefix(raw, "~/") || (runtime.GOOS == "windows" && strings.HasPrefix(raw, `~\`)):
		p = filepath.Join(home, raw[2:])
	case filepath.IsAbs(raw):
		p = raw
	case filepath.VolumeName(raw) != "" || strings.HasPrefix(raw, `\`) || strings.HasPrefix(raw, "/"):
		return "", ErrPath
	default:
		p = filepath.Join(pageDir, raw)
	}
	p = filepath.Clean(p)
	if err := inside(home, p); err != nil {
		return "", err
	}
	return p, nil
}

// inside refuses p unless it is home or below it with no component that starts
// with a dot. On Windows it also refuses a colon below home, which would name
// an alternate data stream.
func inside(home, p string) error {
	rel, err := filepath.Rel(filepath.Clean(home), p)
	if err != nil || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ErrOutside
	}
	if rel == "." {
		return nil
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if strings.HasPrefix(part, ".") {
			return ErrHidden
		}
		if runtime.GOOS == "windows" && strings.Contains(part, ":") {
			return ErrPath
		}
	}
	return nil
}

// CheckKind refuses a document whose name is not on the documents list.
func CheckKind(kind Kind, p string) error { return checkKindOn(runtime.GOOS, kind, p) }

// checkKindOn is CheckKind for one system. On Windows a reveal goes through
// explorer /select, which splits its argument at commas and quotes, so a path
// holding either could make Explorer open another file; it is refused.
func checkKindOn(goos string, kind Kind, p string) error {
	if kind == Document && !IsDocument(p) {
		return ErrNotDocument
	}
	if kind == Reveal && goos == "windows" && strings.ContainsAny(p, ",\"") {
		return ErrPath
	}
	return nil
}

// IsDocument reports whether p's extension is on the documents list.
func IsDocument(p string) bool {
	return documents[strings.ToLower(strings.TrimPrefix(filepath.Ext(p), "."))]
}

// Real follows links and checks what only the disk can say: the real path is
// still inside the real home with no hidden component, a document is a regular
// file with no execute bit (Unix) and a document's real name, a folder is a
// folder and not a package, and the path is not inside one of HTML Clay's own
// folders (deny: its settings and mirror, which on Windows sit under AppData
// with no dot). Its errors are for the log, never for the page.
func Real(home, p string, kind Kind, deny ...string) (string, error) {
	realHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	if err := inside(realHome, real); err != nil {
		return "", err
	}
	for _, d := range deny {
		if d == "" {
			continue
		}
		if dr, err := filepath.EvalSymlinks(d); err == nil {
			d = dr
		}
		if rel, err := filepath.Rel(d, real); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", errors.New("inside HTML Clay's own files")
		}
	}
	if err := CheckKind(kind, real); err != nil {
		return "", err
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	switch kind {
	case Document:
		if !info.Mode().IsRegular() {
			return "", errors.New("not a regular file")
		}
		if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 != 0 {
			return "", errors.New("an executable file")
		}
	case Folder:
		if !info.IsDir() {
			return "", errors.New("not a folder")
		}
		if isPackage(real) {
			return "", errors.New("a package, which opening would launch")
		}
	}
	return real, nil
}
