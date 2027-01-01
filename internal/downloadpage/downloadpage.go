// Package downloadpage is the page behind "Download as one HTML file". The
// browser packs the file, with the packer of the bundled ClayJS, on the address
// of the page itself: it gets into the file what the page shows and nothing
// else, and offline copies answer when there is no internet.
package downloadpage

import (
	_ "embed"
	"html/template"
	"net/http"
	"net/url"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/clayruntime"
)

const (
	// Path is where every site of Hyperclay Desktop serves the page.
	Path       = "/_/download"
	scriptPath = "/_/download.js"
	packer     = "src/pack/index.js"
)

//go:embed page.html
var pageSource string

//go:embed download.js
var script []byte

var page = template.Must(template.New("download").Parse(pageSource))

// Offered reports whether the bundled ClayJS can pack a page.
func Offered() bool { return clayruntime.SelectedHas(packer) }

// Address is where the page served at pageURL is downloaded.
func Address(pageURL string) (string, error) {
	u, err := url.Parse(pageURL)
	if err != nil {
		return "", err
	}
	return u.Scheme + "://" + u.Host + Path + "?" + url.Values{"page": {u.RequestURI()}}.Encode(), nil
}

// Handles reports whether path belongs to the page.
func Handles(path string) bool { return path == Path || path == scriptPath }

// ServeHTTP answers the page and its script. Neither names a file or holds a
// token: the script reads the page as any script on that address can.
func ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	if r.URL.Path == scriptPath {
		h.Set("Content-Type", "text/javascript; charset=utf-8")
		w.Write(script)
		return
	}
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'unsafe-inline'; img-src 'self' data:; connect-src 'self' http: https: data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	page.Execute(w, map[string]string{
		"Runtime": clayruntime.LocalPrefix + clayruntime.Selected + "/",
		"Script":  scriptPath,
		"Title":   appcore.TextDownloadTitle,
		"Working": appcore.TextDownloadWorking,
		"Failed":  appcore.TextDownloadFailed,
		"Back":    appcore.TextDownloadBack,
	})
}
