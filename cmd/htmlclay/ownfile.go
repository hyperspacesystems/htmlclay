package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/panphora/htmlclay/internal/ownfile"
	"github.com/panphora/htmlclay/internal/server"
	"github.com/panphora/htmlclay/internal/update"
)

// This file gives the app's own file the name Hyperclay Desktop has now
// (internal/ownfile). On Windows and Linux the program does it itself, right
// after it holds the single-instance lock. On macOS the Swift app asks its host
// at its own start, before AppKit runs (ownfile_darwin.go).

// ownFileOS and ownProgram are the platform and the program running now; tests
// replace them.
var (
	ownFileOS  = runtime.GOOS
	ownProgram = update.InstallPath
)

// nameRestartWithin is how long after an update the one extra restart may still
// come. Past it a person is likely at work, so the name waits for the next start.
var nameRestartWithin = 30 * time.Second

// newNameTarget is the program running now and where it belongs under the new
// name. ok is false for a build that is not a release, for a run without the
// tray, which something else started and watches, and for a folder this account
// cannot write to.
func (a *app) newNameTarget() (exe, target string, ok bool) {
	if a.shell || a.noTray || updateChannel == "" {
		return "", "", false
	}
	exe, err := ownProgram()
	if err != nil {
		return "", "", false
	}
	target, ok = ownfile.Target(ownFileOS, exe)
	return exe, target, ok && nameFree(exe, target)
}

// nameFree reports whether file could be renamed to target now.
func nameFree(file, target string) bool {
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		return false
	}
	return update.CheckWritable(file) == nil
}

// takeNewName renames the program and starts it again from there with the same
// arguments. True means the caller exits; false means this run goes on under
// the name it has, and a later start tries again.
func (a *app) takeNewName() bool {
	exe, target, ok := a.newNameTarget()
	if !ok || update.InProgress(update.UpdatesDir(a.rt.configDir)) {
		return false
	}
	a.noteRenamedFrom(exe)
	if err := ownfile.Take(exe, target); err != nil {
		a.dropRenamedFrom()
		a.rt.logger.Printf("Keeping the file name %s: %v", exe, err)
		return false
	}
	a.rt.logger.Printf("Renamed %s to %s", exe, target)
	if err := a.runRenamed(exe, target, renamedArgs(os.Args[1:], os.Getpid())); err != nil {
		a.dropRenamedFrom()
		if back := os.Rename(target, exe); back != nil {
			a.rt.logger.Printf("Could not give %s its old name back: %v", target, back)
		}
		a.rt.logger.Printf("Could not start %s, so the program keeps its old name: %v", target, err)
		return false
	}
	return true
}

// renamedArgs is what the renamed program is started with: the arguments of this
// run, and this process to wait for in place of any it waited for itself.
func renamedArgs(args []string, pid int) []string {
	out := []string{"--after-pid=" + strconv.Itoa(pid)}
	for _, arg := range args {
		if !strings.HasPrefix(strings.TrimLeft(arg, "-"), "after-pid=") {
			out = append(out, arg)
		}
	}
	return out
}

// renamedFromFile lists the program's old paths, one on each line, until their
// shortcuts have followed. Only Windows writes it: its shortcuts name the
// program's path.
const renamedFromFile = "renamed-from.txt"

func (a *app) noteRenamedFrom(exe string) {
	if ownFileOS != "windows" {
		return
	}
	list := strings.Join(append(a.renamedFrom(), exe), "\n")
	if err := os.WriteFile(filepath.Join(a.rt.configDir, renamedFromFile), []byte(list), 0o600); err != nil {
		a.rt.logger.Printf("Could not note the program's old path: %v", err)
	}
}

func (a *app) dropRenamedFrom() { os.Remove(filepath.Join(a.rt.configDir, renamedFromFile)) }

func (a *app) renamedFrom() []string {
	data, _ := os.ReadFile(filepath.Join(a.rt.configDir, renamedFromFile))
	return strings.FieldsFunc(string(data), func(r rune) bool { return r == '\n' })
}

// waitsForNewName reports whether this run is an update whose file still has the
// old name, so it restarts once more when the verdict is in. Files the person
// asked for open after that restart and not twice.
func (a *app) waitsForNewName() bool {
	_, _, ok := a.newNameTarget()
	return ok && a.judgedAtStart
}

// quietForRestart reports whether a restart now costs the person nothing: every
// edit is saved and nothing they started is running.
func (a *app) quietForRestart() bool {
	names, answered := a.unsavedDocuments()
	return answered && len(names) == 0 && len(a.workARestartStops()) == 0
}

// closedForRestart stops taking saves once every one in flight is written. False
// means saves kept coming, or another restart holds the app, and nothing changed.
// It waits for the pause first, because closing the app windows is seen.
func (a *app) closedForRestart() bool {
	if !waitQuiet(&a.rt.writesInFlight, updateQuietFor, updateQuietLimit) || !a.updating.CompareAndSwap(false, true) {
		return false
	}
	if a.rt.ls != nil {
		a.rt.ls.FlushOpenSheets(server.FlushWait)
	}
	a.saveAppWindowsBeforeRestart()
	if !waitQuiet(&a.rt.writesInFlight, updateQuietFor, updateQuietLimit) || !a.drainWrites(updateQuietLimit) {
		a.cancelRestart()
		return false
	}
	return true
}

// restartForNewName is the one restart after an update that lets the program
// take its new name while nobody has started working yet. False means it did
// not restart and the next start renames it.
func (a *app) restartForNewName() bool {
	if !a.waitsForNewName() {
		return false
	}
	dir := update.UpdatesDir(a.rt.configDir)
	for deadline := time.Now().Add(nameRestartWithin); update.InProgress(dir) || !a.quietForRestart() || !a.closedForRestart(); time.Sleep(500 * time.Millisecond) {
		if time.Now().After(deadline) {
			a.rt.logger.Printf("Not restarting for the new file name now; the next start takes it")
			return false
		}
	}
	a.rt.logger.Printf("Restarting once more so the program takes its new name")
	if a.rt.restartHost != nil {
		a.rt.restartHost()
		return true
	}
	exe, err := ownProgram()
	if err == nil {
		_, err = update.StartDetached(exe, "--after-pid="+strconv.Itoa(os.Getpid()))
	}
	if err != nil {
		a.cancelRestart()
		a.rt.logger.Printf("Could not restart for the new file name: %v", err)
		return false
	}
	a.shutdown()
	os.Exit(0)
	return true
}

// openCarried opens the files the launch that installed this version was asked
// to open.
func (a *app) openCarried() {
	for _, path := range a.takeOpenAfterUpdate() {
		a.rt.logger.Printf("Opening file from before the update: %s", path)
		a.openFile(path)
	}
}

// nameDue answers name-due, which the Mac app asks after an update: "yes" when
// it may restart now so its bundle takes the new name, "wait" while the update
// is being judged or something is unsaved or running, "no" when the name stays.
func (a *app) nameDue() string {
	if !a.shell || !a.judgedAtStart {
		return "no"
	}
	exe, err := shellInstallPath()
	bundle, inBundle := appBundleFor(exe)
	if err != nil || !inBundle {
		return "no"
	}
	target, ok := ownfile.Target("darwin", bundle)
	if !ok || !nameFree(bundle, target) {
		return "no"
	}
	if update.InProgress(update.UpdatesDir(a.rt.configDir)) || !a.quietForRestart() {
		return "wait"
	}
	return "yes"
}
