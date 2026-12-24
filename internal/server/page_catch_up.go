package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/panphora/htmlclay/internal/logging"
	"github.com/panphora/htmlclay/internal/session"
	"github.com/panphora/htmlclay/internal/specwire"
	"github.com/panphora/htmlclay/internal/versions"
)

// catchUpTimeout bounds one catch-up, a cold service start included.
const catchUpTimeout = 10 * time.Second

// A page history is folded only once its stored tag reaches foldFloor, and only
// when the file has not changed for foldQuiet: a closing tab's last save has
// landed, and typing a crashed or closed tab left in its browser journal has
// had a day to come back onto the page it was typed on, before the history it
// builds on is replaced.
const (
	foldFloor = 256 * 1024
	foldQuiet = 24 * time.Hour
)

// PageCatchUp is the live-room service's answer for one page file caught up onto
// its stored history (POST /v1/blockeditor/catch-up). Kind is unmanaged, pending,
// fresh, unchanged or edited; an edit carries the new page tag and the file a
// save of it writes.
type PageCatchUp struct {
	Kind string `json:"kind"`
	Tag  string `json:"tag,omitempty"`
	HTML string `json:"html,omitempty"`
	Code string `json:"code,omitempty"`
	Rung int    `json:"rung,omitempty"`
}

// PageFold is the live-room service's answer for one stored page tag folded into
// a new history (POST /v1/blockeditor/fold). Kind is folded, with the new tag, or
// unchanged, with the reason.
type PageFold struct {
	Kind string `json:"kind"`
	Tag  string `json:"tag,omitempty"`
	Code string `json:"code,omitempty"`
}

// PageFolder computes a fold of a stored page tag.
type PageFolder func(ctx context.Context, tag string) (PageFold, error)

// PageConverter computes a catch-up: tag is the stored page tag, html the file on
// disk, generation the history and writer the outside writer's name in it.
type PageConverter func(ctx context.Context, tag string, html []byte, generation, writer string) (PageCatchUp, error)

// pageCatchUps is the process's outside writer: the converter, and the writer
// epoch it uses per history. An epoch is reused only while the record on disk is
// the one this process last wrote, so a restored or foreign record never makes
// the writer reuse clock numbers it already spent.
type pageCatchUps struct {
	mu      sync.Mutex
	convert PageConverter
	writers map[string]catchUpWriter
	// waiting holds, per history, the stored state and file bytes the converter last
	// answered could not be caught up yet, so a read of the same bytes does not ask again.
	waiting map[string]string
	fold    PageFolder
	// unfolded holds, per history, the stored state the folder last left as it was.
	unfolded map[string]string
}

func (c *pageCatchUps) stillWaiting(key, stamp string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.waiting[key] == stamp
}

func (c *pageCatchUps) setWaiting(key, stamp string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.waiting == nil {
		c.waiting = map[string]string{}
	}
	c.waiting[key] = stamp
}

type catchUpWriter struct {
	epoch     string
	stateHash string
}

// SetPageConverter gives the process its converter. With none, an outside edit
// keeps the stored record for the bytes before it, and the page is served with
// no state until a converter catches it up.
func (ls *LiveSync) SetPageConverter(convert PageConverter) {
	ls.watcher.catchUps.mu.Lock()
	ls.watcher.catchUps.convert = convert
	ls.watcher.catchUps.mu.Unlock()
}

// SetPageFolder gives the process its folder. With none, a page's history only
// grows until its tab or the room compacts it.
func (ls *LiveSync) SetPageFolder(fold PageFolder) {
	ls.watcher.catchUps.mu.Lock()
	ls.watcher.catchUps.fold = fold
	ls.watcher.catchUps.mu.Unlock()
}

func (c *pageCatchUps) folder() PageFolder {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fold
}

func (c *pageCatchUps) leftUnfolded(key, stateHash string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.unfolded[key] == stateHash
}

func (c *pageCatchUps) setUnfolded(key, stateHash string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.unfolded == nil {
		c.unfolded = map[string]string{}
	}
	c.unfolded[key] = stateHash
}

