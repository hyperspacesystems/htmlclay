package htmlfileapps

import (
	"bufio"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// ProtocolVersion is the launcher protocol this host speaks.
// 3: ai.ask carries up to 22 MiB of arguments, and a pick's native reply may
// carry the message for a refused pick.
const ProtocolVersion = 3

// Refusal codes a launcher shows its own sentence for.
const (
	RefuseUnknown   = "unknown"
	RefuseUntrusted = "untrusted"
	RefuseMissing   = "missing"
	RefuseFailed    = "failed"
	// RefuseNotHTML is a file picked in Locate File… that is not an HTML file
	// Hyperclay Desktop opens.
	RefuseNotHTML = "notHTML"
	// RefuseAppsOff is a launch while HTML file apps are turned off in Settings.
	RefuseAppsOff = "appsOff"
)

// Hello is the first line a launcher sends.
type Hello struct {
	Type string `json:"type"`
	V    int    `json:"v"`
	ID   string `json:"id"`
	PID  int    `json:"pid,omitempty"`
	// Secret is what Hyperclay Desktop handed a window process it started itself on
	// Windows and Linux. A Mac launcher proves itself by its code signature.
	Secret string `json:"secret,omitempty"`
	// Questions reports that this window process draws its own native permission
	// and code questions (Windows and Linux).
	Questions bool `json:"questions,omitempty"`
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
	// Worker is the worker binary's absolute path: Hyperclay Desktop's own executable,
	// which the launcher starts so macOS judges its file access as the app's.
	Worker string `json:"worker,omitempty"`
	// Window is the declared window size, nil when the declaration sets none.
	Window *WindowSpec `json:"window,omitempty"`
	// Owner is whose app it is, "yours" or "elsewhere", as install decided.
	// Address is the app's own address label, Reach the origins an app from
	// elsewhere may reach, and WindowKey what the window sets as its
	// clay-window cookie on the app's address before its first load.
	Owner     string   `json:"owner,omitempty"`
	Address   string   `json:"address,omitempty"`
	Reach     []string `json:"reach,omitempty"`
	WindowKey string   `json:"windowKey,omitempty"`
}

// missingWait is how long a launcher whose file is missing may take to answer:
// the person is reading its alert or picking a file.
const missingWait = 15 * time.Minute

type launcherConn struct {
	conn     net.Conn
	write    sync.Mutex
	flushing sync.Mutex
	flushed  chan bool
	done     chan struct{}
}

// ErrPeerRefused is a connection whose process is not the launcher that was sealed.
var ErrPeerRefused = errors.New("htmlfileapps: the connecting app is not the one Hyperclay Desktop installed")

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

// Server answers launchers. Every field is required. Resolve refuses every
// launch while HTML file apps are turned off in Settings.
type Server struct {
	Store   *Store
	Verify  func(conn net.Conn, cdhash string) error
	Resolve func(Record) Launch
	Logger  interface{ Printf(format string, v ...any) }

	// Locate points the app at the file the person picked after its file went
	// missing, and answers like Resolve. Uninstall uninstalls the app at its
	// launcher's own request.
	Locate    func(Record, string) Launch
	Uninstall func(Record) error

	// Bridge opens the host's side of a window that spoke protocol 2. send
	// writes one frame to that launcher and is safe from any goroutine.
	Bridge func(r Record, pid int, send func(Frame) bool) Session
	// Reseal rebuilds a launcher from the current template once its window
	// has closed: one that spoke an older protocol, or a Mac bundle that
	// holds an older loader than this Hyperclay Desktop builds.
	Reseal func(Record)

	// OpenURL opens an address the window process may not open itself (it
	// starts no programs): an http, https or mailto address, in the browser.
	// Nil ignores the frame.
	OpenURL func(r Record, url string)
	// Reveal shows the app's HTML file in the file manager. Nil ignores it.
	Reveal func(r Record)

	conns sync.Map // install id → *launcherConn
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

const childHelloWait = 60 * time.Second

func (s *Server) handle(conn net.Conn) {
	s.serve(conn, 5*time.Second, func(_ Hello, r Record) error { return s.Verify(conn, r.CDHash) })
}

// ServeChild speaks protocol 3 with a window process Hyperclay Desktop started itself,
// over conn: the window's standard output and input. The window proves it is
// that process by echoing secret in its hello. It returns when the window goes.
func (s *Server) ServeChild(conn net.Conn, id, secret string) {
	s.serve(conn, childHelloWait, func(h Hello, _ Record) error {
		if h.V != ProtocolVersion || h.ID != id || secret == "" ||
			subtle.ConstantTimeCompare([]byte(h.Secret), []byte(secret)) != 1 {
			return ErrPeerRefused
		}
		return nil
	})
}

func (s *Server) serve(conn net.Conn, helloWait time.Duration, check func(Hello, Record) error) {
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(helloWait))
	reader := bufio.NewReaderSize(conn, 4096)
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return
	}
	var hello Hello
	if json.Unmarshal(line, &hello) != nil || hello.Type != "hello" || hello.V < 1 || hello.V > ProtocolVersion {
		s.reply(conn, Refuse(RefuseFailed))
		return
	}
	record, launch := s.answer(hello, check)
	if launch.Type != "launch" && launch.Code != RefuseMissing {
		s.reply(conn, launch)
		return
	}
	lc := &launcherConn{conn: conn, flushed: make(chan bool, 1), done: make(chan struct{})}
	defer close(lc.done)
	var sess Session
	tracked := false
	start := func(answer Launch) bool {
		if tracked {
			return s.send(lc, answer)
		}
		tracked = true
		lc.write.Lock()
		prev, loaded := s.conns.Swap(record.ID, lc)
		ok := s.writeLocked(lc, answer)
		lc.write.Unlock()
		if !ok {
			return false
		}
		if loaded && prev.(*launcherConn) != lc {
			// One live session per app: Revoke All, Ask AI off and quit reach
			// only the session the map names, so the older one must end first.
			old := prev.(*launcherConn)
			old.conn.Close()
			select {
			case <-old.done:
			case <-time.After(3 * time.Second):
			}
		}
		conn.SetReadDeadline(time.Time{})
		if hello.V == ProtocolVersion && s.Bridge != nil {
			sess = s.Bridge(record, hello.PID, func(f Frame) bool { return s.send(lc, f) })
			if hello.Questions && sess != nil {
				sess.Frame(Frame{Type: "questions", OK: true})
			}
		}
		return true
	}
	defer func() {
		if sess != nil {
			sess.Close()
		}
		if (hello.V < ProtocolVersion || record.Loader < LoaderVersion) && tracked && s.Reseal != nil {
			go s.Reseal(record)
		}
	}()
	defer func() {
		if tracked {
			s.conns.CompareAndDelete(record.ID, lc)
		}
	}()
	if launch.Type == "launch" {
		if !start(launch) {
			return
		}
	} else {
		if !s.reply(conn, launch) {
			return
		}
		conn.SetReadDeadline(time.Now().Add(missingWait))
	}
	for {
		line, err := readFrame(reader)
		if err != nil {
			return
		}
		var m Frame
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		switch m.Type {
		case "page", "call", "cancel", "native", "worker", "answer", "questions":
			if sess != nil {
				sess.Frame(m)
			}
		case "flushed":
			select {
			case lc.flushed <- m.OK:
			default:
			}
		case "locate":
			current, ok := s.Store.Get(record.ID)
			if !ok || s.Locate == nil {
				s.send(lc, Refuse(RefuseUnknown))
				return
			}
			answer := s.Locate(current, m.Path)
			if answer.Type == "launch" {
				if located, ok := s.Store.Get(record.ID); ok {
					record = located
				}
				if !start(answer) {
					return
				}
			} else if !s.send(lc, answer) {
				return
			}
		case "uninstall":
			current, ok := s.Store.Get(record.ID)
			if !ok {
				s.send(lc, Message{Type: "done"})
				return
			}
			if s.Uninstall == nil {
				s.send(lc, Refuse(RefuseFailed))
				continue
			}
			if err := s.Uninstall(current); err != nil {
				s.Logger.Printf("Could not uninstall %s: %v", current.Name, err)
				s.send(lc, Refuse(RefuseFailed))
				continue
			}
			s.send(lc, Message{Type: "done"})
			return
		case "open":
			if tracked && s.OpenURL != nil {
				current := record
				if fresh, ok := s.Store.Get(record.ID); ok {
					current = fresh
				}
				s.OpenURL(current, m.URL)
			}
		case "reveal":
			if tracked && s.Reveal != nil {
				current := record
				if fresh, ok := s.Store.Get(record.ID); ok {
					current = fresh
				}
				s.Reveal(current)
			}
		}
	}
}

