package main

import (
	"bytes"
	"context"
	"crypto/sha512"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	htmlesc "html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/egress"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/shellapi"
	"github.com/panphora/htmlclay/internal/tier"
)

const (
	maxFixScripts = 20
	maxFixBytes   = 5 << 20
	fixFetchWait  = 10 * time.Second
)

// notices for the script fix, Carbon's milestone 4 wording (slot 17).
const noticeScriptsNotFixed = "scriptsNotFixed"

var (
	errCannotFix  = errors.New("the scripts cannot be fixed as planned")
	versionedPath = regexp.MustCompile(`\d+\.\d+`)
	scriptClose   = regexp.MustCompile(`(?i)</script`)
	scriptOpen    = regexp.MustCompile(`(?i)<script`)
	commentOpen   = regexp.MustCompile(`<!--`)
)

// scriptFix is a ScriptFix with what applying it needs.
type scriptFix struct {
	htmlfileapps.ScriptFix
	integrity string
	body      []byte
}

// offerScriptFix shows the refusal panel, at most once a minute per app. On a
// file that is the person's and still holds the loaded code, it offers to fix
// the scripts; anyone else's file gets the sentence and the list only, because
// changing a stranger's code to unlock full access is the author's job.
func (s *appSession) offerScriptFix(rec htmlfileapps.Record) {
	d := s.a.htmlFileApps
	if d.isQuiet(rec.ID, "unpinned-offer") {
		return
	}
	d.quietFor(rec.ID, "unpinned-offer", time.Minute)
	s.mu.Lock()
	loaded := s.loaded
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	verdict, data := s.a.readTier(rec.DocumentPath)
	mine := verdict.Tier == tier.Mine && data != nil && verdict.Code == loaded.Hash
	var fixes []scriptFix
	if mine {
		fixes = planScriptFixes(ctx, data, loaded.Unpinned, rec.DocumentPath, s.a.appOrigin(rec))
	} else {
		for _, src := range loaded.Unpinned {
			fixes = append(fixes, scriptFix{ScriptFix: htmlfileapps.ScriptFix{Src: src, Action: "cannot", Why: "not-yours"}})
		}
	}
	origin := verdict.Tier.String()
	if !mine && verdict.Tier == tier.Mine {
		origin = "" // the file changed since the window loaded it: not offered as the person's own
	}
	q := confirm.Ask{Kind: appcore.RequestAppUnpinned, Scope: "unpinned", Power: "full-access", Origin: origin, Answers: []string{"deny"}}
	fixable := len(fixes) > 0
	for _, f := range fixes {
		q.Fixes = append(q.Fixes, f.ScriptFix)
		fixable = fixable && f.Action != "cannot"
	}
	if fixable {
		q.Answers = []string{"deny", "fix-scripts"}
	}
	if choice, _ := s.ask(ctx, rec, q); choice != "fix-scripts" || !fixable {
		return
	}
	if err := s.a.fixScripts(ctx, rec, data, fixes); err != nil {
		s.a.rt.logger.Printf("HTML file apps: could not fix the scripts of %s: %v", rec.Name, err)
		s.a.showNotice(rec)
		return
	}
	s.pushReload()
}

// showNotice tells the person the script update could not be saved.
func (a *app) showNotice(rec htmlfileapps.Record) {
	a.notice(shellapi.Notice{ID: "scripts-not-fixed-" + rec.ID, Kind: noticeScriptsNotFixed, Name: rec.Name})
}

// planScriptFixes decides, before the panel opens, what fixing does to each
// unpinned script, fetching each outside script once. The bytes fetched now
// are the bytes written later, so the person approves exactly what lands.
func planScriptFixes(ctx context.Context, doc []byte, unpinned []string, documentPath, origin string) []scriptFix {
	tags := scriptTags(doc)
	fixes := make([]scriptFix, 0, len(unpinned))
	for i, src := range unpinned {
		f := scriptFix{ScriptFix: htmlfileapps.ScriptFix{Src: src, Action: "cannot"}}
		tag, found := tags[src]
		u, err := url.Parse(strings.TrimSpace(src))
		switch {
		case i >= maxFixScripts:
			f.Why = "too-many"
		case !found || err != nil:
			f.Why = "markup"
		case u.Scheme == "https":
			f.NoVersion = !versionedPath.MatchString(u.Path)
			body, cors, err := fetchScript(ctx, u, origin)
			switch {
			case errors.Is(err, errTooLarge):
				f.Why = "too-large"
			case err != nil:
				f.Why = "unreadable"
			case cors:
				f.Action, f.integrity = "pin", sriOf(body)
			default:
				f.Action, f.body = "copy", body
			}
		case u.Scheme == "" && u.Host == "" && !strings.HasPrefix(u.Path, "/"):
			body, err := readBeside(documentPath, u.Path)
			if errors.Is(err, errTooLarge) {
				f.Why = "too-large"
			} else if err != nil {
				f.Why = "unreadable"
			} else {
				f.Action, f.body = "copy", body
			}
		case u.Scheme == "" && u.Host == "":
			f.Why = "root-relative" // from the top of a served folder, which HTML Clay cannot place; the panel says it cannot fix it
		default:
			f.Why = "http"
		}
		if f.Action == "copy" && (tag.module || tag.deferred) {
			f.Action, f.Why, f.body = "cannot", "deferred", nil
		}
		if f.Action == "copy" && !utf8.Valid(f.body) {
			f.Action, f.Why, f.body = "cannot", "unreadable", nil
		}
		fixes = append(fixes, f)
	}
	return fixes
}

