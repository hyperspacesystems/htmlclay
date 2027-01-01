package served

import (
	"log"
	"os"
	"sync"

	"github.com/panphora/htmlclay/internal/pagename"
	"github.com/panphora/htmlclay/internal/specwire"
)

// artifact-paths.js's TAILWIND_DIR: the one folder a site's generated
// stylesheets live in.
const tailwindDirName = ".hyperclay/tailwindcss"

// tailwindMaxCompiles is how many compiles may run at once. A save answers
// without waiting for its compile, so two saves in quick succession start two,
// and no more run beside them.
const tailwindMaxCompiles = 2

// tailwindSlots is the process-wide bound on compiles in flight.
var tailwindSlots = make(chan struct{}, tailwindMaxCompiles)

var defaultTailwindCompile func(localSource string) func(html string) (string, error)

// tailwindHost is one root's Tailwind work: the compiles a save starts, the
// compile a read starts when it misses, and the record of which stylesheets are
// being compiled, so a read can wait for one.
type tailwindHost struct {
	baseDir    string
	compileCSS func(html string) (string, error)
	registry   *consentRegistry
	mu         sync.Mutex
	running    map[string]*tailwindRun
}

// tailwindRun is the compiles in flight for one stylesheet. done closes when the
// last of them finishes.
type tailwindRun struct {
	count int
	done  chan struct{}
}

func newTailwindHost(baseDir string, compile func(html string) (string, error), registry *consentRegistry) *tailwindHost {
	return &tailwindHost{
		baseDir:    baseDir,
		compileCSS: compile,
		registry:   registry,
		running:    make(map[string]*tailwindRun),
	}
}

// refresh is a save's Tailwind refresh, from after the commit has published: the
// compile is registered before it starts, so a read that follows the save waits
// for it, and the save answers without waiting for the compile.
func (t *tailwindHost) refresh(content string) error {
	name := tailwindCSSName(content)
	if name == "" {
		return nil
	}
	t.begin(name)
	go func() {
		defer t.end(name)
		t.compile(name, content)
	}()
	return nil
}

// begin registers one compile of a stylesheet.
func (t *tailwindHost) begin(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	run := t.running[name]
	if run == nil {
		run = &tailwindRun{done: make(chan struct{})}
		t.running[name] = run
	}
	run.count++
}

// end retires one compile of a stylesheet, releasing the reads waiting on it.
func (t *tailwindHost) end(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	run := t.running[name]
	if run == nil {
		return
	}
	run.count--
	if run.count == 0 {
		delete(t.running, name)
		close(run.done)
	}
}

// wait blocks while a compile of this stylesheet is running.
func (t *tailwindHost) wait(name string) {
	t.mu.Lock()
	run := t.running[name]
	t.mu.Unlock()
	if run != nil {
		<-run.done
	}
}

// compile writes the stylesheet for the document a save published, and only
// while the document still holds the bytes it compiled from: a newer compile is
// coming or has already written its own. A failure leaves the old stylesheet, as
// in Local.
func (t *tailwindHost) compile(name, content string) {
	if holdTailwind(name) {
		defer finishHeldTailwind(name)
	}
	tailwindSlots <- struct{}{}
	defer func() { <-tailwindSlots }()

	css, err := t.compileCSS(content)
	if err != nil {
		log.Printf("compileTailwind failed (non-fatal): %v", err)
		return
	}
	file, _ := splitPage(content)
	// The check and the write run under the document's lock, the lock a save
	// takes, so no save can land between them and be overtaken by this
	// stylesheet.
	sourcePath, err := t.sourceLockPath(name)
	if err != nil {
		log.Printf("compileTailwind failed (non-fatal): %v", err)
		return
	}
	unlock := fileLocks.lock(sourcePath)
	defer unlock()
	if !t.stillStored(name, file) {
		return
	}
	cssPath, err := t.writePath(name)
	if err != nil {
		log.Printf("compileTailwind failed (non-fatal): %v", err)
		return
	}
	if err := atomicWriteFile(cssPath, []byte(css), nil, true); err != nil {
		log.Printf("compileTailwind failed (non-fatal): %v", err)
	}
}

// stillStored reports whether the document this stylesheet is named for still
// holds the bytes this compile read. The file on disk is the same file part the
// save wrote, so its checksum is the guard.
func (t *tailwindHost) stillStored(name, file string) bool {
	stored, err := readTailwindDocument(t.baseDir, name)
	if err != nil {
		return false
	}
	return specwire.Etag(stored) == specwire.Etag([]byte(file))
}

// compileOnMiss is the read path's compile: the document is read and compiled
// now, and the stylesheet is re-checked first, since a compile this one queued
// behind may already have written a fresher one.
func (t *tailwindHost) compileOnMiss(cssPath, htmlPath string) (string, error) {
	tailwindSlots <- struct{}{}
	defer func() { <-tailwindSlots }()

	if css, err := os.ReadFile(cssPath); err == nil {
		return string(css), nil
	}
	html, err := os.ReadFile(htmlPath)
	if err != nil {
		return "", err
	}
	css, err := t.compileCSS(string(html))
	if err != nil {
		return "", err
	}
	if err := atomicWriteFile(cssPath, []byte(css), nil, true); err != nil {
		return "", err
	}
	return css, nil
}

// writePath is server.js's resolveTailwindWrite: only the name comes from the
// document or the URL, so only the name is validated, and the reserved
// `.hyperclay/` prefix is added afterwards.
func (t *tailwindHost) writePath(name string) (string, error) {
	if _, err := validateSegments(name + ".css"); err != nil {
		return "", err
	}
	return resolveWritePath(t.registry, upathJoin(tailwindDirName, name+".css"))
}

// sourcePath is a stylesheet's source document through the same phase-2 and
// phase-4 pass as a user file.
func (t *tailwindHost) sourcePath(relPath string) (string, error) {
	if _, err := validateSegments(relPath); err != nil {
		return "", err
	}
	return resolveWritePath(t.registry, relPath)
}

// sourceLockPath is the path the commit lanes lock for the document a
// stylesheet is named for: the first ending of a page that exists, as
// readTailwindDocument reads them.
func (t *tailwindHost) sourceLockPath(name string) (string, error) {
	path, err := "", error(nil)
	for _, ending := range pagename.Endings {
		if path, err = t.sourcePath(name + ending); err != nil {
			return "", err
		}
		if _, statErr := os.Lstat(path); !os.IsNotExist(statErr) {
			break
		}
	}
	return path, nil
}

// readTailwindDocument is the document a stylesheet's name stands for: the
// first ending of a page that exists.
func readTailwindDocument(baseDir, name string) ([]byte, error) {
	raw, err := []byte(nil), error(nil)
	for _, ending := range pagename.Endings {
		if raw, err = os.ReadFile(upathJoin(baseDir, name+ending)); !os.IsNotExist(err) {
			break
		}
	}
	return raw, err
}

// RefreshTailwind is the commit core's Tailwind hook (G6a). Local awaits the
// compile inside the save; this host starts it once the commit has published and
// answers without waiting.
func (h *liveHooks) RefreshTailwind(content string) error {
	if h.tailwind == nil {
		return nil
	}
	return h.tailwind.refresh(content)
}
