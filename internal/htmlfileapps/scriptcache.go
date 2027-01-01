package htmlfileapps

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	htmlesc "html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// AppScriptPrefix is where Hyperclay Desktop serves its local copies of classic outside scripts.
const AppScriptPrefix = "/_/appscript/"

const (
	attrClayAuthoredURL = "clay-authored-url"
	attrClayRuntimeURL  = "clay-runtime-url"
	attrClayURLAttr     = "clay-url-attr"
)

// CachedScriptMeta records the original address and content hash of a pinned
// classic outside script stored under <configDir>/apps/scripts/<key>.js.
type CachedScriptMeta struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

type liveScriptProjectionKey struct{}

// WithLiveScriptProjection marks a context as a live-sync frame projection so
// AppScripts rewrites already-cached scripts without making network fetches or
// consuming background drift-check slots while holding document locks.
func WithLiveScriptProjection(ctx context.Context) context.Context {
	return context.WithValue(ctx, liveScriptProjectionKey{}, true)
}

// IsLiveScriptProjection reports whether ctx was tagged by WithLiveScriptProjection.
func IsLiveScriptProjection(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(liveScriptProjectionKey{}).(bool)
	return v
}

// ScriptCacheKey returns the 32-hex storage key for rawURL.
func ScriptCacheKey(rawURL string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(rawURL)))
	return hex.EncodeToString(sum[:16])
}