var errTooLarge = errors.New("script too large")

// fixDial is how the fix connects; tests replace it to reach their own server.
var fixDial = egress.DialPublic

// fixTLS is how the fix checks the server's certificate; tests replace it to
// trust their own server. A nil value leaves Go's own check in place.
var fixTLS *tls.Config

// fetchScript downloads one script the way the window would, from the public
// internet only (egress refuses this computer and private networks), without
// cookies, following at most five https redirects. cors reports whether the
// window may check its integrity: the response allows the app's origin, or any
// origin after a redirect to another site.
func fetchScript(ctx context.Context, u *url.URL, origin string) (body []byte, cors bool, err error) {
	redirected := false
	client := &http.Client{
		Timeout:   fixFetchWait,
		Transport: &http.Transport{DialContext: fixDial, TLSClientConfig: fixTLS},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 || req.URL.Scheme != "https" {
				return errors.New("redirect refused")
			}
			redirected = redirected || req.URL.Host != via[0].URL.Host
			return nil
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Origin", origin)
	resp, err := client.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err = io.ReadAll(io.LimitReader(resp.Body, maxFixBytes+1))
	if err != nil {
		return nil, false, err
	}
	if len(body) > maxFixBytes {
		return nil, false, errTooLarge
	}
	allow := resp.Header.Get("Access-Control-Allow-Origin")
	return body, allow == "*" || (allow == origin && !redirected), nil
}

// readBeside reads a relative script from the HTML file's own folder, never
// above it. The host already serves this folder.
func readBeside(documentPath, rel string) ([]byte, error) {
	dir := filepath.Dir(documentPath)
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if !strings.HasPrefix(path, dir+string(filepath.Separator)) {
		return nil, errCannotFix
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxFixBytes {
		return nil, errTooLarge
	}
	return os.ReadFile(path)
}

func sriOf(body []byte) string {
	sum := sha512.Sum384(body)
	return "sha384-" + base64.StdEncoding.EncodeToString(sum[:])
}

type tagInfo struct{ module, deferred bool }

// scriptTags maps each HTML script start tag's src to how it loads; the first
// tag with a src wins. A self-closing script tag is left out, so it cannot be
// fixed (the parser treats it as a start tag the rewrite would misread).
func scriptTags(doc []byte) map[string]tagInfo {
	out := map[string]tagInfo{}
	z := html.NewTokenizer(bytes.NewReader(doc))
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			return out
		}
		if tt != html.StartTagToken {
			continue
		}
		tok := z.Token()
		src, ok := attrOf(tok, "src")
		if tok.Data != "script" || !ok {
			continue
		}
		if _, seen := out[src]; !seen {
			typ, _ := attrOf(tok, "type")
			_, async := attrOf(tok, "async")
			_, deferred := attrOf(tok, "defer")
			out[src] = tagInfo{module: strings.EqualFold(strings.TrimSpace(typ), "module"), deferred: async || deferred}
		}
	}
}

