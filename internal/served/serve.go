package served

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/panphora/htmlclay/internal/clayruntime"
	"github.com/panphora/htmlclay/internal/downloadpage"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/htmlutil"
	"github.com/panphora/htmlclay/internal/pagecall"
	"github.com/panphora/htmlclay/internal/pagename"
	"github.com/panphora/htmlclay/internal/wire"
)

// rootServer answers one root: Local's static catch-all, its document lane, its
// folder listings and its error body.
type rootServer struct {
	id string
	// workspaceEntry is where a top-level load of "/" goes (Options.WorkspaceEntry).
	workspaceEntry func(rootID string) string
	// onPageLoad hears about a document that answered a top-level page load
	// (Options.OnPageLoad). Nil hears nothing.
	onPageLoad func(rootID, rel string)
	// onUnsavedReport hears an open tab say whether its document holds unsaved
	// edits (Options.OnUnsavedReport). inApp is a tab inside a Hyperclay Desktop app
	// window. Nil hears nothing.
	onUnsavedReport func(absPath, tab string, seq int64, unsaved, frozen, inApp bool)
	// htmlFileApp is what the page menu offers for running a document as its
	// own app (Options.HTMLFileApp).
	htmlFileApp func(absPath string, inApp bool) string
	// appServed names the code an app window's document response carries
	// (Options.AppServed). Nil names nothing.
	appServed func(absPath string, stored, served []byte, documentURL string) (nonce, policy string)
	// documentPolicy is the network limit header for a document
	// (Options.DocumentPolicy). Nil sends none.
	documentPolicy func(absPath, documentURL string) string
	appScripts     func(ctx context.Context, absPath string, served []byte, documentURL string) []byte
	appID          func(absPath string) string
	// installApp and openApp install and open a document's app
	// (Options.InstallApp and Options.OpenApp).
	installApp func(absPath string) (string, error)
	openApp    func(absPath string) (string, error)
	// newDocument makes a blank copy of a document (Options.NewDocument).
	newDocument      func(absPath string, html []byte) (href, refusal string, err error)
	newDocumentTurns newDocumentTurns
	// openPath is a page's safe action on a path in home (Options.OpenPath).
	openPath func(pageFile, kind, path string) string
	// pageCall and pageEvents are a page's commands (Options.PageCall and
	// Options.PageEvents).
	pageCall   func(ctx context.Context, page pagecall.Ref, body []byte) (status int, reply []byte)
	pageEvents func(ctx context.Context, page pagecall.Ref, send func(line []byte) bool)
	// agentOffered and agentSend are Send to Agent (Options.AgentOffered and
	// Options.AgentSend).
	agentOffered func(absPath string) (label string, ok bool)
	agentSend    func(ctx context.Context, page pagecall.Ref, body []byte) (status int, reply []byte)
	// serviceCall and serviceEvents are a page's calls to installed background
	// services (Options.ServiceCall and Options.ServiceEvents).
	serviceCall   func(ctx context.Context, page pagecall.Ref, body []byte) (status int, reply []byte)
	serviceEvents func(ctx context.Context, page pagecall.Ref, send func(line []byte) bool)
	// heldCopy finds a held conflict's kept server copy (Options.HeldCopy).
	heldCopy        func(rootID, rel string) (string, bool)
	onExternalWrite func(absPath string, data []byte)
	// beforePage hears about a top-level page load before any of the page is
	// written (Options.BeforePage). Nil hears nothing.
	beforePage func(rootID, absPath string)
	// stranger reports a document this root must serve with its scripts off
	// (Options.Stranger). Nil serves every page as itself.
	stranger func(absPath string, linked bool) bool
	// onStranger hears that a person opened one (Options.OnStranger).
	onStranger func(absPath string, framed bool)
	// offlineBoot adds the offline copies boot script to a document load
	// (Options.OfflineBoot). Nil adds nothing.
	offlineBoot func(html []byte) []byte
	baseDir     string
	// publicHost is the served folder's address; empty in the trial binary.
	publicHost string
	registry   *consentRegistry
	assets     fs.FS
	selected   string
	releases   map[string]clayruntime.Release
	// commit is the one writer of this root's documents: every route that writes
	// goes through the same host, so two of them cannot interleave.
	commit *commitHost
	// service and serviceProxy are the full host's JS service: the room-owning
	// public routes are forwarded to it (forward.go). Both nil without one.
	service      *serviceLink
	serviceProxy *httputil.ReverseProxy
	// live is this root's projection of the process hub: every tab's sync stream
	// joins it, and hooks carries every commit's live calls into it.
	live  *rootLive
	hooks *liveHooks
	// syncWorker and syncDataWorker are the SharedWorker scripts this host
	// serves, read at boot.
	syncWorker     []byte
	syncDataWorker []byte
	// tailwind is this root's generated stylesheets: the compiles a save starts
	// and the one a read starts when it misses.
	tailwind *tailwindHost
	// control is this root as the control listener and the watcher see it.
	control *controlRoot
	// framePolicy is the one frame rule this folder's answers carry: its own
	// pages, the dashboard and every other page Hyperclay Desktop serves on this
	// computer (any *.localhost name on its port), never an outside site.
	framePolicy string
	// wire is this root's wire core, nil when the root carries none; wireMux is
	// its handler.
	wire    *wire.Core
	wireMux http.Handler
	// wirePolicy is what this root's wire may grant; nil with no wire.
	wirePolicy wire.Policy
	// internalDir is the app's own data folder, the one nothing under it may name.
	internalDir string
	// tokens binds each served page's <html savetoken> to its root-relative path
	// when publicHost != "".
	tokens *pageTokenStore
}

