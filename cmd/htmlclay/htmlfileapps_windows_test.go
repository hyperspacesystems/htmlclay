//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

const windowsAppPage = `<!DOCTYPE html><html><head><title>Focus &amp; Timer</title></head><body>0</body></html>`

// answerInstallWindows answers the first install question with Install once it
// appears.
func answerInstallWindows(t *testing.T, a *app) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, p := range a.registry().Pending() {
			if p.Ask.Kind == appcore.RequestInstallApp {
				if err := a.registry().Answer(p.ID, p.Revision, installAnswerInstall, "", ""); err != nil {
					t.Errorf("answer: %v", err)
				}
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("no install question was asked")
}

// TestWindowsProgramsRetiredAndBannerMigration: a Windows host with a legacy 2.0
// program registered says HTML file apps are available, shows the one-time
// retirement banner, forgets it once the person dismisses it, and answers the
// old command with text that does not name the Mac. Bugs that fail it: leaving
// "windows" out of the availability gate, so programs keep running there, or the
// dismissal not reaching the saved config.
func TestWindowsProgramsRetiredAndBannerMigration(t *testing.T) {
	home := evalTempHome(t)
	cfgBase := t.TempDir()
	a := newTestAppAs(t, home, cfgBase, true)
	if _, err := a.rt.cfg.AddHelperProgram("search", writeTestProgram(t, t.TempDir(), "search", 0o755)); err != nil {
		t.Fatal(err)
	}
	if err := a.rt.cfg.Save(); err != nil {
		t.Fatal(err)
	}

	snapshot := a.facts()
	if !snapshot.Host.AppsAvailable {
		t.Fatal("the Windows snapshot does not say HTML file apps are available")
	}
	if !snapshot.ProgramsRetiredNotice {
		t.Fatal("a Windows person with a registered program is not due the retirement banner")
	}

	if refusal := a.runEffect(context.Background(), appcore.Effect{
		Type:  "prefs.set",
		Key:   "programsRetiredNotice",
		Value: json.RawMessage("true"),
	}); refusal != nil {
		t.Fatalf("prefs.set programsRetiredNotice refused: %+v", refusal)
	}
	if a.facts().ProgramsRetiredNotice {
		t.Fatal("the dismissed banner is still due")
	}
	a.shutdown()

	reloaded := newTestAppAs(t, evalTempHome(t), cfgBase, true)
	if len(reloaded.rt.cfg.HelperProgramList()) == 0 {
		t.Fatal("the legacy program did not survive the reload")
	}
	if reloaded.facts().ProgramsRetiredNotice {
		t.Fatal("the dismissal did not survive a reload")
	}

	var out, errs bytes.Buffer
	if code := runTrust(filepath.Join(t.TempDir(), "trust"), home, []string{"programs", "enable"}, &out, &errs); code != trustExitFailed {
		t.Fatalf("programs enable = %d, want %d: %s", code, trustExitFailed, errs.String())
	}
	if text := errs.String(); text == "" || strings.Contains(text, "Mac") {
		t.Fatalf("programs enable said %q, want text written for every platform", text)
	}

	if !inTrash(`C:\$Recycle.Bin\S-1-5-21\Shortcut.lnk`) {
		t.Fatal("a shortcut in the Recycle Bin is not recognized as trashed")
	}
}

// TestWindowsInstallRenameUninstallShortcutLifecycle: installing an HTML file app
// on Windows writes a Start Menu shortcut carrying the app's AppUserModelID and
// its icon under the account's local AppData, renaming replaces that shortcut
// with one under the new name, and uninstalling trashes it, removes the app's
// data folder and leaves the HTML file alone. Bugs that fail it: writing the
// shortcut without the AppUserModelID, so Windows cannot group the app's window,
// keeping the old shortcut after a rename, and uninstalling the HTML file with
// the app.
func TestWindowsInstallRenameUninstallShortcutLifecycle(t *testing.T) {
	localAppData := t.TempDir()
	t.Setenv("LOCALAPPDATA", localAppData)
	t.Setenv("APPDATA", t.TempDir())

	var opened, trashed []string
	savedCanOpen, savedOpen, savedTrash := appWindowsCanOpen, openAppWith, trashPath
	appWindowsCanOpen = func() bool { return true }
	openAppWith = func(_ *app, r htmlfileapps.Record) error {
		opened = append(opened, r.ID)
		return nil
	}
	trashFolder := t.TempDir()
	trashPath = func(path string) error {
		trashed = append(trashed, path)
		return os.Rename(path, filepath.Join(trashFolder, strconv.Itoa(len(trashed))+"-"+filepath.Base(path)))
	}
	t.Cleanup(func() { appWindowsCanOpen, openAppWith, trashPath = savedCanOpen, savedOpen, savedTrash })

	home := evalTempHome(t)
	a := newShellTestApp(t, home)
	a.startHTMLFileApps()
	if a.htmlFileApps == nil {
		t.Fatal("startHTMLFileApps left htmlFileApps nil")
	}
	folder := a.htmlFileApps.appsFolder
	if filepath.Base(folder) != "Hyperclay Desktop Apps" {
		t.Fatalf("the shortcut folder is %s, want Hyperclay Desktop Apps", folder)
	}

	doc := filepath.Join(home, "timer.htmlclay")
	writeTestFile(t, doc, windowsAppPage)
	go answerInstallWindows(t, a)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatalf("install: %v", err)
	}
	record, ok := a.htmlFileApps.store.ForDocument(doc)
	if !ok {
		t.Fatal("the app was not installed")
	}
	installed := filepath.Join(folder, "Focus & Timer.lnk")
	if _, err := os.Stat(installed); err != nil {
		t.Fatalf("the shortcut was not written: %v", err)
	}
	if got := htmlfileapps.InstallIDOf(installed); got != record.ID {
		t.Fatalf("the shortcut's AppUserModelID names %q, want %q", got, record.ID)
	}
	icon := filepath.Join(localAppData, "htmlclay-apps", record.ID, "app.ico")
	if _, err := os.Stat(icon); err != nil {
		t.Fatalf("the app's icon was not written: %v", err)
	}
	if len(opened) != 1 || opened[0] != record.ID {
		t.Fatalf("opened %v, want the app just installed", opened)
	}

	// Simulate WebView2 creating the app's profile inside the shared folder plus
	// a sibling installed app's profile that must survive uninstalling this app.
	shared := htmlfileapps.WindowsWebViewSharedDir(home)
	ownProfile := filepath.Join(shared, "EBWebView", htmlfileapps.WindowsProfileName(record.ID))
	siblingProfile := filepath.Join(shared, "EBWebView", "app-fedcba9876543210")
	for _, dir := range []string{ownProfile, siblingProfile} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := htmlfileapps.WindowsRecordProfilePath(htmlfileapps.WindowsAppDataDir(home, record.ID), shared, record.ID, ownProfile); err != nil {
		t.Fatal(err)
	}

	if refusal := a.runAppEffect(appcore.Effect{Type: "app.rename", DocumentID: record.ID, Name: "Renamed Timer"}); refusal != nil {
		t.Fatalf("app.rename refused: %+v", refusal)
	}
	renamed, ok := a.htmlFileApps.store.Get(record.ID)
	if !ok || renamed.Name != "Renamed Timer" {
		t.Fatalf("renamed = %+v, %v", renamed, ok)
	}
	if _, err := os.Stat(installed); !os.IsNotExist(err) {
		t.Fatalf("the old shortcut %s is still there: %v", installed, err)
	}
	replaced := filepath.Join(folder, "Renamed Timer.lnk")
	if _, err := os.Stat(replaced); err != nil {
		t.Fatalf("the renamed shortcut was not written: %v", err)
	}
	if got := htmlfileapps.InstallIDOf(replaced); got != record.ID {
		t.Fatalf("the renamed shortcut names %q, want %q", got, record.ID)
	}
	if len(trashed) != 1 || trashed[0] != installed {
		t.Fatalf("trashed %v, want %s", trashed, installed)
	}

	if refusal := a.runAppEffect(appcore.Effect{Type: "app.uninstall", DocumentID: record.ID}); refusal != nil {
		t.Fatalf("app.uninstall refused: %+v", refusal)
	}
	if len(trashed) != 2 || trashed[1] != replaced {
		t.Fatalf("trashed %v, want %s after it", trashed, replaced)
	}
	if _, err := os.Stat(replaced); !os.IsNotExist(err) {
		t.Fatalf("the shortcut %s survived the uninstall: %v", replaced, err)
	}
	if _, ok := a.htmlFileApps.store.Get(record.ID); ok {
		t.Fatal("the app's record is still there")
	}
	appData := filepath.Join(localAppData, "htmlclay-apps", record.ID)
	waitFor(t, "the app's data folder and WebView2 profile to be removed", func() bool {
		_, errApp := os.Stat(appData)
		_, errProf := os.Stat(ownProfile)
		return os.IsNotExist(errApp) && os.IsNotExist(errProf)
	})
	if _, err := os.Stat(siblingProfile); err != nil {
		t.Fatalf("uninstall removed another app's WebView2 profile: %v", err)
	}
	after, err := os.ReadFile(doc)
	if err != nil || string(after) != windowsAppPage {
		t.Fatalf("the HTML file changed: %v", err)
	}
}
