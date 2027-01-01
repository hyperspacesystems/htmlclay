package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/panphora/htmlclay/internal/htmlutil"
	"github.com/panphora/htmlclay/internal/session"
	"github.com/panphora/htmlclay/internal/sse"
	"github.com/panphora/htmlclay/internal/versions"
)

// The data people add to a page Claude wrote, opened by itself in no served folder.
// The service has the room that orders the changes of the tabs (its file-rooms.js).
// Here are the file, the streams and the time of each save. The last known data is
// the page state stored for the file, so a new version from another program gets it
// back through pageCatchUps.run.

const (
	// fileDataDelay is how long added data waits for more before it is written.
	fileDataDelay = 8 * time.Second
	// fileDataVersions is how often a save that changes only data makes a version.
	fileDataVersions = time.Hour
	// A file another program writes is taken when it was left alone for outsideQuiet,
	// and for unfinishedQuiet while its end is missing.
	outsideQuiet    = time.Second
	unfinishedQuiet = 10 * time.Second
	maxFileDataBody = 5 << 20
)

var keptTag = regexp.MustCompile(`^\s*<script\b[^>]*\bclay="[^"]*\bkept\b`)

// FileTab is one open tab that takes part in the data of a page.
type FileTab struct {
	Client string `json:"client"`
	Conn   string `json:"conn"`
}

// FileDataRequest is one question to the service (POST /v1/file-data). Op is lines,
// tab, save or leave.
type FileDataRequest struct {
	Op     string            `json:"op"`
	File   string            `json:"file,omitempty"`
	HTML   string            `json:"html"`
	Method string            `json:"method,omitempty"`
	Query  map[string]string `json:"query,omitempty"`
	Body   json.RawMessage   `json:"body,omitempty"`
	Client string            `json:"client,omitempty"`
	Tabs   []FileTab         `json:"tabs"`
}

// FileDataEvent is what open tabs hear, all of them or the one named.
type FileDataEvent struct {
	Client string          `json:"client"`
	Name   string          `json:"name"`
	Data   json.RawMessage `json:"data"`
}

type FileDataAnswer struct {
	Kind       string          `json:"kind"`
	Code       string          `json:"code"`
	HTML       string          `json:"html"`
	Tag        string          `json:"tag"`
	TakesOut   bool            `json:"takesOut"`
	Status     int             `json:"status"`
	RetryAfter int             `json:"retryAfter"`
	Body       json.RawMessage `json:"body"`
	Events     []FileDataEvent `json:"events"`
}

// FileDataKeeper asks the service, which it starts when it does not run.
type FileDataKeeper func(ctx context.Context, request FileDataRequest) (FileDataAnswer, error)

type fileDataStore struct {
	mu     sync.Mutex
	keeper FileDataKeeper
	// quitting ends every question, so that none of them starts the service again.
	quitting bool
	open     map[*session.File]*openFileData
	// known is the last page of each file that was looked at, and whether people can add data to it.
	known map[*session.File]lookedAt
	// versioned is when a save of added data last made a version of each file.
	versioned map[*session.File]time.Time
}

type lookedAt struct {
	hash     string
	keeps    bool
	writable bool
}

// openFileData is a page with a room.
type openFileData struct {
	store *fileDataStore
	s     *Server
	f     *session.File
	id    string

	// mu lets one request of a tab or one save run at a time. It is taken before the file's lock.
	mu    sync.Mutex
	dirty bool
	// failed counts the writes that failed in a row, and failedOn is the page they were to replace.
	failed   int
	failedOn string

	// outside is set when another program changed the file.
	outside atomic.Bool
	timerMu sync.Mutex
	timer   *time.Timer
	due     time.Time
}

// SetFileData gives the process the service that keeps the data of single files.
// With none, a page Claude wrote is shown as it is stored.
func (ls *LiveSync) SetFileData(keeper FileDataKeeper) {
	ls.data.mu.Lock()
	ls.data.keeper = keeper
	ls.data.mu.Unlock()
}

// SaveFileData writes what the open pages still hold, before the app quits.
func (ls *LiveSync) SaveFileData() {
	ls.data.mu.Lock()
	open := make([]*openFileData, 0, len(ls.data.open))
	for _, each := range ls.data.open {
		open = append(open, each)
	}
	ls.data.mu.Unlock()
	for _, each := range open {
		each.mu.Lock()
		each.saveLocked()
		if each.dirty {
			each.keepTagLocked()
		}
		each.mu.Unlock()
	}
	ls.data.mu.Lock()
	ls.data.quitting = true
	ls.data.mu.Unlock()
}

