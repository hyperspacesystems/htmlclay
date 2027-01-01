package htmlfileapps

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const lnkTestID = "0123456789abcdef"

// TestWindowsICO wraps PNG bytes in the icon file Windows reads. The bug that
// fails it: writing the PNG without an ICONDIR, so Explorer shows a blank icon
// and a shortcut points at a file that is not an icon at all.
func TestWindowsICO(t *testing.T) {
	png := append(append([]byte{}, pngMagic...), []byte("rest of the picture")...)
	ico, err := BuildICO(png)
	if err != nil {
		t.Fatal(err)
	}
	if len(ico) != 22+len(png) {
		t.Fatalf("icon is %d bytes, want %d", len(ico), 22+len(png))
	}
	if got := binary.LittleEndian.Uint16(ico[0:2]); got != 0 {
		t.Errorf("reserved = %d", got)
	}
	if got := binary.LittleEndian.Uint16(ico[2:4]); got != 1 {
		t.Errorf("type = %d, want 1 (icon)", got)
	}
	if got := binary.LittleEndian.Uint16(ico[4:6]); got != 1 {
		t.Errorf("images = %d, want 1", got)
	}
	if ico[6] != 0 || ico[7] != 0 {
		t.Errorf("size = %d x %d, want 0 x 0 for 256 pixels", ico[6], ico[7])
	}
	if got := binary.LittleEndian.Uint32(ico[14:18]); got != uint32(len(png)) {
		t.Errorf("image bytes = %d, want %d", got, len(png))
	}
	if got := binary.LittleEndian.Uint32(ico[18:22]); got != 22 {
		t.Errorf("image offset = %d, want 22", got)
	}
	if !bytes.Equal(ico[22:], png) {
		t.Error("the image did not survive")
	}
	if _, err := BuildICO([]byte("not a png")); err == nil {
		t.Error("BuildICO took a file that is not a PNG")
	}
}