func validScriptKey(key string) bool {
	if len(key) != 32 {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func scriptsDir(configDir string) string {
	return filepath.Join(Dir(configDir), "scripts")
}

// ReadCachedScript loads a cached classic outside script and its metadata.
func ReadCachedScript(configDir, key string) (body []byte, meta CachedScriptMeta, ok bool) {
	if configDir == "" || !validScriptKey(key) {
		return nil, CachedScriptMeta{}, false
	}
	dir := scriptsDir(configDir)
	rawMeta, err := os.ReadFile(filepath.Join(dir, key+".json"))
	if err != nil || json.Unmarshal(rawMeta, &meta) != nil || meta.URL == "" || meta.SHA256 == "" {
		return nil, CachedScriptMeta{}, false
	}
	body, err = os.ReadFile(filepath.Join(dir, key+".js"))
	if err != nil {
		return nil, CachedScriptMeta{}, false
	}
	sum := sha256.Sum256(body)
	if hex.EncodeToString(sum[:]) != meta.SHA256 {
		return nil, CachedScriptMeta{}, false
	}
	return body, meta, true
}

// WriteCachedScriptOnce stores the first copy of rawURL under key. If a copy is
// already on disk, it returns the existing metadata without overwriting the copy.
func WriteCachedScriptOnce(configDir, key, rawURL string, body []byte) (CachedScriptMeta, error) {
	if configDir == "" || !validScriptKey(key) {
		return CachedScriptMeta{}, errors.New("htmlfileapps: invalid script cache key")
	}
	if _, existing, ok := ReadCachedScript(configDir, key); ok {
		return existing, nil
	}
	dir := scriptsDir(configDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return CachedScriptMeta{}, err
	}
	sum := sha256.Sum256(body)
	meta := CachedScriptMeta{
		URL:    strings.TrimSpace(rawURL),
		SHA256: hex.EncodeToString(sum[:]),
	}
	metaBytes, err := json.Marshal(meta)
	if err != nil {
		return CachedScriptMeta{}, err
	}
	if err := writeAtomicScriptFile(dir, key+".js", body); err != nil {
		return CachedScriptMeta{}, err
	}
	if err := writeAtomicScriptFile(dir, key+".json", metaBytes); err != nil {
		return CachedScriptMeta{}, err
	}
	if _, existing, ok := ReadCachedScript(configDir, key); ok {
		return existing, nil
	}
	return meta, nil
}

func writeAtomicScriptFile(dir, name string, data []byte) error {
	target := filepath.Join(dir, name)
	if _, err := os.Stat(target); err == nil {
		return nil
	}
	tmp, err := os.CreateTemp(dir, "."+name+".*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := os.Stat(target); err == nil {
		_ = os.Remove(tmpName)
		return nil
	}
	if err := os.Rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// ServeCachedScript answers GET or HEAD /_/appscript/<key>.js from configDir.
// It refuses cross-origin and sibling same-site requests so another *.localhost
// origin cannot read or probe cached scripts.
func ServeCachedScript(w http.ResponseWriter, r *http.Request, configDir string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !sameOriginScriptFetch(r) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	name, ok := strings.CutPrefix(r.URL.Path, AppScriptPrefix)
	if !ok {
		writeCachedScriptMiss(w, r)
		return
	}
	key, ok := strings.CutSuffix(name, ".js")
	if !ok || !validScriptKey(key) {
		writeCachedScriptMiss(w, r)
		return
	}
	body, _, found := ReadCachedScript(configDir, key)
	if !found {
		writeCachedScriptMiss(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

func sameOriginScriptFetch(r *http.Request) bool {
	if sites := r.Header.Values("Sec-Fetch-Site"); len(sites) > 0 {
		if len(sites) > 1 || (sites[0] != "same-origin" && sites[0] != "none") {
			return false
		}
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && r.Host != "" {
		if !strings.EqualFold(origin, "http://"+r.Host) && !strings.EqualFold(origin, "https://"+r.Host) {
			return false
		}
	}
	return true
}

func writeCachedScriptMiss(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte("Not Found"))
	}
}

// ProjectOutsideScripts rewrites unpinned classic outside <script src="...">
// tags onto local /_/appscript/<key>.js URLs returned by resolve, leaving
// module scripts, SRI-pinned scripts, and every other byte of doc untouched.
func ProjectOutsideScripts(doc []byte, resolve func(rawURL string) (localPath string, ok bool)) []byte {
	if resolve == nil || !utf8.Valid(doc) || !bytes.Contains(bytes.ToLower(doc), []byte("<script")) {
		return doc
	}
	z := html.NewTokenizer(bytes.NewReader(doc))
	var out bytes.Buffer
	changed := false
	foreignDepth := 0
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			if errors.Is(z.Err(), io.EOF) {
				break
			}
			return doc
		}
		raw := slices.Clone(z.Raw())
		switch tt {
		case html.StartTagToken:
			tok := z.Token()
			if foreignDepth > 0 {
				if tok.Data == "svg" || tok.Data == "math" {
					foreignDepth++
				}
				out.Write(raw)
				continue
			}
			if tok.Data == "svg" || tok.Data == "math" {
				foreignDepth = 1
				out.Write(raw)
				continue
			}
			if tok.Data != "script" || !eligibleClassicOutsideScript(tok) {
				out.Write(raw)
				continue
			}
			origSrc, _ := tokenAttr(tok, "src")
			localPath, ok := resolve(strings.TrimSpace(origSrc))
			if !ok || localPath == "" {
				out.Write(raw)
				continue
			}
			out.WriteString(rebuildScriptStartTag(tok, localPath, origSrc))
			changed = true
		case html.SelfClosingTagToken:
			out.Write(raw)
		case html.EndTagToken:
			tok := z.Token()
			if foreignDepth > 0 && (tok.Data == "svg" || tok.Data == "math") {
				foreignDepth--
			}
			out.Write(raw)
		default:
			out.Write(raw)
		}
	}
	if !changed {
		return doc
	}
	return out.Bytes()
}

// RestoreOutsideScripts turns projected /_/appscript/<key>.js script tags back
// into their authored outside URLs and strips the projection attributes, so the
// saved HTML file on disk never records Hyperclay Desktop's local script route.
func RestoreOutsideScripts(doc []byte, configDir string) []byte {
	if !utf8.Valid(doc) ||
		(!bytes.Contains(doc, []byte(AppScriptPrefix)) && !bytes.Contains(doc, []byte(attrClayAuthoredURL))) {
		return doc
	}
	z := html.NewTokenizer(bytes.NewReader(doc))
	var out bytes.Buffer
	changed := false
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			if errors.Is(z.Err(), io.EOF) {
				break
			}
			return doc
		}
		raw := slices.Clone(z.Raw())
		if tt != html.StartTagToken {
			out.Write(raw)
			continue
		}
		tok := z.Token()
		if tok.Data != "script" {
			out.Write(raw)
			continue
		}
		rewritten, ok := restoreScriptStartTag(tok, configDir)
		if !ok {
			out.Write(raw)
			continue
		}
		out.WriteString(rewritten)
		changed = true
	}
	if !changed {
		return doc
	}
	return out.Bytes()
}

func eligibleClassicOutsideScript(tok html.Token) bool {
	if _, already := tokenAttr(tok, attrClayAuthoredURL); already {
		return false
	}
	if integ, ok := tokenAttr(tok, "integrity"); ok && strings.TrimSpace(integ) != "" {
		return false
	}
	typ, hasType := tokenAttr(tok, "type")
	if hasType && !classicJSMIME(typ) {
		return false
	}
	src, ok := tokenAttr(tok, "src")
	if !ok {
		return false
	}
	return outsideHTTPAddress(src)
}

func classicJSMIME(raw string) bool {
	essence := strings.ToLower(strings.TrimSpace(raw))
	if semi := strings.IndexByte(essence, ';'); semi >= 0 {
		essence = strings.TrimSpace(essence[:semi])
	}
	switch essence {
	case "", "text/javascript", "application/javascript", "javascript",
		"text/ecmascript", "application/ecmascript", "application/x-javascript",
		"application/x-ecmascript", "text/javascript1.0", "text/javascript1.1",
		"text/javascript1.2", "text/javascript1.3", "text/javascript1.4",
		"text/javascript1.5", "text/jscript", "text/livescript":
		return true
	}
	return false
}

func outsideHTTPAddress(raw string) bool {
	s := strings.TrimSpace(raw)
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return false
	}
	return true
}