// htmlRoutePattern is Local's SPA-aware route: the document names a page and
// everything after it is a client-side route. The extension ignores case, as the
// home folder's extractFilePath does.
var htmlRoutePattern = regexp.MustCompile(pagename.Route)

// svgPathPattern matches a file send must hand over as a download: an SVG can
// carry <script>, and served inline from this origin it runs with the page's own
// authority.
var svgPathPattern = regexp.MustCompile(`(?i)\.svgz?$`)

func newRootServer(root rootSpec, cfg config) (*rootServer, error) {
	runtime, err := loadRuntimeReleases(cfg.assets)
	if err != nil {
		return nil, err
	}
	registry := newConsentRegistry(root.path, nil)
	registry.Ready()
	baseDir := registry.BaseReal()
	liveRoot := newRootLive(runtime.Releases, runtime.Selected)
	liveRoot.id = root.id
	if cfg.keptApart != nil {
		liveRoot.keptApart = func() []string { return cfg.keptApart(root.id) }
	}
	if cfg.service != nil {
		liveRoot.notices = func(name string, payload any) {
			cfg.events.appendNotice(root.id, name, payload)
		}
		liveRoot.attached = func() bool { return cfg.service.active() != nil }
	}
	hooks := newLiveHooks(liveRoot)
	hooks.guard.v2 = root.publicHost != ""
	compile := cfg.compileTailwind
	if compile == nil && defaultTailwindCompile != nil {
		compile = defaultTailwindCompile(cfg.localSource)
	}
	tailwind := newTailwindHost(baseDir, compile, registry)
	hooks.tailwind = tailwind
	tokens := newPageTokenStore(baseDir)
	tokens.changed = cfg.onPageTokens
	host := newCommitHost(baseDir, root.id, registry, hooks, runtime.Releases)
	host.service = cfg.service
	host.onStructure = func(rootID, from, to string, isDir bool) {
		tokens.move(from, to, isDir)
		if cfg.onStructure != nil {
			cfg.onStructure(rootID, from, to, isDir)
		}
	}
	host.onRetire = func(rootID, name string, isDir bool) {
		tokens.retire(name, isDir)
		if cfg.onRetire != nil {
			cfg.onRetire(rootID, name, isDir)
		}
	}
	host.onCreate = cfg.onCreate
	host.onCopy = cfg.onCopy
	host.onBeforeWrite = cfg.onBeforeWrite
	host.appScripts = cfg.appScripts
	host.publicHost = root.publicHost
	host.internalDir = cfg.internalDir
	if cfg.service != nil {
		cfg.service.setRoot(root.id, baseDir)
	}
	worker, err := readWorkerScript(cfg.assets, "sync-worker.js")
	if err != nil {
		return nil, err
	}
	dataWorker, err := readWorkerScript(cfg.assets, "sync-data-worker.js")
	if err != nil {
		return nil, err
	}
	framePolicy := "frame-ancestors 'self'"
	if cfg.dashboard != "" {
		framePolicy = "frame-ancestors 'self' " + cfg.dashboard
		if u, err := url.Parse(cfg.dashboard); err == nil && u.Port() != "" {
			framePolicy += " http://*.localhost:" + u.Port()
		}
	}
	server := &rootServer{
		id:              root.id,
		stranger:        cfg.stranger,
		onStranger:      cfg.onStranger,
		offlineBoot:     cfg.offlineBoot,
		workspaceEntry:  cfg.workspaceEntry,
		onPageLoad:      cfg.onPageLoad,
		onUnsavedReport: cfg.onUnsavedReport,
		heldCopy:        cfg.heldCopy,
		onExternalWrite: cfg.onExternalWrite,
		htmlFileApp:     cfg.htmlFileApp,
		appServed:       cfg.appServed,
		documentPolicy:  cfg.documentPolicy,
		appScripts:      cfg.appScripts,
		appID:           cfg.appID,
		installApp:      cfg.installApp,
		openApp:         cfg.openApp,
		newDocument:     cfg.newDocument,
		openPath:        cfg.openPath,
		pageCall:        cfg.pageCall,
		pageEvents:      cfg.pageEvents,
		serviceCall:     cfg.serviceCall,
		serviceEvents:   cfg.serviceEvents,
		beforePage:      cfg.beforePage,
		baseDir:         baseDir,
		publicHost:      root.publicHost,
		registry:        registry,
		assets:          cfg.assets,
		selected:        runtime.Selected,
		releases:        runtime.Releases,
		commit:          host,
		live:            liveRoot,
		hooks:           hooks,
		tailwind:        tailwind,
		syncWorker:      worker,
		syncDataWorker:  dataWorker,
		control:         newControlRoot(root.id, baseDir, registry, host, cfg.events),
		framePolicy:     framePolicy,
		tokens:          tokens,
	}
	if cfg.service != nil {
		server.service = cfg.service
		server.serviceProxy = newServiceProxy(cfg.service, root.id, cfg.dashboard, server.framedAnswer)
	}
	return server, nil
}

