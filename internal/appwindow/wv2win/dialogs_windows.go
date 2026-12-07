//go:build windows

package wv2win

import (
	"runtime"
	"unsafe"

	"github.com/panphora/htmlclay/internal/appwindow/winapi"
	"golang.org/x/sys/windows"
)

// Task dialog flags and the ids its buttons answer with.
const (
	tdfAllowDialogCancellation  = 0x0008
	tdfPositionRelativeToWindow = 0x1000
	tdfSizeToContent            = 0x01000000

	tdFirstButton    = 100
	messageBoxOK     = 0x00000000
	messageBoxCancel = 2

	// File dialog options and SIGDN_FILESYSPATH, the name IFileDialog hands a
	// caller as a path.
	fosOverwritePrompt = 0x00000002
	fosNoChangeDir     = 0x00000008
	fosPickFolders     = 0x00000020
	fosForceFileSystem = 0x00000040
	fosPathMustExist   = 0x00000800
	fosFileMustExist   = 0x00001000

	sigdnFileSystemPath = 0x80058000

	errorCancelled = 0x800704C7

	// The IFileDialog vtable slots this driver calls.
	slotDialogShow          = 3
	slotDialogSetFileTypes  = 4
	slotDialogSetOptions    = 9
	slotDialogGetOptions    = 10
	slotDialogSetFolder     = 12
	slotDialogSetFileName   = 15
	slotDialogSetTitle      = 17
	slotDialogGetResult     = 20
	slotDialogSetDefaultExt = 22
	slotDialogSetOkLabel    = 18

	slotShellItemGetDisplayName = 5
)

var (
	clsidFileOpenDialog = windows.GUID{Data1: 0xDC1C5A9C, Data2: 0xE88A, Data3: 0x4DDE, Data4: [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7}}
	clsidFileSaveDialog = windows.GUID{Data1: 0xC0B4E2F3, Data2: 0xBA21, Data3: 0x4334, Data4: [8]byte{0xA7, 0xB3, 0xB9, 0x1E, 0x7D, 0xB0, 0x7B, 0x1C}}
	iidFileDialog       = windows.GUID{Data1: 0x42F85136, Data2: 0xDB7E, Data3: 0x439C, Data4: [8]byte{0x85, 0xF1, 0xE4, 0x7C, 0x5D, 0x13, 0x5F, 0xC8}}
	iidShellItem        = windows.GUID{Data1: 0x43826D1E, Data2: 0xE718, Data3: 0x42EE, Data4: [8]byte{0xBC, 0x55, 0xA1, 0xE2, 0x61, 0xC3, 0x7B, 0xFE}}
)

const clsctxInprocServer = 0x1

// comDlgFilter is one COMDLG_FILTERSPEC: a name and a pattern list.
type comDlgFilter struct {
	name     *uint16
	patterns *uint16
}

// Alert asks the person a question and reports the button they pressed, as an
// index into a.Buttons. It works before Open, when there is no page yet.
func (d *driver) Alert(a winapi.Alert, done func(int)) {
	d.Post(func() {
		button := d.askNow(a)
		d.Post(func() { done(button) })
	})
}

// askNow shows the question on the UI thread, in a task dialog so every button
// carries the window's own word for it.
func (d *driver) askNow(a winapi.Alert) int {
	if len(a.Buttons) == 0 {
		messageBox(d.hwnd, a.Title, a.Lead, messageBoxOK)
		return 0
	}
	if unsafe.Sizeof(uintptr(0)) != 8 || procTaskDialogIndirect.Find() != nil {
		return messageBoxChoice(d.hwnd, a)
	}
	keep := make([]*uint16, 0, len(a.Buttons)+3)
	buttons := make([]TaskDialogButton64, len(a.Buttons))
	for i, label := range a.Buttons {
		p := utf16(label)
		keep = append(keep, p)
		buttons[i] = TaskDialogButton64{ID: int32(tdFirstButton + i), TextPtr: uint64(uintptr(unsafe.Pointer(p)))}
	}
	btnBytes := PackTaskDialogButtons64(buttons)
	winTitle := utf16(a.Title)
	mainInst := utf16(a.Title)
	content := utf16(a.Lead)
	keep = append(keep, winTitle, mainInst, content)
	flags := uint32(tdfSizeToContent | tdfPositionRelativeToWindow)
	if a.Cancel >= 0 {
		flags |= tdfAllowDialogCancellation
	}
	cfg := PackTaskDialogConfig64(TaskDialogSpec64{
		Parent:          uint64(d.hwnd),
		Flags:           flags,
		WindowTitle:     uint64(uintptr(unsafe.Pointer(winTitle))),
		MainInstruction: uint64(uintptr(unsafe.Pointer(mainInst))),
		Content:         uint64(uintptr(unsafe.Pointer(content))),
		ButtonCount:     uint32(len(buttons)),
		ButtonsPtr:      uint64(uintptr(unsafe.Pointer(&btnBytes[0]))),
		DefaultButton:   int32(tdFirstButton),
	})
	var pressed int32
	hr, _, _ := procTaskDialogIndirect.Call(uintptr(unsafe.Pointer(&cfg[0])), uintptr(unsafe.Pointer(&pressed)), 0, 0)
	runtime.KeepAlive(keep)
	runtime.KeepAlive(btnBytes)
	runtime.KeepAlive(&cfg)
	if comFailed(hr) {
		return messageBoxChoice(d.hwnd, a)
	}
	if int(pressed) == messageBoxCancel {
		if a.Cancel >= 0 {
			return a.Cancel
		}
		return 0
	}
	if index := int(pressed) - tdFirstButton; index >= 0 && index < len(a.Buttons) {
		return index
	}
	return 0
}

