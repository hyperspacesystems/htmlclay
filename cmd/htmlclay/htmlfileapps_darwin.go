//go:build darwin

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/macfs"
	"github.com/panphora/htmlclay/internal/procsweep"
	"github.com/panphora/htmlclay/internal/update"
	"golang.org/x/sys/unix"
)

// appsForBundleID and trashPath are Launch Services and the Trash. Tests replace them.
var (
	appsForBundleID = macfs.AppsForBundleID
	trashPath       = macfs.Trash
	bookmarkFor     = macfs.Bookmark
	resolveBookmark = macfs.ResolveBookmark
)

// launchersOf lists the copies of r's launcher Launch Services knows.
func (d *htmlFileAppsHost) launchersOf(r htmlfileapps.Record) []string {
	return appsForBundleID(r.BundleID)
}

// trashedLauncher is r's launcher in the Trash, or "": the recorded launcher,
// a copy Launch Services knows by the app's bundle id, or the launcher's name
// in ~/.Trash, whichever is in the Trash and carries r's install id. A copy
// Launch Services names for r's bundle id is r's (bundle ids are unique per
// install), and a ~/.Trash entry Hyperclay Desktop may not look at counts too, so the
// data waits there instead of going at once.
func (d *htmlFileAppsHost) trashedLauncher(home string, r htmlfileapps.Record) string {
	type candidate struct {
		path         string
		byBundleID   bool
		namedInTrash bool
	}
	candidates := []candidate{{path: r.LauncherPath}}
	for _, p := range appsForBundleID(r.BundleID) {
		candidates = append(candidates, candidate{path: p, byBundleID: true})
	}
	if r.LauncherPath != "" {
		candidates = append(candidates, candidate{path: filepath.Join(home, ".Trash", filepath.Base(r.LauncherPath)), namedInTrash: true})
	}
	for _, c := range candidates {
		if c.path == "" || !htmlfileapps.InTrash(c.path) {
			continue
		}
		if htmlfileapps.InstallIDOf(c.path) == r.ID || c.byBundleID {
			return c.path
		}
		if c.namedInTrash {
			if _, err := os.Lstat(c.path); err != nil && errors.Is(err, fs.ErrPermission) {
				return c.path
			}
		}
	}
	return ""
}

func init() {
	workerTrash = macfs.Trash
	workerBookmark = macfs.Bookmark
	workerResolveBookmark = macfs.ResolveBookmark
}

// workerPath is the binary a launcher starts to touch files for its app: this
// host, so macOS judges the file access as the app's own.
var workerPath = hostExecutable

// workerBinary is the worker path a launch names, or empty.
func workerBinary() string {
	path, err := workerPath()
	if err != nil {
		return ""
	}
	return path
}

// htmlFileAppTemplateEnv names a launcher template outside the app bundle, for a host
// run by hand or by a test.
const htmlFileAppTemplateEnv = "HTMLCLAY_HTMLFILEAPP_TEMPLATE"

// startHTMLFileApps opens the install records and the launcher socket. Only a host
// the Mac app runs can install: the install question shows in its window, and the
// launcher template ships inside its bundle. Without both, the menu offers nothing.
func (a *app) startHTMLFileApps() {
	if !a.shell {
		return
	}
	bundle, _ := bundledMacHost()
	template := os.Getenv(htmlFileAppTemplateEnv)
	if template == "" && bundle != "" {
		template = filepath.Join(bundle, "Contents", "Helpers", htmlfileapps.ExecutableName)
	}
	if info, err := os.Stat(template); template == "" || err != nil || !info.Mode().IsRegular() {
		a.rt.logger.Printf("HTML file apps: no launcher template (%s)", template)
		return
	}
	store, grants, err := htmlfileapps.Open(a.rt.configDir, a.firstSight)
	if err != nil {
		a.rt.logger.Printf("HTML file apps: %v", err)
		return
	}
	sock := htmlfileapps.SocketPath(a.rt.configDir)
	ln, err := htmlfileapps.Listen(sock)
	if err != nil {
		a.rt.logger.Printf("HTML file apps: cannot listen on %s: %v", sock, err)
		return
	}
	a.htmlFileApps = &htmlFileAppsHost{store: store, grants: grants, appsFolder: htmlfileapps.MacAppsFolder(a.rt.home), template: template, hostApp: bundle, hostID: bundleIdentifier(bundle), teamID: a.windowLibraryTeam(bundle), socketPath: sock, listener: ln, served: htmlfileapps.NewServed()}
	a.initHTMLFileAppAddresses()
}

