package served

import (
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/panphora/htmlclay/internal/helper"
	"github.com/panphora/htmlclay/internal/pagecall"
	"github.com/panphora/htmlclay/internal/pagename"
	"github.com/panphora/htmlclay/internal/specwire"
	"github.com/panphora/htmlclay/internal/unsavedreport"
)

const (
	saveMaxBytes   = 20 * 1024 * 1024
	uploadMaxBytes = 25 * 1024 * 1024
	uploadAccess   = "local"
)

// trialMetaExtensions is Local's recorded extension list minus AD1, the
// difference the trial is allowed to announce: no `format`, no
// `scoped-stylesheet`, no `presence`, no name starting with `live-`, and no
// `sync-worker-data`, whose worker carries room events this stage has no rooms
// for. It is
// written out rather than computed so later steps implement what is announced
// here, and the golden test pins the result.
var trialMetaExtensions = []string{
	"blockeditor",
	"blockeditor-awareness-v1",
	"blockeditor-format-v1",
	"blockeditor-recovery-v1",
	"conditional",
	"data-guard-v1",
	"data-read",
	"data-write",
	"people",
	"receipts",
	"record-awareness-v1",
	"sync",
	"sync-worker",
	"upload",
	"wire",
}

// managedMetaExtensions is what the service announces for a served folder
// (service/local/src/main/server.js /_/meta, sorted), plus `people`, whose
// block Go answers itself: the list the full-host stage announces once the JS
// service is attached, because the service answers the rooms, the live streams
// and presence, and normalizes every page document save. cmd/htmlclay's
// TestServedMetaMatchesService compares the two answers.
var managedMetaExtensions = []string{
	"blockeditor",
	"blockeditor-awareness-v1",
	"blockeditor-format-v1",
	"blockeditor-recovery-v1",
	"conditional",
	"data-guard-v1",
	"data-read",
	"data-write",
	"format",
	"grid-awareness-v1",
	"live-data",
	"live-provenance",
	"ordered-room",
	"people",
	"presence",
	"presence-editing",
	"receipts",
	"record-awareness-v1",
	"scoped-stylesheet",
	"sync",
	"sync-worker",
	"sync-worker-data",
	"upload",
	"wire",
}

// documentTargetPattern is Local's validateAndResolvePath extension check: a
// document block is only ever answered for a page file.
var documentTargetPattern = regexp.MustCompile(`(?i)[^/]\.` + pagename.Pattern + `$`)

// htmlResourcePattern is Local's resolveResourceFromHref prefix match: everything
// up to the page extension is the document, and the rest is a client route.
var htmlResourcePattern = regexp.MustCompile(`(?i)^(.*?[^/]\.` + pagename.Pattern + `)(?:/|$)`)

// documentURLHeader is the request's target document, `Document-URL` first and
// the pre-spec `Page-URL` when it is absent.
func documentURLHeader(r *http.Request) string {
	if value := r.Header.Get("Document-URL"); value != "" {
		return value
	}
	return r.Header.Get("Page-URL")
}

// sameOriginDiscovery is Local's rule for naming a person: only a page on this
// root's own origin gets one.
func sameOriginDiscovery(r *http.Request) bool {
	site := r.Header.Get("Sec-Fetch-Site")
	if site != "" && site != "same-origin" && site != "none" {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return origin == scheme+"://"+r.Host
}

// resolveResourceFromHref is Local's Document-URL to logical name: the URL's
// pathname, decoded once, with the document part of an SPA route kept.
func resolveResourceFromHref(href string) string {
	pathname := href
	if parsed, err := url.Parse(href); err == nil && parsed.IsAbs() {
		pathname = parsed.EscapedPath()
		if pathname == "" {
			pathname = "/"
		}
		pathname = normalizeURLPath(pathname)
	}
	if decoded, err := url.PathUnescape(pathname); err == nil {
		pathname = decoded
	}
	if pathname == "/" {
		return "index.html"
	}
	pathname = strings.TrimPrefix(pathname, "/")
	if match := htmlResourcePattern.FindStringSubmatch(pathname); match != nil {
		return path.Clean(match[1])
	}
	return path.Clean(pathname)
}

// normalizeURLPath removes dot segments the way a WHATWG URL parser does,
// keeping empty segments so a doubled slash survives.
func normalizeURLPath(value string) string {
	leading := strings.HasPrefix(value, "/")
	segments := strings.Split(value, "/")
	stack := make([]string, 0, len(segments))
	for _, segment := range segments {
		switch segment {
		case ".":
			continue
		case "..":
			for len(stack) > 0 {
				last := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if last != "" {
					break
				}
			}
		default:
			stack = append(stack, segment)
		}
	}
	out := strings.Join(stack, "/")
	if leading && !strings.HasPrefix(out, "/") {
		out = "/" + out
	}
	if leading && out == "" {
		out = "/"
	}
	return out
}

// resolveWriteTarget is Local's name check plus canonical write resolution. A
// name that is not a page file is refused, so /_/meta, /_/blockeditor-state and
// /_/save answer for pages only, with the one message Local gives them.
func resolveWriteTarget(registry *consentRegistry, name string) (string, error) {
	if !documentTargetPattern.MatchString(name) {
		return "", invalidFilePathError()
	}
	if _, err := validateSegments(name); err != nil {
		return "", invalidFilePathError()
	}
	if nameTooLong(upathBase(name) + sidecarSuffix) {
		return "", &PathError{Status: 400, Message: "This HTML file's name is too long to save. Rename it to something shorter, then save again."}
	}
	return resolveWritePath(registry, name)
}

// A document keeps records beside it named "<name>.json" (page state, data
// API, guard), so that name must fit too.
const sidecarSuffix = ".json"

// nameTooLong reports whether name is past the file system's name limit: 255
// bytes on Linux, 255 UTF-16 units on macOS (APFS, HFS+) and Windows (NTFS),
// where a long Cyrillic or Japanese name is legal at well over 255 bytes.
func nameTooLong(name string) bool {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return jsStringLength(name) > 255
	}
	return len(name) > 255
}

