package htmlfileapps

import (
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/panphora/htmlclay/internal/codeset"
)

// RuntimePrefix is where the host serves its own copy of ClayJS.
const RuntimePrefix = "/_/clayjs/"

// OfflineBootPath is the boot script of offline copies, which the host adds to
// an HTML file it keeps an offline copy of (htmlutil.OfflineBootTag).
const OfflineBootPath = "/_/offline/boot.js"

// OfflineWorkerPath is the service worker of offline copies.
const OfflineWorkerPath = "/_/offline/sw.js"

// AppUnpinned lists the scripts a full-access app window would load that no
// hash covers. set is the code set of the bytes the window gets, after the host
// rewrote ClayJS addresses to its own copy; a source is fine only when it is
// pinned or is that copy. A clayjs.com or hyperclay.com address the host did
// not rewrite is unpinned here, because the script policy does not list those
// sites.
func AppUnpinned(set codeset.Set, documentURL string) []string {
	base, err := url.Parse(documentURL)
	var out []string
	for _, src := range slices.Concat(set.Unpinned, set.Excused) {
		if err == nil && (ownRuntime(base, src) || offlineBoot(base, src)) {
			continue
		}
		out = append(out, src)
	}
	return out
}

// AppUnpinnedV2 lists the scripts a full-access app window would load that
// version 2 cannot cover: UnpinnedV2 plus any ClayJS release address the host
// did not rewrite to its own local copy, excluding the host's copy, offline
// boot script and Hyperclay Desktop's local outside-script copies.
func AppUnpinnedV2(set codeset.Set, documentURL string) []string {
	unpinned, _ := FilterAppScripts(set, documentURL, "")
	return unpinned
}

// FilterAppScripts filters a window's version 2 script list for Decide row 4
// and ScriptPolicy: it removes the host's ClayJS copy, the offline boot script,
// Hyperclay Desktop's local outside-script copies (/_/appscript/<key>.js), and, when
// reachPrefix is non-empty, same-origin sibling scripts under reachPrefix.
// allowedLocal lists the exact /_/appscript/ and sibling script addresses to
// include in ScriptPolicy so the window's Content-Security-Policy lets them run.
func FilterAppScripts(set codeset.Set, documentURL, reachPrefix string) (unpinned, allowedLocal []string) {
	base, err := url.Parse(documentURL)
	for _, src := range slices.Concat(set.UnpinnedV2, set.Excused) {
		if err == nil {
			if ownRuntime(base, src) || offlineBoot(base, src) {
				continue
			}
			if ownAppScript(base, src) || (reachPrefix != "" && reachableSibling(base, reachPrefix, src)) {
				if !slices.Contains(allowedLocal, src) {
					allowedLocal = append(allowedLocal, src)
				}
				continue
			}
		}
		if !slices.Contains(unpinned, src) {
			unpinned = append(unpinned, src)
		}
	}
	return unpinned, allowedLocal
}

