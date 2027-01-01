package served

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/panphora/htmlclay/internal/pagename"
)

// canonicalKey carries the canonical path Go resolved for a forwarded data API
// request to the proxy's rewrite.
type canonicalKey struct{}

// framedPathKey carries a framed document load's public path from the proxy's
// rewrite to its answer, whose own request names the service's /v1/route path.
type framedPathKey struct{}

// framedURLKey carries the same load's public address, for the hooks that
// judge a document by where it is served.
type framedURLKey struct{}

// framedAnswer gives the service's answer for a document the workspace frames
// what Go's own route gives the same file: the downloaded-page sandbox or an
// installed app's network limit in header, and, when withToken, pinned outside
// scripts and the save token in body. It returns the body to send.
type framedAnswer func(ctx context.Context, rel, documentURL string, header http.Header, body []byte, withToken bool) []byte

// newServiceProxy forwards a room-owning public request to the service's
// /v1/route/* (protocol v1). Every client header named X-Trial-* and the
// client's Authorization are dropped; Go sets the bearer, both epochs, the
// root, the public origin and host, an installed app's word address when the
// request came through one, and for a data API request the canonical path it
// resolved. Answers stream with immediate flushes, and the upstream
// request ends with the client's.
//
// A document load carrying workspace-frame may be framed by the dashboard and by
// nothing else, and frame decides what else its answer carries.
func newServiceProxy(link *serviceLink, rootID, dashboard string, frame framedAnswer) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			peer := link.currentPeer()
			target, _ := url.Parse(peer.URL)
			for name := range pr.Out.Header {
				if strings.HasPrefix(http.CanonicalHeaderKey(name), "X-Trial-") {
					pr.Out.Header.Del(name)
				}
			}
			pr.Out.Header.Del("Authorization")
			pr.Out.URL.Scheme = target.Scheme
			pr.Out.URL.Host = target.Host
			pr.Out.URL.Path = "/v1/route" + pr.In.URL.Path
			pr.Out.URL.RawPath = ""
			if pr.In.URL.RawPath != "" {
				pr.Out.URL.RawPath = "/v1/route" + pr.In.URL.RawPath
			}
			pr.Out.Host = target.Host
			pr.Out.Header.Set("Authorization", controlScheme+peer.Secret)
			pr.Out.Header.Set("X-Trial-Epoch", link.selfEpoch)
			pr.Out.Header.Set("X-Trial-Peer-Epoch", peer.Epoch)
			pr.Out.Header.Set("X-Trial-Root", rootID)
			pr.Out.Header.Set("X-Trial-Public-Origin", "http://"+pr.In.Host)
			pr.Out.Header.Set("X-Trial-Public-Host", pr.In.Host)
			// An installed app's word address answers for this folder only after
			// AppLens and the alias's own gate passed; the service accepts that
			// one host and origin for this request instead of the folder's.
			if alias := aliasHost(pr.In); alias != "" {
				pr.Out.Header.Set("X-Trial-Alias-Host", alias)
			}
			if canonical, ok := pr.In.Context().Value(canonicalKey{}).(string); ok {
				pr.Out.Header.Set("X-Trial-Canonical", canonical)
			}
			// A framed answer carries a save token, so the service answers it in
			// full every time: a 304 would bring back a token the host no longer
			// knows.
			if dashboard != "" && workspaceFramed(pr.In) {
				pr.Out.Header.Del("If-None-Match")
				pr.Out.Header.Del("If-Modified-Since")
				ctx := context.WithValue(pr.Out.Context(), framedPathKey{}, pr.In.URL.EscapedPath())
				ctx = context.WithValue(ctx, framedURLKey{}, "http://"+pr.In.Host+pr.In.URL.RequestURI())
				pr.Out = pr.Out.WithContext(ctx)
			}
		},
		FlushInterval: -1,
		ModifyResponse: func(res *http.Response) error {
			sent, _ := res.Request.Context().Value(sentCookiesKey{}).([]string)
			dropRepeatedCookies(res.Header, sent)
			if dashboard != "" && workspaceFramed(res.Request) {
				res.Header.Del("X-Frame-Options")
				res.Header.Set("Content-Security-Policy", "frame-ancestors "+dashboard)
				res.Header.Del("ETag")
				res.Header.Del("Last-Modified")
				res.Header.Set("Cache-Control", "no-store")
				// Only the dashboard's cross-origin iframe (Sec-Fetch-Dest: iframe)
				// receives the document's save token; a sibling page's fetch() or
				// same-origin iframe never does. Chromium calls the dashboard's
				// load same-site and Safari cross-site; any other site's frame is
				// refused by the frame-ancestors above, so its script never reads
				// the token. Every load gets the file's sandbox or network limit.
				publicPath, _ := res.Request.Context().Value(framedPathKey{}).(string)
				documentURL, _ := res.Request.Context().Value(framedURLKey{}).(string)
				if frame != nil && res.StatusCode == http.StatusOK && publicPath != "" &&
					strings.HasPrefix(strings.ToLower(res.Header.Get("Content-Type")), "text/html") {
					withToken := res.Request.Header.Get("Clay-Source") != "1" &&
						res.Request.Header.Get("Sec-Fetch-Dest") == "iframe" &&
						slices.Contains([]string{"same-site", "cross-site"}, res.Request.Header.Get("Sec-Fetch-Site"))
					raw, err := io.ReadAll(res.Body)
					_ = res.Body.Close()
					if err != nil {
						return err
					}
					out := frame(res.Request.Context(), resolveResourceFromHref(publicPath), documentURL, res.Header, raw, withToken)
					res.Body = io.NopCloser(bytes.NewReader(out))
					res.ContentLength = int64(len(out))
					res.Header.Set("Content-Length", strconv.Itoa(len(out)))
				}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			writeServiceUnavailable(w, r, "service-unavailable")
		},
	}
}