func (s *Server) answer(hello Hello, check func(Hello, Record) error) (Record, Launch) {
	record, ok := s.Store.Get(hello.ID)
	if !ValidID(hello.ID) || !ok {
		return Record{}, Refuse(RefuseUnknown)
	}
	if err := check(hello, record); err != nil {
		s.Logger.Printf("Refused a launcher for %s: %v", record.Name, err)
		return Record{}, Refuse(RefuseUntrusted)
	}
	return record, s.Resolve(record)
}

// Focus asks a running app's window to come forward, with the desktop's
// activation token when there is one. It reports whether the app was running
// and the line went out.
func (s *Server) Focus(id, token string) bool {
	lc, ok := s.running(id)
	if !ok {
		return false
	}
	return s.send(lc, Message{Type: "push", Name: "focus", Message: token})
}

// Moved tells a running app's window that its HTML file now serves at address
// path and lives at file on disk. It reports whether the app was running and
// the line went out.
func (s *Server) Moved(id, path, file string) bool {
	lc, ok := s.running(id)
	if !ok {
		return false
	}
	return s.send(lc, Moved(path, file))
}

func (s *Server) send(lc *launcherConn, v any) bool {
	lc.write.Lock()
	defer lc.write.Unlock()
	return s.writeLocked(lc, v)
}