// TestWindowsLNK writes a shortcut and reads every field back, the way
// InstallIDOf and LauncherOf read one Explorer wrote.
//
// Bugs that fail it: dropping the property store's AppUserModelID, so Windows
// cannot group the app's window and its notifications; leaving the arguments
// without --app, so the shortcut starts Hyperclay Desktop with nothing to open; and
// launching with SW_SHOWNORMAL, which flashes the console window Explorer gave
// htmlclay.exe before it lets the console go.
func TestWindowsLNK(t *testing.T) {
	spec := LNKSpec{
		Target:       `C:\Users\tester\Program Files\Hyperclay Desktop\htmlclay.exe`,
		Arguments:    "--app " + lnkTestID,
		WorkingDir:   `C:\Users\tester\Program Files\Hyperclay Desktop`,
		Name:         "Jöhn's notes",
		IconLocation: `C:\Users\tester\AppData\Local\htmlclay-apps\` + lnkTestID + `\app.ico`,
		AppUserModel: WindowsAppID(lnkTestID),
		IDList:       []byte{0x04, 0x00, 0x1f, 0x50, 0x00, 0x00},
	}
	data, err := BuildLNK(spec)
	if err != nil {
		t.Fatal(err)
	}
	if got := binary.LittleEndian.Uint32(data[0:4]); got != 0x4C {
		t.Fatalf("header size = %#x, want 0x4C", got)
	}
	if got := binary.LittleEndian.Uint32(data[60:64]); got != 7 {
		t.Errorf("ShowCommand = %d, want 7 (SW_SHOWMINNOACTIVE)", got)
	}
	back, err := ParseLNK(data)
	if err != nil {
		t.Fatal(err)
	}
	if back.Target != spec.Target {
		t.Errorf("target = %q, want %q", back.Target, spec.Target)
	}
	if back.Name != spec.Name || back.WorkingDir != spec.WorkingDir || back.IconLocation != spec.IconLocation {
		t.Errorf("strings = %q, %q, %q", back.Name, back.WorkingDir, back.IconLocation)
	}
	if back.Arguments != spec.Arguments {
		t.Errorf("arguments = %q, want %q", back.Arguments, spec.Arguments)
	}
	if back.AppUserModel != WindowsAppID(lnkTestID) {
		t.Errorf("AppUserModelID = %q, want %q", back.AppUserModel, WindowsAppID(lnkTestID))
	}
	if !bytes.Equal(back.IDList, spec.IDList) {
		t.Errorf("IDList = %x, want %x", back.IDList, spec.IDList)
	}
	if got := LNKInstallID(data); got != lnkTestID {
		t.Errorf("LNKInstallID = %q, want %q", got, lnkTestID)
	}
	if _, err := ParseLNK([]byte("not a shortcut")); err == nil {
		t.Error("ParseLNK took a file that is not a Shell Link")
	}
	if _, err := BuildLNK(LNKSpec{Arguments: "--app " + lnkTestID}); err == nil {
		t.Error("BuildLNK wrote a shortcut with no target")
	}
	// A shortcut Hyperclay Desktop did not write carries no install id, so nothing may
	// adopt or trash it.
	foreign, err := BuildLNK(LNKSpec{Target: `C:\Windows\notepad.exe`, Name: "Notepad"})
	if err != nil {
		t.Fatal(err)
	}
	if id := LNKInstallID(foreign); id != "" {
		t.Errorf("LNKInstallID(notepad) = %q, want empty", id)
	}
	// A shortcut with only --app still names its app, so a shortcut written by
	// an older Hyperclay Desktop keeps working.
	older, err := BuildLNK(LNKSpec{Target: `C:\htmlclay.exe`, Arguments: "--app " + lnkTestID})
	if err != nil {
		t.Fatal(err)
	}
	if id := LNKInstallID(older); id != lnkTestID {
		t.Errorf("LNKInstallID(--app only) = %q, want %q", id, lnkTestID)
	}
}

// TestWindowsLNKFiles: a shortcut on disk is a launcher, InstallIDOf reads its
// install id, and one in the Recycle Bin is gone.
func TestWindowsLNKFiles(t *testing.T) {
	folder := t.TempDir()
	data, err := BuildLNK(LNKSpec{Target: `C:\htmlclay.exe`, Arguments: "--app " + lnkTestID, AppUserModel: WindowsAppID(lnkTestID)})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(folder, "Notes.lnk")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if !LauncherPresent(path) {
		t.Fatal("LauncherPresent refused a shortcut on disk")
	}
	if got := InstallIDOf(path); got != lnkTestID {
		t.Fatalf("InstallIDOf = %q, want %q", got, lnkTestID)
	}
	if !LauncherOf(path, lnkTestID) {
		t.Fatal("LauncherOf refused the app's own shortcut")
	}
	if LauncherOf(path, "fedcba9876543210") {
		t.Fatal("LauncherOf adopted another app's shortcut")
	}
	for _, trashed := range []string{
		`C:\Users\tester\$Recycle.Bin\S-1-5-21-1\Notes.lnk`,
		`C:/Users/tester/$Recycle.Bin/S-1-5-21-1/Notes.lnk`,
		`C:\Users\tester\.Trash\Notes.lnk`,
	} {
		if LauncherPresent(trashed) {
			t.Errorf("LauncherPresent(%q) = true, want false", trashed)
		}
		if !InTrash(trashed) {
			t.Errorf("InTrash(%q) = false, want true", trashed)
		}
	}
	for _, kept := range []string{`C:\Users\tester\Documents\Notes.lnk`, "/Users/tester/Applications/Notes.app", ""} {
		if InTrash(kept) {
			t.Errorf("InTrash(%q) = true, want false", kept)
		}
	}
}

// TestWindowsShortcutName: a document title becomes a file name Windows takes.
// Bug that fails it: writing a name with a colon or a trailing dot, or the
// device name NUL, which makes the shortcut impossible to create.
func TestWindowsShortcutName(t *testing.T) {
	cases := map[string]string{
		"My notes":     "My notes",
		"a:b/c*d":      "a-b-c d",
		"  Trim me.  ": "Trim me",
		"":             "App",
		"CON":          "_CON",
		"lpt1":         "_lpt1",
		"COM10":        "COM10",
		"....":         "App",
		"a  b":         "a b",
		"Q1: what?":    "Q1- what",
	}
	for in, want := range cases {
		if got := WindowsShortcutName(in); got != want {
			t.Errorf("WindowsShortcutName(%q) = %q, want %q", in, got, want)
		}
	}
	for _, in := range []string{"a:b", "trailing.", "NUL", "CON"} {
		if got := WindowsShortcutName(in); strings.ContainsAny(got, `<>:"/\|?*`) || strings.HasSuffix(got, ".") || got == "" {
			t.Errorf("WindowsShortcutName(%q) = %q, which Windows refuses", in, got)
		}
	}
}

