//go:build synctest

package main

import "os"

// syncServerFromBuild reads the stand-in server's address in a synctest build,
// the one the pair and round-trip runs use (08-sync.md decision 8).
func syncServerFromBuild() string { return os.Getenv("HTMLCLAY_SYNC_SERVER") }

// remoteSendHostFromBuild is the host the stand-in server's pages run at in a
// synctest build (hyperclay.test:<port> in the remote Send run), where the
// browser's address and the sync address differ.
func remoteSendHostFromBuild() string { return os.Getenv("HTMLCLAY_REMOTE_SEND_HOST") }

// A synctest build reads its release check's address from the environment, so a
// round-trip run never reaches htmlclay.com: "updates": "off" still checks for
// the download link.
func init() {
	if v := os.Getenv("HTMLCLAY_RELEASE_INFO_URL"); v != "" {
		releaseInfoURL = v
	}
}
