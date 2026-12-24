package served

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/panphora/htmlclay/internal/downloadpage"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/wire"
)

// AppLensOptions configures the single-app allow-list lens mounted in front of
// a served folder's handler for an installed app's permanent word address.
type AppLensOptions struct {
	// FolderHost is the served folder's own host ("<name>.htmlclay.localhost:<port>").
	FolderHost string
	// AliasHost is this app's permanent word host ("htmlclay-<word>.localhost:<port>").
	AliasHost string
	// AppRel is the app's slash-separated path relative to the served folder root.
	AppRel string
	// SiblingAssets allows read-only non-page assets under the served folder
	// (true for OwnerYours, false for OwnerElsewhere).
	SiblingAssets bool
	// RedirectFor optionally returns the full redirect URL for another HTML file
	// in the served folder (for instance when that neighbour is itself an
	// installed app with its own word address). Empty falls back to FolderHost.
	RedirectFor func(rel string) string
}

var lensMarkupExtensions = map[string]bool{
	".html": true, ".htm": true, ".shtml": true, ".xhtml": true, ".xht": true, ".htmlclay": true,
	".xml": true, ".xsl": true, ".xslt": true, ".mathml": true, ".mml": true, ".rss": true,
	".atom": true, ".rdf": true,
}

func cleanLensRel(rel string) string {
	s := strings.ReplaceAll(rel, `\`, "/")
	cleaned := strings.TrimPrefix(path.Clean("/"+s), "/")
	if cleaned == "." {
		return ""
	}
	return cleaned
}

func activeMarkupPath(rel string) bool {
	ext := strings.ToLower(filepath.Ext(rel))
	if ext == ".gz" || ext == ".br" {
		ext = strings.ToLower(filepath.Ext(strings.TrimSuffix(rel, ext)))
	}
	return lensMarkupExtensions[ext]
}

// AppLens wraps a served folder's root handler so an installed app inside the
// folder answers at its own word address (one writer, one lock, shared version
// history and live sync) while isolating its origin to AppRel alone.
func AppLens(root http.Handler, opts AppLensOptions) http.Handler {
	appRel := cleanLensRel(opts.AppRel)
	policy := namePolicy(opts.AliasHost)
	baseDir := ""
	var rootSrv *rootServer
	if rs, ok := root.(*rootServer); ok {
		rootSrv = rs
		baseDir = rs.baseDir
	}

	sameAppRel := func(rel string) bool {
		return sameDocRel(baseDir, rel, appRel)
	}

	sameAppToken := func(tok string) bool {
		if tok == "" || rootSrv == nil {
			return false
		}
		return rootSrv.tokenMatchesRel(tok, appRel)
	}

	relExists := func(rel string) bool {
		if baseDir == "" || rel == "" {
			return false
		}
		info, err := os.Stat(filepath.Join(baseDir, filepath.FromSlash(rel)))
		return err == nil && !info.IsDir()
	}

	eligibleSelfRedirect := func(r *http.Request) bool {
		if !pageLoad(r) {
			return false
		}
		switch r.Header.Get("Sec-Fetch-Site") {
		case "", "none", "same-origin":
			return true
		default:
			return false
		}
	}

	sameAppHref := func(href string) bool {
		if href == "" || appRel == "" {
			return false
		}
		if parsed, err := url.Parse(href); err == nil && parsed.IsAbs() {
			if !strings.EqualFold(parsed.Host, opts.AliasHost) {
				return false
			}
		}
		return sameAppRel(cleanLensRel(resolveResourceFromHref(href)))
	}

	sameAppHrefForToken := func(tok, href string) bool {
		if sameAppHref(href) {
			return true
		}
		if tok == "" || rootSrv == nil || href == "" {
			return false
		}
		if parsed, err := url.Parse(href); err == nil && parsed.IsAbs() {
			if !strings.EqualFold(parsed.Host, opts.AliasHost) {
				return false
			}
		}
		return rootSrv.tokenMatchesPrevRel(tok, cleanLensRel(resolveResourceFromHref(href)))
	}

	sameAppRequestHrefs := func(r *http.Request, tok string) bool {
		for _, hdr := range []string{r.Header.Get("Document-URL"), r.Header.Get("Page-URL")} {
			hdr = strings.TrimSpace(hdr)
			if hdr == "" {
				continue
			}
			if !sameAppHrefForToken(tok, hdr) {
				return false
			}
		}
		return true
	}

	redirectSelf := func(w http.ResponseWriter, r *http.Request) {
		if opts.AliasHost == "" || appRel == "" {
			sendText(w, r, http.StatusForbidden, "Access denied")
			return
		}
		target := "http://" + opts.AliasHost + "/" + appRel
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, target, http.StatusFound)
	}

	redirectOther := func(w http.ResponseWriter, r *http.Request, rel string) {
		target := ""
		if opts.RedirectFor != nil && rel != "" {
			target = opts.RedirectFor(rel)
		}
		if target == "" {
			if opts.FolderHost == "" {
				sendText(w, r, http.StatusForbidden, "Access denied")
				return
			}
			if rel == "" {
				target = "http://" + opts.FolderHost + "/"
			} else {
				target = "http://" + opts.FolderHost + "/" + rel
			}
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, target, http.StatusFound)
	}

	refuse := func(w http.ResponseWriter, r *http.Request) {
		sendText(w, r, http.StatusForbidden, "Access denied")
	}

	forward := func(w http.ResponseWriter, r *http.Request) {
		root.ServeHTTP(w, WithAliasHost(r, opts.AliasHost))
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !policy.hostAllowed(r.Host) {
			sendText(w, r, http.StatusForbidden, "Invalid Host header")
			return
		}
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			if !originAllowed(w, r, policy) {
				return
			}
		}

		rawPath := r.URL.EscapedPath()
		if rawPath == "" {
			rawPath = r.URL.Path
		}
		getOrHead := r.Method == http.MethodGet || r.Method == http.MethodHead
		post := r.Method == http.MethodPost
		marked := strings.HasPrefix(r.URL.Path, "/_/")

		if marked {
			urlPath := stripSystemRouteMarker(r.URL.Path)
			if !systemRoutes[systemRouteSegment(urlPath)] {
				sendText(w, r, http.StatusNotFound, "File not found")
				return
			}
			if !sameOriginFetch(r) {
				refuseOrigin(w, r)
				return
			}
			if isWriteMethod(r.Method) && isPageOnlyWriteRoute(urlPath, true) && !admittedAsPage(r) {
				refuseOrigin(w, r)
				return
			}
			systemPath := strings.TrimSuffix(urlPath, "/")
			versionsTail, hasVersions := routeTail(urlPath, "/versions/")
			versionTail, hasVersion := routeTail(urlPath, "/version/")
			restoreTail, hasRestore := routeTail(urlPath, "/restore/")
			dataLossTail, hasDataLossTail := routeTail(urlPath, "/data-loss/")
			saveToken, hasSaveToken := singleSegmentTail(urlPath, "/save/")
			uploadToken, hasUploadToken := singleSegmentTail(urlPath, "/upload/")
			unsavedToken, hasUnsavedToken := singleSegmentTail(urlPath, "/unsaved/")
			metaToken, hasMetaToken := singleSegmentTail(urlPath, "/meta/")
			pageStateToken, hasPageStateToken := singleSegmentTail(urlPath, "/blockeditor-state/")
			installAppToken, hasInstallAppToken := singleSegmentTail(urlPath, "/install-app/")
			openAppToken, hasOpenAppToken := singleSegmentTail(urlPath, "/open-app/")
			openPathToken, hasOpenPathToken := singleSegmentTail(urlPath, "/open/")
			_, docActionToken, hasDocAction := matchDocumentActionPath(urlPath)
			apiName := apiDocumentName(urlPath)

			switch {
			case urlPath == "/wire/subscribe" || urlPath == "/wire/send":
				if !sameAppHref(wire.PageURL(r)) {
					refuse(w, r)
					return
				}
				forward(w, r)
			case strings.HasPrefix(urlPath, "/wire/runs/"):
				forward(w, r)
			case getOrHead && urlPath == "/data-loss":
				if qFile := r.URL.Query().Get("file"); qFile != "" {
					if !sameAppHref(qFile) {
						refuse(w, r)
						return
					}
				} else if !sameAppHref(documentURLHeader(r)) {
					refuse(w, r)
					return
				}
				forward(w, r)
			case getOrHead && hasDataLossTail:
				if !sameAppToken(dataLossTail) {
					refuse(w, r)
					return
				}
				if qFile := r.URL.Query().Get("file"); qFile != "" && !sameAppHrefForToken(dataLossTail, qFile) {
					refuse(w, r)
					return
				}
				if !sameAppRequestHrefs(r, dataLossTail) {
					refuse(w, r)
					return
				}
				forward(w, r)
			case post && (urlPath == "/data-loss" || hasDataLossTail):
				if hasDataLossTail && sameAppToken(dataLossTail) {
					if !allowTokenizedDataLossPost(r, func(h string) bool { return sameAppHrefForToken(dataLossTail, h) }) || !sameAppRequestHrefs(r, dataLossTail) {
						refuse(w, r)
						return
					}
					forward(w, r)
					return
				}
				if !allowDataLossPost(r, sameAppHref) {
					refuse(w, r)
					return
				}
				forward(w, r)
			case post && (urlPath == "/unsaved" || hasUnsavedToken):
				if hasUnsavedToken {
					if !sameAppToken(unsavedToken) || !sameAppRequestHrefs(r, unsavedToken) {
						refuse(w, r)
						return
					}
				} else if !sameAppHref(documentURLHeader(r)) {
					refuse(w, r)
					return
				}
				forward(w, r)
			case getOrHead && hasVersions:
				m := docTailPattern.FindStringSubmatch(versionsTail)
				if m == nil || !sameAppRel(cleanLensRel(m[1])) {
					refuse(w, r)
					return
				}
				forward(w, r)
			case getOrHead && hasVersion:
				m := docVersionPattern.FindStringSubmatch(versionTail)
				if m == nil || !sameAppRel(cleanLensRel(m[1])) {
					refuse(w, r)
					return
				}
				forward(w, r)
			case post && hasRestore:
				if cut := strings.IndexByte(restoreTail, '/'); cut > 0 && !strings.Contains(restoreTail[cut+1:], "/") && sameAppToken(restoreTail[:cut]) {
					if !sameAppRequestHrefs(r, restoreTail[:cut]) {
						refuse(w, r)
						return
					}
					forward(w, r)
					return
				}
				m := docVersionPattern.FindStringSubmatch(restoreTail)
				if m == nil || !sameAppRel(cleanLensRel(m[1])) {
					refuse(w, r)
					return
				}
				forward(w, r)
			case (getOrHead || post) && apiName != "":
				if !sameAppRel(cleanLensRel(apiName)) {
					refuse(w, r)
					return
				}
				forward(w, r)
			case (getOrHead || post) && systemPath == "/api":
				if !sameAppRel("index.html") {
					refuse(w, r)
					return
				}
				forward(w, r)
			case post && (systemPath == "/upload" || hasUploadToken):
				if hasUploadToken {
					if !sameAppToken(uploadToken) || !sameAppRequestHrefs(r, uploadToken) {
						refuse(w, r)
						return
					}
				} else if !sameAppHref(documentURLHeader(r)) {
					refuse(w, r)
					return
				}
				forward(w, r)
			case post && (systemPath == "/install-app" || hasInstallAppToken || systemPath == "/open-app" || hasOpenAppToken || hasOpenPathToken || hasDocAction):
				actionTok := installAppToken
				if hasOpenAppToken {
					actionTok = openAppToken
				} else if hasOpenPathToken {
					actionTok = openPathToken
				} else if hasDocAction {
					actionTok = docActionToken
				}
				if actionTok != "" {
					if !sameAppToken(actionTok) || !sameAppRequestHrefs(r, actionTok) {
						refuse(w, r)
						return
					}
				} else if !sameAppHref(documentURLHeader(r)) {
					refuse(w, r)
					return
				}
				forward(w, r)
			case getOrHead && strings.HasPrefix(rawPath, theirsPrefix) && len(rawPath) > len(theirsPrefix):
				decoded, err := decodeOnce(rawPath)
				if err != nil || !sameAppRel(cleanLensRel(strings.TrimPrefix(decoded, theirsPrefix))) {
					refuse(w, r)
					return
				}
				forward(w, r)
			case getOrHead && strings.HasPrefix(rawPath, "/_/uploads/") && len(rawPath) > len("/_/uploads/"):
				if !opts.SiblingAssets {
					ownPrefix := "/_/uploads/" + strictSegment(assetsFolderName(appRel)) + "/"
					if !strings.HasPrefix(rawPath, ownPrefix) {
						refuse(w, r)
						return
					}
				}
				forward(w, r)
			case getOrHead && (urlPath == "/meta" || hasMetaToken):
				if hasMetaToken && !sameAppToken(metaToken) {
					refuse(w, r)
					return
				}
				if !sameAppRequestHrefs(r, metaToken) {
					refuse(w, r)
					return
				}
				forward(w, r)
			case getOrHead && (urlPath == "/blockeditor-state" || hasPageStateToken):
				if hasPageStateToken {
					if !sameAppToken(pageStateToken) || !sameAppRequestHrefs(r, pageStateToken) {
						refuse(w, r)
						return
					}
				} else if !sameAppHref(documentURLHeader(r)) {
					refuse(w, r)
					return
				}
				forward(w, r)
			case getOrHead && (urlPath == preSpecSyncWorkerPath || urlPath == syncDataWorkerPath):
				forward(w, r)
			case getOrHead && (urlPath == "/sync" || urlPath == "/live-sync/stream"):
				if !allowLiveStream(r, true, sameAppHref) {
					refuse(w, r)
					return
				}
				forward(w, r)
			case post && relayAddress(urlPath):
				if !sameAppHref(documentURLHeader(r)) {
					refuse(w, r)
					return
				}
				forward(w, r)
			case (getOrHead || post) && systemPath == "/sync/data":
				if !sameAppHref(documentURLHeader(r)) {
					refuse(w, r)
					return
				}
				forward(w, r)
			case (getOrHead || post) && systemPath == "/sync/room":
				if !sameAppHref(documentURLHeader(r)) {
					refuse(w, r)
					return
				}
				forward(w, r)
			case post && systemPath == "/presence":
				if !sameAppHref(documentURLHeader(r)) {
					refuse(w, r)
					return
				}
				forward(w, r)
			case post && (urlPath == "/save" || hasSaveToken):
				if hasSaveToken {
					if !sameAppToken(saveToken) || !sameAppRequestHrefs(r, saveToken) {
						refuse(w, r)
						return
					}
				} else if !sameAppHref(documentURLHeader(r)) {
					refuse(w, r)
					return
				}
				forward(w, r)
			case getOrHead && (strings.HasPrefix(rawPath, "/_/clayjs/") || strings.HasPrefix(rawPath, htmlfileapps.AppScriptPrefix) || downloadpage.Handles(rawPath)):
				forward(w, r)
			default:
				refuse(w, r)
			}
			return
		}

		// Unmarked system and plain-URL data lanes.
		if post && r.URL.Path == "/save" {
			if !admittedAsPage(r) {
				refuseOrigin(w, r)
				return
			}
			if !sameAppHref(documentURLHeader(r)) {
				refuse(w, r)
				return
			}
			forward(w, r)
			return
		}
		if post && relayAddress(r.URL.Path) {
			if !admittedAsPage(r) {
				refuseOrigin(w, r)
				return
			}
			if !sameAppHref(documentURLHeader(r)) {
				refuse(w, r)
				return
			}
			forward(w, r)
			return
		}
		if getOrHead && (r.URL.Path == "/sync" || r.URL.Path == "/live-sync/stream") {
			if !allowLiveStream(r, false, sameAppHref) {
				refuse(w, r)
				return
			}
			forward(w, r)
			return
		}
		if readDataQuery(r.RequestURI).present {
			if plainName, ok := plainDataName(r.URL.Path); ok && (getOrHead || post) && sameAppRel(cleanLensRel(plainName)) {
				forward(w, r)
				return
			}
			refuse(w, r)
			return
		}
		if !getOrHead {
			refuse(w, r)
			return
		}
		if _, ok := faviconFiles[strings.TrimSuffix(rawPath, "/")]; ok {
			forward(w, r)
			return
		}
		if _, ok := templateFilename(rawPath); ok {
			forward(w, r)
			return
		}
		if m := tailwindRoutePattern.FindStringSubmatch(rawPath); m != nil {
			decoded, err := decodeOnce(m[1])
			if err != nil {
				refuse(w, r)
				return
			}
			clean := cleanLensRel(decoded)
			if !sameAppRel(clean+".html") && !sameAppRel(clean+".htmlclay") {
				refuse(w, r)
				return
			}
			forward(w, r)
			return
		}

		decoded, err := decodeOnce(rawPath)
		if err != nil || decoded == "" || decoded[0] != '/' {
			serveError(w, r, malformedURLError())
			return
		}
		if decoded == "/" {
			if eligibleSelfRedirect(r) {
				redirectSelf(w, r)
				return
			}
			refuse(w, r)
			return
		}

		requested := decoded[1:]
		if match := htmlRoutePattern.FindStringSubmatch(requested); match != nil {
			rel := cleanLensRel(match[1])
			if rel == appRel {
				forward(w, r)
				return
			}
			if sameAppRel(rel) {
				if pageLoad(r) {
					redirectSelf(w, r)
					return
				}
				forward(w, r)
				return
			}
			if pageLoad(r) {
				if relExists(rel) {
					redirectOther(w, r, rel)
					return
				}
				if eligibleSelfRedirect(r) {
					redirectSelf(w, r)
					return
				}
			}
			refuse(w, r)
			return
		}
		if activeMarkupPath(requested) {
			rel := cleanLensRel(requested)
			if pageLoad(r) {
				if relExists(rel) {
					redirectOther(w, r, rel)
					return
				}
				if eligibleSelfRedirect(r) {
					redirectSelf(w, r)
					return
				}
			}
			refuse(w, r)
			return
		}
		if strings.HasSuffix(decoded, "/") || !opts.SiblingAssets {
			refuse(w, r)
			return
		}
		forward(w, r)
	})
}

func allowLiveStream(r *http.Request, marked bool, sameAppHref func(string) bool) bool {
	query := r.URL.Query()
	if raw, hasS := query["s"]; hasS && marked {
		if len(raw) == 0 || len(raw) > maxSharedSubs {
			return false
		}
		for _, val := range raw {
			entry, ok := parseSharedEntry(val)
			if !ok || !hrefIsThisOrigin(r, entry.href) || !sameAppHref(entry.href) {
				return false
			}
		}
		return true
	}
	pageURL := query.Get("document-url")
	if pageURL == "" {
		pageURL = query.Get("page-url")
	}
	return sameAppHref(pageURL)
}

func allowTokenizedDataLossPost(r *http.Request, sameAppHref func(string) bool) bool {
	if qFile := r.URL.Query().Get("file"); qFile != "" && !sameAppHref(qFile) {
		return false
	}
	if hdr := documentURLHeader(r); hdr != "" && !sameAppHref(hdr) {
		return false
	}
	if isJSONContentType(r.Header.Get("Content-Type")) && r.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(r.Body, dataLossBodyLimit+1))
		r.Body = io.NopCloser(bytes.NewReader(raw))
		if err != nil {
			return false
		}
		if len(raw) <= dataLossBodyLimit && len(bytes.TrimSpace(raw)) > 0 {
			var obj map[string]any
			if json.Unmarshal(raw, &obj) == nil {
				if bodyFile, ok := obj["file"].(string); ok && bodyFile != "" && !sameAppHref(bodyFile) {
					return false
				}
			}
		}
	}
	return true
}

func allowDataLossPost(r *http.Request, sameAppHref func(string) bool) bool {
	matched := false
	if qFile := r.URL.Query().Get("file"); qFile != "" {
		if !sameAppHref(qFile) {
			return false
		}
		matched = true
	}
	if hdr := documentURLHeader(r); hdr != "" {
		if !sameAppHref(hdr) {
			return false
		}
		matched = true
	}
	if isJSONContentType(r.Header.Get("Content-Type")) && r.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(r.Body, dataLossBodyLimit+1))
		r.Body = io.NopCloser(bytes.NewReader(raw))
		if err != nil {
			return false
		}
		if len(raw) <= dataLossBodyLimit && len(bytes.TrimSpace(raw)) > 0 {
			var obj map[string]any
			if json.Unmarshal(raw, &obj) == nil {
				if bodyFile, ok := obj["file"].(string); ok && bodyFile != "" {
					if !sameAppHref(bodyFile) {
						return false
					}
					matched = true
				}
			}
		}
	}
	return matched
}