// TestWindowsPaths: the folders a shortcut, an icon and an app's own data live
// in follow the account's AppData.
func TestWindowsPaths(t *testing.T) {
	t.Setenv("APPDATA", "")
	t.Setenv("LOCALAPPDATA", "")
	home := filepath.Join(string(filepath.Separator), "Users", "tester")
	want := filepath.Join(home, "AppData", "Roaming", "Microsoft", "Windows", "Start Menu", "Programs", "Hyperclay Desktop Apps")
	if got := WindowsAppsFolder(home); got != want {
		t.Errorf("WindowsAppsFolder = %q, want %q", got, want)
	}
	data := filepath.Join(home, "AppData", "Local", "htmlclay-apps", lnkTestID)
	if got := WindowsAppDataDir(home, lnkTestID); got != data {
		t.Errorf("WindowsAppDataDir = %q, want %q", got, data)
	}
	if got := WindowsIconPath(home, lnkTestID); got != filepath.Join(data, "app.ico") {
		t.Errorf("WindowsIconPath = %q", got)
	}
	if got := WindowsAppID(lnkTestID); got != WindowsAppIDPrefix+lnkTestID {
		t.Errorf("WindowsAppID = %q", got)
	}
	shared := filepath.Join(home, "AppData", "Local", "htmlclay-apps", "webview")
	if got := WindowsWebViewSharedDir(home); got != shared {
		t.Errorf("WindowsWebViewSharedDir = %q, want %q", got, shared)
	}
	wantPaths := []string{
		filepath.Join(shared, "EBWebView", "WV2Profile_app-"+lnkTestID),
		filepath.Join(shared, "EBWebView", "app-"+lnkTestID),
		filepath.Join(shared, "app-"+lnkTestID),
		data,
	}
	if got := AppDataPaths(home, WindowsAppID(lnkTestID)); !slices.Equal(got, wantPaths) {
		t.Errorf("AppDataPaths = %v, want %v", got, wantPaths)
	}
	if got := AppDataPaths(home, WindowsAppID("nope")); got != nil {
		t.Errorf("AppDataPaths(foreign id) = %v, want nil", got)
	}
	if got := AppDataPaths(home, BundleIDPrefix+lnkTestID); len(got) == 0 {
		t.Errorf("AppDataPaths(Mac id) = %v", got)
	}
	if m := windowsBundleID.FindStringSubmatch(WindowsAppID(lnkTestID)); len(m) != 2 || m[1] != lnkTestID {
		t.Errorf("windowsBundleID matched %v", m)
	}
}