// sentCookiesKey carries the Set-Cookie values Go's gate already put on the
// public answer. Local's app sets the same session cookies on the forwarded
// request, and a tab must receive each once, as Local sends it.
type sentCookiesKey struct{}

// dropRepeatedCookies removes from the service's answer every Set-Cookie value
// the public answer already carries, keeping any other cookie the app sets.
func dropRepeatedCookies(header http.Header, sent []string) {
	values := header.Values("Set-Cookie")
	if len(sent) == 0 || len(values) == 0 {
		return
	}
	already := make(map[string]bool, len(sent))
	for _, value := range sent {
		already[value] = true
	}
	header.Del("Set-Cookie")
	for _, value := range values {
		if !already[value] {
			header.Add("Set-Cookie", value)
		}
	}
}

// writeServiceUnavailable is the recoverable 503 a forwarded route answers when
// the service cannot answer it.
func writeServiceUnavailable(w http.ResponseWriter, r *http.Request, reason string) {
	refusal := retryableRefusal(reason)
	_ = writeRefusal(w, r, &refusal)
}

// forwardsToService says whether a public request belongs to a room, and for a
// data API request names the document it reads or writes.
func (s *rootServer) forwardsToService(r *http.Request, urlPath string, marked bool) (bool, string) {
	getOrHead := r.Method == http.MethodGet || r.Method == http.MethodHead
	post := r.Method == http.MethodPost
	systemPath := strings.TrimSuffix(urlPath, "/")
	switch {
	case getOrHead && (urlPath == "/sync" || urlPath == "/live-sync/stream"):
		return true, ""
	case getOrHead && !marked && aliasHost(r) == "" && workspaceFramed(r) && framedDocument.MatchString(urlPath):
		return true, ""
	case post && relayAddress(urlPath) && bareAllowed(urlPath, marked):
		return true, ""
	case marked && (getOrHead || post) && systemPath == "/sync/data":
		return true, ""
	case marked && post && systemPath == "/presence":
		return true, ""
	case marked && (getOrHead || post) && systemPath == "/sync/room":
		return true, ""
	}
	if !getOrHead && !post {
		return false, ""
	}
	if marked {
		if name := apiDocumentName(urlPath); name != "" {
			return true, name
		}
		if systemPath == "/api" {
			return true, "index.html"
		}
		return false, ""
	}
	if readDataQuery(r.RequestURI).present {
		if name, ok := plainDataName(urlPath); ok {
			return true, name
		}
	}
	return false, ""
}