// framedAnswer is this root's framedAnswer: the service reads the file and
// knows nothing of downloads, installed apps or pinned scripts, so Go adds what
// serveRequest and serveHtml add for the same file.
func (s *rootServer) framedAnswer(ctx context.Context, rel, documentURL string, header http.Header, body []byte, withToken bool) []byte {
	realPath, err := resolveReadPath(s.registry, rel)
	if err != nil {
		return body
	}
	if s.strangerPage(realPath) {
		header.Add("Content-Security-Policy", "sandbox")
		if withToken {
			s.reportStranger(realPath, true)
		}
		return body
	}
	if s.documentPolicy != nil {
		if policy := s.documentPolicy(realOrSame(realPath), documentURL); policy != "" {
			header.Add("Content-Security-Policy", policy)
		}
	}
	if !withToken {
		return body
	}
	if s.appScripts != nil {
		body = s.appScripts(ctx, realOrSame(realPath), body, documentURL)
	}
	if s.publicHost != "" {
		if tok := s.tokenFor(rel); tok != "" {
			body = htmlutil.InjectToken(body, tok)
		}
	}
	return body
}

// pageLoad is a GET a browser makes for a page: no Sec-Fetch-Dest, or document.
func pageLoad(r *http.Request) bool {
	dest := r.Header.Get("Sec-Fetch-Dest")
	return r.Method == http.MethodGet && (dest == "" || dest == "document")
}

// renamedPage is the page at target after a person changed its ending by hand: the
// same name with the app's other ending, or "" when the folder has none.
func (s *rootServer) renamedPage(target string) string {
	for _, name := range pagename.OtherNames(target) {
		if realPath, err := resolveReadPath(s.registry, name); err == nil {
			if info, err := os.Stat(realPath); err == nil && info.Mode().IsRegular() {
				return name
			}
		}
	}
	return ""
}