func (s *Server) writeLocked(lc *launcherConn, v any) bool {
	data, err := json.Marshal(v)
	if err != nil {
		return false
	}
	lc.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err = fmt.Fprintf(lc.conn, "%s\n", data)
	lc.conn.SetWriteDeadline(time.Time{})
	return err == nil
}

func (s *Server) running(id string) (*launcherConn, bool) {
	v, ok := s.conns.Load(id)
	if !ok {
		return nil, false
	}
	return v.(*launcherConn), true
}

// Running reports whether the app with id has its window connected now.
func (s *Server) Running(id string) bool {
	_, ok := s.running(id)
	return ok
}

// Flush asks a running app to save what its page holds and waits up to wait.
// ok is false when it could not save or did not answer in time; ran is false
// when the app is not running, or closed while asked (it saved or asked the
// person as it closed), which needs nothing saved.
func (s *Server) Flush(id string, wait time.Duration) (ok, ran bool) {
	lc, found := s.running(id)
	if !found {
		return true, false
	}
	lc.flushing.Lock()
	defer lc.flushing.Unlock()
	select {
	case <-lc.flushed:
	default:
	}
	if !s.send(lc, Message{Type: "push", Name: "flush"}) {
		return false, true
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case ok := <-lc.flushed:
		return ok, true
	case <-lc.done:
		return true, false
	case <-timer.C:
		return false, true
	}
}

// FlushAll flushes every running app at once. It answers, for each app that
// was running, whether it saved.
func (s *Server) FlushAll(wait time.Duration) map[string]bool {
	var ids []string
	s.conns.Range(func(k, _ any) bool {
		ids = append(ids, k.(string))
		return true
	})
	var mu sync.Mutex
	var wg sync.WaitGroup
	results := map[string]bool{}
	for _, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, ran := s.Flush(id, wait); ran {
				mu.Lock()
				results[id] = ok
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return results
}

// Quit asks a running app to close the way its Quit menu does (it saves, or
// asks the person) and waits up to wait for its window to go. It reports
// whether the app is no longer running.
func (s *Server) Quit(id string, wait time.Duration) bool {
	lc, found := s.running(id)
	if !found {
		return true
	}
	if !s.send(lc, Message{Type: "push", Name: "quit"}) {
		return false
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-lc.done:
		return true
	case <-timer.C:
		return false
	}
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
