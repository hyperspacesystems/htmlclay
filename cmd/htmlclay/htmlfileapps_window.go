package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/appwindow"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/procsweep"
)

// appWindowsInProcess: on Windows and Linux an installed app is a window
// process this HTML Clay starts; on a Mac it is a signed launcher.
const appWindowsInProcess = runtime.GOOS != "darwin"

// appEndWait is how long HTML Clay waits for its window processes to save and
// close as it quits, and for a closing window before opening the app again.
const appEndWait = 3 * time.Second

var errAppWindowsClosed = errors.New("HTML Clay is not serving app windows")

// openAppWith opens an installed app. Tests replace it.
var openAppWith = func(a *app, r htmlfileapps.Record) error {
	if !appWindowsInProcess {
		return openLauncher(r.LauncherPath)
	}
	return a.openAppWindow(r, "")
}

func (a *app) openApp(r htmlfileapps.Record) error { return openAppWith(a, r) }

// appWindowsCanOpen reports whether this computer can show an app window:
// Linux needs WebKitGTK (htmlfileapps_linux.go sets it), Windows needs WebView2
// (Lane 8a). Tests replace it.
var appWindowsCanOpen = func() bool { return false }

// appWindowExecutable is the binary a window process runs: this one. Tests
// replace it with the test binary.
var appWindowExecutable = func() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

func appPlatform() string {
	switch runtime.GOOS {
	case "darwin":
		return "macos"
	case "windows":
		return "windows"
	}
	return "linux"
}

// appChild is one window process. code is its exit code, set before done closes.
type appChild struct {
	id    string
	conn  net.Conn
	ended atomic.Bool // its protocol connection ended; the process is finishing
	asked atomic.Bool // endAppWindows closed its connection, so a later call leaves it be
	done  chan struct{}
	code  int
}

func (a *app) appWindowServer() *htmlfileapps.Server {
	return &htmlfileapps.Server{
		Store:     a.htmlFileApps.store,
		Verify:    htmlfileapps.VerifyPeer,
		Resolve:   a.resolveLaunch,
		Logger:    a.rt.logger,
		Locate:    a.locateHTMLFileApp,
		Uninstall: func(r htmlfileapps.Record) error { return a.uninstallHTMLFileApp(r, true) },
		Bridge:    a.openAppSession,
		OpenURL:   a.openAppURL,
		Reveal:    func(r htmlfileapps.Record) { a.revealAppFile(r) },
	}
}

// openAppWindow starts the app's window process, or brings its open window
// forward with the desktop's activation token.
func (a *app) openAppWindow(r htmlfileapps.Record, token string) error {
	d := a.htmlFileApps
	if d == nil || d.server == nil || d.closing.Load() {
		return errAppWindowsClosed
	}
	d.childMu.Lock()
	c := d.children[r.ID]
	d.childMu.Unlock()
	if c != nil && !c.ended.Load() {
		// A window still starting comes forward by itself once it opens.
		d.server.Focus(r.ID, token)
		return nil
	}
	if c != nil {
		// The last window's connection ended (a rename's Quit) and its process
		// is finishing: wait for it, so two windows never run for one app.
		select {
		case <-c.done:
		case <-time.After(appEndWait):
			return errAppStillOpen
		}
	}
	d.childMu.Lock()
	defer d.childMu.Unlock()
	if d.children[r.ID] != nil {
		d.server.Focus(r.ID, token)
		return nil
	}
	c, err := a.startAppChild(r.ID, token)
	if err != nil {
		return err
	}
	if d.children == nil {
		d.children = map[string]*appChild{}
	}
	d.children[r.ID] = c
	return nil
}

// startAppChild starts htmlclay --app-window <id> with its standard input and
// output on two pipes, hands it a secret, and serves it.
func (a *app) startAppChild(id, token string) (*appChild, error) {
	exe, err := appWindowExecutable()
	if err != nil {
		return nil, err
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	secret := hex.EncodeToString(raw[:])
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, err
	}
	session, err := newAppSession()
	if err != nil {
		inR.Close()
		inW.Close()
		outR.Close()
		outW.Close()
		return nil, err
	}
	cmd := exec.Command(exe, appwindow.Arg, id)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, os.Stderr
	cmd.Env = appChildEnv(os.Environ(), token)
	appChildAttr(cmd, session)
	err = cmd.Start()
	inR.Close()
	outW.Close()
	if session != nil {
		session.Started()
	}
	if err != nil {
		inW.Close()
		outR.Close()
		if session != nil {
			session.Close()
		}
		return nil, err
	}
	c := &appChild{id: id, done: make(chan struct{})}
	c.conn = htmlfileapps.NewPipeConn(outR, inW, func() { cmd.Process.Kill() })
	if _, err := io.WriteString(inW, secret+"\n"); err != nil {
		cmd.Process.Kill()
	}
	d := a.htmlFileApps
	go func() {
		d.server.ServeChild(c.conn, id, secret)
		c.ended.Store(true)
	}()
	go a.watchAppChild(c, cmd, session)
	return c, nil
}

