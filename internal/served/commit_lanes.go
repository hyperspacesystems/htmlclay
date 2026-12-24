package served

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"regexp"
	"time"

	"github.com/panphora/htmlclay/internal/dataguard"
	"github.com/panphora/htmlclay/internal/specwire"
)

// The three lanes this stage ports from Local's document host: `exact` (a sync
// download), `create` (a new document) and `save` (a browser save and a data
// API write). All three run with no local authority, so every branch that needs
// a room, a target or a token is the full-host stage's to add.

// commitExact is Local's commitExact: the bytes a sync download brought, stored
// as they are, with the versions and blockeditor-state record that came with them.
func (h *commitHost) commitExact(request *commitRequest, filePath string) (commitResult, error) {
	isDocument := request.Text && isDocumentName(request.Name)
	var consult *consultation
	if isDocument {
		var refusal *commitResult
		consult, refusal = h.beginLane(request, filePath, "exact", request.Kind)
		if refusal != nil {
			return *refusal, nil
		}
	}
	// What a download replaces is kept as a version first, as a save's is. Bytes
	// that could not be kept are not replaced: the download is refused and the
	// file stays as it is (08-sync.md defect D-A).
	var previous *string
	if isDocument {
		data, err := os.ReadFile(filePath)
		if err == nil {
			text := string(data)
			previous = &text
		}
		kept := errors.Is(err, fs.ErrNotExist) ||
			(err == nil && (request.NoVersionOf != "" && specwire.Etag(data) == request.NoVersionOf ||
				CreateBackup(h.baseDir, backupSiteName(request.Name), data, h.observer()) != nil))
		if !kept {
			if consult != nil {
				consult.end(errReplacedNotKept)
			}
			return refused("backup-failed"), nil
		}
		if request.PageRecord != nil {
			if err := writePageState(h.baseDir, request.Name, request.PageRecord, false); err != nil {
				return commitResult{}, err
			}
		}
	} else if data, err := os.ReadFile(filePath); err == nil {
		if CreateBinaryBackup(h.baseDir, request.Name, data, h.observer()) == nil {
			return refused("backup-failed"), nil
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return refused("backup-failed"), nil
	}

	stored := any(request.Bytes)
	content := any(request.Bytes)
	storedBytes := request.Bytes
	if isDocument {
		text, err := storePageState(h.baseDir, request.Name, string(request.Bytes), false)
		if err != nil {
			return commitResult{}, err
		}
		stored = text
		content = text
		storedBytes = []byte(text)
		h.hooks.MarkPending(h.baseDir, request.Name, text)
	}

	if err := atomicWriteFile(filePath, storedBytes, nil, true); err != nil {
		if consult != nil {
			consult.settleFailed(err, "sync-engine")
		}
		return commitResult{}, err
	}
	h.hooks.MarkBrowserSave(request.Name)

	if request.ModifiedAt != nil {
		stamp := modifiedTime(*request.ModifiedAt)
		if err := os.Chtimes(filePath, stamp, stamp); err != nil {
			if consult != nil {
				_ = consult.settle(settleArgs{Outcome: "indeterminate", Sender: "sync-engine"})
			}
			return commitResult{}, indefinite(err)
		}
	}
	if consult != nil {
		// Local's confirmExact: a confirmation that fails leaves the write
		// indeterminate, as Local's does, and the document unconfirmed.
		logical := string(request.Bytes)
		file := stored.(string)
		// A download that made a file where none was is an explicit create, so a
		// document re-created at a path trashed or moved earlier settles.
		if err := consult.settle(settleArgs{Outcome: "committed", Logical: &logical, File: &file, Sender: "sync-engine", ExplicitCreate: previous == nil}); err != nil {
			return commitResult{}, indefinite(err)
		}
	}

	if isDocument {
		if err := h.hooks.RefreshDerivedArtifacts(h.baseDir, request.Name, string(request.Bytes)); err != nil {
			if consult == nil {
				return commitResult{}, indefinite(err)
			}
			log.Printf("[SYNC] derived artifact refresh failed: %v", err)
		}
		h.hooks.RunDataLossGuard(dataLossGuardArgs{
			BaseDir:     h.baseDir,
			Name:        request.Name,
			NewHTML:     string(request.Bytes),
			PrevContent: previous,
			Prov:        "external",
		})
	}

	checksum := specwire.Etag(request.Bytes)
	if text, ok := stored.(string); ok {
		checksum = specwire.Etag([]byte(text))
	}
	if isDocument && h.store != nil {
		h.store.noteObserved(filePath, specwire.Etag(request.Bytes))
	}
	return commitResult{
		Outcome:     "committed",
		Checksum:    checksum,
		Stored:      stored,
		Content:     content,
		HasChecksum: true,
	}, nil
}

// commitCreate is Local's commitCreate: a brand-new document, its page state
// split off first.
func (h *commitHost) commitCreate(request *commitRequest, filePath string) (commitResult, error) {
	var consult *consultation
	if request.Text {
		var refusal *commitResult
		consult, refusal = h.beginLane(request, filePath, "create", request.Kind)
		if refusal != nil {
			return *refusal, nil
		}
	}
	stored, err := storePageState(h.baseDir, request.Name, string(request.Bytes), false)
	if err != nil {
		return commitResult{}, err
	}
	h.hooks.MarkPending(h.baseDir, request.Name, stored)
	if err := atomicWriteFile(filePath, []byte(stored), nil, true); err != nil {
		if consult != nil {
			consult.settleFailed(err, "server-save")
		}
		return commitResult{}, err
	}
	if consult != nil {
		logical := string(request.Bytes)
		etag := specwire.Etag(request.Bytes)
		if err := consult.settle(settleArgs{Outcome: "committed", Logical: &logical, File: &stored, Etag: &etag, Sender: "server-save"}); err != nil {
			return commitResult{}, indefinite(err)
		}
	}
	content := any(stored)
	if !request.Text {
		content = request.Bytes
	}
	if h.onCreate != nil && isDocumentName(request.Name) {
		h.onCreate(h.rootID, request.Name)
	}
	return commitResult{
		Outcome:     "committed",
		Etag:        specwire.Etag(request.Bytes),
		Stored:      stored,
		Content:     content,
		HasChecksum: true,
	}, nil
}

// commitSave is Local's commitSave for kinds `browser-save` and `data-api`.
func (h *commitHost) commitSave(request *commitRequest, policy commitLane, filePath string) (commitResult, error) {
	backupName := backupSiteName(request.Name)

	var consult *consultation
	var content, fileContent string
	lane, origin := "save", "browser"
	switch policy.origin {
	case "api":
		lane, origin = "api", "data-api"
	case "room":
		origin = "room"
	}
	consult, refusal := h.beginLane(request, filePath, lane, origin)
	if refusal != nil {
		return *refusal, nil
	}
	if consult != nil {
		// The full-host stage: the service supplies Local's normalization, the
		// stale rebase and the room's admission, and confirms the write once it
		// lands (protocol v1, admit and settle).
		//
		// A program's write has no page behind it, and the room of a document it
		// replaces keeps its unsaved edits only in memory. The service writes them
		// as a recovered copy inside this admit, so the copy is on disk before the
		// first byte of the document changes.
		var refusedAnswer *commitResult
		content, fileContent, refusedAnswer = h.admitted(consult, admitArgs{
			Incoming: request.Bytes, DataLossPrev: request.DataLossPrev, Headers: request.Headers, Recover: request.Program,
		})
		if refusedAnswer != nil {
			return *refusedAnswer, nil
		}
	} else {
		// Normalized once, before anything is backed up: a refusal must leave no
		// backup and no written byte behind.
		content = h.canonicalForWrite(string(request.Bytes))

		// AD2: where Local rebases a save made against an older page, this host
		// refuses it, before anything is written.
		stale, err := stalePageLineage(h.baseDir, request.Name, content)
		if err != nil {
			return commitResult{}, err
		}
		if stale {
			return refused("stale-blockeditor-lineage"), nil
		}

		var logical string
		fileContent, logical, err = h.splitWrite(request.Name, content, true)
		if err != nil {
			return commitResult{}, err
		}
		content = logical
	}

	// A program's write that would remove data is refused unless it named the
	// exact version it read. It is judged on the bytes about to be written, after
	// the lane or the service has normalized them and before anything is kept or
	// placed. A page is never refused.
	if refusal := readRequired(request, content); refusal != nil {
		if consult != nil {
			consult.link.abort(consult.ID, "refused")
		}
		return refusedBy(*refusal), nil
	}

	// The bytes already on disk, read once. Local keeps them only on the first
	// save, so bytes another program wrote were replaced with no copy anywhere.
	// The sidecar lands before the file, and only the file part reaches disk.
	replaced, keepOutsideWrite, kept := h.keepReplacedBytes(request, consult, filePath)
	if !kept {
		if consult != nil {
			consult.end(errReplacedNotKept)
		}
		return refused("backup-failed"), nil
	}
	existingContent := replaced.seen
	stored, err := h.placeBytes(request.Name, filePath, content, keepOutsideWrite)
	if err != nil {
		if consult != nil {
			consult.settleFailed(err, saveSender(policy))
		}
		if errors.Is(err, errReplacedNotKept) {
			return refused("backup-failed"), nil
		}
		return commitResult{}, err
	}
	// Published after the rename, so history lists it after anything it replaced,
	// including bytes another program wrote mid-save.
	if replaced.seen != existingContent || !replaced.unversioned && (existingContent == nil || *existingContent != fileContent) {
		CreateBackup(h.baseDir, backupName, []byte(fileContent), nil)
	}

	// Recorded from the bytes actually written.
	h.store.setEtag(filePath, etagRecord{
		Etag:    specwire.Etag([]byte(content)),
		MtimeNs: mtimeNs(filePath),
		Writer:  policy.writer(),
		SaveID:  request.SaveID,
	})

	sender := saveSender(policy)
	if consult != nil {
		// Local's confirmation point. The service publishes the data API notice
		// and the saved broadcast; a failed settle leaves the document
		// unconfirmed and its abort retried, and the write still committed,
		// because the bytes are on disk.
		etag := specwire.Etag([]byte(content))
		var userDriven *bool
		if request.UserDrivenSet {
			value := request.UserDriven
			userDriven = &value
		}
		var saveID *string
		if request.SaveID != "" {
			saveID = &request.SaveID
		}
		_ = consult.settle(settleArgs{
			Outcome: "committed", Logical: &content, File: &fileContent, Etag: &etag,
			Sender: sender, UserDriven: userDriven, CaptureID: request.CaptureID, SaveID: saveID,
		})
	} else {
		// A data API write has no tab behind it, so it reaches edit-mode tabs the
		// way an external disk change does. Whether the document needs adoption is
		// ClayJS's checkpoint classifier, which this stage has not ported: no
		// observer is attached yet and the classifier answers false here. The
		// full-host stage adds it.
		adopt := false
		liveHTML := h.projectLiveHTML(request.Name, filePath, fileContent)
		if policy.origin == "api" && !adopt {
			change := externalChange{Kind: "external-change", Sender: "data-api"}
			if len(liveHTML) <= maxExternalHTML {
				change.HTML = liveHTML
				change.Etag = specwire.Etag([]byte(content))
				change.HasHTML = true
			}
			h.hooks.Notify(request.Name, liveNotification{
				MsgType: "warning",
				Msg:     upathBase(request.Name) + " was updated through the data API",
				Action:  "reload",
				Data:    change,
			})
		}
		h.hooks.Broadcast(request.Name, liveMessage{HTML: liveHTML, Sender: sender}, broadcastOptions{Lane: "saved"})
	}
	if policy.origin != "api" && h.relayBlocked != nil && h.relayBlocked(filePath, []byte(fileContent)) {
		h.publishSave(request, filePath, content, fileContent)
	}

	// The API data sidecar before the fallible Tailwind compile, and non-fatal:
	// a sidecar error must never fail the save.
	writeAPISidecar(h.baseDir, request.Name, content)

	prov := "external"
	if policy.origin != "api" {
		prov = "ui-unknown"
		if request.UserDrivenSet {
			prov = h.hooks.ProvenanceForLocalSave(request.UserDriven)
		}
	}
	ifMatched := policy.origin == "api" && request.IfMatched
	h.hooks.RunDataLossGuard(dataLossGuardArgs{
		BaseDir:      h.baseDir,
		Name:         request.Name,
		NewHTML:      content,
		PrevContent:  request.DataLossPrev,
		Prov:         prov,
		IfMatched:    &ifMatched,
		ProvenReader: request.Program && ifMatched,
		FromPage:     policy.origin == "api" && !request.Program,
	})

	// Generate the site's Tailwind CSS when it uses one. Non-fatal, for the same
	// reason as the sidecar: the file is already written, backed up and
	// broadcast, so a compiler error must not report the save as failed.
	if tailwindCSSName(content) != "" {
		_ = h.hooks.RefreshTailwind(content)
	}

	// The provenance bit for platform sync, merged rather than replaced with the
	// snapshot /live-sync/save contributes.
	previous, _ := h.store.snapshot(request.Name)
	entry := snapshotEntry{UserDriven: request.UserDriven, UserDrivenSet: request.UserDrivenSet, Timestamp: time.Now().UnixMilli()}
	if previous.HTML != nil {
		entry.HTML = previous.HTML
	}
	h.store.setSnapshot(request.Name, entry)

	return commitResult{
		Outcome:  "committed",
		Etag:     specwire.Etag([]byte(content)),
		Stored:   stored,
		Content:  content,
		File:     fileContent,
		HasFile:  true,
		Replaced: replaced.version,
	}, nil
}

// commitEstablish is a room's establishing commit: the page with the commit
// record that starts a new generation. Its cells are the cells already on disk,
// so it runs no data-loss guard. It keeps the bytes it replaces as a version, as
// a save does, with any another program wrote while the service admitted it.
func (h *commitHost) commitEstablish(request *commitRequest, filePath string) (commitResult, error) {
	consult, refusal := h.beginLane(request, filePath, "save", "room")
	if refusal != nil {
		return *refusal, nil
	}
	var content, fileContent string
	if consult != nil {
		var refusedAnswer *commitResult
		content, fileContent, refusedAnswer = h.admitted(consult, admitArgs{Incoming: request.Bytes, Headers: request.Headers})
		if refusedAnswer != nil {
			return *refusedAnswer, nil
		}
	} else {
		var err error
		fileContent, content, err = h.splitWrite(request.Name, h.canonicalForWrite(string(request.Bytes)), true)
		if err != nil {
			return commitResult{}, err
		}
	}
	replaced, keepOutsideWrite, kept := h.keepReplacedBytes(request, consult, filePath)
	if !kept {
		if consult != nil {
			consult.end(errReplacedNotKept)
		}
		return refused("backup-failed"), nil
	}
	stored, err := h.placeBytes(request.Name, filePath, content, keepOutsideWrite)
	if err != nil {
		if consult != nil {
			consult.settleFailed(err, "server-save")
		}
		if errors.Is(err, errReplacedNotKept) {
			return refused("backup-failed"), nil
		}
		return commitResult{}, err
	}
	etag := specwire.Etag([]byte(content))
	h.store.setEtag(filePath, etagRecord{Etag: etag, MtimeNs: mtimeNs(filePath), Writer: "save"})
	if consult != nil {
		_ = consult.settle(settleArgs{Outcome: "committed", Logical: &content, File: &fileContent, Etag: &etag, Sender: "server-save"})
	}
	return commitResult{Outcome: "committed", Etag: etag, Stored: stored, Content: content, File: fileContent, HasFile: true, Replaced: replaced.version}, nil
}

// roomMoved says whether a room's write would replace bytes other than the
// version the room read: a room names that version as If-Match, the logical
// document's ETag, and a room write that names none is refused the same way.
func roomMoved(request *commitRequest, baseDir, filePath string) (bool, error) {
	if request.IfMatch == "" {
		return true, nil
	}
	current, err := currentLogical(baseDir, request.Name, filePath)
	if err != nil {
		return false, err
	}
	return current == nil || !specwire.IfMatchSatisfied(request.IfMatch, []byte(*current)), nil
}

// readRequiredBody is the 428 a program gets for a write that would remove data
// it has not shown it read: the code, the etag to send as If-Match, and what the
// write would have taken.
type readRequiredBody struct {
	Error       string          `json:"error"`
	Message     string          `json:"message"`
	Code        string          `json:"code"`
	Etag        string          `json:"etag"`
	WouldRemove wouldRemoveBody `json:"wouldRemove"`
}

type wouldRemoveBody struct {
	Items  int      `json:"items"`
	Values int      `json:"values"`
	Paths  []string `json:"paths"`
}

// readRequired judges a program's data API write against the document as it
// stood under the lock, with the extraction and classification the guard uses.
// It answers the refusal, or nil when the write is a page's, names the exact
// version it read, or removes nothing.
func readRequired(request *commitRequest, written string) *serviceRefusal {
	if !request.Program || request.IfMatched || request.DataLossPrev == nil {
		return nil
	}
	current := *request.DataLossPrev
	base, ok := safeExtractIsland(current)
	if !ok || dataguard.IsEmptyIsland(base) {
		return nil
	}
	inc, readable := safeExtractIsland(written)
	destruction := dataguard.ClassifyDestruction(base, inc)
	if readable && !destruction.AnyDestruction {
		return nil
	}
	body, err := json.Marshal(readRequiredBody{
		Error:   "Read first",
		Message: "This write would remove data. Read the document first and send its etag as If-Match.",
		Code:    "read-required",
		Etag:    specwire.Etag([]byte(current)),
		WouldRemove: wouldRemoveBody{
			Items:  destruction.RemovedItems,
			Values: destruction.DestroyedLeaves,
			Paths:  append([]string{}, destruction.Paths...),
		},
	})
	if err != nil {
		return nil
	}
	return &serviceRefusal{Status: http.StatusPreconditionRequired, Code: "read-required", Body: body}
}

// saveSender is who a save lane write is from, as its broadcast names it.
// publishSave tells a document's other editing clients about a page save whose
// snapshot relay is refused (an installed app, AI tools, helpers): no tab can
// relay it, so the save itself goes out as an external change naming its
// Save-ID, which the page that saved drops. Notify reaches the service while
// one is attached and Go's own hub otherwise, so both transports carry it.
func (h *commitHost) publishSave(request *commitRequest, filePath, content, fileContent string) {
	change := externalChange{Kind: "external-change", Sender: "server-save", SaveID: request.SaveID}
	if liveHTML := h.projectLiveHTML(request.Name, filePath, fileContent); len(liveHTML) <= maxExternalHTML {
		change.HTML = liveHTML
		change.Etag = specwire.Etag([]byte(content))
		change.HasHTML = true
	}
	h.hooks.Notify(request.Name, liveNotification{
		MsgType: "warning",
		Msg:     upathBase(request.Name) + " was saved",
		Action:  "reload",
		Data:    change,
	})
}

func saveSender(policy commitLane) string {
	if policy.origin == "api" {
		return "data-api"
	}
	return "server-save"
}

// tailwindHref is tailwind-hyperclay's extractHrefs: every href value, in order.
var tailwindHref = regexp.MustCompile(`(?i)href\s*=\s*["']([^"']+)["']`)

// tailwindNamePattern is tailwind-hyperclay's getTailwindName: a relative
// /tailwindcss/<name>.css or the same path on any origin, with an optional
// query or fragment.
var tailwindNamePattern = regexp.MustCompile(`^(?:https?://[^/]+)?/tailwindcss/([^?#]+)\.css(?:[?#].*)?$`)

// tailwindCSSName is tailwind-hyperclay's getTailwindCssName: the first Tailwind
// stylesheet the document links, or nothing when it links none.
func tailwindCSSName(html string) string {
	for _, match := range tailwindHref.FindAllStringSubmatch(html, -1) {
		if name := tailwindNamePattern.FindStringSubmatch(match[1]); name != nil {
			return name[1]
		}
	}
	return ""
}

// indefinite marks a failure after the bytes landed: Local sets
// `error.indeterminate = true` on these and the dispatcher reports them as
// indeterminate, never committed.
func indefinite(err error) error {
	return &indeterminateError{err: err, code: errnoCode(err)}
}

// errReplacedNotKept stops a write whose replaced bytes could not be read or
// kept as a version, before anything is written.
// keepOutsideAttempts bounds the re-reads before a rename, so a program
// rewriting the file nonstop cannot hold a save forever.
const keepOutsideAttempts = 5

var errReplacedNotKept = errors.New("the bytes this write replaces could not be kept as a version")

// keepReplaced keeps the bytes a write is about to replace as a version, unless
// they already are the newest one, and answers the bytes it read. kept is false
// when they needed keeping and could not be: the write must not replace them.
func (h *commitHost) keepReplaced(name, filePath string) (existing *string, kept bool) {
	existing, _, kept = h.keepReplacedVersion(name, filePath, "")
	return existing, kept
}

// replacedBytes is what a write's rename replaces: the bytes it last read on
// disk, and the version that holds them.
type replacedBytes struct {
	seen    *string
	version string
	// unversioned says no version was made of them, because only the data people
	// add to the page differs from a recent one (consultation.unversioned).
	unversioned bool
}

// keepReplacedBytes keeps the bytes a write is about to replace as a version
// (keepReplacedVersion) and answers the check its rename runs first. Another
// program can write the file while the write runs: the check reads it again
// just before the rename and keeps what it wrote. kept is false when the bytes
// needed keeping and could not be: the write must not replace them.
func (h *commitHost) keepReplacedBytes(request *commitRequest, consult *consultation, filePath string) (replaced *replacedBytes, beforeRename func() error, kept bool) {
	unversioned := ""
	if consult != nil {
		unversioned = consult.unversioned
	}
	existing, version, kept := h.keepReplacedVersion(request.Name, filePath, unversioned)
	if !kept {
		return nil, nil, false
	}
	replaced = &replacedBytes{seen: existing, version: version, unversioned: existing != nil && version == ""}
	backupName := backupSiteName(request.Name)
	beforeRename = func() error {
		if request.BeforeRename != nil {
			if err := request.BeforeRename(); err != nil {
				return err
			}
		}
		// Keeping a version takes a while (it is fsynced), and another write
		// can land meanwhile: read again until the file holds still.
		for attempt := 0; attempt < keepOutsideAttempts; attempt++ {
			data, err := os.ReadFile(filePath)
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return errReplacedNotKept
			}
			current := string(data)
			if replaced.seen != nil && current == *replaced.seen {
				return nil
			}
			currentFile, _ := splitPage(current)
			outside := CreateBackup(h.baseDir, backupName, []byte(currentFile), nil)
			if outside == nil {
				return errReplacedNotKept
			}
			replaced.version = outside.Filename
			replaced.seen = &current
		}
		return nil
	}
	return replaced, beforeRename, true
}

// keepReplacedVersion is keepReplaced, and it also names the version that holds
// the replaced bytes: the one it kept, or the recent one that already held them.
func (h *commitHost) keepReplacedVersion(name, filePath, unversioned string) (existing *string, version string, kept bool) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, "", errors.Is(err, fs.ErrNotExist)
	}
	text := string(data)
	if unversioned != "" && specwire.Etag(data) == unversioned {
		return &text, "", true
	}
	file, _ := splitPage(text)
	if held := recentVersionHolding(upathJoin(h.baseDir, versionsDirName, backupSiteName(name)), file); held != "" {
		return &text, held, true
	}
	published := CreateBackup(h.baseDir, backupSiteName(name), []byte(file), nil)
	if published == nil {
		return &text, "", false
	}
	return &text, published.Filename, true
}
