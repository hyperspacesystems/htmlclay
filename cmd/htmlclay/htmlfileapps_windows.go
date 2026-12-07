//go:build windows

package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"unsafe"

	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

func init() {
	appWindowsCanOpen = func() bool {
		version, err := webviewloader.GetAvailableCoreWebView2BrowserVersionString("")
		return err == nil && version != ""
	}
	trashPath = moveToRecycleBin
	workerTrash = moveToRecycleBin
}

var procSHFileOperationW = windows.NewLazySystemDLL("shell32.dll").NewProc("SHFileOperationW")

// shfileOpStruct is SHFILEOPSTRUCTW, which SHFileOperationW fills in.
type shfileOpStruct struct {
	hwnd                 windows.HWND
	op                   uint32
	from                 *uint16
	to                   *uint16
	flags                uint16
	anyOperationsAborted int32
	nameMappings         uintptr
	progressTitle        *uint16
}

// errTrashRefused is a path no Recycle Bin will take: nothing, or a whole drive.
var errTrashRefused = errors.New("this path cannot go to the Recycle Bin")

// moveToRecycleBin puts path in the Recycle Bin, so an uninstalled app's
// shortcut and an app's removed file can be restored.
func moveToRecycleBin(path string) error {
	if path == "" {
		return errTrashRefused
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if filepath.Dir(abs) == abs {
		return errTrashRefused
	}
	from, err := windows.UTF16FromString(abs)
	if err != nil {
		return err
	}
	from = append(from, 0) // SHFileOperationW wants a double-NUL-terminated list
	const (
		foDelete           = 0x0003
		fofSilent          = 0x0004
		fofNoConfirmation  = 0x0010
		fofAllowUndo       = 0x0040
		fofNoErrorUI       = 0x0400
		fofWantNukeWarning = 0x4000
	)
	op := shfileOpStruct{op: foDelete, from: &from[0], flags: fofSilent | fofNoConfirmation | fofAllowUndo | fofNoErrorUI | fofWantNukeWarning}
	code, _, _ := procSHFileOperationW.Call(uintptr(unsafe.Pointer(&op)))
	runtime.KeepAlive(from)
	if code != 0 {
		return fmt.Errorf("SHFileOperationW: %#x", code)
	}
	if op.anyOperationsAborted != 0 {
		return errTrashRefused
	}
	return nil
}
