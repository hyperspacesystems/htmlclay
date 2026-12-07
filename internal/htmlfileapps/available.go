package htmlfileapps

import "runtime"

// AvailableOn reports whether HTML file apps install and open on goos.
// Windows needs WebView2 and Linux needs WebKitGTK as well; startHTMLFileApps
// checks that at run time.
func AvailableOn(goos string) bool {
	return goos == "darwin" || goos == "linux" || goos == "windows"
}

// Available reports whether this build installs HTML files as apps.
func Available() bool {
	return AvailableOn(runtime.GOOS)
}