// appChildEnv is the window process's environment: HTML Clay's own, without
// HTML Clay's activation token, with the one this open came with.
func appChildEnv(env []string, token string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, "XDG_ACTIVATION_TOKEN=") || strings.HasPrefix(kv, "DESKTOP_STARTUP_ID=") {
			continue
		}
		out = append(out, kv)
	}
	if token != "" {
		out = append(out, "XDG_ACTIVATION_TOKEN="+token)
	}
	return out
}

// watchAppChild waits for a window process to end. A command it started that
// outlived it (the window crashed or was killed) still holds the session pipe,
// so a sweep stops it.
func (a *app) watchAppChild(c *appChild, cmd *exec.Cmd, session *procsweep.Pipe) {
	cmd.Wait()
	c.code = cmd.ProcessState.ExitCode()
	c.conn.Close()
	if session != nil {
		procsweep.Sweeper{Self: os.Getpid()}.Sweep([]*procsweep.Pipe{session}, 3, 100*time.Millisecond)
		session.Close()
	}
	d := a.htmlFileApps
	d.childMu.Lock()
	if d.children[c.id] == c {
		delete(d.children, c.id)
	}
	d.childMu.Unlock()
	close(c.done)
	switch c.code {
	case appwindow.ExitNoWebView:
		a.informUser(textAppNoWebViewTitle, textAppNoWebView())
	case appwindow.ExitNoDisplay:
		a.informUser(textAppNoWebViewTitle, textAppNoDisplay)
	}
}

const (
	textAppNoWebViewTitle = "HTML Clay can't open this HTML file app"
	textAppNoDisplay      = "No desktop display is available right now. Open the HTML file app from your desktop session."
)

func textAppNoWebView() string {
	if runtime.GOOS == "windows" {
		return "Install the Microsoft Edge WebView2 Runtime, then quit and reopen HTML Clay and open this HTML file app again."
	}
	return "Install WebKitGTK (libwebkitgtk-6.0-4 or libwebkit2gtk-4.1-0) with your package manager, then quit and reopen HTML Clay and open this HTML file app again."
}

func appsNeed() string {
	return appsNeedFor(appWindowsInProcess, htmlfileapps.Available(), appWindowsCanOpen(), runtime.GOOS)
}

func appsNeedFor(inProcess, available, canOpen bool, goos string) string {
	if !inProcess || !available || canOpen {
		return ""
	}
	if goos == "windows" {
		return "Install the Microsoft Edge WebView2 Runtime, then quit and reopen HTML Clay to install and open HTML file apps."
	}
	return "Install WebKitGTK (libwebkitgtk-6.0-4 or libwebkit2gtk-4.1-0) with your package manager, then quit and reopen HTML Clay to install and open HTML file apps."
}

// endAppWindows closes every window process's pipe as HTML Clay quits. Each
// saves once and closes, or stays open and says why (section 1.6). A restart
// for an update or a port change records the windows that closed, so the next
// HTML Clay opens them again. A restart calls it twice, before it closes writes
// and again as it quits, so the second call waits only on windows opened in
// between and adds them to the list the first call wrote.
func (a *app) endAppWindows() {
	d := a.htmlFileApps
	d.childMu.Lock()
	children := make([]*appChild, 0, len(d.children))
	for _, c := range d.children {
		if c.asked.CompareAndSwap(false, true) {
			children = append(children, c)
		}
	}
	d.childMu.Unlock()
	if len(children) == 0 {
		return
	}
	for _, c := range children {
		c.conn.Close()
	}
	timer := time.NewTimer(appEndWait)
	defer timer.Stop()
	expired := false
	var reopen []string
	for _, c := range children {
		if !expired {
			select {
			case <-c.done:
			case <-timer.C:
				expired = true
			}
		}
		select {
		case <-c.done:
			if c.code == 0 {
				reopen = append(reopen, c.id)
			}
		default:
		}
	}
	if a.updating.Load() && len(reopen) > 0 {
		path := reopenAppsPath(a.rt.configDir)
		var earlier []string
		if data, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(data, &earlier)
		}
		reopen = append(reopen, earlier...)
		slices.Sort(reopen)
		reopen = slices.Compact(reopen)
		if data, err := json.Marshal(reopen); err == nil {
			_ = os.WriteFile(path, data, 0o600)
		}
	}
}

// reopenAppsPath names the restart reopen list.
func reopenAppsPath(configDir string) string {
	return filepath.Join(configDir, "app-windows-reopen.json")
}

