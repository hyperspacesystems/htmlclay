package served

import (
	"context"
	"io/fs"
	"regexp"
	"strings"
	"time"

	"github.com/panphora/htmlclay/internal/pagecall"
)

const (
	shutdownTimeout = 5 * time.Second
	readHeaderLimit = 10 * time.Second
)

// liveRoot names the folder no root may touch, when there is one. Only the trial binary sets it (rootguard_trial.go); tests replace it.
var liveRoot func() (string, error)

type config struct {
	roots       []string
	port        int
	localSource string
	assets      fs.FS
	// compileTailwind turns one document into its generated stylesheet. Nil
	// means the Node compile over localSource.
	compileTailwind func(html string) (string, error)
	personName      string
	controlFD       int
	bootstrapStdin  bool
	// service is the JS service this host consults while it holds a document's
	// lock, when the bootstrap line attaches one.
	service *serviceLink
	// dashboard is the workspace origin a framed document load may be framed by.
	dashboard string
	// workspaceEntry is where a top-level load of a root's "/" goes, if anywhere.
	workspaceEntry func(rootID string) string
	// onPageLoad hears about a document that answered a top-level page load.
	onPageLoad func(rootID, rel string)
	// onUnsavedReport hears a tab say whether its document holds unsaved edits.
	// inApp is a tab inside a Hyperclay Desktop app window.
	onUnsavedReport func(absPath, tab string, seq int64, unsaved, frozen, inApp bool)
	// heldCopy is Options.HeldCopy.
	heldCopy        func(rootID, rel string) (string, bool)
	onBeforeWrite   func(absPath string, data []byte)
	onExternalWrite func(absPath string, data []byte)
	// beforePage hears about a top-level page load before the page is written.
	beforePage func(rootID, absPath string)
	// onStructure hears about a completed structure step that moved a name.
	onStructure func(rootID, from, to string, isDir bool)
	// onCreate hears about a document the workspace created in this root.
	onCreate func(rootID, rel string)
	// onCopy hears about a completed duplicate in this root.
	onCopy func(rootID, from, to string)
	// stranger reports a document served with its scripts off here.
	stranger func(absPath string, linked bool) bool
	// onStranger hears that a person opened one (Options.OnStranger).
	onStranger func(absPath string, framed bool)
	// offlineBoot adds the offline copies boot script to a document load.
	offlineBoot func(html []byte) []byte
	// onRetire hears about a completed structure step that retired a name.
	onRetire func(rootID, name string, isDir bool)
	// onPageTokens hears every change to a root's page save tokens.
	onPageTokens func(removed bool)
	// htmlFileApp says what the page menu offers for running a document as its
	// own app: "install", "open" or "". installApp and openApp do what it says.
	htmlFileApp func(absPath string, inApp bool) string
	// appServed names the code an app window's document response carries
	// (Options.AppServed). Nil names nothing.
	appServed func(absPath string, stored, served []byte, documentURL string) (nonce, policy string)
	// documentPolicy is the network limit header for a document
	// (Options.DocumentPolicy). Nil sends none.
	documentPolicy func(absPath, documentURL string) string
	appScripts     func(ctx context.Context, absPath string, served []byte, documentURL string) []byte
	appID          func(absPath string) string
	// keptApart lists a served folder's apps installed from somewhere else (Options.KeptApart).
	keptApart  func(rootID string) []string
	installApp func(absPath string) (string, error)
	openApp    func(absPath string) (string, error)
	// newDocument makes a blank copy of a document (Options.NewDocument).
	newDocument func(absPath string, html []byte) (href, refusal string, err error)
	// openPath is a page's safe action on a path in home (Options.OpenPath).
	openPath func(pageFile, kind, path string) string
	// pageCall and pageEvents are a page's commands (Options.PageCall and
	// Options.PageEvents).
	pageCall   func(ctx context.Context, page pagecall.Ref, body []byte) (status int, reply []byte)
	pageEvents func(ctx context.Context, page pagecall.Ref, send func(line []byte) bool)
	// agentOffered and agentSend are Send to Agent (Options.AgentOffered and
	// Options.AgentSend).
	agentOffered func(absPath string) (label string, ok bool)
	agentSend    func(ctx context.Context, page pagecall.Ref, body []byte) (status int, reply []byte)
	// serviceCall and serviceEvents are a page's calls to installed background
	// services (Options.ServiceCall and Options.ServiceEvents).
	serviceCall   func(ctx context.Context, page pagecall.Ref, body []byte) (status int, reply []byte)
	serviceEvents func(ctx context.Context, page pagecall.Ref, send func(line []byte) bool)
	// internalDir is the app's own data folder (Options.InternalDir).
	internalDir string
	// logf writes to the app's log (Options.Logf).
	logf func(format string, args ...any)
	// events is the process's one frame stream: every root's commits and
	// watcher observations land in it, and the control listener reads it.
	events *eventRing
}

type rootSpec struct {
	id   string
	path string
	// publicHost is the served folder's own address, "<name>.htmlclay.localhost:<port>".
	// Empty in the trial binary, where each root has its own port.
	publicHost string
}

type readyRoot struct {
	ID   string `json:"id"`
	Path string `json:"path"`
	URL  string `json:"url"`
}

type readyLine struct {
	PID     int         `json:"pid"`
	Control string      `json:"control"`
	Roots   []readyRoot `json:"roots"`
	Epoch   string      `json:"epoch"`
}

// controlSecretPattern is the shape of the control secret: exactly 64 lowercase
// hex characters.
var controlSecretPattern = regexp.MustCompile("^[0-9a-f]{64}$")

// serviceEpochPattern is the shape of the JS service's epoch: 16 lowercase hex.
var serviceEpochPattern = regexp.MustCompile("^[0-9a-f]{16}$")

// validServicePeer is the shape every service peer must have: a loopback
// address, a 64-hex secret and a 16-hex epoch.
func validServicePeer(peer servicePeer) bool {
	return strings.HasPrefix(peer.URL, "http://127.0.0.1:") &&
		controlSecretPattern.MatchString(peer.Secret) &&
		serviceEpochPattern.MatchString(peer.Epoch)
}

// newRootHandler serves one root: Local's static catch-all, its document lane
// and its folder listings.
func newRootHandler(root rootSpec, cfg config) (*rootServer, error) {
	return newRootServer(root, cfg)
}