// personOpened is a pageLoad a person sees: not a program that fetches the page,
// a read of its source, or a page the browser loads ahead of time.
func personOpened(r *http.Request) bool {
	return pageLoad(r) && r.Header.Get("Clay-Source") != "1" && r.Header.Get("Sec-Purpose") == "" &&
		(r.Header.Get("Sec-Fetch-Dest") == "document" || strings.Contains(r.Header.Get("Accept"), "text/html"))
}

type aliasHostKey struct{}

// WithAliasHost serves r as if this root's public host were alias: an installed
// app's own word address, answered by the folder's one writer.
func WithAliasHost(r *http.Request, alias string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), aliasHostKey{}, strings.ToLower(alias)))
}

func aliasHost(r *http.Request) string {
	alias, _ := r.Context().Value(aliasHostKey{}).(string)
	return alias
}

// policy is this root's gate: by name when it is a served folder, else by port.
func (s *rootServer) policy(r *http.Request) originPolicy {
	if alias := aliasHost(r); alias != "" && s.publicHost != "" {
		return namePolicy(alias)
	}
	if s.publicHost != "" {
		return namePolicy(s.publicHost)
	}
	return portPolicy(localPort(r))
}

func (s *rootServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", s.framePolicy)
	urlPath, marked, ok := gateFor(w, r, s.policy(r), s.fromService(r))
	if !ok {
		return
	}
	if marked && s.wireMux != nil && (urlPath == "/wire/subscribe" || urlPath == "/wire/send" || strings.HasPrefix(urlPath, "/wire/runs/")) {
		s.wireMux.ServeHTTP(w, r)
		return
	}
	if pages := streamedPages(r, urlPath); len(pages) > 0 {
		defer s.control.showPages(pages)()
	}
	if s.service.active() != nil {
		if r.Method == http.MethodPost && relayAddress(urlPath) && s.relayTargetBlocked(r) {
			relayError(w, r, http.StatusForbidden, wire.RelayBlockedText)
			return
		}
		if forward, name := s.forwardsToService(r, urlPath, marked); forward && s.forwardToService(w, r, name) {
			return
		}
	}
	// The root opens the workspace, as Local's does: only a top-level page load
	// of "/" (not HEAD, a framed document's link, an <img>), and only when the
	// workspace can open; otherwise the listing answers.
	if urlPath == "/" && !marked && s.workspaceEntry != nil && pageLoad(r) {
		if entry := s.workspaceEntry(s.id); entry != "" {
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, entry, http.StatusFound)
			return
		}
	}
	// Express matches its routes against the still-encoded path, so a `%2F`
	// inside a segment does not split it here either.
	rawPath := r.URL.EscapedPath()
	favicon, isFavicon := faviconFiles[strings.TrimSuffix(rawPath, "/")]
	_, isTemplate := templateFilename(rawPath)
	getOrHead := r.Method == http.MethodGet || r.Method == http.MethodHead
	versionsTail, hasVersionsTail := routeTail(urlPath, "/versions/")
	versionTail, hasVersionTail := routeTail(urlPath, "/version/")
	restoreTail, hasRestoreTail := routeTail(urlPath, "/restore/")
	dataLossTail, hasDataLossTail := routeTail(urlPath, "/data-loss/")
	saveToken, hasSaveToken := singleSegmentTail(urlPath, "/save/")
	uploadToken, hasUploadToken := singleSegmentTail(urlPath, "/upload/")
	unsavedToken, hasUnsavedToken := singleSegmentTail(urlPath, "/unsaved/")
	metaToken, hasMetaToken := singleSegmentTail(urlPath, "/meta/")
	pageStateToken, hasPageStateToken := singleSegmentTail(urlPath, "/blockeditor-state/")
	installAppToken, hasInstallAppToken := singleSegmentTail(urlPath, "/install-app/")
	openAppToken, hasOpenAppToken := singleSegmentTail(urlPath, "/open-app/")
	openToken, hasOpenToken := singleSegmentTail(urlPath, "/open/")
	pageCallToken, hasPageCallToken := singleSegmentTail(urlPath, "/page-call/")
	agentSendToken, hasAgentSendToken := singleSegmentTail(urlPath, "/agent-send/")
	pageEventsToken, hasPageEventsToken := singleSegmentTail(urlPath, "/page-events/")
	serviceCallToken, hasServiceCallToken := singleSegmentTail(urlPath, "/service-call/")
	serviceEventsToken, hasServiceEventsToken := singleSegmentTail(urlPath, "/service-events/")
	docActionBase, docActionToken, hasDocAction := matchDocumentActionPath(urlPath)
	// Express matches its routes non-strictly, so `/upload` answers `/upload/` too.
	systemPath := strings.TrimSuffix(urlPath, "/")
	apiName := apiDocumentName(urlPath)
	// The plain-URL data pair is the one lane that is not under `/_/`: Local
	// answers `<name>.html?data=` and `/` as index.html.
	plainQuery := readDataQuery(r.RequestURI)
	plainName, plainDocument := plainDataName(urlPath)
	var err error
	switch {
	case marked && getOrHead && urlPath == "/data-loss":
		err = s.serveDataLossGet(w, r, "")
	case marked && getOrHead && hasDataLossTail:
		err = s.serveDataLossGet(w, r, dataLossTail)
	case marked && r.Method == http.MethodPost && (urlPath == "/unsaved" || hasUnsavedToken) && s.publicHost != "":
		err = s.serveUnsavedReport(w, r, unsavedToken)
	case marked && r.Method == http.MethodPost && urlPath == "/data-loss":
		err = s.serveDataLossPost(w, r, "")
	case marked && r.Method == http.MethodPost && hasDataLossTail:
		err = s.serveDataLossPost(w, r, dataLossTail)
	case marked && getOrHead && hasVersionsTail:
		err = s.serveVersions(w, r, versionsTail)
	case marked && getOrHead && hasVersionTail:
		err = s.serveVersion(w, r, versionTail)
	case marked && r.Method == http.MethodPost && hasRestoreTail:
		err = s.serveRestore(w, r, restoreTail)
	case marked && r.Method == http.MethodPost && apiName != "":
		err = s.serveAPIWrite(w, r, apiName)
	case marked && r.Method == http.MethodPost && systemPath == "/api":
		err = s.serveAPIWrite(w, r, "index.html")
	case marked && getOrHead && apiName != "":
		err = s.serveAPIGet(w, r, apiName)
	case marked && getOrHead && systemPath == "/api":
		err = s.serveAPIGet(w, r, "index.html")
	case marked && r.Method == http.MethodPost && (systemPath == "/upload" || hasUploadToken):
		err = s.serveUpload(w, r, uploadToken)
	case marked && r.Method == http.MethodPost && (systemPath == "/install-app" || hasInstallAppToken):
		err = s.serveAppAction(w, r, true, installAppToken)
	case marked && r.Method == http.MethodPost && (systemPath == "/open-app" || hasOpenAppToken):
		err = s.serveAppAction(w, r, false, openAppToken)
	case marked && r.Method == http.MethodPost && hasOpenToken:
		err = s.serveOpenPath(w, r, openToken)
	case marked && r.Method == http.MethodPost && hasServiceCallToken:
		err = s.serveServiceCall(w, r, serviceCallToken)
	case marked && r.Method == http.MethodGet && hasServiceEventsToken:
		err = s.serveServiceEvents(w, r, serviceEventsToken)
	case marked && r.Method == http.MethodPost && hasPageCallToken:
		err = s.servePageCall(w, r, pageCallToken)
	case marked && r.Method == http.MethodPost && hasAgentSendToken:
		err = s.serveAgentSend(w, r, agentSendToken)
	case marked && r.Method == http.MethodGet && hasPageEventsToken:
		err = s.servePageEvents(w, r, pageEventsToken)
	case marked && r.Method == http.MethodPost && hasDocAction:
		if docActionBase == newDocumentSegment {
			err = s.serveNewDocument(w, r, docActionToken)
		} else {
			err = s.serveDocumentAction(w, r, docActionToken)
		}
	case marked && getOrHead && strings.HasPrefix(rawPath, theirsPrefix) && len(rawPath) > len(theirsPrefix):
		err = s.serveTheirs(w, r)
	case marked && getOrHead && strings.HasPrefix(rawPath, "/_/uploads/") && len(rawPath) > len("/_/uploads/"):
		err = s.serveUploadFile(w, r)
	case marked && getOrHead && (urlPath == "/meta" || hasMetaToken):
		err = s.serveMeta(w, r, metaToken)
	case marked && getOrHead && (urlPath == "/blockeditor-state" || hasPageStateToken):
		err = s.servePageState(w, r, pageStateToken)
	case marked && getOrHead && urlPath == preSpecSyncWorkerPath:
		err = serveWorkerScript(w, s.syncWorker)
	case marked && getOrHead && urlPath == syncDataWorkerPath:
		err = serveWorkerScript(w, s.syncDataWorker)
	case getOrHead && (urlPath == "/sync" || urlPath == "/live-sync/stream"):
		err = s.serveLiveStream(w, r)
	case r.Method == http.MethodPost && relayAddress(urlPath) && bareAllowed(urlPath, marked):
		err = s.serveRelay(w, r, urlPath)
	case r.Method == http.MethodPost && urlPath == "/save" && bareAllowed(urlPath, marked):
		err = s.serveSave(w, r, "")
	case marked && r.Method == http.MethodPost && hasSaveToken:
		err = s.serveSave(w, r, saveToken)
	case getOrHead && isFavicon:
		err = s.serveFavicon(w, r, favicon)
	case getOrHead && isTemplate:
		err = s.serveTemplate(w, r, rawPath)
	case marked && getOrHead && strings.HasPrefix(rawPath, "/_/clayjs/"):
		err = s.serveRuntimeAsset(w, r)
	case marked && getOrHead && downloadpage.Handles(rawPath):
		downloadpage.ServeHTTP(w, r)
	case marked && getOrHead && strings.HasPrefix(rawPath, htmlfileapps.AppScriptPrefix):
		htmlfileapps.ServeCachedScript(w, r, s.internalDir)
	case getOrHead && tailwindRoutePattern.MatchString(rawPath):
		err = s.serveTailwind(w, r, rawPath)
	case r.Method == http.MethodPost && !marked && plainQuery.present && plainDocument:
		err = s.servePlainAPIWrite(w, r, plainName)
	case getOrHead && !marked && plainQuery.present && plainDocument:
		err = s.servePlainDataGet(w, r, plainName)
	default:
		err = s.serve(w, r, marked)
	}
	if err != nil {
		serveError(w, r, err)
	}
}

