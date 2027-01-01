package appwindow

import (
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// After a crash an app window stays open (David, 2026-12-02): it saves once,
// shows a bar with Open Hyperclay Desktop, watches for Hyperclay Desktop at the app's port,
// and hands the page over to a window the new Hyperclay Desktop opens once the page
// has saved. A quit never comes here: Hyperclay Desktop closes its windows first.

const hostWatchEvery = 2 * time.Second

// lostHost: Hyperclay Desktop's pipe closed. Commands stop and the page saves once. A
// window not open yet ends; an open one stays with the bar.
func (w *window) lostHost() {
	if w.hostGone {
		return
	}
	w.hostGone = true
	w.closeAllQuestions()
	if w.state != stateOpen {
		w.finish(1)
		return
	}
	w.b.hostLost(func(bool) {
		w.flushedWithin(2*time.Second, func(bool) {
			w.d.ShowHostBar(words.hostGoneBar, words.openHTMLClay, w.openHost)
			w.watchHost()
		})
	})
}

// openHost is the bar's button: when Hyperclay Desktop already answers it hands over
// at once, otherwise it starts Hyperclay Desktop and the watch hands over.
func (w *window) openHost() {
	origin := w.origin
	w.async(func() {
		up := w.hostAnswers(origin)
		w.d.Post(func() {
			if up {
				w.handOver()
				return
			}
			if err := w.startHTMLClay(); err != nil {
				w.notice(words.hostStartFailed)
				return
			}
			w.watchHost()
		})
	})
}

// watchHost checks every two seconds whether Hyperclay Desktop answers at the app's port.
func (w *window) watchHost() {
	if w.watching || w.closing {
		return
	}
	w.watching = true
	w.d.After(hostWatchEvery, w.checkHost)
}

func (w *window) checkHost() {
	if w.closing {
		w.watching = false
		return
	}
	origin := w.origin
	w.async(func() {
		up := w.hostAnswers(origin)
		w.d.Post(func() {
			if !up {
				w.d.After(hostWatchEvery, w.checkHost)
				return
			}
			w.watching = false
			w.handOver()
		})
	})
}

// handOver saves the page to the Hyperclay Desktop that now answers, asks it to open
// this app as the desktop launcher does, and closes this window, whose pipe
// went to the Hyperclay Desktop that stopped. A page that cannot save asks first; a
// person who keeps the window keeps the bar, and its button tries again.
func (w *window) handOver() {
	if w.handingOver || w.closing {
		return
	}
	w.handingOver = true
	proceed := func(ok bool) {
		if !ok {
			w.handingOver = false
			return
		}
		if err := w.openApp(w.id); err != nil {
			w.handingOver = false
			w.notice(words.hostStartFailed)
			return
		}
		w.d.HideHostBar()
		w.closing = true
		w.finish(0)
	}
	w.flushed(func(saved bool) {
		if saved {
			proceed(true)
			return
		}
		w.askLoseChanges(words.unsavedLead, words.closeAnyway, proceed)
	})
}

// startHTMLClay starts Hyperclay Desktop with no arguments, as its menu entry does.
func startHTMLClay() error { return startDetached() }

// openAppWindow asks Hyperclay Desktop to open app id, as a desktop launcher does
// (hyperclay --app <id>).
func openAppWindow(id string) error { return startDetached(ForwardArg, id) }

// startDetached starts this binary with args, apart from this window: no
// standard streams (they are the old protocol pipe) and its own session.
func startDetached(args ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	exe = htmlfileapps.HostProgram(exe)
	cmd := exec.Command(exe, args...)
	detach(cmd, true)
	if err := cmd.Start(); err != nil {
		// A job that refuses breakaway (Windows) gets a plain detached start.
		cmd = exec.Command(exe, args...)
		detach(cmd, false)
		if err := cmd.Start(); err != nil {
			return err
		}
	}
	go cmd.Wait()
	return nil
}

// hostAnswers reports whether something listens on the app's port on this
// computer, which after a crash is the new Hyperclay Desktop.
func hostAnswers(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Port() == "" {
		return false
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", u.Port()), 500*time.Millisecond)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}
