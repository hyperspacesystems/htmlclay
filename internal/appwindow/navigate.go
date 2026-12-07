package appwindow

import (
	"net/url"
	"strings"

	"github.com/panphora/htmlclay/internal/appwindow/winapi"
	"github.com/panphora/htmlclay/internal/netlimit"
)

// NavAction is what a window does with a navigation request.
type NavAction int

const (
	AllowInWindow NavAction = iota
	OpenInBrowser
	AskOpenInBrowser
	Cancel
)

func (a NavAction) String() string {
	switch a {
	case AllowInWindow:
		return "AllowInWindow"
	case OpenInBrowser:
		return "OpenInBrowser"
	case AskOpenInBrowser:
		return "AskOpenInBrowser"
	default:
		return "Cancel"
	}
}

// NavRequest is one navigation decision's inputs.
type NavRequest struct {
	Origin, DocumentPath string // the window's own origin and document
	Owner                string
	Reach                []string
	Target               *url.URL
	MainFrame, Gesture   bool
}

// Navigate decides what an app window allows in-window, opens in the browser,
// asks before opening, or cancels.
func Navigate(r NavRequest) NavAction {
	u := r.Target
	if u == nil || u.User != nil || winapi.HasBackslashPath(u) {
		return Cancel
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "about":
		switch aboutName(u) {
		case "blank":
			return AllowInWindow
		case "srcdoc":
			if !r.MainFrame {
				return AllowInWindow
			}
		}
		return Cancel
	case "data", "blob":
		if !r.MainFrame {
			return AllowInWindow
		}
		return Cancel
	case "mailto":
		if !r.MainFrame || !r.Gesture || strings.TrimSpace(u.Opaque+u.Path) == "" {
			return Cancel
		}
		if isElsewhere(r.Owner) {
			return AskOpenInBrowser
		}
		return OpenInBrowser
	case "http", "https":
		targetOrigin := winapi.NormalizedOrigin(u)
		if targetOrigin == "" {
			return Cancel
		}
		appOrigin := winapi.NormalizedOriginString(r.Origin)
		sameOrigin := appOrigin != "" && targetOrigin == appOrigin
		if !r.MainFrame {
			if sameOrigin {
				if winapi.MatchesDocumentPath(u, r.DocumentPath) {
					return AllowInWindow
				}
				return Cancel
			}
			if !isElsewhere(r.Owner) || inReach(targetOrigin, r.Reach) {
				return AllowInWindow
			}
			return Cancel
		}
		if sameOrigin && winapi.MatchesDocumentPath(u, r.DocumentPath) {
			return AllowInWindow
		}
		if !r.Gesture {
			return Cancel
		}
		if !isElsewhere(r.Owner) || (!sameOrigin && inReach(targetOrigin, r.Reach)) {
			return OpenInBrowser
		}
		return AskOpenInBrowser
	default:
		return Cancel
	}
}

func isElsewhere(owner string) bool {
	return owner != "" && owner != "yours"
}

func aboutName(u *url.URL) string {
	if u.Host != "" {
		return ""
	}
	if u.Opaque != "" && u.Path == "" {
		return strings.ToLower(u.Opaque)
	}
	if u.Opaque == "" && !strings.HasPrefix(u.Path, "/") {
		return strings.ToLower(u.Path)
	}
	return ""
}

func inReach(targetOrigin string, reach []string) bool {
	for _, entry := range reach {
		if winapi.NormalizedOriginString(entry) == targetOrigin {
			return true
		}
	}
	return netlimit.Allows(reach, targetOrigin)
}