// serve is Local's static catch-all: the folder listing at `/` and below, the
// SPA-aware document route, and every other file through send.
func (s *rootServer) serve(w http.ResponseWriter, r *http.Request, marked bool) error {
	// A request that arrived under the reserved `/_/` marker and reached the
	// catch-all was not consumed by any system route, so its stripped path must
	// not be served as a document.
	if marked {
		sendText(w, r, http.StatusNotFound, "File not found")
		return nil
	}

	urlPath, err := decodeOnce(r.URL.EscapedPath())
	if err != nil {
		return err
	}
	if urlPath == "/" {
		if aliasHost(r) != "" {
			return accessDeniedError()
		}
		return s.serveDirListing(w, r, s.baseDir, s.baseDir)
	}
	if urlPath == "" || urlPath[0] != '/' {
		return invalidPathError()
	}

	requestedPath := urlPath[1:]
	match := htmlRoutePattern.FindStringSubmatch(requestedPath)
	target := requestedPath
	if match != nil {
		target = match[1]
	}
	if _, err := validateSegments(target); err != nil {
		return err
	}
	realPath, err := resolveReadPath(s.registry, target)
	if err != nil {
		var missing *PathError
		if errors.As(err, &missing) && missing.Status == http.StatusNotFound && pageLoad(r) {
			if renamed := s.renamedPage(target); renamed != "" {
				to := url.URL{Path: "/" + renamed + match[2], RawQuery: r.URL.RawQuery}
				http.Redirect(w, r, to.String(), http.StatusFound)
				return nil
			}
		}
		return err
	}
	info, err := os.Stat(realPath)
	if err != nil {
		return err
	}
	if info.IsDir() {
		// An .html segment names a document, never a folder.
		if match != nil {
			return fileNotFoundError()
		}
		if aliasHost(r) != "" {
			return accessDeniedError()
		}
		return s.serveDirListing(w, r, realPath, s.baseDir)
	}

	// A page type in an uploads folder is a download on every branch, so the
	// decision is made before the page branch is reached rather than beside the
	// header below. Uploads store directly inside `assets-<stem>/`, so only the
	// immediate parent counts, compared without case.
	uploaded := refusedUploadPath(realPath) && inUploadsFolder(realPath)
	// A document nobody vouches for is served with its scripts off at the
	// folder's shared origin, because that origin can read the whole folder
	// and a page on it can change any file there. An installed app's word
	// address is its own isolated origin.
	stranger := aliasHost(r) == "" && s.strangerPage(realPath)
	if stranger {
		w.Header().Set("Content-Security-Policy", "sandbox")
		if personOpened(r) {
			s.reportStranger(realPath, false)
		}
	}
	if match != nil && !uploaded {
		if pageLoad(r) && s.beforePage != nil && r.Header.Get("Clay-Source") != "1" {
			// The app keys a document on the path as the system writes it.
			s.beforePage(s.id, realOrSame(realPath))
		}
		err := s.serveHtml(w, r, realPath, match[1])
		// A page a person asked for is a document they opened. Everything else
		// this root answers is the page's own business.
		if err == nil && pageLoad(r) && s.onPageLoad != nil {
			if rel, relErr := filepath.Rel(s.baseDir, realPath); relErr == nil {
				s.onPageLoad(s.id, filepath.ToSlash(rel))
			}
		}
		return err
	}

	// nosniff on everything: the browser takes the type send sets from the
	// extension and never second-guesses it from the bytes.
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if svgPathPattern.MatchString(realPath) || uploaded {
		w.Header().Set("Content-Disposition", "attachment")
	}
	// send types an extensionless file by its bare basename, as if `html` or
	// `svg` were an extension: a file with no extension is bytes, never a page.
	contentType := "application/octet-stream"
	if filepath.Ext(realPath) != "" {
		contentType = mimeTypeFor(realPath)
	}
	sendFile(w, r, realPath, info, contentType)
	return nil
}

