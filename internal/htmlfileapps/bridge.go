package htmlfileapps

import (
	"bufio"
	"encoding/json"
	"errors"
)

// MaxFrame is the longest line either side of the socket sends: a 16 MiB file
// as base64 inside JSON, plus room.
const MaxFrame = 24 << 20

var errFrameTooLong = errors.New("htmlfileapps: frame over MaxFrame")

// Frame is every line after the hello and its answer, either way.
// Launcher to host: page, call, cancel, native, worker, and milestone 2's
// flushed, locate, uninstall. Host to launcher: reply, event, push, worker, and
// milestone 2's done.
type Frame struct {
	Type   string          `json:"type"`
	ID     string          `json:"id,omitempty"`
	Name   string          `json:"name,omitempty"`
	Path   string          `json:"path,omitempty"`
	File   string          `json:"file,omitempty"`
	OK     bool            `json:"ok,omitempty"`
	Native bool            `json:"native,omitempty"`
	Served string          `json:"served,omitempty"`
	Power  string          `json:"power,omitempty"`
	Method string          `json:"method,omitempty"`
	Args   json.RawMessage `json:"args,omitempty"`
	// User marks a call the person started with a click or a key press in the
	// window just before it. The window sets it from the engine's own record
	// (Windows and Linux) or its own last input (Mac); the page never sets it.
	User    bool            `json:"user,omitempty"`
	Value   json.RawMessage `json:"value,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
	Code    string          `json:"code,omitempty"`
	Message string          `json:"message,omitempty"`
	URL     string          `json:"url,omitempty"`
	Powers  []string        `json:"powers,omitempty"`
}

// Moved tells an open window that its HTML file now serves at address path and
// lives at file on disk, after a rename or a move while it was open.
func Moved(path, file string) Frame { return Frame{Type: "moved", Path: path, File: file} }

// Question is one permission or code question Hyperclay Desktop asks an open app
// window to draw natively over itself (Frame.Type == "question"). Its fields
// mirror the app-question subset of appcore.Request (C3.4).
type Question struct {
	ID                  string      `json:"id"`
	Revision            uint64      `json:"revision"`
	Attention           uint64      `json:"attention,omitempty"`
	Kind                string      `json:"kind"`
	AppName             string      `json:"appName,omitempty"`
	Document            string      `json:"document,omitempty"`
	Origin              string      `json:"origin,omitempty"`
	Owner               string      `json:"owner,omitempty"`
	Power               string      `json:"power,omitempty"`
	Target              string      `json:"target,omitempty"`
	Action              string      `json:"action,omitempty"`
	Dir                 string      `json:"dir,omitempty"`
	Loads               []string    `json:"loads,omitempty"`
	MayAskFor           []string    `json:"mayAskFor,omitempty"`
	Addresses           []string    `json:"addresses,omitempty"`
	ClipboardBackground bool        `json:"clipboardBackground,omitempty"`
	Typed               bool        `json:"typed,omitempty"`
	Answers             []string    `json:"answers"`
	CodeChange          *Change     `json:"codeChange,omitempty"`
	Fixes               []ScriptFix `json:"fixes,omitempty"`
}

// QuestionAnswer is what a window process sends back when the person answers a
// native question dialog (Frame.Type == "answer").
type QuestionAnswer struct {
	Revision uint64 `json:"revision"`
	Answer   string `json:"answer"`
	Text     string `json:"text,omitempty"`
}

// Message is milestone 2's name for a frame.
type Message = Frame

// Session is the host's side of one app window that spoke protocol 2. Frame
// gets each bridge frame in the order the launcher sent it and must return
// quickly: long work runs on its own goroutine. Close runs once, when the
// connection ends.
type Session interface {
	Frame(Frame)
	Close()
}

// ReadFrame reads one protocol line of at most MaxFrame bytes, without its newline.
func ReadFrame(r *bufio.Reader) ([]byte, error) { return readFrame(r) }

// readFrame reads one line of at most MaxFrame bytes, without its newline.
// bufio's own buffer is small, so a long line arrives in pieces; a line past
// the cap is an error and the connection closes.
func readFrame(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(line)+len(chunk) > MaxFrame {
			return nil, errFrameTooLong
		}
		line = append(line, chunk...)
		if err == nil {
			return line[:len(line)-1], nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
}