// windowLibraryTeam is the team that signed the window library inside bundle,
// which each app bundle's loader requires of it. A build without one (signed
// ad hoc) names the release team, so its apps open once a signed Hyperclay Desktop is
// installed.
func (a *app) windowLibraryTeam(bundle string) string {
	if bundle == "" {
		return htmlfileapps.ReleaseTeamID
	}
	team, err := htmlfileapps.TeamID(filepath.Join(bundle, "Contents", "Frameworks", htmlfileapps.LibraryName))
	if err != nil || team == "" {
		a.rt.logger.Printf("HTML file apps: the window library in %s has no team (%v), so apps installed now open only with a signed Hyperclay Desktop", bundle, err)
		return htmlfileapps.ReleaseTeamID
	}
	return team
}

// serveHTMLFileApps answers launchers once the sites are up, so a launcher that was
// waiting on the socket is served by a host that can open its document.
func (a *app) serveHTMLFileApps() {
	d := a.htmlFileApps
	if d == nil || d.listener == nil {
		return
	}
	srv := &htmlfileapps.Server{
		Store:     d.store,
		Verify:    htmlfileapps.VerifyPeer,
		Resolve:   a.resolveLaunch,
		Logger:    a.rt.logger,
		Locate:    a.locateHTMLFileApp,
		Uninstall: func(r htmlfileapps.Record) error { return a.uninstallHTMLFileApp(r, true) },
		Bridge:    a.openAppSession,
		Reseal:    a.resealHTMLFileApp,
		OpenURL:   a.openAppURL,
		Reveal:    func(r htmlfileapps.Record) { a.revealAppFile(r) },
	}
	d.server = srv
	a.initHTMLFileAppAddresses()
	a.backfillAppReach()
	a.startAppFileWatches()
	go srv.Serve(d.listener)
	d.startupDone = make(chan struct{})
	go func() {
		defer close(d.startupDone)
		a.healHTMLFileAppLaunchers()
		a.repairHTMLFileAppLaunchers()
		a.emptyTrashedApps(time.Now())
	}()
}

// keepCustomIcon copies an icon the person pasted onto an app in Finder to its
// rebuilt bundle: the Icon\r file, whose resource fork holds the image, and the
// bundle folder's Finder info, which says to show it. The bundle's seal leaves
// both out, so the rebuilt app still opens.
func keepCustomIcon(from, to string) {
	icon := filepath.Join(from, "Icon\r")
	if _, err := os.Lstat(icon); err != nil {
		return
	}
	info := make([]byte, 32)
	n, err := unix.Getxattr(from, "com.apple.FinderInfo", info)
	if err != nil || n != len(info) {
		return
	}
	if out, err := exec.Command("/bin/cp", "-p", icon, filepath.Join(to, "Icon\r")).CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "[htmlclay] Could not keep the custom icon of %s: %v %s\n", from, err, out)
		return
	}
	_ = unix.Setxattr(to, "com.apple.FinderInfo", info, 0)
}

// updateStays reports whether this Hyperclay Desktop is past an update's verdict and
// kept. Every bundle it builds holds a loader, which the older Hyperclay Desktop a
// rollback puts back cannot open, so nothing is rebuilt before the verdict or
// after a rollback; a later start does it.
func (a *app) updateStays() bool {
	st, _ := update.ReadState(update.UpdatesDir(a.rt.configDir))
	return st == nil || (st.Phase != update.PhaseRolledBack && st.Phase != update.PhaseApplying)
}

// launcherRunning reports whether an app bundle's program is running. Tests
// replace it.
var launcherRunning = procsweep.RunningFrom