// pageExtensions are the types a browser renders as a page that can run
// script: a sandbox header on these is what keeps a stranger's page inert.
var pageExtensions = pagename.With(".htm", ".xhtml", ".xml", ".svg", ".svgz")

// strangerPage reports a file that renders as a page and whose document needs
// the warning. A compressed page (evil.html.gz) is a page with its sidecar on.
func (s *rootServer) strangerPage(realPath string) bool {
	return s.stranger != nil && RendersAsPage(realPath) && s.stranger(realOrSame(realPath), s.linked(realPath))
}

// linked reports a file outside this folder that a link in it leads to.
func (s *rootServer) linked(realPath string) bool {
	return !isContained(s.registry.BaseReal(), realPath)
}

// reportStranger says that a stranger was opened. Nothing is said about a
// linked file: no answer about it can count here.
func (s *rootServer) reportStranger(realPath string, framed bool) {
	if s.onStranger != nil && !s.linked(realPath) {
		s.onStranger(realOrSame(realPath), framed)
	}
}

// RendersAsPage reports a file a browser can run script in on the folder's
// address, compressed or not: the files a served folder sandboxes when nobody
// vouches for them.
func RendersAsPage(name string) bool {
	ext := filepath.Ext(name)
	if lower := strings.ToLower(ext); lower == ".gz" || lower == ".br" {
		ext = filepath.Ext(strings.TrimSuffix(name, ext))
	}
	return pageExtensions[strings.ToLower(ext)]
}