func (d *fileDataStore) ask(ctx context.Context, request FileDataRequest) (FileDataAnswer, error) {
	d.mu.Lock()
	keeper, quitting := d.keeper, d.quitting
	d.mu.Unlock()
	if quitting {
		return FileDataAnswer{}, errors.New("Hyperclay Desktop is quitting")
	}
	if request.Tabs == nil {
		request.Tabs = []FileTab{}
	}
	ctx, cancel := context.WithTimeout(ctx, catchUpTimeout)
	defer cancel()
	return keeper(ctx, request)
}

func (d *fileDataStore) on() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.keeper != nil
}

func (d *fileDataStore) of(s *Server, f *session.File) *openFileData {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.open[f] == nil {
		d.open[f] = &openFileData{store: d, s: s, f: f, id: randomID()}
	}
	return d.open[f]
}

func (d *fileDataStore) opened(f *session.File) *openFileData {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.open[f]
}

// changedOutside has the room of f, when it has one, look at the file again: the tabs
// get what the new version brought, and the file what they added.
func (d *fileDataStore) changedOutside(f *session.File) {
	if o := d.opened(f); o != nil {
		o.outside.Store(true)
		o.later(outsideQuiet)
	}
}

func randomID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// fileSettled reports whether data can be taken for a whole version of f: this app
// wrote it, or the program that did is done with it. Caller holds f.Lock.
func fileSettled(f *session.File, data []byte) bool {
	if f.LastServerWrite() == versions.Hash(data) {
		return true
	}
	info, err := os.Stat(f.AbsPath)
	if err != nil {
		return false
	}
	quiet := outsideQuiet
	if !htmlutil.IsCompleteHTMLDocument(data) {
		quiet = unfinishedQuiet
	}
	age := time.Since(info.ModTime())
	return age >= quiet || age < 0
}

// withFileData is data as a browser gets it: a page Claude wrote gets the lines that
// make its calls to Claude work here. The file gets them with the first data somebody
// adds. Caller holds f.Lock.
func (s *Server) withFileData(ctx context.Context, f *session.File, key string, data []byte) []byte {
	if !s.ls.data.on() || !htmlutil.CallsClaude(data) {
		return data
	}
	answer, err := s.ls.data.ask(ctx, FileDataRequest{Op: "lines", HTML: string(data)})
	if err != nil {
		s.Logger.Printf("The lines of %s were not added: %v", f.RelPath, err)
		return data
	}
	look := lookedAt{hash: versions.Hash(data), keeps: answer.Kind == "kept"}
	look.writable = look.keeps && folderTakesFiles(filepath.Dir(f.AbsPath))
	s.ls.data.mu.Lock()
	s.ls.data.known[f] = look
	s.ls.data.mu.Unlock()
	if answer.Kind == "none" || answer.HTML == "" {
		return data
	}
	s.noteFileData(f, key, data, answer.Tag)
	return []byte(answer.HTML)
}

// folderTakesFiles tries it, because a file's mode says nothing of a read-only stick or
// of the rights on a shared drive.
func folderTakesFiles(dir string) bool {
	probe, err := os.CreateTemp(dir, ".htmlclay-save-*")
	if err != nil {
		return false
	}
	probe.Close()
	os.Remove(probe.Name())
	return true
}

// noteFileData stores the data a page came with, when nothing is known of it yet.
func (s *Server) noteFileData(f *session.File, key string, data []byte, tag string) {
	hash := versions.Hash(data)
	if tag == "" || key == "" || !fileSettled(f, data) {
		return
	}
	if _, ok, err := s.versions.PageStateFor(key, f.AbsPath, hash); ok || err != nil {
		return
	}
	if _, ok, err := s.versions.PageStateBase(key, f.AbsPath, "", data); ok || err != nil {
		return
	}
	generation, err := versions.NewPageGeneration()
	if err == nil {
		err = s.versions.PublishPageState(key, f.AbsPath, versions.NewPageStateRecord(hash, generation, tag))
	}
	if err != nil {
		s.Logger.Printf("The data of %s was not noted: %v", f.RelPath, err)
	}
}

// keepsFileData reports whether people can add data to the page a request names, and
// whether it may be written. A page of somebody else runs on an address of its own and
// may save itself, so it may keep data too.
func (s *Server) keepsFileData(r *http.Request) (f *session.File, keeps, writable bool) {
	href := r.Header.Get("Document-URL")
	if href == "" || !s.ls.data.on() {
		return nil, false, false
	}
	f, ok := s.resolvePageURL(r, href)
	if !ok {
		return nil, false, false
	}
	f.Lock()
	defer f.Unlock()
	data, err := s.readRegisteredFile(f.AbsPath)
	if err != nil || !htmlutil.CallsClaude(data) {
		return nil, false, false
	}
	s.ls.data.mu.Lock()
	known, seen := s.ls.data.known[f]
	s.ls.data.mu.Unlock()
	if !seen || known.hash != versions.Hash(data) {
		key, _ := s.ensureHistoryKeyLocked(f, data)
		s.withFileData(r.Context(), f, key, data)
		s.ls.data.mu.Lock()
		known = s.ls.data.known[f]
		s.ls.data.mu.Unlock()
	}
	return f, known.keeps, known.writable && !s.trustedWriteRevoked(f)
}

