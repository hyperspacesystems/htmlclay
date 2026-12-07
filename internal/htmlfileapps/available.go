package htmlfileapps

import (
	"runtime"
	"sync/atomic"
)

// availableOverride lets a test run either side: 0 follows the platform, 1
// forces apps on, -1 forces them off.
var availableOverride atomic.Int32

// Available reports whether this build installs HTML files as apps. Where it
// does, the old programs are retired: no Programs menu or page, and a page's
// program or page AI tools request is refused as unavailable. The Mac has apps
// from milestone 6, Windows from milestone 8a, and Linux from milestone 8b.
// AvailableOn reports whether HTML file apps install and open on goos.
// Windows needs WebView2 and Linux needs WebKitGTK as well; startHTMLFileApps
// checks that at run time.
func AvailableOn(goos string) bool {
	return goos == "darwin" || goos == "linux" || goos == "windows"
}

func Available() bool {
	switch availableOverride.Load() {
	case 1:
		return true
	case -1:
		return false
	}
	return AvailableOn(runtime.GOOS)
}

// SetAvailableForTest forces Available for a test and returns the function
// that puts the previous setting back.
func SetAvailableForTest(on bool) (restore func()) {
	v := int32(-1)
	if on {
		v = 1
	}
	old := availableOverride.Swap(v)
	return func() { availableOverride.Store(old) }
}
