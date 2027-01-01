package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/panphora/htmlclay/internal/appwindow"
	"github.com/panphora/htmlclay/internal/appworker"
	"github.com/panphora/htmlclay/internal/procsweep"
)

// appChildHelperMode makes this test binary a window process without a
// window, for the test that checks how Hyperclay Desktop serves and cleans up one.
const appChildHelperMode = "HTMLCLAY_TEST_FAKE_APP_CHILD"

func TestMain(m *testing.M) {
	if os.Getenv(appChildHelperMode) != "" {
		os.Exit(runFakeAppChild())
	}
	if len(os.Args) > 1 && os.Args[1] == appworker.PageArg {
		os.Exit(pageWorkerMain())
	}
	if len(os.Args) > 1 && os.Args[1] == appworker.Arg {
		appworker.Trash = workerTrash
		appworker.Bookmark = workerBookmark
		appworker.ResolveBookmark = workerResolveBookmark
		os.Exit(appworker.Main())
	}
	if len(os.Args) > 2 && os.Args[1] == appwindow.Arg {
		appworker.Trash = workerTrash
		appworker.Bookmark = workerBookmark
		appworker.ResolveBookmark = workerResolveBookmark
		os.Exit(appwindow.Main(os.Args[2]))
	}
	http.DefaultTransport = loopbackTransport()
	if os.Getenv("HTMLCLAY_LOCAL_USERDATA") == "" {
		os.Setenv("HTMLCLAY_LOCAL_USERDATA", filepath.Join(os.TempDir(), "htmlclay-test-no-local-"+strconv.Itoa(os.Getpid())))
	}
	// A sweep may stop only processes whose command line carries this marker.
	// Tests that start commands set their own (markerFor); this default matches
	// nothing, so a test whose made-up launcher PID belongs to a real app on
	// this Mac can never stop that app's processes.
	if os.Getenv(procsweep.TestMarkerEnv) == "" {
		os.Setenv(procsweep.TestMarkerEnv, "htmlclay-test-"+strconv.Itoa(os.Getpid())+"-matches-nothing")
	}
	os.Exit(m.Run())
}
