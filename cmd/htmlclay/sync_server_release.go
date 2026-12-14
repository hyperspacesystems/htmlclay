//go:build !synctest

package main

// syncServerFromBuild is empty in every build but synctest's, so a shipped
// binary carries no way to point sync elsewhere.
func syncServerFromBuild() string { return "" }

// remoteSendHostFromBuild is empty in every build but synctest's: a shipped
// binary checks passkey presses only against hyperclay.com's own host.
func remoteSendHostFromBuild() string { return "" }
