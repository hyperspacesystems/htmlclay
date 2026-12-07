//go:build darwin

package peeruid

func clearCacheForTest() {
	recentClientPIDs.clear()
}
