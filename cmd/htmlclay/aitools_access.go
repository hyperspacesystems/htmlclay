package main

import (
	"os"
	"path/filepath"

	"github.com/panphora/htmlclay/internal/aitools"
	"github.com/panphora/htmlclay/internal/runner"
)

// aiToolsService is the one ai-tools service, or nil when its store cannot be
// made. Its scratch folders go in the system's temporary folder, whose path
// agy's folder rule can name.
func (a *app) aiToolsService() *aitools.Service {
	a.toolsOnce.Do(func() {
		store, err := aitools.OpenStore(filepath.Join(a.rt.configDir, "aitools"))
		if err != nil {
			a.rt.logger.Printf("AI with tools is off: %v", err)
			return
		}
		home, _ := os.UserHomeDir()
		a.toolsService = aitools.NewService(aitools.Config{
			Store:    store,
			Scratch:  filepath.Join(os.TempDir(), "htmlclay-ai-tools"),
			Home:     home,
			LoginEnv: runner.LoginEnv,
		})
	})
	return a.toolsService
}

// closeAITools stops the self-tests and sign-in renewals still running, when
// AI Editing is turned off or Hyperclay Desktop quits.
func (a *app) closeAITools() {
	if a.toolsService != nil {
		a.toolsService.Close()
	}
}
