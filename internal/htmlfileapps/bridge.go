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
	Type    string          `json:"type"`
	ID      string          `json:"id,omitempty"`
	Name    string          `json:"name,omitempty"`
	Path    string          `json:"path,omitempty"`
	File    string          `json:"file,omitempty"`
	OK      bool            `json:"ok,omitempty"`
	Native  bool            `json:"native,omitempty"`
	Served  string          `json:"served,omitempty"`
	Power   string          `json:"power,omitempty"`
	Method  string          `json:"method,omitempty"`
	Args    json.RawMessage `json:"args,omitempty"`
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
