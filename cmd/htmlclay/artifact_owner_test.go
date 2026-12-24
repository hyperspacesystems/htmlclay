//go:build darwin || linux

package main

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/platform"
)

// Catches: a page out of the browser's downloads that keeps nothing, or one that counts as the person's own after a vote.
func TestArtifactOutOfTheDownloads(t *testing.T) {
	serviceRepoTarget(t)
	home := evalTempHome(t)
	path := filepath.Join(home, "Downloads", "lunch.html")
	writeTestFile(t, path, artifactPage("Lunch"))
	markDownloaded(t, path)
	a := openArtifactByItself(t, home, nil)
	if !a.stranger(path) {
		t.Fatal("a downloaded page counts as the person's own")
	}
	a.shown(t)
	_, closeAna := a.listen(t, "ana")
	a.vote(t, "ana", "ann")
	closeAna()
	within(t, 3*time.Second, "the vote never reached the file", func() bool { return holds(a.file(t), "ann") })
	if !a.stranger(path) || !platform.Downloaded(path) {
		t.Fatal("a downloaded page counts as the person's own after a vote")
	}
}
