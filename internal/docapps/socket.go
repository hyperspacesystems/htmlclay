package docapps

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"
)

// ProtocolVersion is the launcher protocol this host speaks.
const ProtocolVersion = 1

// Refusal codes a launcher shows its own sentence for.
const (
	RefuseUnknown   = "unknown"
	RefuseUntrusted = "untrusted"
	RefuseMissing   = "missing"
	RefuseFailed    = "failed"
)

// Hello is the first line a launcher sends.
type Hello struct {
	Type string `json:"type"`
	V    int    `json:"v"`
	ID   string `json:"id"`
}

// Launch is the host's one answer to a hello: where the document is served now,
// or why the app cannot open.
type Launch struct {
	Type   string `json:"type"`
	URL    string `json:"url,omitempty"`
	Origin string `json:"origin,omitempty"`
	Path   string `json:"path,omitempty"`
	Title  string `json:"title,omitempty"`
	Code   string `json:"code,omitempty"`
}

// ErrPeerRefused is a connection whose process is not the launcher that was sealed.
var ErrPeerRefused = errors.New("docapps: the connecting app is not the one HTML Clay installed")

// Refuse builds a refusal answer.
func Refuse(code string) Launch { return Launch{Type: "refuse", Code: code} }

// SocketPath is where the host listens for launchers: <configDir>/apps/sock, or a
// folder of its own under the per-user temp folder when that path would pass the
// 104-byte limit macOS puts on a socket address (a long home path, or a candidate).
func SocketPath(configDir string) string {
	p := filepath.Join(Dir(configDir), "sock")
	if len(p) < 100 {
		return p
	}
	sum := sha256.Sum256([]byte(configDir))
	return filepath.Join(os.TempDir(), "htmlclay-apps-"+hex.EncodeToString(sum[:4]), "sock")
}

// Server answers launchers. Every field is required. Hiding "Install as app"
// never refuses an installed app: the setting is about the menu, not the app.
type Server struct {
	Store   *Store
	Verify  func(conn net.Conn, cdhash string) error
	Resolve func(Record) Launch
	Logger  interface{ Printf(format string, v ...any) }
}

// Listen makes the socket's folder private, replaces a stale socket and listens.
func Listen(path string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// Serve answers each connection on its own goroutine until ln closes.
func (s *Server) Serve(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go s.handle(conn)
	}
}

func (s *Server) handle(conn net.Conn) {
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	reader := bufio.NewReaderSize(conn, 4096)
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return
	}
	var hello Hello
	if json.Unmarshal(line, &hello) != nil || hello.Type != "hello" || hello.V != ProtocolVersion {
		s.reply(conn, Refuse(RefuseFailed))
		return
	}
	launch := s.answer(conn, hello.ID)
	if !s.reply(conn, launch) || launch.Type != "launch" {
		return
	}
	conn.SetReadDeadline(time.Time{})
	io.Copy(io.Discard, reader)
}

func (s *Server) answer(conn net.Conn, id string) Launch {
	record, ok := s.Store.Get(id)
	if !ValidID(id) || !ok {
		return Refuse(RefuseUnknown)
	}
	if err := s.Verify(conn, record.CDHash); err != nil {
		s.Logger.Printf("Refused a launcher for %s: %v", record.Name, err)
		return Refuse(RefuseUntrusted)
	}
	return s.Resolve(record)
}

func (s *Server) reply(conn net.Conn, launch Launch) bool {
	data, err := json.Marshal(launch)
	if err != nil {
		return false
	}
	conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err = fmt.Fprintf(conn, "%s\n", data)
	conn.SetWriteDeadline(time.Time{})
	return err == nil
}