func tokenAttr(tok html.Token, key string) (string, bool) {
	for _, a := range tok.Attr {
		if a.Namespace == "" && a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}

func rebuildScriptStartTag(tok html.Token, localPath, origSrc string) string {
	var b strings.Builder
	b.WriteString("<script")
	wroteSrc := false
	writeAttr := func(key, val string, forceValue bool) {
		b.WriteByte(' ')
		b.WriteString(key)
		if forceValue || val != "" {
			b.WriteString(`="` + htmlesc.EscapeString(val) + `"`)
		}
	}
	for _, a := range tok.Attr {
		if a.Namespace == "" && (a.Key == attrClayAuthoredURL || a.Key == attrClayRuntimeURL || a.Key == attrClayURLAttr) {
			continue
		}
		if a.Namespace == "" && a.Key == "src" && !wroteSrc {
			wroteSrc = true
			writeAttr("src", localPath, true)
			continue
		}
		key := a.Key
		if a.Namespace != "" {
			key = a.Namespace + ":" + a.Key
		}
		writeAttr(key, a.Val, false)
	}
	if !wroteSrc {
		writeAttr("src", localPath, true)
	}
	writeAttr(attrClayAuthoredURL, origSrc, true)
	writeAttr(attrClayRuntimeURL, localPath, true)
	writeAttr(attrClayURLAttr, "src", true)
	b.WriteByte('>')
	return b.String()
}

func restoreScriptStartTag(tok html.Token, configDir string) (string, bool) {
	src, hasSrc := tokenAttr(tok, "src")
	authored, hasAuthored := tokenAttr(tok, attrClayAuthoredURL)
	runtimeURL, _ := tokenAttr(tok, attrClayRuntimeURL)
	urlAttr, _ := tokenAttr(tok, attrClayURLAttr)

	if hasAuthored && (strings.Contains(runtimeURL, AppScriptPrefix) || strings.Contains(src, AppScriptPrefix)) {
		newSrc := src
		if (urlAttr == "" || urlAttr == "src") && (runtimeURL == "" || sameAppScriptRef(src, runtimeURL)) {
			newSrc = authored
		}
		return writeRestoredScriptTag(tok, newSrc), true
	}
	if !hasSrc || configDir == "" {
		return "", false
	}
	key, ok := extractAppScriptKey(src)
	if !ok {
		return "", false
	}
	_, meta, found := ReadCachedScript(configDir, key)
	if !found || meta.URL == "" {
		return "", false
	}
	return writeRestoredScriptTag(tok, meta.URL), true
}

func sameAppScriptRef(src, runtimeURL string) bool {
	if src == runtimeURL {
		return true
	}
	k1, ok1 := extractAppScriptKey(src)
	k2, ok2 := extractAppScriptKey(runtimeURL)
	return ok1 && ok2 && k1 == k2
}

func extractAppScriptKey(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if idx := strings.Index(s, AppScriptPrefix); idx >= 0 {
		rest := s[idx+len(AppScriptPrefix):]
		if !strings.HasPrefix(s, AppScriptPrefix) {
			u, err := url.Parse(s)
			if err != nil || !strings.HasPrefix(u.Path, AppScriptPrefix) {
				return "", false
			}
			rest = strings.TrimPrefix(u.Path, AppScriptPrefix)
		}
		key, ok := strings.CutSuffix(rest, ".js")
		if ok && validScriptKey(key) {
			return key, true
		}
	}
	return "", false
}

func writeRestoredScriptTag(tok html.Token, restoredSrc string) string {
	var b strings.Builder
	b.WriteString("<script")
	wroteSrc := false
	for _, a := range tok.Attr {
		if a.Namespace == "" && (a.Key == attrClayAuthoredURL || a.Key == attrClayRuntimeURL || a.Key == attrClayURLAttr) {
			continue
		}
		if a.Namespace == "" && a.Key == "src" && !wroteSrc {
			wroteSrc = true
			if restoredSrc != "" {
				b.WriteString(` src="` + htmlesc.EscapeString(restoredSrc) + `"`)
			}
			continue
		}
		key := a.Key
		if a.Namespace != "" {
			key = a.Namespace + ":" + a.Key
		}
		b.WriteByte(' ')
		b.WriteString(key)
		if a.Val != "" {
			b.WriteString(`="` + htmlesc.EscapeString(a.Val) + `"`)
		}
	}
	b.WriteByte('>')
	return b.String()
}
