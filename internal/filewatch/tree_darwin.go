//go:build darwin && cgo

package filewatch

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// macPace is how long a macTree waits for what.
type macPace struct {
	// first is for the first stream, while somebody waits for the folder to be served, and for the last goodbye.
	first time.Duration
	// call is for every later message to fseventsd.
	call time.Duration
	// silent is how long a stream may say nothing while something changed on this Mac, and idle how long in any case.
	silent, idle time.Duration
	// doubt is how old the last report may be when a look finds a change.
	doubt time.Duration
	// answer is how long each test waits for its report.
	answer []time.Duration
	// retry is the time between new streams while none of them reports. The last one repeats.
	retry []time.Duration
}

var macPaceNormal = macPace{
	first:  time.Second,
	call:   10 * time.Second,
	silent: time.Minute,
	idle:   10 * time.Minute,
	doubt:  5 * time.Second,
	answer: []time.Duration{5 * time.Second, 10 * time.Second},
	retry:  []time.Duration{time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute},
}

// macTree reads FSEvents for a Tree. fseventsd can stop reporting without an error, so a stream that has been silent has to
// prove itself: a file in the canary folder is renamed and the report about it must come.
type macTree struct {
	tree   *Tree
	root   string
	canary string
	skip   func(rel string) bool
	logf   func(format string, args ...any)
	pace   macPace
	system macSystem

	// Only tend touches these. number is the Mac's change number when the last report from the canary folder came. strayed
	// means the folder was moved since the stream opened, so the stream may not hear it any more.
	number  uint64
	strayed bool

	// calling is held by the one message to fseventsd that is on its way. Its holder alone touches closeStream.
	calling     chan struct{}
	closeStream func()

	sound   chan struct{}
	chirped chan struct{}
	doubted chan struct{}
	moved   chan struct{}
	halt    chan struct{}
	done    chan struct{}

	mu sync.Mutex
	// real is the folder as the disk names it, which is how reports name it.
	real  string
	heard time.Time
}

// WatchTree opens the reports about root. The error is ErrNoReports for a disk whose changes macOS does not hear of.
func WatchTree(root string, o TreeOptions) (*Tree, error) {
	return watchMac(root, o, macPaceNormal, fsevents)
}

func watchMac(root string, o TreeOptions, pace macPace, system macSystem) (*Tree, error) {
	real, err := diskPath(root)
	if err != nil {
		return nil, err
	}
	kind, reports, err := diskReports(real)
	if err != nil {
		return nil, err
	}
	if !reports {
		return nil, fmt.Errorf("%w, because it is on a network drive or another disk that macOS does not watch (%s)", ErrNoReports, kind)
	}
	canary := o.Canary
	if canary != "" {
		if err := os.MkdirAll(canary, 0o700); err != nil {
			return nil, err
		}
		if canary, err = diskPath(canary); err != nil {
			return nil, err
		}
	}
	m := &macTree{
		tree: newTree(), root: root, canary: canary, skip: o.Skip, logf: o.Logf, pace: pace, system: system,
		calling: make(chan struct{}, 1), sound: make(chan struct{}, 1), chirped: make(chan struct{}, 1), doubted: make(chan struct{}, 1), moved: make(chan struct{}, 1),
		halt: make(chan struct{}), done: make(chan struct{}), real: real,
	}
	m.tree.system = m
	err = m.open(pace.first)
	go m.tend(err)
	return m.tree, nil
}

func diskReports(path string) (kind string, reports bool, err error) {
	var disk unix.Statfs_t
	if err := unix.Statfs(path, &disk); err != nil {
		return "", false, err
	}
	kind = unix.ByteSliceToString(disk.Fstypename[:])
	return kind, disk.Flags&unix.MNT_LOCAL != 0 && reportingDisk(kind), nil
}

// listing leaves out a server or cloud drive that is mounted in the folder.
func (m *macTree) listing(rel string) bool {
	_, reports, err := diskReports(filepath.Join(m.root, rel))
	return err != nil || reports
}

func (m *macTree) forget(string) {}

// reportingDisk leaves out a server or cloud drive that is mounted as if it were local: what others change there is never
// reported, and the canary, which is on this Mac's own disk, would not tell.
func reportingDisk(kind string) bool {
	return slices.Contains([]string{"apfs", "hfs", "exfat", "msdos"}, kind)
}

// diskPath is a folder's path without links and spelled as on the disk. Reading the folder first also has macOS ask the
// person for access, when it has to, before a stream is opened that would be refused.
func diskPath(path string) (string, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer unix.Close(fd)
	return fdPathDarwin(fd)
}

// tend keeps the stream alive. err is why the first one did not open.
func (m *macTree) tend(err error) {
	defer close(m.done)
	for {
		for tries := 0; err != nil; tries++ {
			if m.tree.live.Swap(false) {
				m.say("%v; checking at intervals until reports are back", err)
				m.tree.noteAll()
			}
			if !m.wait(m.pace.retry[min(tries, len(m.pace.retry)-1)]) {
				return
			}
			if err = m.renew(); err == nil {
				m.tree.live.Store(true)
				m.say("reports are back")
				m.tree.noteAll()
			}
		}
		if !m.rest() {
			return
		}
		if err = m.prove(); err == nil {
			continue
		}
		m.say("%v; opening a new stream", err)
		if err = m.renew(); err == nil {
			m.say("the new stream reports")
			m.tree.noteAll()
		}
	}
}