func attrOf(tok html.Token, key string) (string, bool) {
	for _, a := range tok.Attr {
		if a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}

// fixScripts writes the fixed file through the normal save path, so the change
// gets a version history entry and live sync, and only while the file still
// holds exactly the bytes the panel was planned from.
func (a *app) fixScripts(ctx context.Context, rec htmlfileapps.Record, planned []byte, fixes []scriptFix) error {
	access, err := a.documentAccess(rec.DocumentPath)
	if err != nil {
		return err
	}
	now, etag, err := access.Read(ctx)
	if err != nil {
		return err
	}
	if !bytes.Equal(now, planned) {
		return errCannotFix
	}
	fixed, err := applyScriptFixes(planned, fixes)
	if err != nil {
		return err
	}
	_, err = access.Save(ctx, Save{HTML: fixed, IfMatch: etag})
	return err
}

// applyScriptFixes rewrites only the script tags it fixes, on the tokenizer's
// raw bytes, so every other byte of the file stays as it was. A pinned tag is
// rebuilt with its other attributes in order plus integrity and crossorigin; a
// copied tag becomes an inline script holding the bytes the panel planned.
func applyScriptFixes(doc []byte, fixes []scriptFix) ([]byte, error) {
	bySrc := map[string]scriptFix{}
	for _, f := range fixes {
		if f.Action != "pin" && f.Action != "copy" {
			return nil, errCannotFix
		}
		bySrc[f.Src] = f
	}
	z := html.NewTokenizer(bytes.NewReader(doc))
	var out bytes.Buffer
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			if errors.Is(z.Err(), io.EOF) {
				break
			}
			return nil, z.Err()
		}
		raw := slices.Clone(z.Raw())
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			out.Write(raw)
			continue
		}
		tok := z.Token()
		src, _ := attrOf(tok, "src")
		f, ok := bySrc[src]
		if tok.Data != "script" || !ok {
			out.Write(raw)
			continue
		}
		if tt == html.SelfClosingTagToken {
			return nil, errCannotFix
		}
		if f.Action == "pin" {
			out.WriteString(startTag(tok, []html.Attribute{{Key: "integrity", Val: f.integrity}, {Key: "crossorigin", Val: "anonymous"}},
				"integrity", "crossorigin"))
			continue
		}
		out.WriteString(startTag(tok, nil, "src", "integrity", "crossorigin", "charset"))
		out.Write(escapeScript(f.body))
		for {
			tt := z.Next()
			if tt == html.ErrorToken {
				return nil, errCannotFix
			}
			if tt == html.EndTagToken && z.Token().Data == "script" {
				break
			}
		}
		out.WriteString("</script>")
	}
	fixed := out.Bytes()
	if err := checkFixed(fixed, fixes); err != nil {
		return nil, err
	}
	return fixed, nil
}

// startTag rebuilds a start tag: every attribute except drop, in order, then
// add, each value escaped and quoted.
func startTag(tok html.Token, add []html.Attribute, drop ...string) string {
	var b strings.Builder
	b.WriteString("<" + tok.Data)
	write := func(a html.Attribute) {
		b.WriteString(" " + a.Key)
		if a.Val != "" {
			b.WriteString(`="` + htmlesc.EscapeString(a.Val) + `"`)
		}
	}
	for _, a := range tok.Attr {
		if !slices.Contains(drop, a.Key) {
			write(a)
		}
	}
	for _, a := range add {
		write(a)
	}
	b.WriteString(">")
	return b.String()
}

// escapeScript keeps copied bytes from ending the script element early or
// putting the HTML parser in a comment state, and writes line breaks as the
// parser will read them. Both sequences appear in real scripts only inside
// strings, regular expressions and comments, where the escaped spelling means
// the same thing.
func escapeScript(body []byte) []byte {
	body = bytes.ReplaceAll(body, []byte("\r\n"), []byte("\n"))
	body = bytes.ReplaceAll(body, []byte("\r"), []byte("\n"))
	body = scriptClose.ReplaceAllFunc(body, func(m []byte) []byte { return append([]byte(`<\/`), m[2:]...) })
	// <!-- matters only before a <script, where the parser would stop ending
	// the element at </script>. Escaping it everywhere breaks a regular
	// expression with the u flag, such as /<!--/u, so it stays as written
	// otherwise (checkFixed still refuses any copy that would not parse back).
	if scriptOpen.Match(body) {
		body = commentOpen.ReplaceAll(body, []byte(`<\!--`))
	}
	return body
}

// checkFixed reads the fixed file back as a browser would and refuses it unless
// every pinned source now counts as pinned and every copied script's element
// holds exactly the escaped bytes, so a parser state the escape missed can
// never swallow the rest of the file.
func checkFixed(fixed []byte, fixes []scriptFix) error {
	set, err := codeset.Of(fixed)
	if err != nil {
		return err
	}
	doc, err := html.Parse(bytes.NewReader(fixed))
	if err != nil {
		return err
	}
	inline := map[string]bool{}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "script" && n.Namespace == "" {
			var b strings.Builder
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.TextNode {
					b.WriteString(c.Data)
				}
			}
			inline[b.String()] = true
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	for _, f := range fixes {
		switch f.Action {
		case "pin":
			if !slices.Contains(set.Pinned, f.Src) {
				return errCannotFix
			}
		case "copy":
			if !inline[string(escapeScript(f.body))] || slices.Contains(set.Unpinned, f.Src) || slices.Contains(set.Excused, f.Src) {
				return errCannotFix
			}
		}
	}
	return nil
}

// appOrigin is the origin the launch answer gives an app's window, which is
// what the fix sends as the fetch's Origin.
func (a *app) appOrigin(rec htmlfileapps.Record) string {
	target, refusal := a.documentURL(rec.DocumentPath)
	if refusal != nil {
		return ""
	}
	u, err := url.Parse(target)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}
