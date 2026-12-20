package server

import (
	"encoding/json"
	"errors"
	"github.com/panphora/htmlclay/internal/wire"
	"io/fs"
	"net/http"
	"os"
	"strings"

	"github.com/panphora/htmlclay/internal/dataguard"
	"github.com/panphora/htmlclay/internal/htmlutil"
	"github.com/panphora/htmlclay/internal/pageadmission"
	"github.com/panphora/htmlclay/internal/session"
	"github.com/panphora/htmlclay/internal/specwire"
	"github.com/panphora/htmlclay/internal/versions"
)

// maxRestoreSize is the explicit ceiling on a version accepted back into a live
// file. HasHTMLTag is not sufficient on its own: it accepts `<html><body>partial`.
const maxRestoreSize = 50 * 1024 * 1024

// historyKey returns the file's resolved backup identity, resolving it once from
// current disk bytes if nothing has resolved it yet (a token used before the file
// was ever served). It is never re-derived once set: deriving the key per request
// meant an external delete or a stripped htmlclayid moved it to a path hash, so
// GET /_/versions returned empty and POST /_/restore 404'd while the id-keyed
// backups sat on disk.
//
// Caller must hold f.Lock().
func historyKey(f *session.File) string {
	if key := f.HistoryKey(); key != "" {
		return key
	}
	data, err := os.ReadFile(f.AbsPath)
	if err != nil {
		// An unreadable file cannot resolve an identity. Leave the key unset so a
		// later readable request can resolve it properly, and answer this one from
		// a key derived on the spot.
		return versions.Key(f.AbsPath, nil)
	}
	f.SetHistoryKey(versions.Key(f.AbsPath, data))
	return f.HistoryKey()
}

// noStoreJSON marks every token-bearing response uncacheable.
func noStoreJSON(w http.ResponseWriter) {
	wire.NoStoreJSON(w)
}

func (s *Server) handleListVersions(w http.ResponseWriter, r *http.Request) {
	f, ok := s.lookupSession(w, r)
	if !ok {
		return
	}

	f.Lock()
	entries, err := s.versions.List(historyKey(f), f.AbsPath)
	f.Unlock()

	if err != nil {
		s.Logger.Printf("Error listing versions for %s: %v", f.RelPath, err)
		s.writeError(w, http.StatusInternalServerError, "list error")
		return
	}
	if entries == nil {
		entries = []versions.Entry{}
	}

	noStoreJSON(w)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":       true,
		"name":     f.Name,
		"versions": entries,
	})
}

// keepRequest is what a page sends to keep a version of itself: the whole file,
// the name it is listed under, and the request it answers, so a retry keeps the
// same version.
type keepRequest struct {
	HTML  string `json:"html"`
	Label string `json:"label"`
	Key   string `json:"key"`
}

const (
	maxKeepLabel = 120
	maxKeepKey   = 256
)

// handleKeepVersion keeps a page the document hands over as a version of its
// history without touching the file, and answers the version's name once it is
// on disk. The same key answers the same version.
func (s *Server) handleKeepVersion(w http.ResponseWriter, r *http.Request) {
	f, ok := s.lookupSession(w, r)
	if !ok {
		return
	}
	if s.trustedWriteRevoked(f) {
		s.writeError(w, http.StatusUnauthorized, "invalid token")
		return
	}
	var body keepRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*maxSaveSize)).Decode(&body); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			s.writeError(w, http.StatusRequestEntityTooLarge, "version too large")
			return
		}
		s.writeError(w, http.StatusBadRequest, "invalid version request")
		return
	}
	if len(body.HTML) > maxSaveSize {
		s.writeError(w, http.StatusRequestEntityTooLarge, "version too large")
		return
	}
	label := strings.TrimSpace(body.Label)
	if !htmlutil.HasHTMLTag([]byte(body.HTML)) || body.Key == "" || len(body.Key) > maxKeepKey || len(label) > maxKeepLabel || strings.ContainsAny(label, "\r\n") {
		s.writeError(w, http.StatusBadRequest, "invalid version request")
		return
	}

	kept := htmlutil.StripBanner([]byte(pageadmission.StripPageTag(body.HTML)))
	kept = htmlutil.StripToken(kept)
	kept = htmlutil.StripHTMLClayID(kept)
	kept = s.canonicalForWrite(r.Host, kept)

	f.Lock()
	name, err := s.versions.KeepLabeled(historyKey(f), f.AbsPath, kept, label, body.Key)
	f.Unlock()
	if err != nil {
		s.Logger.Printf("Error keeping a version of %s: %v", f.RelPath, err)
		s.writeError(w, http.StatusInternalServerError, "keep error")
		return
	}

	noStoreJSON(w)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":      true,
		"version": name,
	})
}

