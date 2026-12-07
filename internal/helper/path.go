package helper

import "github.com/panphora/htmlclay/internal/runner"

// LoginEnv and RefreshLoginEnv are the runner's: the login environment is what
// an installed app's commands get too.
func LoginEnv() []string { return runner.LoginEnv() }

func RefreshLoginEnv() []string { return runner.RefreshLoginEnv() }