// foldIdle replaces the history stored for data with one folded update of the
// same page when no tab has the file open. The folded state starts a new
// generation: a tab or a journal from before it is kept as a version instead of
// merged, and the outside writer starts a new client in it. The file is not
// touched. Caller holds f.Lock.
func (c *pageCatchUps) foldIdle(store *versions.Store, f *session.File, key string, data []byte, open bool, logger *logging.Logger) {
	fold := c.folder()
	if fold == nil || key == "" || open {
		return
	}
	fileHash := versions.Hash(data)
	record, ok, err := store.PageStateFor(key, f.AbsPath, fileHash)
	if err != nil || !ok || len(record.Tag) < foldFloor || c.leftUnfolded(key, record.StateHash) {
		return
	}
	if info, err := os.Stat(f.AbsPath); err != nil || time.Since(info.ModTime()) < foldQuiet {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), catchUpTimeout)
	defer cancel()
	answer, err := fold(ctx, record.Tag)
	if err != nil {
		logger.Printf("Could not fold the page history of %s: %v", f.RelPath, err)
		// A fold that ran out of time would run out again on every open.
		if errors.Is(err, context.DeadlineExceeded) {
			c.setUnfolded(key, record.StateHash)
		}
		return
	}
	if answer.Kind != "folded" || answer.Tag == "" {
		if answer.Code != "service-unavailable" {
			c.setUnfolded(key, record.StateHash)
		}
		return
	}
	generation, err := versions.NewPageGeneration()
	if err != nil {
		return
	}
	if err := store.PublishPageState(key, f.AbsPath, versions.NewPageStateRecord(fileHash, generation, answer.Tag)); err != nil {
		logger.Printf("Could not store the folded page state of %s: %v", f.RelPath, err)
	}
}

// tagFolds is how many times the page history in a stored page tag has been
// folded: its "g", 0 for a history never folded.
func tagFolds(tag string) int {
	if !strings.Contains(tag, `"g"`) {
		return 0
	}
	start, end := strings.IndexByte(tag, '>'), strings.LastIndex(tag, "</")
	if start < 0 || end <= start {
		return 0
	}
	var value struct {
		G int `json:"g"`
	}
	if json.Unmarshal([]byte(tag[start+1:end]), &value) != nil || value.G < 0 {
		return 0
	}
	return value.G
}

func (c *pageCatchUps) converter() PageConverter {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.convert
}

func (c *pageCatchUps) writer(key, baseState string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if w, ok := c.writers[key]; ok && w.stateHash == baseState {
		return "file:" + w.epoch
	}
	var b [8]byte
	rand.Read(b[:])
	epoch := hex.EncodeToString(b[:])
	if c.writers == nil {
		c.writers = map[string]catchUpWriter{}
	}
	c.writers[key] = catchUpWriter{epoch: epoch}
	return "file:" + epoch
}

func (c *pageCatchUps) wrote(key, writer, stateHash string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if w, ok := c.writers[key]; ok && "file:"+w.epoch == writer {
		c.writers[key] = catchUpWriter{epoch: w.epoch, stateHash: stateHash}
	}
}

// run takes an outside edit of f (data, the bytes on disk, read under f.Lock)
// into the page's one history and returns the bytes on disk after it: data, or
// the file a save of the caught-up page writes, saved here once the way a tab's
// save is (record, version, write, settle). That save's record matches its own
// bytes and its hash becomes the file's last server write, so neither the
// watcher nor a later read takes it for another outside edit. Caller holds
// f.Lock.
func (c *pageCatchUps) run(store *versions.Store, f *session.File, key string, data []byte, beforeWrite func(string, []byte), logger *logging.Logger) []byte {
	convert := c.converter()
	if convert == nil || key == "" || !utf8.Valid(data) {
		return data
	}
	base, ok, err := store.PageStateBase(key, f.AbsPath, f.LastServerWrite(), data)
	if err != nil || !ok {
		return data
	}
	if keptTag.MatchString(base.Tag) && !fileSettled(f, data) {
		return data
	}
	stamp := base.StateHash + "|" + versions.Hash(data)
	if c.stillWaiting(key, stamp) {
		return data
	}
	writer := c.writer(key, base.StateHash)
	ctx, cancel := context.WithTimeout(context.Background(), catchUpTimeout)
	defer cancel()
	answer, err := convert(ctx, base.Tag, data, base.Generation, writer)
	if err != nil {
		logger.Printf("Could not catch %s up onto its page history: %v", f.RelPath, err)
		return data
	}
	switch answer.Kind {
	case "fresh":
		if err := store.DropPageState(key, f.AbsPath); err != nil {
			logger.Printf("Could not drop the page state of %s: %v", f.RelPath, err)
		}
	case "unchanged":
		if err := store.PublishPageState(key, f.AbsPath, versions.NewPageStateRecord(versions.Hash(data), base.Generation, base.Tag)); err != nil {
			logger.Printf("Could not store the page state of %s: %v", f.RelPath, err)
		}
	case "edited":
		if _, err := store.Backup(key, f.AbsPath, data); err != nil {
			logger.Printf("Backup of the outside edit to %s failed: %v", f.RelPath, err)
		}
		saved := []byte(answer.HTML)
		if len(saved) == 0 || bytes.Equal(saved, data) {
			record := versions.NewPageStateRecord(versions.Hash(data), base.Generation, answer.Tag)
			if err := store.PublishPageState(key, f.AbsPath, record); err != nil {
				logger.Printf("Could not store the page state of %s: %v", f.RelPath, err)
				return data
			}
			c.wrote(key, writer, record.StateHash)
			return data
		}
		record := versions.NewPageStateRecord(versions.Hash(saved), base.Generation, answer.Tag)
		if !c.publish(store, f, key, data, saved, record, true, beforeWrite, logger) {
			return data
		}
		c.wrote(key, writer, record.StateHash)
		return saved
	default:
		if answer.Kind == "pending" {
			logger.Printf("%s waits to be caught up onto its page history: %s", f.RelPath, answer.Code)
		}
		if answer.Code != "service-unavailable" {
			c.setWaiting(key, stamp)
		}
	}
	return data
}