func (s *Server) handleReadVersion(w http.ResponseWriter, r *http.Request) {
	f, ok := s.lookupSession(w, r)
	if !ok {
		return
	}

	// PathValue is already decoded exactly once by net/http. The name must be
	// exactly one generated filename; Read revalidates it and opens beneath the
	// resolved identity directory.
	name := r.PathValue("name")
	if _, _, err := versions.ParseEntryName(name); err != nil {
		s.writeError(w, http.StatusBadRequest, "invalid version name")
		return
	}

	f.Lock()
	data, err := s.versions.Read(historyKey(f), f.AbsPath, name)
	f.Unlock()

	if err != nil {
		s.Logger.Printf("Error reading version %s of %s: %v", name, f.RelPath, err)
		s.writeError(w, http.StatusNotFound, "version not found")
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(data)
}

func (s *Server) handleRestoreVersion(w http.ResponseWriter, r *http.Request) {
	f, ok := s.lookupSession(w, r)
	if !ok {
		return
	}
	// A restore writes to disk, so it re-checks trusted coverage the same way
	// a save does.
	if s.trustedWriteRevoked(f) {
		s.writeError(w, http.StatusUnauthorized, "invalid token")
		return
	}

	name := r.PathValue("name")
	if err := s.RestoreVersion(f, r.Host, name); err != nil {
		var refusal *RestoreRefusal
		if errors.As(err, &refusal) {
			s.writeError(w, refusal.Status, refusal.Message)
			return
		}
		s.writeError(w, http.StatusInternalServerError, "write error")
		return
	}

	noStoreJSON(w)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":      true,
		"msg":     "Restored " + name,
		"msgType": "success",
	})
}

// RestoreRefusal is a restore the host did not perform, with the status and the
// message its own route answers for it.
type RestoreRefusal struct {
	Status  int
	Message string
}

func (e *RestoreRefusal) Error() string { return e.Message }

// RestoreVersion puts one kept version back on disk through the lane POST
// /_/restore uses: the document's current bytes are kept first, and nothing is
// written when the version cannot be read, is not a complete HTML document, or
// cannot be backed up. host is the host the restored bytes are canonicalised
// for. A caller that has no HTTP request of its own (the dashboard's restore)
// calls this rather than writing the file itself. The person starts every
// restore that comes here, so it is an own save.
func (s *Server) RestoreVersion(f *session.File, host, name string) error {
	data, err := s.restoreVersion(f, host, name)
	if err != nil {
		return err
	}
	if s.hooks.Saved != nil {
		s.hooks.Saved(f.AbsPath, data)
	}
	return nil
}

