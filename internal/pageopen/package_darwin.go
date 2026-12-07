//go:build darwin

package pageopen

import (
	"os"
	"path/filepath"
	"strings"
)

// packages are folder extensions the Mac treats as one item; `open` launches or
// installs them instead of showing a folder.
var packages = map[string]bool{
	"app": true, "bundle": true, "framework": true, "plugin": true, "pkg": true, "mpkg": true,
	"workflow": true, "action": true, "prefpane": true, "saver": true, "qlgenerator": true,
	"kext": true, "mdimporter": true, "appex": true, "xpc": true, "wdgt": true, "scptd": true,
	"systemextension": true, "dext": true, "service": true,
}

// isPackage reports whether dir is a Mac package: a known package extension,
// or a bundle's Contents/Info.plist inside.
func isPackage(dir string) bool {
	if packages[strings.ToLower(strings.TrimPrefix(filepath.Ext(dir), "."))] {
		return true
	}
	_, err := os.Stat(filepath.Join(dir, "Contents", "Info.plist"))
	return err == nil
}
