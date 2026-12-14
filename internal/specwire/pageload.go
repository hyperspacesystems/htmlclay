package specwire

import "net/http"

// IsPageLoad reports whether a request is a page load in the spec's sense (section 4): a
// navigation that shows the file, which browsers mark Sec-Fetch-Dest document, iframe or
// frame. Every other read, a page's own fetch, a command-line tool, a request with no header
// at all, is a plain read: it gets the stored file with nothing added but served attributes.
func IsPageLoad(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Dest") {
	case "document", "iframe", "frame":
		return true
	}
	return false
}