// framedDocument is a path that names a document, as Local's catch-all route
// matches one (an .html or .htmlclay segment, then anything).
var framedDocument = regexp.MustCompile(`(?i)^/.*?[^/]\.` + pagename.Pattern + `(?:/.*)?$`)

// workspaceFramed reports a document load the workspace made for its frame:
// Local's own code in the service checks the id and adds the workspace bridge.
func workspaceFramed(r *http.Request) bool {
	return r.URL.Query().Has("workspace-frame")
}

// forwardToService answers a room-owning request through the service. A data
// API request is forwarded only when its document has a live page store;
// otherwise it stays on the native route (answered false).
func (s *rootServer) forwardToService(w http.ResponseWriter, r *http.Request, name string) bool {
	svc := s.service.active()
	if svc == nil {
		return false
	}
	var filePath string
	if name != "" {
		if r.Method == http.MethodPost && !s.authorizeAPIWrite(w, r, name) {
			return true
		}
		var err error
		filePath, err = s.commit.resolveWrite(name)
		if err != nil {
			return false
		}
		store, err := s.composedHasPageStore(name, filePath)
		if err != nil || !store {
			return false
		}
		if r.Method == http.MethodPost && svc.barred(filePath) {
			writeServiceUnavailable(w, r, "unconfirmed")
			return true
		}
		r = r.WithContext(context.WithValue(r.Context(), canonicalKey{}, filePath))
	}
	if svc.currentPeer().URL == "" {
		writeServiceUnavailable(w, r, "service-unavailable")
		return true
	}
	sent := append([]string(nil), w.Header().Values("Set-Cookie")...)
	r = r.WithContext(context.WithValue(r.Context(), sentCookiesKey{}, sent))
	if r.Method == http.MethodPost && filePath != "" {
		rec := &proxyStatusWriter{ResponseWriter: w, status: http.StatusOK}
		s.serviceProxy.ServeHTTP(rec, r)
		if rec.status >= 200 && rec.status < 300 {
			if data, err := os.ReadFile(filePath); err == nil {
				if admittedAsPage(r) {
					if s.wirePolicy != nil {
						s.wirePolicy.NoteDocumentSaved(realOrSame(filePath), data)
					}
				} else if s.onExternalWrite != nil {
					s.onExternalWrite(realOrSame(filePath), data)
				}
			}
		}
		return true
	}
	if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		keepStreamOpen(w)
	}
	s.serviceProxy.ServeHTTP(w, r)
	return true
}

// keepStreamOpen lifts the listener's whole-request deadlines from an event stream
// the service answers, as the native stream handlers do. Left in place, the host's
// 60-second WriteTimeout cut every proxied /_/sync stream and the dashboard's at the
// service's third keepalive (75 s), and each cut made every tab on the origin reconnect.
func keepStreamOpen(w http.ResponseWriter) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
}

type proxyStatusWriter struct {
	http.ResponseWriter
	status int
}

func (w *proxyStatusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *proxyStatusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// composedHasPageStore reads one document under its lock and tests its composed
// form, the document Local's hasPageStore is given.
func (s *rootServer) composedHasPageStore(name, filePath string) (bool, error) {
	unlock := s.commit.locks.lock(filePath)
	defer unlock()
	state, err := readFile(filePath)
	if err != nil || state == nil || !utf8.Valid(state.Bytes) {
		return false, err
	}
	logical, err := logicalDocument(s.baseDir, name, string(state.Bytes))
	if err != nil {
		return false, err
	}
	return hasPageStore(logical), nil
}