// messageBoxChoice is the fallback when the task dialog cannot start: a plain
// box can only say yes or no, so the two first buttons and Cancel keep their
// places and the rest are lost.
func messageBoxChoice(hwnd windows.HWND, a winapi.Alert) int {
	const mbYesNoCancel = 0x00000003
	const mbYes = 6
	switch messageBox(hwnd, a.Title, a.Lead, mbYesNoCancel) {
	case mbYes:
		return 0
	case messageBoxCancel:
		if a.Cancel >= 0 {
			return a.Cancel
		}
		return 0
	}
	if len(a.Buttons) > 1 {
		return 1
	}
	return 0
}

// messageBox shows one button's worth of sentence and returns what was pressed.
func messageBox(hwnd windows.HWND, title, text string, kind uintptr) int {
	shown := text
	if shown == "" {
		shown = title
	}
	shownPtr := utf16(shown)
	titlePtr := utf16(title)
	r, _, _ := procMessageBoxW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(shownPtr)),
		uintptr(unsafe.Pointer(titlePtr)), kind)
	runtime.KeepAlive(shownPtr)
	runtime.KeepAlive(titlePtr)
	return int(r)
}

// Pick shows a file or folder panel and reports the path the person chose, or
// "" when they closed it.
func (d *driver) Pick(p winapi.Pick, done func(string)) {
	d.Post(func() {
		path := d.pickNow(p)
		d.Post(func() { done(path) })
	})
}

// pickNow shows the panel on the UI thread.
func (d *driver) pickNow(p winapi.Pick) string {
	class, iid := &clsidFileOpenDialog, &iidFileDialog
	if p.Kind == "save" {
		class = &clsidFileSaveDialog
	}
	var dialog uintptr
	hr, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(class)), 0, clsctxInprocServer,
		uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&dialog)))
	if comFailed(hr) || dialog == 0 {
		return ""
	}
	defer comCall(dialog, 2) // Release

	var options uint32
	if comFailed(comCall(dialog, slotDialogGetOptions, uintptr(unsafe.Pointer(&options)))) {
		options = 0
	}
	comCall(dialog, slotDialogSetOptions, uintptr(options|fosNoChangeDir|fosForceFileSystem|fosPathMustExist))
	switch p.Kind {
	case "folder":
		comCall(dialog, slotDialogSetOptions, uintptr(options|fosNoChangeDir|fosForceFileSystem|fosPathMustExist|fosPickFolders))
	default:
		opts := uintptr(options | fosNoChangeDir | fosForceFileSystem | fosPathMustExist | fosFileMustExist)
		if p.Kind == "save" {
			opts = uintptr(options | fosNoChangeDir | fosPathMustExist | fosOverwritePrompt)
		}
		comCall(dialog, slotDialogSetOptions, opts)
	}
	if p.Title != "" {
		tp := utf16(p.Title)
		comCall(dialog, slotDialogSetTitle, uintptr(unsafe.Pointer(tp)))
		runtime.KeepAlive(tp)
	}
	if len(p.Extensions) > 0 {
		d.setFilters(dialog, p.Extensions)
	}
	if p.Name != "" && p.Kind == "save" {
		np := utf16(p.Name)
		comCall(dialog, slotDialogSetFileName, uintptr(unsafe.Pointer(np)))
		runtime.KeepAlive(np)
	}
	if p.Folder != "" {
		if item := shellItem(p.Folder); item != 0 {
			comCall(dialog, slotDialogSetFolder, item)
			comCall(item, 2)
		}
	}
	hr = comCall(dialog, slotDialogShow, uintptr(d.hwnd))
	if uint32(hr) == errorCancelled {
		return ""
	}
	if comFailed(hr) {
		return ""
	}
	item := comOut(dialog, slotDialogGetResult)
	if item == 0 {
		return ""
	}
	defer comCall(item, 2)
	var name *uint16
	if comFailed(comCall(item, slotShellItemGetDisplayName, sigdnFileSystemPath, uintptr(unsafe.Pointer(&name)))) || name == nil {
		return ""
	}
	return takeString(name)
}

// setFilters gives the panel the file types the app asked for.
func (d *driver) setFilters(dialog uintptr, extensions []string) {
	specs := make([]comDlgFilter, 0, len(extensions)+1)
	for _, ext := range extensions {
		if ext == "" {
			continue
		}
		pattern := ext
		if pattern[0] != '*' {
			pattern = "*." + pattern
		}
		specs = append(specs, comDlgFilter{name: utf16(pattern), patterns: utf16(pattern)})
	}
	if len(specs) == 0 {
		return
	}
	comCall(dialog, slotDialogSetFileTypes, uintptr(len(specs)), uintptr(unsafe.Pointer(&specs[0])))
	runtime.KeepAlive(specs)
}

// shellItem is the IShellItem for path, or 0 when Windows cannot parse it.
func shellItem(path string) uintptr {
	p := utf16(path)
	if p == nil {
		return 0
	}
	var item uintptr
	hr, _, _ := procSHCreateItemFromParsingName.Call(uintptr(unsafe.Pointer(p)), 0,
		uintptr(unsafe.Pointer(&iidShellItem)), uintptr(unsafe.Pointer(&item)))
	runtime.KeepAlive(p)
	if comFailed(hr) {
		return 0
	}
	return item
}
