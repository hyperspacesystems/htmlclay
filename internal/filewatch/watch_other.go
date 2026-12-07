//go:build !darwin && !linux && !windows

package filewatch

import "errors"

type platformState struct{}

func (w *Watcher) initPlatform(string) error { return errors.New("filewatch unsupported on this OS") }
func (w *Watcher) wakePlatform()             {}
func (w *Watcher) runPlatform()              {}