// rest waits until the stream has to prove itself. It is false when the tree closes.
func (m *macTree) rest() bool {
	for {
		wait := m.pace.silent - time.Since(m.lastHeard())
		if wait <= 0 {
			if m.stirred() || time.Since(m.lastHeard()) >= m.pace.idle {
				return true
			}
			wait = m.pace.silent
		}
		// All streams hear every canary. The first one to ask answers for the others, unless they all ask at once.
		apart := rand.N(m.pace.silent/30 + 1)
		select {
		case <-m.halt:
			return false
		case <-m.chirped:
			m.count()
		case <-m.doubted:
			return true
		case <-m.moved:
			m.strayed = true
			return true
		case <-time.After(wait + apart):
		}
	}
}

// stirred reports whether anything but a canary changed on this Mac since the last canary was heard.
func (m *macTree) stirred() bool {
	before := m.number
	return !m.count() || m.number == 0 || m.number != before
}

func (m *macTree) count() bool {
	var number uint64
	if !m.ask(m.pace.call, m.halt, func() { number = m.system.number() }) {
		return false
	}
	m.number = number
	return true
}

// prove answers nil when the stream watches the folder where it is now and still reports.
func (m *macTree) prove() error {
	if real, err := diskPath(m.root); err == nil && (m.strayed || real != m.where()) {
		return fmt.Errorf("the folder was moved and is now %s", real)
	}
	if m.canary == "" {
		m.mu.Lock()
		m.heard = time.Now()
		m.mu.Unlock()
		return nil
	}
	if len(m.calling) != 0 {
		return errors.New("fseventsd does not answer")
	}
	for _, limit := range m.pace.answer {
		asked := time.Now()
		if err := m.chirp(); err != nil {
			return err
		}
		if m.hears(asked, limit) {
			return nil
		}
	}
	return errors.New("macOS stopped reporting changes")
}

// chirp makes one change in the canary folder. A rename writes no file content.
func (m *macTree) chirp() error {
	one, other := filepath.Join(m.canary, "tick"), filepath.Join(m.canary, "tock")
	if os.Rename(one, other) == nil || os.Rename(other, one) == nil {
		return nil
	}
	if err := os.MkdirAll(m.canary, 0o700); err != nil {
		return err
	}
	return os.WriteFile(one, nil, 0o600)
}

func (m *macTree) hears(asked time.Time, limit time.Duration) bool {
	late := time.After(limit)
	for !m.lastHeard().After(asked) {
		select {
		case <-m.halt:
			return false
		case <-late:
			return false
		case <-m.sound:
		}
	}
	return true
}

func (m *macTree) renew() error {
	if err := m.open(m.pace.call); err != nil {
		return err
	}
	m.strayed = false
	return m.prove()
}

// open replaces the stream with a new one. While the folder is gone its last path is watched, because it may come back there.
func (m *macTree) open(limit time.Duration) error {
	var refused error
	if !m.ask(limit, m.halt, func() {
		m.hangUp()
		real, err := diskPath(m.root)
		m.mu.Lock()
		if err == nil {
			m.real = real
		}
		m.heard = time.Now()
		folders := []string{m.real}
		m.mu.Unlock()
		if m.canary != "" {
			folders = append(folders, m.canary)
		}
		m.closeStream, refused = m.system.open(folders, m.report)
	}) {
		return fmt.Errorf("fseventsd did not answer in %v", limit)
	}
	return refused
}

func (m *macTree) hangUp() {
	if m.closeStream != nil {
		m.closeStream()
		m.closeStream = nil
	}
}

// ask sends fseventsd one message and waits for the answer until limit or halt. A message that hangs keeps its goroutine and
// its place, so a daemon that never answers holds one goroutine and not one more at every try. A stream that opens after
// the tree was closed is closed again.
func (m *macTree) ask(limit time.Duration, halt <-chan struct{}, message func()) bool {
	late := time.NewTimer(limit)
	defer late.Stop()
	select {
	case m.calling <- struct{}{}:
	case <-halt:
		return false
	case <-late.C:
		return false
	}
	answered := make(chan struct{})
	go func() {
		message()
		if m.closing() {
			m.hangUp()
		}
		<-m.calling
		close(answered)
	}()
	select {
	case <-answered:
		return true
	case <-halt:
		return false
	case <-late.C:
		return false
	}
}

// report takes what fseventsd says, on a thread of the system's.
func (m *macTree) report(paths []string, flags []uint32) {
	m.mu.Lock()
	m.heard = time.Now()
	real := m.real
	m.mu.Unlock()
	poke(m.sound)
	for i, path := range paths {
		rel, inside := below(real, path)
		switch {
		case flags[i]&flagLost != 0:
			m.tree.noteAll()
		case m.canary != "" && isBelow(m.canary, path):
			poke(m.chirped)
		case flags[i]&flagRootMoved != 0:
			m.tree.noteAll()
			poke(m.moved)
		case !inside:
			m.tree.note("", true)
		case !m.skip(rel):
			m.tree.note(rel, flags[i] != 0)
		}
	}
}

func (m *macTree) lastHeard() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.heard
}

func (m *macTree) where() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.real
}

// doubt compares clock times, because the time a computer sleeps counts too.
func (m *macTree) doubt() {
	if ago := time.Now().Round(0).Sub(m.lastHeard().Round(0)); ago < 0 || ago > m.pace.doubt {
		poke(m.doubted)
	}
}

func (m *macTree) close() {
	close(m.halt)
	<-m.done
	m.ask(m.pace.first, nil, m.hangUp)
}

func (m *macTree) closing() bool {
	select {
	case <-m.halt:
		return true
	default:
		return false
	}
}

func (m *macTree) wait(d time.Duration) bool {
	select {
	case <-m.halt:
		return false
	case <-time.After(d):
		return true
	}
}

func (m *macTree) say(format string, args ...any) {
	if !m.closing() {
		m.logf(format, args...)
	}
}