// handleFileData is /_/sync/data for a single file: GET reads the room of the page,
// POST adds to it. Every other page answers as if the address did not exist.
func (s *Server) handleFileData(w http.ResponseWriter, r *http.Request) {
	f, keeps, writable := s.keepsFileData(r)
	if !keeps {
		s.writeError(w, http.StatusNotFound, "unknown page")
		return
	}
	if !writable {
		s.writeError(w, http.StatusForbidden, "this page may not keep data")
		return
	}
	var body json.RawMessage
	if r.Method == http.MethodPost {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxFileDataBody))
		if err != nil {
			s.writeError(w, http.StatusRequestEntityTooLarge, "body too large (max 5MB)")
			return
		}
		if !json.Valid(raw) {
			s.writeError(w, http.StatusBadRequest, "invalid json body")
			return
		}
		body = raw
	}
	query := map[string]string{}
	for name, values := range r.URL.Query() {
		query[name] = values[0]
	}

	o := s.ls.data.of(s, f)
	o.mu.Lock()
	defer o.mu.Unlock()
	f.Lock()
	data, err := s.readRegisteredFile(f.AbsPath)
	f.Unlock()
	if err != nil {
		s.writeError(w, http.StatusNotFound, "unknown page")
		return
	}
	answer, err := s.ls.data.ask(r.Context(), FileDataRequest{
		Op: "tab", File: o.id, HTML: string(data), Method: r.Method, Query: query, Body: body, Tabs: s.hub.tabs(f.Path()),
	})
	if err != nil {
		s.Logger.Printf("The data of %s has no service: %v", f.Rel(), err)
		s.writeError(w, http.StatusServiceUnavailable, "try again")
		return
	}
	for _, event := range answer.Events {
		if event.Name == "data" {
			o.dirty = true
			o.later(fileDataDelay)
		}
	}
	o.tell(answer.Events)
	if answer.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(answer.RetryAfter))
	}
	noStoreJSON(w)
	w.WriteHeader(answer.Status)
	w.Write(answer.Body)
}

func (o *openFileData) tell(events []FileDataEvent) {
	for _, event := range events {
		o.s.hub.tell(o.f.Path(), event.Client, sse.NamedFrame(event.Name, event.Data))
	}
}

// later saves the page after wait, or earlier when a save is due before that.
func (o *openFileData) later(wait time.Duration) {
	o.timerMu.Lock()
	defer o.timerMu.Unlock()
	due := time.Now().Add(wait)
	if o.timer != nil && !due.Before(o.due) {
		return
	}
	if o.timer != nil {
		o.timer.Stop()
	}
	o.due = due
	o.timer = time.AfterFunc(wait, func() {
		o.timerMu.Lock()
		o.timer = nil
		o.timerMu.Unlock()
		o.save()
	})
}

func (o *openFileData) save() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.saveLocked()
}

// saveLocked writes what the room holds into the file as it is on disk now. A file
// another program is writing is left alone, and looked at again. Caller holds o.mu.
func (o *openFileData) saveLocked() {
	outside := o.outside.Swap(false)
	if !o.dirty && !outside {
		return
	}
	s, f := o.s, o.f
	f.Lock()
	defer f.Unlock()
	data, err := s.readRegisteredFile(f.AbsPath)
	if err != nil {
		s.Logger.Printf("The data of %s was not saved: %v", f.RelPath, err)
		return
	}
	if !utf8.Valid(data) {
		s.Logger.Printf("The data of %s was not saved: the file is not UTF-8", f.RelPath)
		return
	}
	if !fileSettled(f, data) {
		o.outside.Store(true)
		o.later(outsideQuiet)
		return
	}
	key, _ := s.ensureHistoryKeyLocked(f, data)
	if o.failedOn != versions.Hash(data) {
		data = s.catchUpForRead(f, key, data)
	}
	answer, err := s.ls.data.ask(context.Background(), FileDataRequest{Op: "save", File: o.id, HTML: string(data), Tabs: s.hub.tabs(f.Path())})
	if err != nil {
		s.Logger.Printf("The data of %s was not saved, trying again: %v", f.RelPath, err)
		o.later(fileDataDelay)
		return
	}
	o.tell(answer.Events)
	saved := []byte(answer.HTML)
	if answer.Kind == "edited" && !bytes.Equal(saved, data) {
		if !o.write(key, data, saved, answer) {
			o.outside.Store(true)
			o.failed, o.failedOn = min(o.failed+1, 6), versions.Hash(data)
			o.later(outsideQuiet << o.failed)
			return
		}
		o.failed, o.failedOn = 0, ""
	} else if answer.Kind == "refused" {
		s.Logger.Printf("%s has no place for its data any more: %s", f.RelPath, answer.Code)
	}
	o.dirty = false
	o.outside.Store(false)
}

