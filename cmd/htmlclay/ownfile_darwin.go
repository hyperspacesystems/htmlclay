package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/ownfile"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/update"
	"golang.org/x/sys/unix"
)

// ourMacApp reports whether bundle is a release of this app, signed by its own
// Apple team. Tests replace it.
var ourMacApp = func(bundle string) bool {
	const requirement = `=identifier "com.htmlclay.HTMLClay" and anchor apple generic and certificate leaf[subject.OU] = "JC7YGGXYKH"`
	return exec.Command("/usr/bin/codesign", "--verify", "--ignore-resources", "-R", requirement, bundle).Run() == nil
}

// macAppFolders are the folders an installed Mac app is in. Tests replace it.
var macAppFolders = func() []string {
	folders := []string{"/Applications"}
	if home, err := os.UserHomeDir(); err == nil {
		folders = append(folders, filepath.Join(home, "Applications"))
	}
	return folders
}

// takeNewNameDispatch is `htmlclay-host take-new-name`, which the Mac app runs at
// its very start, before AppKit. It prints one line: "moved <app>" when the app
// is there now, and "stay" when nothing changes for this run.
func takeNewNameDispatch(argv []string) (int, bool) {
	if len(argv) != 2 || argv[1] != "take-new-name" {
		return 0, false
	}
	fmt.Println(takeMacName())
	return 0, true
}

func takeMacName() string {
	bundle, ok := bundledMacHost()
	if !ok || strings.Contains(bundle, "/AppTranslocation/") {
		return "stay"
	}
	configDir, err := config.Dir()
	if err != nil || !updateSettles(update.UpdatesDir(configDir), bundle) {
		return "stay"
	}
	// The lock says no copy of the app is running. With no config folder none
	// ever has, and making one here would hide a first run from the app.
	if _, err := os.Stat(configDir); err == nil {
		si := platform.NewSingleInstance(configDir)
		if primary, err := si.TryLock(); err != nil || !primary {
			return "stay"
		}
		defer si.Unlock()
	}
	return settleMacCopies(bundle)
}

// olderUpdateWithin is how long a new download waits for the older copy's update.
var olderUpdateWithin = 60 * time.Second

// updateSettles reports whether no update is being installed or judged. An older
// copy that was just asked to quit installs its waiting update first, so a new
// download beside it waits for that. The copy being judged never waits.
func updateSettles(dir, bundle string) bool {
	if filepath.Base(bundle) == ownfile.OldBundle || len(oldMacCopies(bundle)) == 0 {
		return !update.InProgress(dir)
	}
	for deadline := time.Now().Add(olderUpdateWithin); update.InProgress(dir); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			return false
		}
	}
	return true
}

// settleMacCopies leaves one app: the newest, under the new name, with a hidden
// link at each old path. Only a copy in an Applications folder, or beside this
// one, is touched, and only when both are releases.
func settleMacCopies(bundle string) string {
	target, oldName := ownfile.Target("darwin", bundle)
	if !oldName {
		answer := "stay"
		for _, old := range oldMacCopies(bundle) {
			if err := mergeMacCopies(old, bundle); err != nil {
				fmt.Fprintf(os.Stderr, "htmlclay: the older app stays at %s: %v\n", old, err)
				continue
			}
			answer = "moved " + bundle
		}
		return answer
	}
	if isAppBundle(target) {
		if !ourMacApp(bundle) || !ourMacApp(target) {
			return "stay"
		}
		if err := mergeMacCopies(bundle, target); err != nil {
			fmt.Fprintf(os.Stderr, "htmlclay: two copies stay, %s and %s: %v\n", bundle, target, err)
			return "stay"
		}
		return "moved " + target
	}
	if err := takeMacPath(bundle, target); err != nil {
		fmt.Fprintf(os.Stderr, "htmlclay: keeping the name %s: %v\n", bundle, err)
		return "stay"
	}
	return "moved " + target
}

// mergeMacCopies leaves one app of the two, the newer one, at bundle's path. A
// Dock icon and an alias follow the folder they were made for, even into the
// Trash, so the folder at old is the one that stays: when bundle is not older the
// two swap their contents first, then bundle goes to the Trash and old takes its
// path. Nothing has changed after an error.
func mergeMacCopies(old, bundle string) error {
	if err := update.CheckWritable(old); err != nil {
		return err
	}
	swap := func() error { return nil }
	if !newerBundle(old, bundle) {
		swap = func() error {
			return unix.RenamexNp(filepath.Join(old, "Contents"), filepath.Join(bundle, "Contents"), unix.RENAME_SWAP)
		}
	}
	if err := swap(); err != nil {
		return err
	}
	if err := trashPath(bundle); err != nil {
		return errors.Join(err, swap())
	}
	return takeMacPath(old, bundle)
}

func takeMacPath(old, target string) error {
	if err := ownfile.Take(old, target); err != nil {
		return err
	}
	if err := ownfile.LeaveLink(old, target); err != nil {
		fmt.Fprintf(os.Stderr, "htmlclay: could not leave a link at %s: %v\n", old, err)
	}
	return nil
}

// oldMacCopies lists the releases of this app that still have the old name,
// beside bundle and, when bundle is installed, in the Applications folders.
func oldMacCopies(bundle string) []string {
	folders := []string{filepath.Dir(bundle)}
	installed := macAppFolders()
	for _, dir := range installed {
		if dir == folders[0] {
			folders = installed
			break
		}
	}
	var found []string
	for _, dir := range folders {
		old := filepath.Join(dir, ownfile.OldBundle)
		if isAppBundle(old) && ourMacApp(old) && ourMacApp(bundle) {
			found = append(found, old)
		}
	}
	return found
}

// isAppBundle is false for a link, which is what the old path becomes.
func isAppBundle(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

// newerBundle reports whether a holds a newer version than b. A version that
// cannot be read is not newer.
func newerBundle(a, b string) bool {
	va, errA := update.BundleVersion(a)
	vb, errB := update.BundleVersion(b)
	return errA == nil && errB == nil && update.IsStrictVersion(va) && update.IsStrictVersion(vb) &&
		(&update.Release{Version: va}).Newer(vb)
}

// openAfterExit is the host's half of the app's restart for its new name:
// `htmlclay-host --after-pid=N` waits for the app to quit and opens it again. An
// app that does not quit, because the person cancelled, is left alone.
func openAfterExit(pid int, shellStdin, noTray bool) (int, bool) {
	bundle, mac := bundledMacHost()
	if pid <= 0 || shellStdin || noTray || !mac {
		return 0, false
	}
	syscall.Setsid()
	if !update.WaitGone(pid, 60*time.Second) {
		return 1, true
	}
	// Launch Services can take a moment to notice the app is gone, and refuses
	// to open it until then.
	code := 1
	for i := 0; i < 10 && code != 0; i++ {
		time.Sleep(300 * time.Millisecond)
		code = openThroughApp(bundle, nil)
	}
	return code, true
}
