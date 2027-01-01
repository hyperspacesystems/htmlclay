package appwindow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/appworker"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

var (
	idShape     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,24}$`)
	powerShape  = regexp.MustCompile(`^(?:[a-z][a-z-]{0,31}|service:[a-z][a-z0-9-]{1,30}[a-z0-9])$`)
	methodShape = regexp.MustCompile(`^[A-Za-z]{1,32}$`)
)

const maxInFlight = 8

var (
	pickKinds     = map[string]string{"chooseFolder": "folder", "chooseFile": "file", "saveFile": "save"}
	windowMethods = map[string]bool{"setTitle": true, "getBounds": true, "setBounds": true, "setBadge": true, "focus": true}
)

// answer is what the page's clay.postMessage promise resolves to. The page
// reads the code; it never gets an error string from the bridge.
type answer struct {
	OK      bool            `json:"ok"`
	Value   json.RawMessage `json:"value,omitempty"`
	Code    string          `json:"code,omitempty"`
	Message string          `json:"message,omitempty"`
	URL     string          `json:"url,omitempty"`
}

func (a answer) text() string {
	if a.OK && len(a.Value) == 0 {
		a.Value = json.RawMessage("null")
	}
	data, _ := json.Marshal(a)
	return string(data)
}

func denied(code string) string { return answer{Code: code}.text() }

var okText = answer{OK: true}.text()

type call struct {
	reply  func(string)
	power  string
	method string
	args   json.RawMessage
}

type response struct{ url, served string }

// bridge checks every call before it reaches Hyperclay Desktop, which checks again.
// Everything but the worker relay runs on the UI thread.
type bridge struct {
	w                 *window
	load              int
	reported          bool
	pending           map[string]*call
	last              *response
	lastRestoreReload time.Time
	pickOpen          bool
	powers            *powers
	now               func() time.Time

	wmu    sync.Mutex
	worker *appworker.Local
	execs  map[string]bool
}

func newBridge(w *window) *bridge {
	b := &bridge{w: w, pending: map[string]*call{}, execs: map[string]bool{}, now: time.Now}
	b.powers = newPowers(w, b)
	return b
}

// message is one clay.postMessage call from the top frame. The driver already
// checked the closure token, which only the top frame's script holds.
func (b *bridge) message(body string, user bool, reply func(string)) {
	// The window still shows this HTML file: same origin, same path.
	if !b.w.isDocument(b.w.d.URL()) {
		reply(denied("permission_denied"))
		return
	}
	var m struct {
		Cancel *string         `json:"cancel"`
		ID     string          `json:"id"`
		Power  string          `json:"power"`
		Method string          `json:"method"`
		Args   json.RawMessage `json:"args"`
	}
	if json.Unmarshal([]byte(body), &m) != nil {
		reply(denied("invalid"))
		return
	}
	if m.Cancel != nil {
		key := fmt.Sprintf("%d.%s", b.load, *m.Cancel)
		if b.pending[key] != nil {
			b.w.send(htmlfileapps.Frame{Type: "cancel", ID: key})
		}
		reply(`{"ok":true}`)
		return
	}
	// Hyperclay Desktop knows this load and is still there.
	if !b.reported || !b.w.connected() {
		reply(denied("host_gone"))
		return
	}
	if !idShape.MatchString(m.ID) || !powerShape.MatchString(m.Power) || !methodShape.MatchString(m.Method) {
		reply(denied("invalid"))
		return
	}
	args := objectOrEmpty(m.Args)
	limit := 1 << 20
	if strings.HasPrefix(m.Power, "service:") && m.Method == "invoke" {
		limit = 4<<20 + 64<<10
	} else if m.Method == "writeBytes" || m.Method == "writeText" || (m.Power == "ai" && m.Method == "ask") {
		limit = 22 << 20
	}
	if len(args) > limit {
		reply(denied("too_large"))
		return
	}
	key := fmt.Sprintf("%d.%s", b.load, m.ID)
	if b.pending[key] != nil {
		reply(denied("invalid"))
		return
	}
	// A page that bypasses ClayJS's queue.
	if len(b.pending) >= maxInFlight {
		reply(denied("busy"))
		return
	}
	// A power this desktop cannot give at all: clay.use is null, and Hyperclay Desktop
	// never asks the person for something that cannot happen.
	if b.w.d.Lacks(m.Power) {
		reply(denied("unavailable"))
		return
	}
	b.pending[key] = &call{reply: reply, power: m.Power, method: m.Method, args: args}
	if !b.w.send(htmlfileapps.Frame{Type: "call", ID: key, Power: m.Power, Method: m.Method, Args: args, User: user}) {
		b.finish(key, denied("host_gone"))
	}
}

// objectOrEmpty is raw when it is one JSON object, else {}: the Mac launcher
// reads any other args as none.
func objectOrEmpty(raw json.RawMessage) json.RawMessage {
	var buf bytes.Buffer
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) && json.Compact(&buf, raw) == nil {
		return buf.Bytes()
	}
	return json.RawMessage("{}")
}

func (b *bridge) finish(key, text string) {
	c := b.pending[key]
	if c == nil {
		return
	}
	delete(b.pending, key)
	c.reply(text)
}

// response remembers the main frame's response and its served nonce.
func (b *bridge) response(url, served string) { b.last = &response{url, served} }

// committed: every main frame commit is a new load. The old load's calls end
// and Hyperclay Desktop learns which code this load runs. A commit with no response
// of its own came from the back and forward cache, so it reloads from Hyperclay
// Desktop, at most once every 10 seconds.
func (b *bridge) committed(url string) {
	b.powers.dropAll()
	b.w.lastGesture = time.Time{}
	for key := range b.pending {
		b.finish(key, denied("stopped"))
	}
	b.load++
	matched := b.last != nil && withoutFragment(b.last.url) == withoutFragment(url)
	served := ""
	if matched {
		served = b.last.served
	}
	b.last = nil
	b.reported = b.w.send(htmlfileapps.Frame{Type: "page", ID: strconv.Itoa(b.load), Served: served})
	if !matched && b.w.isDocument(url) && b.now().Sub(b.lastRestoreReload) > 10*time.Second {
		b.lastRestoreReload = b.now()
		b.w.reload()
	}
}

func withoutFragment(u string) string {
	if i := strings.IndexByte(u, '#'); i >= 0 {
		return u[:i]
	}
	return u
}

func rawOrNull(r json.RawMessage) json.RawMessage {
	if len(r) == 0 {
		return json.RawMessage("null")
	}
	return r
}

// heard handles one Hyperclay Desktop line meant for the bridge and reports whether
// it was one.
func (b *bridge) heard(f *hostLine) bool {
	switch f.Type {
	case "reply":
		if b.pending[f.ID] == nil {
			return true
		}
		switch {
		case f.Native:
			b.native(f.ID, f.Message)
		case f.OK:
			b.finish(f.ID, answer{OK: true, Value: f.Value}.text())
		default:
			code := f.Code
			if code == "" {
				code = "io_error"
			}
			b.finish(f.ID, answer{Code: code, Message: f.Message, URL: f.URL}.text())
		}
		return true
	case "event":
		dot := strings.IndexByte(f.ID, '.')
		if b.pending[f.ID] == nil || f.Name == "" || dot < 0 {
			return true
		}
		b.deliver(map[string]any{"kind": "event", "id": f.ID[dot+1:], "name": f.Name, "data": rawOrNull(f.Data)})
		return true
	case "push":
		switch f.Name {
		case "revoke":
			revoked := f.Powers
			if revoked == nil {
				revoked = []string{}
			}
			b.powers.drop(revoked)
			b.deliver(map[string]any{"kind": "revoke", "powers": revoked})
			return true
		case "reload":
			b.w.readyToReload(func(ok bool) {
				if ok {
					b.w.reload()
				}
			})
			return true
		}
		return false
	case "worker":
		b.relayToWorker(f.Data)
		return true
	}
	return false
}

// deliver dispatches a clayapp event to the top frame only.
func (b *bridge) deliver(detail map[string]any) {
	data, err := json.Marshal(detail)
	if err == nil {
		b.w.d.Deliver(string(data))
	}
}

// signal delivers a menu, menu bar or notification click, or a shortcut press.
func (b *bridge) signal(name, id string) {
	b.deliver(map[string]any{"kind": "signal", "name": name, "id": id})
}

// native: Hyperclay Desktop said yes to this call id. The window acts only on the
// method it recorded for that id, never on anything Hyperclay Desktop's line carries.
func (b *bridge) native(key, message string) {
	c := b.pending[key]
	if c == nil {
		return
	}
	if kind := pickKinds[c.method]; c.power == "files" && kind != "" {
		b.pick(key, kind, c.args, message)
		return
	}
	if powerCalls[c.power+"."+c.method] {
		b.powers.act(c.power, c.method, c.args, func(text string) { b.finish(key, text) })
		return
	}
	if c.power != "app" || !windowMethods[c.method] {
		b.finish(key, denied("invalid"))
		return
	}
	var a struct {
		Title  *string  `json:"title"`
		Text   *string  `json:"text"`
		X      *float64 `json:"x"`
		Y      *float64 `json:"y"`
		Width  *float64 `json:"width"`
		Height *float64 `json:"height"`
	}
	json.Unmarshal(c.args, &a)
	switch c.method {
	case "setTitle":
		title := ""
		if a.Title != nil {
			title = strings.TrimSpace(*a.Title)
		}
		if title == "" {
			title = b.w.name
		}
		b.w.d.SetTitle(prefix(title, 200))
	case "getBounds":
		r := b.w.d.Bounds()
		v, _ := json.Marshal(map[string]int{"x": r.X, "y": r.Y, "width": r.Width, "height": r.Height})
		b.finish(key, answer{OK: true, Value: v}.text())
		return
	case "setBounds":
		r := b.w.d.Bounds()
		if v, ok := finite(a.X); ok {
			r.X = int(v)
		}
		if v, ok := finite(a.Y); ok {
			r.Y = int(v)
		}
		if v, ok := finite(a.Width); ok {
			r.Width = int(min(max(v, 100), 20000))
		}
		if v, ok := finite(a.Height); ok {
			r.Height = int(min(max(v, 100), 20000))
		}
		b.w.d.SetBounds(r)
	case "setBadge":
		text := ""
		if a.Text != nil {
			text = prefix(*a.Text, 8)
		}
		b.w.d.SetBadge(text)
	default:
		// focus never takes the keyboard from another app on a timer; right
		// after a shortcut or menu bar item of this app, it brings the window forward.
		if b.w.consumeGesture() {
			b.w.showWindow("")
		} else if b.w.d.Active() {
			b.w.d.Show("")
		} else {
			b.w.d.RequestAttention()
		}
	}
	b.finish(key, okText)
}

func finite(v *float64) (float64, bool) {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) {
		return 0, false
	}
	return *v, true
}

// prefix is s cut to n characters (runes).
func prefix(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// pick shows the panel for a pick Hyperclay Desktop approved and reports the choice
// back; Hyperclay Desktop checks the path and answers the page. When Hyperclay Desktop refused
// the last choice, refusal says why before the panel opens again.
func (b *bridge) pick(key, kind string, raw json.RawMessage, refusal string) {
	if b.pickOpen {
		b.finish(key, denied("busy"))
		return
	}
	var a struct {
		SuggestedName string   `json:"suggestedName"`
		Extensions    []string `json:"extensions"`
		Title         string   `json:"title"`
		Keep          bool     `json:"keep"`
	}
	json.Unmarshal(raw, &a)
	p := Pick{Kind: kind, Title: prefix(a.Title, 80)}
	if kind == "save" {
		p.Name = prefix(strings.ReplaceAll(a.SuggestedName, "/", "-"), 255)
	}
	if len(a.Extensions) > 32 {
		a.Extensions = a.Extensions[:32]
	}
	p.Extensions = a.Extensions
	if a.Keep {
		p.Title = keepMessage(b.w.name, kind == "folder")
	}
	b.pickOpen = true
	report := func(path string) {
		b.pickOpen = false
		if b.pending[key] == nil {
			return
		}
		value := json.RawMessage("null")
		if path != "" {
			value, _ = json.Marshal(map[string]string{"path": path})
		}
		if !b.w.send(htmlfileapps.Frame{Type: "native", ID: key, Value: value}) {
			b.finish(key, denied("host_gone"))
		}
	}
	if refusal == "" {
		b.w.pickFile(p, report)
		return
	}
	b.w.d.Alert(Alert{Title: prefix(refusal, 400), Buttons: []string{words.chooseAgain, words.cancel}, Destructive: -1, Cancel: 1}, func(button int) {
		if button == 0 {
			b.w.pickFile(p, report)
			return
		}
		report("")
	})
}

// relayToWorker hands one op to the app's worker, starting it on first use.
func (b *bridge) relayToWorker(data json.RawMessage) {
	var line bytes.Buffer
	if len(data) == 0 || json.Compact(&line, data) != nil {
		return
	}
	var op struct {
		ID string `json:"id"`
		Op string `json:"op"`
	}
	if json.Unmarshal(line.Bytes(), &op) != nil {
		return
	}
	b.wmu.Lock()
	if op.Op == "exec" && op.ID != "" {
		b.execs[op.ID] = true
	}
	if b.worker == nil {
		b.worker = appworker.StartLocal(workerOut{b}, b.w.sweeper(), b.w.session)
	}
	worker := b.worker
	b.wmu.Unlock()
	if !worker.Write(line.Bytes()) {
		b.w.send(htmlfileapps.Frame{Type: "worker", Name: "gone"})
	}
}

// workerOut takes the worker's answers, one line per Write, from the worker's
// goroutines, and sends each to Hyperclay Desktop.
type workerOut struct{ b *bridge }

func (o workerOut) Write(p []byte) (int, error) {
	line := bytes.TrimRight(p, "\n")
	var res struct {
		ID   string `json:"id"`
		Done bool   `json:"done"`
	}
	if json.Unmarshal(line, &res) == nil && res.Done && res.ID != "" {
		o.b.wmu.Lock()
		delete(o.b.execs, res.ID)
		o.b.wmu.Unlock()
	}
	o.b.w.send(htmlfileapps.Frame{Type: "worker", Data: json.RawMessage(append([]byte(nil), line...))})
	return len(p), nil
}

// hostLost: Hyperclay Desktop went away. Every waiting call answers host_gone and the
// worker stops, which stops every command and what it started, off the UI
// thread. done gets whether a command was running.
func (b *bridge) hostLost(done func(hadCommands bool)) {
	for key := range b.pending {
		b.finish(key, denied("host_gone"))
	}
	b.reported = false
	b.wmu.Lock()
	had := len(b.execs) > 0
	b.execs = map[string]bool{}
	worker := b.worker
	b.worker = nil
	b.wmu.Unlock()
	if worker == nil {
		done(had)
		return
	}
	go func() {
		worker.Stop()
		b.w.d.Post(func() { done(had) })
	}()
}

// stopWorker stops the worker as the window process ends. It blocks.
func (b *bridge) stopWorker() {
	b.wmu.Lock()
	worker := b.worker
	b.worker = nil
	b.wmu.Unlock()
	if worker != nil {
		worker.Stop()
	}
}

// pickFile shows a file panel, or answers with the test path on the Linux
// box's end-to-end run.
func (w *window) pickFile(p Pick, done func(string)) {
	if path := os.Getenv(testPickEnv); path != "" {
		done(path)
		return
	}
	w.d.Pick(p, done)
}
