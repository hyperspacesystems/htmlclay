//go:build darwin

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/macfs"
	"golang.org/x/sys/unix"
)

// appsForBundleID and trashPath are Launch Services and the Trash. Tests replace them.
var (
	appsForBundleID = macfs.AppsForBundleID
	trashPath       = macfs.Trash
	bookmarkFor     = macfs.Bookmark
	resolveBookmark = macfs.ResolveBookmark
)

func init() { workerTrash = macfs.Trash }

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
	store, err := htmlfileapps.OpenStore(a.rt.configDir)
	if err != nil {
		a.rt.logger.Printf("HTML file apps: %v", err)
		return
	}
	grants, err := htmlfileapps.OpenGrants(a.rt.configDir)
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
	a.htmlFileApps = &htmlFileAppsHost{store: store, grants: grants, appsFolder: htmlfileapps.MacAppsFolder(a.rt.home), template: template, hostApp: bundle, hostID: bundleIdentifier(bundle), socketPath: sock, listener: ln, served: htmlfileapps.NewServed()}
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
	}
	d.server = srv
	go srv.Serve(d.listener)
	go a.sweepHTMLFileApps()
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

// registerLauncher tells Launch Services and Spotlight about a new launcher.
// Tests replace it, so a test launcher never enters the Launch Services database.
var registerLauncher = htmlfileapps.Register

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

// resealHTMLFileApp rebuilds a protocol 1 launcher after its window closed. The
// new bundle is built beside the old one and swapped into its place in one
// rename, so the path the Dock and Finder know never points at nothing; the
// record's code hash changes only after the swap succeeded.
func (a *app) resealHTMLFileApp(r htmlfileapps.Record) {
	d := a.htmlFileApps
	if d == nil {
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
	seal, err := htmlfileapps.BuildLauncher(filepath.Dir(current.LauncherPath), d.template, htmlfileapps.LauncherInfo{
		ID:           current.ID,
		Name:         current.Name,
		HostBundleID: d.hostID,
		HostAppPath:  d.hostApp,
		SocketPath:   d.socketPath,
		OwnerUID:     strconv.Itoa(os.Getuid()),
	}, icns)
	if err != nil {
		a.rt.logger.Printf("Could not rebuild %s for this HTML Clay: %v", current.Name, err)
		return
	}
	if seal.LauncherPath == current.LauncherPath {
		return // never swap a bundle with itself
	}
	if err := unix.RenamexNp(seal.LauncherPath, current.LauncherPath, unix.RENAME_SWAP); err != nil {
		os.RemoveAll(seal.LauncherPath)
		a.rt.logger.Printf("Could not swap in the rebuilt %s: %v", current.Name, err)
		return
	}
	current.CDHash = seal.CDHash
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