// serveDirListing renders one folder's listing.
func (s *rootServer) serveDirListing(w http.ResponseWriter, r *http.Request, dirPath, baseDir string) error {
	entries, err := readListingEntries(dirPath)
	if err != nil {
		sendText(w, r, http.StatusInternalServerError, "Error reading directory")
		return nil
	}
	displayPath := ""
	if rel, err := filepath.Rel(baseDir, dirPath); err == nil && rel != "." {
		displayPath = filepath.ToSlash(rel)
	}
	sendText(w, r, http.StatusOK, string(renderDirListing(displayPath, entries)))
	return nil
}

// readListingEntries reads a folder the way fs.readdir answers: libuv sorts the
// entries by name with strcmp, so the listing is in name order too.
func readListingEntries(dirPath string) ([]listingEntry, error) {
	raw, err := readDir(dirPath)
	if err != nil {
		return nil, err
	}
	entries := make([]listingEntry, 0, len(raw))
	for _, entry := range raw {
		kind := entry.Type()
		isDir := entry.IsDir()
		if !isDir && !kind.IsRegular() {
			continue
		}
		entries = append(entries, listingEntry{Name: entry.Name(), IsDir: isDir})
	}
	return entries, nil
}

// serveError is Local's error handler: the status from the error, ENOENT and
// ENOTDIR as 404, and one body per status class.
func serveError(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusInternalServerError
	var pathErr *PathError
	switch {
	case errors.As(err, &pathErr) && pathErr.Status != 0:
		status = pathErr.Status
	case errors.Is(err, fs.ErrNotExist), isNotDirError(err):
		status = http.StatusNotFound
	}
	body := "Internal server error"
	switch status {
	case http.StatusNotFound:
		body = "File not found"
	case http.StatusForbidden:
		body = "Access denied"
	case http.StatusBadRequest:
		body = "Bad request"
	}
	sendText(w, r, status, body)
}