// TestGlobalAllowedOnWindows: a page cannot take a shortcut that Windows or the
// window in front uses. Bug that fails it: allowing Ctrl+C or Alt+F4 as a
// global shortcut, so the app takes a key every program needs.
func TestGlobalAllowedOnWindows(t *testing.T) {
	cases := map[string]bool{
		"CmdOrCtrl+Shift+J": true,
		"Ctrl+Alt+K":        true,
		"Alt+Shift+D":       true,
		"Ctrl+F5":           true,
		"Ctrl+C":            false,
		"Ctrl+Return":       false,
		"Shift+A":           false,
		"A":                 false,
		"Alt+F4":            false,
		"Alt+Space":         false,
		"Alt+Escape":        false,
		"CmdOrCtrl+Shift+G": true,
	}
	for text, want := range cases {
		a, ok := ParseAccelerator(text)
		if !ok {
			t.Fatalf("ParseAccelerator(%q) failed", text)
		}
		if got := a.GlobalAllowedOn("windows"); got != want {
			t.Errorf("GlobalAllowedOn(windows, %q) = %v, want %v", text, got, want)
		}
	}
	// macOS keeps its own rules.
	mac, _ := ParseAccelerator("Ctrl+Shift+J")
	if !mac.GlobalAllowedOn("darwin") {
		t.Error("GlobalAllowedOn(darwin, Ctrl+Shift+J) = false")
	}
	plain, _ := ParseAccelerator("Shift+A")
	if plain.GlobalAllowedOn("darwin") {
		t.Error("GlobalAllowedOn(darwin, Shift+A) = true")
	}
}

// TestWindowsAvailableOnEnabled: Windows installs HTML file apps, so the gate
// every OS check reads says so. Bug that fails it: leaving "windows" out of
// AvailableOn, which keeps the Programs menu and runs programs there.
func TestWindowsAvailableOnEnabled(t *testing.T) {
	if !AvailableOn("windows") {
		t.Fatal(`AvailableOn("windows") = false, want true`)
	}
}

// At start, a Windows shortcut is pointed at the program running now, written
// over in place so its name and place in the Start Menu stay; a target that
// differs only in letter case is the same program, and another app's shortcut
// is never rewritten. Bugs that fail it: never rewriting, rewriting at every
// start, or rewriting a shortcut that names another install.
func TestRepairLNKPointsAtTheRunningProgram(t *testing.T) {
	spec := func(target string) LNKSpec {
		return LNKSpec{Target: target, Arguments: "--app " + lnkTestID, WorkingDir: filepath.Dir(target), Name: "Notes", AppUserModel: WindowsAppID(lnkTestID)}
	}
	path := filepath.Join(t.TempDir(), "Notes.lnk")
	old, err := BuildLNK(spec(`C:\Users\tester\AppData\Local\Programs\Hyperclay Desktop 2.0\htmlclay.exe`))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, old, 0o644); err != nil {
		t.Fatal(err)
	}
	now := `C:\Users\tester\AppData\Local\Programs\Hyperclay Desktop\htmlclay.exe`
	if changed, err := RepairLNK(path, spec(now), lnkTestID); err != nil || !changed {
		t.Fatalf("repair = %v, %v, want a rewrite", changed, err)
	}
	data, _ := os.ReadFile(path)
	back, err := ParseLNK(data)
	if err != nil {
		t.Fatal(err)
	}
	if back.Target != now || back.Arguments != "--app "+lnkTestID || back.AppUserModel != WindowsAppID(lnkTestID) {
		t.Fatalf("repaired shortcut = %+v", back)
	}
	if changed, err := RepairLNK(path, spec(strings.ToUpper(now)), lnkTestID); err != nil || changed {
		t.Fatalf("same program in other letter case = %v, %v, want nothing to do", changed, err)
	}
	if _, err := RepairLNK(path, spec(now), "fedcba9876543210"); err == nil {
		t.Fatal("repaired a shortcut that names another install")
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(after, data) {
		t.Fatal("a refused repair changed the shortcut")
	}
}

