package htmlfileapps

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// BundleIDPrefix starts every launcher's CFBundleIdentifier; the install id ends it.
const BundleIDPrefix = "com.htmlclay.htmlfileapp."

// ExecutableName is the launcher binary inside every bundle (Contents/MacOS).
const ExecutableName = "HTMLFileApp"

// LoaderVersion is the loader every bundle built now holds, the entry version
// it passes the window library (macos/Sources/HTMLFileAppLoaderCore). A record
// below it names a bundle this Hyperclay Desktop rebuilds; 0 is a bundle that holds
// a full copy of the window program.
const LoaderVersion = 1

// LibraryName is the window library inside Hyperclay Desktop's bundle
// (Contents/Frameworks), which a bundle's loader checks and loads.
const LibraryName = "libHTMLFileAppHost.dylib"

// ReleaseTeamID is the team that signs Hyperclay Desktop's releases, the same team the
// loader has compiled in (HFA_TEAM_ID). A Hyperclay Desktop whose window library has
// no team (signed ad hoc, as a tester's unsigned candidate is) writes it into
// the bundles it builds, so their app.json has the shape the loader reads.
const ReleaseTeamID = "JC7YGGXYKH"

// LauncherInfo is what one launcher's Info.plist says. It names the app and how to
// reach Hyperclay Desktop, and nothing about the document: the host answers that on connect.
type LauncherInfo struct {
	ID           string
	Name         string
	HostBundleID string
	HostAppPath  string
	SocketPath   string
	// OwnerUID is the user ID of the account that installed the app. Apps in
	// /Applications are visible to every account, and only the installer's
	// Hyperclay Desktop answers the launcher, so another account gets a sentence instead.
	OwnerUID string
	// TeamID is the Apple team that signed Hyperclay Desktop's window library, or
	// ReleaseTeamID when no team did. The loader checks its shape, but loads
	// only a library signed by the team compiled into it, whatever this says.
	TeamID string
}

// AppJSON is a Mac bundle's Contents/Resources/app.json: what its loader
// reads to find Hyperclay Desktop and check the window library.
func AppJSON(info LauncherInfo) []byte {
	data, _ := json.Marshal(struct {
		Entry        int    `json:"entry"`
		AppID        string `json:"appId"`
		HostBundleID string `json:"hostBundleId"`
		TeamID       string `json:"teamId"`
	}{LoaderVersion, info.ID, info.HostBundleID, info.TeamID})
	return append(data, '\n')
}

// InfoPlist renders the launcher's Info.plist. The ATS block is required: WebKit
// refuses plain http to *.localhost under NSAllowsLocalNetworking alone (both
// planning spikes saw NSURLErrorDomain -1022 without the localhost exception).
func InfoPlist(info LauncherInfo) []byte {
	strs := map[string]string{
		"CFBundleIdentifier":            BundleIDPrefix + info.ID,
		"CFBundleName":                  info.Name,
		"CFBundleDisplayName":           info.Name,
		"CFBundleExecutable":            ExecutableName,
		"CFBundleIconFile":              "AppIcon",
		"CFBundlePackageType":           "APPL",
		"CFBundleShortVersionString":    "1.0",
		"CFBundleVersion":               "1",
		"CFBundleInfoDictionaryVersion": "6.0",
		"LSMinimumSystemVersion":        "14.0",
		"HTMLClayInstallID":             info.ID,
		"HTMLClayHostBundleID":          info.HostBundleID,
		"HTMLClayHostAppPath":           info.HostAppPath,
		"HTMLClaySocket":                info.SocketPath,
		"HTMLClayOwnerUID":              info.OwnerUID,
	}
	keys := make([]string, 0, len(strs))
	for k := range strs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b bytes.Buffer
	b.WriteString(xml.Header)
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString("<plist version=\"1.0\">\n<dict>\n")
	for _, k := range keys {
		fmt.Fprintf(&b, "\t<key>%s</key>\n\t<string>%s</string>\n", k, escape(strs[k]))
	}
	b.WriteString("\t<key>NSHighResolutionCapable</key>\n\t<true/>\n")
	b.WriteString("\t<key>NSSupportsAutomaticTermination</key>\n\t<false/>\n")
	b.WriteString("\t<key>NSAppTransportSecurity</key>\n\t<dict>\n")
	b.WriteString("\t\t<key>NSAllowsLocalNetworking</key>\n\t\t<true/>\n")
	b.WriteString("\t\t<key>NSExceptionDomains</key>\n\t\t<dict>\n")
	b.WriteString("\t\t\t<key>localhost</key>\n\t\t\t<dict>\n")
	b.WriteString("\t\t\t\t<key>NSIncludesSubdomains</key>\n\t\t\t\t<true/>\n")
	b.WriteString("\t\t\t\t<key>NSExceptionAllowsInsecureHTTPLoads</key>\n\t\t\t\t<true/>\n")
	b.WriteString("\t\t\t</dict>\n\t\t</dict>\n\t</dict>\n")
	b.WriteString("</dict>\n</plist>\n")
	return b.Bytes()
}

func escape(s string) string {
	var b bytes.Buffer
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

var installIDKey = regexp.MustCompile(`<key>HTMLClayInstallID</key>\s*<string>([0-9a-f]{16})</string>`)

// lnkInstallID reads the install id from a Windows Start Menu shortcut. The
// Windows registration file sets it (Lane 8a).
var lnkInstallID = func(string) string { return "" }

// InstallIDOf reads the install id Hyperclay Desktop wrote into a launcher, or empty.
func InstallIDOf(launcher string) string {
	switch strings.ToLower(filepath.Ext(launcher)) {
	case ".desktop":
		return desktopInstallID(launcher)
	case ".lnk":
		return lnkInstallID(launcher)
	}
	data, err := os.ReadFile(filepath.Join(launcher, "Contents", "Info.plist"))
	if err != nil {
		return ""
	}
	if m := installIDKey.FindSubmatch(data); m != nil {
		return string(m[1])
	}
	return ""
}

var appBundleID = regexp.MustCompile(`^` + regexp.QuoteMeta(BundleIDPrefix) + `[0-9a-f]{16}$`)

// AppDataPaths is what to delete with an app beyond its launcher: the data
// macOS keeps under a Mac launcher's bundle ID, or a Linux app's WebKitGTK
// folders and icon, or a Windows app's WebView2 profile in the shared folder
// plus its own folder (icon, window size and any legacy WebView2 data). It is
// nil for any other ID, so an empty or foreign ID can never name a shared folder.
func AppDataPaths(home, bundleID string) []string {
	if m := windowsBundleID.FindStringSubmatch(bundleID); m != nil {
		return windowsAppDataPaths(home, m[1])
	}
	if m := desktopBundleID.FindStringSubmatch(bundleID); m != nil {
		data, cache := WindowDataDirs(home, m[1])
		return []string{data, cache, DesktopIconPath(home, m[1])}
	}
	if !appBundleID.MatchString(bundleID) {
		return nil
	}
	lib := filepath.Join(home, "Library")
	return []string{
		filepath.Join(lib, "WebKit", bundleID),
		filepath.Join(lib, "Caches", bundleID),
		filepath.Join(lib, "HTTPStorages", bundleID),
		filepath.Join(lib, "HTTPStorages", bundleID+".binarycookies"),
		filepath.Join(lib, "Preferences", bundleID+".plist"),
		filepath.Join(lib, "Saved Application State", bundleID+".savedState"),
	}
}