func ownAppScript(base *url.URL, src string) bool {
	src = strings.TrimSpace(src)
	if strings.Contains(src, `\`) || strings.Contains(src, "%") {
		return false
	}
	u, err := base.Parse(src)
	if err != nil || u.User != nil || u.Scheme != base.Scheme || u.Host != base.Host ||
		u.RawQuery != "" || u.Fragment != "" || !strings.HasPrefix(u.Path, AppScriptPrefix) {
		return false
	}
	name := strings.TrimPrefix(u.Path, AppScriptPrefix)
	key, ok := strings.CutSuffix(name, ".js")
	return ok && validScriptKey(key)
}

func reachableSibling(base *url.URL, reachPrefix, src string) bool {
	src = strings.TrimSpace(src)
	lower := strings.ToLower(src)
	if strings.Contains(src, `\`) || strings.Contains(lower, "%2e") || strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") {
		return false
	}
	if !strings.HasPrefix(reachPrefix, "/") || !strings.HasSuffix(reachPrefix, "/") {
		return false
	}
	u, err := base.Parse(src)
	if err != nil || u.User != nil || u.Scheme != base.Scheme || u.Host != base.Host ||
		u.Path == "" || strings.HasSuffix(u.Path, "/") {
		return false
	}
	if path.Clean("/"+u.Path) != u.Path {
		return false
	}
	if strings.HasPrefix(u.Path, "/_/") || strings.Contains(u.Path, "/_/") {
		return false
	}
	return strings.HasPrefix(u.Path, reachPrefix)
}

// ownRuntime reports whether src, resolved against the window's address, is a
// file of the host's ClayJS copy. A backslash or an encoded dot is refused
// rather than normalized, so this never disagrees with how WebKit reads the
// address.
func ownRuntime(base *url.URL, src string) bool {
	src = strings.TrimSpace(src)
	if strings.Contains(src, `\`) || strings.Contains(strings.ToLower(src), "%2e") {
		return false
	}
	u, err := base.Parse(src)
	return err == nil && u.User == nil && u.Scheme == base.Scheme && u.Host == base.Host &&
		strings.HasPrefix(u.Path, RuntimePrefix)
}

// offlineBoot reports whether src, resolved against the window's address, is
// exactly the host's offline copies boot script, with no query or fragment.
func offlineBoot(base *url.URL, src string) bool {
	src = strings.TrimSpace(src)
	if strings.Contains(src, `\`) || strings.Contains(src, "%") {
		return false
	}
	u, err := base.Parse(src)
	return err == nil && u.User == nil && u.Scheme == base.Scheme && u.Host == base.Host &&
		u.Path == OfflineBootPath && u.RawQuery == "" && u.Fragment == ""
}

// ScriptPolicy is the Content-Security-Policy of a full-access app window:
// inline code runs, and so does a script that a download put into the file, which
// counts as code of the file (codeset/packed.go). ClayJS runs from the host's copy, live sync's workers run,
// and an outside script runs only from the exact address of a tag that pins its
// hash, so the browser enforces each tag's integrity. When reachPrefix is
// non-empty, the app's sibling reach folder (origin + reachPrefix) is also
// allowed so a sibling ES module's own relative imports load under CSP.
func ScriptPolicy(documentURL string, pinned []string, reachPrefix ...string) string {
	base, err := url.Parse(documentURL)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return "script-src 'none'; object-src 'none'; base-uri 'none'"
	}
	origin := base.Scheme + "://" + base.Host
	sources := []string{"'unsafe-inline'", "'unsafe-eval'", "'wasm-unsafe-eval'", "data:", origin + RuntimePrefix, origin + OfflineBootPath}
	for _, rp := range reachPrefix {
		if folder, ok := policyReachSource(base, rp); ok && !slices.Contains(sources, folder) {
			sources = append(sources, folder)
		}
	}
	for _, src := range pinned {
		if exact, ok := policySource(base, src); ok && !slices.Contains(sources, exact) {
			sources = append(sources, exact)
		}
	}
	return "script-src " + strings.Join(sources, " ") +
		"; worker-src " + origin + "/_/sync/worker.js " + origin + "/_/sync/data-worker.js " + origin + OfflineWorkerPath +
		"; object-src 'none'; base-uri 'self'"
}

func policyReachSource(base *url.URL, reachPrefix string) (string, bool) {
	if !strings.HasPrefix(reachPrefix, "/") || !strings.HasSuffix(reachPrefix, "/") {
		return "", false
	}
	if strings.Contains(reachPrefix, `\`) {
		return "", false
	}
	cleaned := path.Clean(reachPrefix)
	if cleaned != "/" {
		cleaned += "/"
	}
	if cleaned != reachPrefix {
		return "", false
	}
	if strings.HasPrefix(reachPrefix, "/_/") || strings.Contains(reachPrefix, "/_/") {
		return "", false
	}
	u := &url.URL{Scheme: base.Scheme, Host: base.Host, Path: reachPrefix}
	s := u.String()
	if strings.ContainsAny(s, " \t\r\n\f,;'\"") {
		return "", false
	}
	return s, true
}

// policySource is a pinned script's address as one source expression: absolute
// http or https, no user, no query or fragment (a policy never matches them),
// not a folder (a path ending in / would allow every file under it), and no
// character that could end the expression or the directive.
func policySource(base *url.URL, src string) (string, bool) {
	u, err := base.Parse(strings.TrimSpace(src))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		u.Path == "" || strings.HasSuffix(u.Path, "/") {
		return "", false
	}
	u.RawQuery, u.Fragment = "", ""
	s := u.String()
	if strings.ContainsAny(s, " \t\r\n\f,;'\"") {
		return "", false
	}
	return s, true
}
