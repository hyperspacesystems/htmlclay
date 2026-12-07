package procsweep

import "testing"

// The descendant rule reaches orphans and their children and spares the web
// view's helpers and everything under them. Bug that fails it: returning true
// as soon as the chain reaches self, which kills WebKit's web process and
// blanks the page.
func TestDescendantOfSparesHelperSubtrees(t *testing.T) {
	const self = 100
	parents := map[int]int{101: 100, 102: 100, 103: 102, 104: 101, 105: 1, 106: 200, 200: 1, 107: 107}
	parent := func(p int) int { return parents[p] }
	spare := func(p, s int) bool { return p == 102 && s == self }
	for pid, want := range map[int]bool{101: true, 104: true, 102: false, 103: false, 105: false, 106: false, 107: false} {
		if got := descendantOf(pid, self, parent, spare); got != want {
			t.Errorf("descendantOf(%d) = %v, want %v", pid, got, want)
		}
	}
}