func (s *Server) restoreVersion(f *session.File, host, name string) ([]byte, error) {
	if _, _, err := versions.ParseEntryName(name); err != nil {
		return nil, &RestoreRefusal{Status: http.StatusBadRequest, Message: "invalid version name"}
	}

	f.Lock()

	key := historyKey(f)
	current, readErr := os.ReadFile(f.AbsPath)

	// The safety backup is mandatory, so a live file that exists but cannot be
	// read is a hard refusal rather than a skipped backup. Attempting the backup
	// only when the read succeeded, while letting the restore proceed whenever the
	// selected version read, destroyed an unreadable-but-present file with no
	// recovery copy: exactly what B2 says must never happen. A file that is simply
	// absent has nothing to lose and needs no safety copy.
	if readErr != nil && !errors.Is(readErr, fs.ErrNotExist) {
		f.Unlock()
		s.Logger.Printf("Refusing to restore %s: current file cannot be read: %v", f.RelPath, readErr)
		return nil, &RestoreRefusal{Status: http.StatusInternalServerError, Message: "current file cannot be read, so no safety backup is possible"}
	}

	data, err := s.versions.Read(key, f.AbsPath, name)
	if err != nil {
		f.Unlock()
		s.Logger.Printf("Error reading version %s of %s: %v", name, f.RelPath, err)
		return nil, &RestoreRefusal{Status: http.StatusNotFound, Message: "version not found"}
	}
	// Versions are written from banner-stripped saves, but a restore must not
	// trust that history: strip again so no path writes a banner to disk.
	data = htmlutil.StripBanner(data)
	if len(data) > maxRestoreSize {
		f.Unlock()
		return nil, &RestoreRefusal{Status: http.StatusRequestEntityTooLarge, Message: "version is too large to restore"}
	}
	if !htmlutil.IsCompleteHTMLDocument(data) {
		f.Unlock()
		s.Logger.Printf("Refusing to restore %s of %s: not a complete HTML document", name, f.RelPath)
		return nil, &RestoreRefusal{Status: http.StatusBadRequest, Message: "version is not a complete HTML document"}
	}

	// The safety backup before a restore is mandatory, unlike a normal save: a
	// read-only versions directory would otherwise allow a destructive restore
	// with no recovery copy. Success means a completely and atomically published
	// usable version; a verified identical existing version satisfies it. The
	// version that holds the replaced bytes is pinned, so no pruning rule can
	// remove what a person restored over.
	if readErr == nil {
		history := NewGuardHistory(s.versions, key, f.AbsPath)
		kept, bErr := history.Keep(current)
		if bErr == nil {
			bErr = history.Pin(kept)
		}
		if bErr != nil {
			f.Unlock()
			s.Logger.Printf("Refusing to restore %s: safety backup failed: %v", f.RelPath, bErr)
			return nil, &RestoreRefusal{Status: http.StatusInternalServerError, Message: "could not create a safety backup"}
		}
	}

	// Restore writes the selected version's bytes without asserting any identity on
	// disk. The host never writes a documentid (spec §4): the id is re-injected at
	// the next serve from the tracked key, exactly as for a normal open, so a
	// restored-but-not-yet-saved file still resolves to the right history (model B′
	// rule 1 keys by the resident path). The version's own stored id is stripped,
	// never adopted; it may have come from a clone or a rename.
	data = []byte(pageadmission.StripPageTag(string(data)))
	data = htmlutil.StripToken(data)
	data = htmlutil.StripHTMLClayID(data)
	// A version's bytes are whatever a save once wrote, which may predate the save
	// lane's canonicalization and carry this host's runtime URLs.
	data = s.canonicalForWrite(host, data)
	data = []byte(pageadmission.WithPageFormatFloor(string(data),
		max(pageadmission.PageFormatFloor(string(current)), pageadmission.PageFormatFloor(string(data)))))

	if readErr == nil {
		data = s.foldRecord(f, data, current)
	}

	s.noteBeforeWrite(f.AbsPath, data)
	if wErr := atomicWriteFile(f.AbsPath, data); wErr != nil {
		f.Unlock()
		s.Logger.Printf("Error restoring %s: %v", f.AbsPath, wErr)
		return nil, &RestoreRefusal{Status: http.StatusInternalServerError, Message: "write error"}
	}

	if key != "" {
		if sErr := s.versions.SettlePageState(key, f.AbsPath, data); sErr != nil {
			s.Logger.Printf("Could not settle page state for %s: %v", f.RelPath, sErr)
		}
	}

	// A restore advances both per-file records, so it participates in save
	// suppression exactly like a save does, and emits a live notification.
	f.RecordServerWrite(versions.Hash(data))
	f.NoteWriteByThisHost()
	// A restored version is an outside edit of the page: it joins the one history.
	data = s.catchUpLocked(f, key, data)
	// Restoring engages the history, so it is no longer a throwaway first-open
	// snapshot: clear any provisional flag so it is never reclaimed.
	if pErr := s.versions.SetProvisional(key, f.AbsPath, false); pErr != nil {
		s.Logger.Printf("Could not clear provisional flag for %s: %v", f.RelPath, pErr)
	}
	f.NoteWriteFromOutsideTabs()
	s.coord.acceptServerReplacement(f)
	s.coord.publishExternalChange(f, f.Name+" was restored from a backup", s.forBrowserFile(f, data, key, s.documentURLFor(f)), specwire.Etag(data))
	f.Unlock()

	// A person pressed restore, so the guard judges it as a gestured save: it does
	// not raise a notice about the restore they chose, and a big clobber still does.
	driven := true
	s.observeWrite(f, key, current, data, dataguard.UIProvenanceOf(&driven))

	s.versions.MaybePrune(key, f.Path())

	s.Logger.Printf("Restored %s from version %s", f.Rel(), name)
	return data, nil
}