// write makes a version at most once in fileDataVersions, and always when somebody took
// something out: data is then the last page that holds it.
func (o *openFileData) write(key string, data, saved []byte, answer FileDataAnswer) bool {
	s, f := o.s, o.f
	generation := ""
	if stored, ok, err := s.versions.PageStateFor(key, f.AbsPath, versions.Hash(data)); err == nil && ok {
		generation = stored.Generation
	} else if generation, err = versions.NewPageGeneration(); err != nil {
		return false
	}
	o.store.mu.Lock()
	version := (answer.TakesOut && o.failed == 0) || time.Since(o.store.versioned[f]) >= fileDataVersions
	if version {
		o.store.versioned[f] = time.Now()
	}
	o.store.mu.Unlock()
	if version {
		if _, err := s.versions.Backup(key, f.AbsPath, data); err != nil {
			s.Logger.Printf("Backup of %s failed: %v", f.RelPath, err)
		}
	}
	record := versions.NewPageStateRecord(versions.Hash(saved), generation, answer.Tag)
	return s.watcher.catchUps.publish(s.versions, f, key, data, saved, record, version, s.noteBeforeWrite, s.Logger)
}

// keepTagLocked stores what the room holds as the last known data of a page that another
// program is still writing, so that the page gets it at the next start. Caller holds o.mu.
func (o *openFileData) keepTagLocked() {
	s, f := o.s, o.f
	f.Lock()
	defer f.Unlock()
	data, err := s.readRegisteredFile(f.AbsPath)
	if err != nil {
		return
	}
	key, _ := s.ensureHistoryKeyLocked(f, data)
	base, ok, err := s.versions.PageStateBase(key, f.AbsPath, f.LastServerWrite(), data)
	if err != nil || !ok || !keptTag.MatchString(base.Tag) {
		return
	}
	answer, err := s.ls.data.ask(context.Background(), FileDataRequest{Op: "save", File: o.id, HTML: base.Tag})
	if err == nil && answer.Kind == "edited" {
		err = s.versions.PublishPageState(key, f.AbsPath, versions.NewPageStateRecord(base.FileHash, base.Generation, answer.Tag))
	}
	if err != nil {
		s.Logger.Printf("The data of %s was not kept: %v", f.RelPath, err)
	}
}

// fileTabLeft saves the page and closes its room when its last tab went away.
func (s *Server) fileTabLeft(f *session.File, client string) {
	o := s.ls.data.opened(f)
	if client == "" || o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	tabs := s.hub.tabs(f.Path())
	if len(tabs) == 0 {
		o.saveLocked()
		if o.dirty {
			return
		}
		s.ls.data.mu.Lock()
		delete(s.ls.data.open, f)
		s.ls.data.mu.Unlock()
	}
	if answer, err := s.ls.data.ask(context.Background(), FileDataRequest{Op: "leave", File: o.id, Client: client, Tabs: tabs}); err == nil {
		o.tell(answer.Events)
	}
}

// tabs lists the tabs of a file that take part in its data, the newest last.
func (h *hub) tabs(key string) []FileTab {
	h.mu.Lock()
	defer h.mu.Unlock()
	subs := []*subscriber{}
	for sub := range h.subs[key] {
		if sub.client != "" {
			subs = append(subs, sub)
		}
	}
	sort.Slice(subs, func(i, j int) bool { return subs[i].opened.Before(subs[j].opened) })
	tabs := make([]FileTab, len(subs))
	for i, sub := range subs {
		tabs[i] = FileTab{Client: sub.client, Conn: sub.conn}
	}
	return tabs
}

// tell sends one frame to the tabs that take part in the data of a file, or to the one
// named. A tab too slow to take it is cut off, and reads the whole state when it is back.
func (h *hub) tell(key, client string, frame []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for sub := range h.subs[key] {
		if sub.client != "" && (client == "" || sub.client == client) && !offer(sub, [][]byte{frame}) {
			sub.stop()
		}
	}
}
