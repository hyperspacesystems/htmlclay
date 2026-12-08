package platform

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"unicode/utf16"
)

// CopyText puts text on the clipboard through a tool the platform already has.
// The error is returned so the caller can log why nothing was copied, which is
// the only trace a failure leaves: no window is open.
func CopyText(text string) error {
	argv, err := clipboardCommand(runtime.GOOS, exec.LookPath)
	if err != nil {
		return err
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	noConsoleWindow(cmd)
	cmd.Stdin = bytes.NewReader(clipboardInput(runtime.GOOS, text))
	return cmd.Run()
}

// ReadText reads the clipboard through a tool the platform already has. It is
// the read half of CopyText, and the same rule: the error is the only trace a
// failure leaves.
func ReadText() (string, error) {
	argv, err := clipboardReadCommand(runtime.GOOS, exec.LookPath)
	if err != nil {
		return "", err
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	noConsoleWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.ToValidUTF8(string(out), "\uFFFD"), nil
}

// clipboardReadCommand is the program ReadText runs, and its arguments. Linux
// picks the first of the usual three clipboard tools that is installed, reading
// through it without an added newline.
func clipboardReadCommand(goos string, lookPath func(string) (string, error)) ([]string, error) {
	switch goos {
	case "darwin":
		return []string{"pbpaste"}, nil
	case "windows":
		return []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "Get-Clipboard -Raw"}, nil
	}
	for _, argv := range [][]string{
		{"wl-paste", "--no-newline"},
		{"xclip", "-selection", "clipboard", "-o"},
		{"xsel", "--clipboard", "--output"},
	} {
		if _, err := lookPath(argv[0]); err == nil {
			return argv, nil
		}
	}
	return nil, errors.New("no clipboard tool found (install wl-clipboard or xclip)")
}

// clipboardCommand is the program CopyText runs, and its arguments. Linux has no
// one clipboard tool, so the first of the usual three that is installed wins; the
// answer is an error when none is, which is the plain "nothing here can copy"
// a person can act on.
func clipboardCommand(goos string, lookPath func(string) (string, error)) ([]string, error) {
	switch goos {
	case "darwin":
		return []string{"pbcopy"}, nil
	case "windows":
		return []string{"clip.exe"}, nil
	}
	for _, argv := range [][]string{
		{"wl-copy"},
		{"xclip", "-selection", "clipboard"},
		{"xsel", "--clipboard", "--input"},
	} {
		if _, err := lookPath(argv[0]); err == nil {
			return argv, nil
		}
	}
	return nil, errors.New("no clipboard tool found (install wl-clipboard or xclip)")
}

// clipboardInput is the bytes the tool reads from stdin. clip.exe reads the
// console encoding, so Windows gets UTF-16LE with a byte-order mark and every
// other platform gets the text as it is.
func clipboardInput(goos, text string) []byte {
	if goos != "windows" {
		return []byte(text)
	}
	units := utf16.Encode([]rune(text))
	buf := make([]byte, 2+2*len(units))
	buf[0], buf[1] = 0xff, 0xfe
	for i, unit := range units {
		binary.LittleEndian.PutUint16(buf[2+2*i:], unit)
	}
	return buf
}