// TestWindowsWebViewProfilesAndLegacyData guards W3.2's layout, zero-data-loss
// rule for pre-W3 apps, profile deletion paths on uninstall, and startup sweep:
//   - A new or icon-only app routes to WindowsWebViewSharedDir with profile
//     "app-<id>".
//   - A pre-W3 app that already has <appDir>/EBWebView or <appDir>/Default
//     keeps its own folder (profile "") so localStorage, IndexedDB and
//     DPAPI-encrypted cookies stay intact on first start after updating.
//   - AppDataPaths includes a validated recorded profile directory and the
//     app-<id> profile slots while rejecting Default, EBWebView, sharedDir,
//     traversal and another app's profile.
//   - SweepWindowsWebViewProfiles deletes only uninstalled app-<id> profile
//     folders and never deletes an installed app's profile, Default, Local
//     State, or legacy per-app folders.
//
// Bugs that fail it: routing a pre-W3 app to the shared folder without its old
// storage (data loss), returning sharedDir or Default in AppDataPaths (wiping
// sibling apps on uninstall), or sweeping an installed app's profile at startup.
func TestWindowsWebViewProfilesAndLegacyData(t *testing.T) {
	localAppData := t.TempDir()
	t.Setenv("LOCALAPPDATA", localAppData)
	home := t.TempDir()

	const (
		newID     = "0123456789abcdef"
		legacyEB  = "1111222233334444"
		legacyDef = "5555666677778888"
		goneID    = "9999aaaabbbbcccc"
	)

	// An app folder holding only app.ico and window.json (no pre-W3 WebView2
	// folder) uses the shared WebView2 folder with profile "app-<id>".
	newAppDir := WindowsAppDataDir(home, newID)
	if err := os.MkdirAll(newAppDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newAppDir, "app.ico"), []byte("ico"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newAppDir, "window.json"), []byte(`{"width":900}`), 0o644); err != nil {
		t.Fatal(err)
	}
	shared := WindowsWebViewSharedDir(home)
	gotDir, gotProf, legacy := WindowsWebViewTarget(home, newID)
	if gotDir != shared || gotProf != "app-"+newID || legacy {
		t.Fatalf("new app target = (%q, %q, %v), want (%q, %q, false)", gotDir, gotProf, legacy, shared, "app-"+newID)
	}

	// Pre-W3 app with <appDir>/EBWebView keeps its own folder and cookies/IndexedDB/localStorage.
	ebAppDir := WindowsAppDataDir(home, legacyEB)
	ebStorage := filepath.Join(ebAppDir, "EBWebView", "Default", "Local Storage", "leveldb")
	ebCookies := filepath.Join(ebAppDir, "EBWebView", "Default", "Network", "Cookies")
	ebIDB := filepath.Join(ebAppDir, "EBWebView", "Default", "IndexedDB", "http_localhost.indexeddb.leveldb")
	for _, dir := range []string{ebStorage, filepath.Dir(ebCookies), ebIDB} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(ebCookies, []byte("encrypted-cookie-db"), 0o600); err != nil {
		t.Fatal(err)
	}
	gotDir, gotProf, legacy = WindowsWebViewTarget(home, legacyEB)
	if gotDir != ebAppDir || gotProf != "" || !legacy {
		t.Fatalf("pre-W3 EBWebView target = (%q, %q, %v), want (%q, \"\", true)", gotDir, gotProf, legacy, ebAppDir)
	}

	// Pre-W3 app with <appDir>/Default directly also keeps its own folder.
	defAppDir := WindowsAppDataDir(home, legacyDef)
	if err := os.MkdirAll(filepath.Join(defAppDir, "Default", "Local Storage"), 0o755); err != nil {
		t.Fatal(err)
	}
	gotDir, gotProf, legacy = WindowsWebViewTarget(home, legacyDef)
	if gotDir != defAppDir || gotProf != "" || !legacy {
		t.Fatalf("pre-W3 Default target = (%q, %q, %v), want (%q, \"\", true)", gotDir, gotProf, legacy, defAppDir)
	}

	// Recorded profile validation accepts Profile N and app-<same id>, and rejects
	// shared roots, Default, traversal, and another app's profile.
	numbered := filepath.Join(shared, "EBWebView", "Profile 2")
	if err := WindowsRecordProfilePath(newAppDir, shared, newID, numbered); err != nil {
		t.Fatalf("WindowsRecordProfilePath(Profile 2): %v", err)
	}
	if got := WindowsRecordedProfilePath(home, newID); got != numbered {
		t.Fatalf("WindowsRecordedProfilePath = %q, want %q", got, numbered)
	}
	paths := AppDataPaths(home, WindowsAppID(newID))
	if len(paths) == 0 || paths[0] != numbered || paths[len(paths)-1] != newAppDir {
		t.Fatalf("AppDataPaths with recorded profile = %v", paths)
	}
	for _, p := range paths {
		if p == shared || p == filepath.Join(shared, "EBWebView") {
			t.Fatalf("AppDataPaths named shared WebView2 root %q", p)
		}
	}
	for _, bad := range []string{
		shared,
		filepath.Join(shared, "EBWebView"),
		filepath.Join(shared, "EBWebView", "Default"),
		filepath.Join(shared, "EBWebView", "Local State"),
		filepath.Join(shared, "EBWebView", "app-"+legacyEB),
		filepath.Join(shared, "EBWebView", "WV2Profile_app-"+legacyEB),
		filepath.Join(shared, "EBWebView", "..", legacyEB),
		"relative/Profile 1",
	} {
		if ValidAppProfileDir(shared, newID, bad) {
			t.Fatalf("ValidAppProfileDir accepted %q", bad)
		}
	}

	// Startup sweep removes uninstalled app-<goneID> profiles while preserving
	// installed app-<newID>, Default, Local State, and legacy <ebAppDir>/EBWebView.
	// WebView2 itself keeps a named profile in WV2Profile_<name> (seen in the
	// Windows VM pass), so uninstall and the sweep find that folder too.
	wv2Prof := filepath.Join(shared, "EBWebView", "WV2Profile_app-"+newID)
	if !ValidAppProfileDir(shared, newID, wv2Prof) {
		t.Fatalf("ValidAppProfileDir refused WebView2's own folder %q", wv2Prof)
	}
	if paths := AppDataPaths(home, WindowsAppID(newID)); !slices.Contains(paths, wv2Prof) {
		t.Fatalf("AppDataPaths = %v, want WebView2's own folder %q", paths, wv2Prof)
	}
	installedProf := filepath.Join(shared, "EBWebView", "app-"+newID)
	goneProf := filepath.Join(shared, "EBWebView", "app-"+goneID)
	goneWV2 := filepath.Join(shared, "EBWebView", "WV2Profile_app-"+goneID)
	defaultProf := filepath.Join(shared, "EBWebView", "Default")
	localState := filepath.Join(shared, "EBWebView", "Local State")
	for _, dir := range []string{installedProf, wv2Prof, goneProf, goneWV2, defaultProf} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(localState, []byte(`{"os_crypt":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if removed := SweepWindowsWebViewProfiles(home, nil); len(removed) != 0 {
		t.Fatalf("nil installed set removed %v", removed)
	}
	removed := SweepWindowsWebViewProfiles(home, map[string]bool{newID: true, legacyEB: true})
	if len(removed) != 2 || !slices.Contains(removed, goneProf) || !slices.Contains(removed, goneWV2) {
		t.Fatalf("SweepWindowsWebViewProfiles removed %v, want %s and %s", removed, goneProf, goneWV2)
	}
	for _, gone := range []string{goneProf, goneWV2} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("uninstalled profile %s survived startup sweep", gone)
		}
	}
	for _, keep := range []string{installedProf, wv2Prof, defaultProf, localState, ebCookies} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("startup sweep lost %s: %v", keep, err)
		}
	}
}