// invalidFilePathError is validateAndResolvePath's refusal.
func invalidFilePathError() error {
	return &PathError{Status: 400, Message: "Invalid file path"}
}

// withDataGuardV2 is a served folder's list: Local's names, and data guard v2
// after v1, where the sort puts it. A served folder runs the v2 guard with or
// without the service; the trial's roots run Local's and announce Local's list.
func withDataGuardV2(extensions []string) []string {
	out := make([]string, 0, len(extensions)+1)
	for _, name := range extensions {
		out = append(out, name)
		if name == "data-guard-v1" {
			out = append(out, "data-guard-v2")
		}
	}
	return out
}

// withExtension returns a copy of the sorted list extensions with name added
// where the sort puts it.
func withExtension(extensions []string, name string) []string {
	i := sort.SearchStrings(extensions, name)
	out := make([]string, 0, len(extensions)+1)
	out = append(out, extensions[:i]...)
	out = append(out, name)
	return append(out, extensions[i:]...)
}

// serveMeta is Local's GET /_/meta and tokenized GET /_/meta/<token>: the
// host's capabilities, and the facts and stamp of the document the request
// names, withheld by omission on every failure.
func (s *rootServer) serveMeta(w http.ResponseWriter, r *http.Request, pathToken string) error {
	var boundName string
	if pathToken != "" {
		rel, ok := s.lookupToken(pathToken)
		if !ok {
			encoded, err := jsonStringify(orderedObject{{Key: "error", Value: "invalid token"}})
			if err != nil {
				return err
			}
			sendJSON(w, r, http.StatusUnauthorized, encoded)
			return nil
		}
		if href := documentURLHeader(r); href != "" {
			if !hrefIsThisOrigin(r, href) || !s.namesTokenPage(pathToken, rel, resolveResourceFromHref(href)) {
				encoded, err := jsonStringify(orderedObject{{Key: "error", Value: "Save token does not match this document."}})
				if err != nil {
					return err
				}
				sendJSON(w, r, http.StatusForbidden, encoded)
				return nil
			}
		}
		boundName = rel
	}
	svc := s.service.active()
	extensions := trialMetaExtensions
	if svc != nil {
		extensions = managedMetaExtensions
	}
	if s.publicHost != "" {
		extensions = withExtension(withDataGuardV2(extensions), unsavedreport.Extension)
	}
	body := orderedObject{
		{Key: "spec", Value: 1},
		{Key: "extensions", Value: extensions},
	}
	docName := boundName
	if docName == "" {
		if href := documentURLHeader(r); href != "" {
			docName = resolveResourceFromHref(href)
		}
	}
	if docName != "" {
		document := s.metaDocument(docName, pathToken)
		if document != nil {
			if actions := s.appActions(r, docName, pathToken); actions != nil {
				*document = append(*document, kv{Key: "actions", Value: actions})
			}
			if sameOriginDiscovery(r) {
				*document = append(*document, kv{Key: "people", Value: orderedObject{{Key: "me", Value: nil}}})
				w.Header().Set("Cache-Control", "private, no-store")
			}
			body = append(body, kv{Key: "document", Value: *document})
		}
	}
	encoded, err := jsonStringify(body)
	if err != nil {
		return err
	}
	sendJSON(w, r, http.StatusOK, encoded)
	return nil
}