// sweepWindowsWebViewProfiles cleans leftover app-<id> profile folders from a
// prior uninstall whose shared WebView2 process was still open, while keeping
// every installed app's profile, Default, Local State and legacy per-app data.
// Only the account's own HTML Clay sweeps: a candidate build or a test host on
// HTMLCLAY_CONFIG_BASE has its own app list but shares the WebView2 folder.
func (a *app) sweepWindowsWebViewProfiles() {
	d := a.htmlFileApps
	if standard := standardConfigDir(); d == nil || d.store == nil || standard == "" || a.rt.configDir != standard {
		return
	}
	d.building.Lock()
	defer d.building.Unlock()
	installed := map[string]bool{}
	for _, r := range d.store.List() {
		installed[r.ID] = true
	}
	htmlfileapps.SweepWindowsWebViewProfiles(a.rt.home, installed)
}

// reopenAppWindows opens the windows the last HTML Clay closed to restart. A
// list older than five minutes is from a restart that never came back, so it
// is dropped.
func (a *app) reopenAppWindows() {
	path := reopenAppsPath(a.rt.configDir)
	info, err := os.Stat(path)
	if err != nil {
		return
	}
	data, err := os.ReadFile(path)
	os.Remove(path)
	if err != nil || time.Since(info.ModTime()) > 5*time.Minute {
		return
	}
	var ids []string
	if json.Unmarshal(data, &ids) != nil {
		return
	}
	for _, id := range ids[:min(len(ids), 32)] {
		if r, ok := a.htmlFileApps.store.Get(id); ok {
			if err := a.openAppWindow(r, ""); err != nil {
				a.rt.logger.Printf("HTML file apps: could not reopen %s: %v", r.Name, err)
			}
		}
	}
}

// openAppCommand answers open-app from htmlclay --app: ok, unknown, starting
// (HTML Clay is not serving apps yet), or failed.
func (a *app) openAppCommand(id, token string) string {
	d := a.htmlFileApps
	if !appWindowsInProcess || !htmlfileapps.ValidID(id) || (token != "" && !validActivationToken(token)) {
		return "unknown"
	}
	if d == nil {
		if htmlfileapps.Available() && !appWindowsCanOpen() {
			a.informUser(textAppNoWebViewTitle, textAppNoWebView())
			return "failed"
		}
		return "unknown"
	}
	if d.server == nil {
		return "starting"
	}
	r, ok := d.store.Get(id)
	if !ok {
		return "unknown"
	}
	if err := a.openAppWindow(r, token); err != nil {
		a.rt.logger.Printf("HTML file apps: could not open %s: %v", r.Name, err)
		return "failed"
	}
	return "ok"
}

// validActivationToken: 1 to 200 printable ASCII characters, no spaces.
func validActivationToken(t string) bool {
	if len(t) == 0 || len(t) > 200 {
		return false
	}
	for i := 0; i < len(t); i++ {
		if t[i] <= 0x20 || t[i] > 0x7e {
			return false
		}
	}
	return true
}

// openAppURL opens a link the person clicked in an app window, in the browser.
// The window process starts no programs itself.
func (a *app) openAppURL(r htmlfileapps.Record, raw string) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 8192 || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "mailto") {
		return
	}
	a.launchBrowser(raw)
}

// revealAppFile is the window's Show in Folder.
func (a *app) revealAppFile(r htmlfileapps.Record) {
	if err := a.revealPath(r.DocumentPath); err != nil {
		a.rt.logger.Printf("HTML file apps: could not show %s: %v", r.DocumentPath, err)
	}
}

// raiseKinds are the questions that open the browser dashboard where there is
// no Mac app window: an app's questions and claiming an HTML file.
var raiseKinds = map[string]bool{
	appcore.RequestInstallApp: true, appcore.RequestAppPower: true, appcore.RequestAppCodeChange: true,
	appcore.RequestAppFullAccess: true, appcore.RequestAppUnpinned: true, appcore.RequestClaimDocument: true,
}

// raiseDashboard brings a question forward on a host the Mac app does not
// run: the browser dashboard's Needs you page. A burst of new questions opens
// it once in 10 seconds; the tray's Show opens it at most once in 2.
func (a *app) raiseDashboard(ask confirm.Ask, shown bool) {
	d := a.htmlFileApps
	if a.shell || d == nil || !raiseKinds[ask.Kind] {
		return
	}
	limit := 10 * time.Second
	if shown {
		limit = 2 * time.Second
	}
	d.raiseMu.Lock()
	if time.Since(d.raisedAt) < limit {
		d.raiseMu.Unlock()
		return
	}
	d.raisedAt = time.Now()
	d.raiseMu.Unlock()
	go a.trayDo("dashboard.open", map[string]any{"route": "/needs-you"})
}