// publish writes saved in the place of data, the bytes on disk, with the page state
// record: record, version, write, settle. It reports false and leaves the file alone
// when that failed, or when another program wrote it since data was read. Caller
// holds f.Lock.
func (c *pageCatchUps) publish(store *versions.Store, f *session.File, key string, data, saved []byte, record versions.PageStateRecord, version bool, beforeWrite func(string, []byte), logger *logging.Logger) bool {
	if err := store.PreparePageState(key, f.AbsPath, versions.Hash(data), record); err != nil {
		logger.Printf("Could not store the page state of %s: %v", f.RelPath, err)
		return false
	}
	if version {
		if _, err := store.Backup(key, f.AbsPath, saved); err != nil {
			logger.Printf("Backup of %s failed: %v", f.RelPath, err)
		}
	}
	same := func() error {
		if current, err := os.ReadFile(f.AbsPath); err != nil || !bytes.Equal(current, data) {
			return errors.New("it was written again, so its new version is looked at first")
		}
		return nil
	}
	if err := same(); err != nil {
		logger.Printf("%s was not saved: %v", f.RelPath, err)
		return false
	}
	if beforeWrite != nil {
		beforeWrite(f.AbsPath, saved)
	}
	if err := atomicWriteFileIf(f.AbsPath, saved, same); err != nil {
		logger.Printf("Could not save %s after taking in an outside edit: %v", f.RelPath, err)
		return false
	}
	if err := store.SettlePageState(key, f.AbsPath, saved); err != nil {
		logger.Printf("Could not settle page state for %s: %v", f.RelPath, err)
	}
	f.RecordServerWrite(versions.Hash(saved))
	f.NoteWriteByThisHost()
	f.NoteWriteFromOutsideTabs()
	return true
}

// catchUpLocked is run for this site's writes, which publish the bytes it
// returns themselves. Caller holds f.Lock.
func (s *Server) catchUpLocked(f *session.File, key string, data []byte) []byte {
	return s.watcher.catchUps.run(s.versions, f, key, data, s.noteBeforeWrite, s.Logger)
}

// catchUpForRead is catchUpLocked for a read. A file it saves goes to the tabs
// already open on it the way the watcher sends an outside edit, because the
// watcher takes that save for this host's own. Caller holds f.Lock.
func (s *Server) catchUpForRead(f *session.File, key string, data []byte) []byte {
	out := s.catchUpLocked(f, key, data)
	if !bytes.Equal(out, data) {
		docURL := s.documentURLFor(f)
		s.coord.publishExternalChange(f, fmt.Sprintf("%s changed on disk outside this tab", f.BaseName()), s.forBrowserFile(f, out, key, docURL), specwire.Etag(out))
		f.RecordStableObservation(versions.Hash(out))
		s.ls.data.changedOutside(f)
	}
	return out
}

// foldForRead folds the page history of a file being opened while no other tab
// has it open. Caller holds f.Lock.
func (s *Server) foldForRead(f *session.File, key string, data []byte) {
	s.watcher.catchUps.foldIdle(s.versions, f, key, data, s.watcher.watching(f), s.Logger)
}