// metaDocument builds the document block for one resolved document name, or
// nothing when the document is not there or cannot be read: every failure is
// the same omission, never a different answer.
func (s *rootServer) metaDocument(name, pathToken string) *orderedObject {
	filePath, err := resolveWriteTarget(s.registry, name)
	if err != nil {
		return nil
	}
	info, err := os.Stat(filePath)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	stored, err := os.ReadFile(filePath)
	if err != nil {
		return nil
	}
	logical, err := logicalBytes(s.baseDir, name, stored)
	if err != nil {
		return nil
	}
	stateHref := "/_/blockeditor-state"
	guardHref := "/_/data-loss"
	if pathToken != "" {
		stateHref += "/" + pathToken
		guardHref += "/" + pathToken
	}
	stateMeta := orderedObject{{Key: "href", Value: stateHref}}
	if record, _ := readPageRecord(s.baseDir, name, pageRev(string(stored))); record != nil && record.Generation != "" {
		stateMeta = append(stateMeta, kv{Key: "generation", Value: record.Generation})
	}
	stateMeta = append(stateMeta, kv{Key: "principal", Value: "device"})
	document := orderedObject{
		{Key: "writable", Value: true},
		{Key: "maxBytes", Value: saveMaxBytes},
		{Key: "versions", Value: true},
		{Key: "upload", Value: orderedObject{
			{Key: "allowed", Value: true},
			{Key: "maxBytes", Value: uploadMaxBytes},
			{Key: "access", Value: uploadAccess},
		}},
		{Key: "etag", Value: specwire.Etag(logical)},
		{Key: "blockeditorState", Value: stateMeta},
	}
	if pageExtension.MatchString(name) {
		document = append(document, kv{Key: "dataGuard", Value: orderedObject{{Key: "href", Value: guardHref}}})
	}
	// §6: the id of the save that produced exactly these bytes, when this host can
	// still prove the pairing. This is the surface a client asks after a save
	// whose outcome it never learned.
	if receipt := s.commit.store.saveReceipt(filePath, specwire.Etag(logical)); receipt != "" {
		document = append(document, kv{Key: "saveId", Value: receipt})
	}
	if s.wire != nil {
		mode, helpers := s.wire.HelperDiscovery(realOrSame(filePath))
		if mode != "" {
			document = append(document, kv{Key: "wireMode", Value: mode})
		}
		document = append(document, kv{Key: "wireBudgetMs", Value: helper.StructuredDeadline})
		if len(helpers) > 0 {
			document = append(document, kv{Key: "helpers", Value: helpers})
		}
	}
	return &document
}

// appWindowUserAgent is the token a Hyperclay Desktop app window adds to its user agent.
const appWindowUserAgent = "HTMLClayApp/"

// appActions is the page menu's app item for a served document: Install as app,
// or Open in app once installed.
func (s *rootServer) appActions(r *http.Request, name, pathToken string) orderedObject {
	var actions orderedObject
	if s.openPath != nil && s.publicHost != "" && pathToken != "" {
		actions = append(actions, kv{Key: "open", Value: orderedObject{{Key: "post", Value: "/_/open/" + pathToken}}})
	}
	if s.pageCall != nil && s.pageEvents != nil && s.publicHost != "" && pathToken != "" && !pagecall.FromAppWindow(r) && aliasHost(r) == "" {
		actions = append(actions, kv{Key: "commands", Value: orderedObject{{Key: "post", Value: "/_/page-call/" + pathToken}}})
	}
	if s.agentOffered != nil && s.agentSend != nil && s.publicHost != "" && pathToken != "" && !pagecall.FromAppWindow(r) && aliasHost(r) == "" {
		if filePath, err := resolveWriteTarget(s.registry, name); err == nil {
			if label, ok := s.agentOffered(filePath); ok {
				actions = append(actions, kv{Key: "agent", Value: orderedObject{{Key: "post", Value: "/_/agent-send/" + pathToken}, {Key: "label", Value: label}}})
			}
		}
	}
	if s.serviceCall != nil && s.serviceEvents != nil && s.publicHost != "" && pathToken != "" && !pagecall.FromAppWindow(r) && aliasHost(r) == "" {
		actions = append(actions, kv{Key: "services", Value: orderedObject{{Key: "post", Value: "/_/service-call/" + pathToken}}})
	}
	if s.newDocument != nil && s.publicHost != "" && pathToken != "" && aliasHost(r) == "" {
		actions = append(actions, kv{Key: "newDocument", Value: orderedObject{{Key: "post", Value: "/_" + newDocumentSegment + "/" + pathToken}}})
	}
	hook := s.htmlFileApp
	if hook == nil {
		return actions
	}
	filePath, err := resolveWriteTarget(s.registry, name)
	if err != nil {
		return actions
	}
	suffix := ""
	if pathToken != "" {
		suffix = "/" + pathToken
	}
	switch hook(filePath, strings.Contains(r.UserAgent(), appWindowUserAgent)) {
	case "install":
		return append(actions, kv{Key: "installApp", Value: orderedObject{{Key: "post", Value: "/_/install-app" + suffix}}})
	case "install-service":
		return append(actions, kv{Key: "installService", Value: orderedObject{{Key: "post", Value: "/_/install-app" + suffix}}})
	case "open":
		return append(actions, kv{Key: "openApp", Value: orderedObject{{Key: "post", Value: "/_/open-app" + suffix}}})
	}
	return actions
}