// refusedUploadPath is Local's refusedUpload: the types a document folder may
// not hold, because a document stored beside a document and served from the
// same origin is stored XSS. SVG is deliberately accepted and served inert.
func refusedUploadPath(fileName string) bool {
	ext := strings.ToLower(filepath.Ext(fileName))
	if ext == "" || ext == ".svg" || ext == ".svgz" {
		return false
	}
	if uploadRefusedExtensions[ext] {
		return true
	}
	return documentTypePattern.MatchString(mimeLookup(ext[1:]))
}

var uploadRefusedExtensions = pagename.With(".htm", ".shtml", ".xhtml", ".xht",
	".xml", ".xsl", ".xslt", ".mathml", ".mml", ".rss", ".atom", ".rdf",
	".js", ".mjs", ".cjs", ".ecma")

var documentTypePattern = regexp.MustCompile(`^(?:text/html|application/xhtml\+xml|text/xml|application/xml|[a-z0-9.-]+/[a-z0-9.+-]*\+xml|text/mathml|text/javascript|application/javascript|application/x-javascript|application/ecmascript|text/ecmascript)$`)

// inUploadsFolder is Local's inUploadsFolder: a file directly inside a
// document's uploads folder, where every upload is stored.
func inUploadsFolder(realPath string) bool {
	return strings.HasPrefix(strings.ToLower(filepath.Base(filepath.Dir(realPath))), "assets-")
}

// mimeExtensionFor is the extension `send` looks up: everything after the last
// `.`, `/` or `\` of the whole path, lowercased.
func mimeExtensionFor(path string) string {
	if at := strings.LastIndexAny(path, `./\`); at >= 0 {
		return strings.ToLower(path[at+1:])
	}
	return strings.ToLower(path)
}

func mimeLookup(path string) string {
	if value, ok := mimeTypes[mimeExtensionFor(path)]; ok {
		return value
	}
	return mimeDefaultType
}

// mimeCharset is send's charset rule: text types and JavaScript or JSON are
// UTF-8, and any other type is served without a charset.
func mimeCharset(mediaType string) string {
	if strings.HasPrefix(mediaType, "text/") ||
		strings.HasPrefix(mediaType, "application/javascript") ||
		strings.HasPrefix(mediaType, "application/json") {
		return "UTF-8"
	}
	return ""
}

// mimeTypeFor is what send sets for a file it serves: the type its extension
// names, with the charset send appends to that type.
func mimeTypeFor(path string) string {
	mediaType := mimeLookup(path)
	if charset := mimeCharset(mediaType); charset != "" {
		return mediaType + "; charset=" + charset
	}
	return mediaType
}
