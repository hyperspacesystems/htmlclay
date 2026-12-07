package server

import (
	"testing"

	"github.com/panphora/htmlclay/internal/wire"
)

func TestRunningWorkCountsAIEdits(t *testing.T) {
	srv, f := setupLiveSyncTest(t)
	if n := srv.RunningWork(); n != 0 {
		t.Fatalf("an idle server reports %d running", n)
	}
	srv.AIEdit.Mu.Lock()
	srv.AIEdit.Running = map[string]wire.AIEditRun{f.AbsPath: {ID: "e1", Cancel: func() {}}}
	srv.AIEdit.Mu.Unlock()
	t.Cleanup(func() {
		srv.AIEdit.Mu.Lock()
		srv.AIEdit.Running = nil
		srv.AIEdit.Mu.Unlock()
	})
	if n := srv.RunningWork(); n != 1 {
		t.Fatalf("RunningWork = %d, want 1 (one AI edit)", n)
	}
}