// repairHTMLFileAppLaunchers rebuilds, once, each app bundle that holds an
// older loader than this Hyperclay Desktop builds, such as a full copy of the window
// program. A bundle whose window is still open from before this start is left
// alone: its window's close reseals it. An update still being judged is waited
// for first (resealHTMLFileApp says why).
func (a *app) repairHTMLFileAppLaunchers() {
	d := a.htmlFileApps
	if d == nil {
		return
	}
	for update.Unjudged(update.UpdatesDir(a.rt.configDir)) {
		time.Sleep(250 * time.Millisecond)
	}
	for _, r := range d.store.List() {
		if r.Loader >= htmlfileapps.LoaderVersion || launcherRunning(r.LauncherPath) {
			continue
		}
		a.resealHTMLFileApp(r)
	}
}

// openLauncher opens an installed app through Launch Services, which starts it or
// brings its running window forward. Tests replace it.
var openLauncher = func(path string) error {
	out, err := exec.Command("/usr/bin/open", path).CombinedOutput()
	if err != nil {
		return fmt.Errorf("open %s: %v: %s", path, err, out)
	}
	return nil
}

var bundleIDKey = regexp.MustCompile(`<key>CFBundleIdentifier</key>\s*<string>([^<]+)</string>`)

// bundleIdentifier reads the app bundle's CFBundleIdentifier, or empty.
func bundleIdentifier(bundle string) string {
	if bundle == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(bundle, "Contents", "Info.plist"))
	if err != nil {
		return ""
	}
	if m := bundleIDKey.FindSubmatch(data); m != nil {
		return string(m[1])
	}
	return ""
}

// resealHTMLFileApp rebuilds a launcher an older Hyperclay Desktop built, once its
// window is closed. The new bundle is built beside the old one and swapped into
// its place in one rename, so the path the Dock and Finder know never points at
// nothing; the record's code hash and loader change only after the swap
// succeeded.
func (a *app) resealHTMLFileApp(r htmlfileapps.Record) {
	d := a.htmlFileApps
	if d == nil || !a.updateStays() {
		return
	}
	d.building.Lock()
	defer d.building.Unlock()
	current, ok := d.store.Get(r.ID)
	if !ok || current.CDHash != r.CDHash {
		return // uninstalled or already resealed
	}
	if current, ok = a.healLauncher(current); !ok {
		return // its launcher is gone; the sweep forgets the app
	}
	if d.server != nil && d.server.Running(r.ID) {
		return // reopened meanwhile; the next close reseals it
	}
	icns, err := os.ReadFile(filepath.Join(current.LauncherPath, "Contents", "Resources", "AppIcon.icns"))
	if err != nil {
		icon, ierr := htmlfileapps.Monogram(current.Name)
		if ierr != nil {
			return
		}
		if icns, err = htmlfileapps.ICNS(icon); err != nil {
			return
		}
	}
	seal, err := htmlfileapps.BuildLauncher(filepath.Dir(current.LauncherPath), d.template, d.launcherInfo(current.ID, current.Name), icns)
	if err != nil {
		a.rt.logger.Printf("Could not rebuild %s for this Hyperclay Desktop: %v", current.Name, err)
		return
	}
	if seal.LauncherPath == current.LauncherPath {
		return // never swap a bundle with itself
	}
	keepCustomIcon(current.LauncherPath, seal.LauncherPath)
	if err := unix.RenamexNp(seal.LauncherPath, current.LauncherPath, unix.RENAME_SWAP); err != nil {
		os.RemoveAll(seal.LauncherPath)
		a.rt.logger.Printf("Could not swap in the rebuilt %s: %v", current.Name, err)
		return
	}
	current.CDHash = seal.CDHash
	current.Loader = seal.Loader
	if err := d.store.Put(current); err != nil {
		// The new bundle is in place but the record still names the old hash:
		// swap back, so the record and the bundle agree.
		unix.RenamexNp(seal.LauncherPath, current.LauncherPath, unix.RENAME_SWAP)
		os.RemoveAll(seal.LauncherPath)
		return
	}
	if err := trashPath(seal.LauncherPath); err != nil { // the old bundle now sits at seal.LauncherPath
		os.RemoveAll(seal.LauncherPath)
	}
	registerLauncher(current.LauncherPath)
}
