package served

import (
	"context"
	"net/http"

	"github.com/panphora/htmlclay/internal/remotesend"
)

// AgentRemoteSend is POST /v1/agent/remote-send: the service asks Go to relay
// one Send that came through hyperclay.com. It names the file only by the
// served root the service syncs it into and the slash path inside it, both
// from its own node map; Go checks everything again before it relays. Wait is
// syncing or sync_conflict when the service holds the Send back: Go answers
// from a receipt first and otherwise defers with that code. NodeID is the file
// the service mapped to Rel and FolderNodeID the switched-on folder it sits
// in, both from the service's node map; Commitment and Proof are the passkey
// press hyperclay.com kept, which Go checks against those and its own keys.
type AgentRemoteSend struct {
	V             int              `json:"v"`
	SendID        string           `json:"sendId"`
	RootID        string           `json:"rootId"`
	Rel           string           `json:"rel"`
	NodeID        int64            `json:"nodeId"`
	FolderNodeID  int64            `json:"folderNodeId"`
	Binding       string           `json:"binding"`
	Action        string           `json:"action"`
	ContentSha256 string           `json:"contentSha256"`
	Commitment    string           `json:"commitment"`
	Proof         remotesend.Proof `json:"proof"`
	Wait          string           `json:"wait,omitempty"`
}

// AgentRemotePasskeys is POST /v1/agent/remote-passkeys: the owner's passkeys
// as hyperclay.com listed them on this pass. Go keeps which of them the person
// trusts on this computer.
type AgentRemotePasskeys struct {
	V        int                  `json:"v"`
	Passkeys []remotesend.Passkey `json:"passkeys"`
}

// AgentRemoteAnswer is Go's answer: delivered, deferred (the bytes on disk are
// not the sent version yet, the service holds the Send back, or another relay
// holds the file) or refused, with the code hyperclay.com is told.
type AgentRemoteAnswer struct {
	Outcome string `json:"outcome"`
	Code    string `json:"code,omitempty"`
	Via     string `json:"via,omitempty"`
}

// Agent remote outcomes.
const (
	AgentRemoteDelivered = "delivered"
	AgentRemoteDeferred  = "deferred"
	AgentRemoteRefused   = "refused"
)

// AgentRemoteWanted is POST /v1/agent/remote-wanted: what Go wants hyperclay.com
// to hold for Send from hyperclay.com, read by the service before each pass.
// SessionID is "" when no personal sync session can take a Send.
type AgentRemoteWanted struct {
	SessionID string              `json:"sessionId"`
	RootID    string              `json:"rootId"`
	Folders   []AgentRemoteFolder `json:"folders"`
	Links     []AgentRemoteLink   `json:"links"`
}

// AgentRemoteFolder is one folder's switch, by its slash path inside the root.
type AgentRemoteFolder struct {
	Rel string `json:"rel"`
	On  bool   `json:"on"`
}

// AgentRemoteLink is one HTML file bound to an agent session on this computer,
// inside a switched-on folder, with the binding id hyperclay.com sends back.
type AgentRemoteLink struct {
	Folder  string `json:"folder"`
	Rel     string `json:"rel"`
	Binding string `json:"binding"`
}

// AgentRemoteReport is a sync report's agent part: each folder's state on
// hyperclay.com and how many Sends wait for it.
type AgentRemoteReport struct {
	SessionID string                   `json:"sessionId"`
	Folders   []AgentRemoteFolderState `json:"folders"`
}

// AgentRemoteFolderState is one folder in a report. State is on, off, pending
// or error; Code says why a folder is pending or in error.
type AgentRemoteFolderState struct {
	Rel     string  `json:"rel"`
	State   string  `json:"state"`
	Code    *string `json:"code"`
	Waiting int     `json:"waiting"`
}

// AgentRemoteSinks are the functions the service's half of Send from
// hyperclay.com reaches Go through.
type AgentRemoteSinks struct {
	Wanted   func() AgentRemoteWanted
	Deliver  func(context.Context, AgentRemoteSend) AgentRemoteAnswer
	Passkeys func(AgentRemotePasskeys)
}

// SetAgentRemote names the functions behind the agent routes. Until they are
// set both routes answer 503, and the service leaves every Send waiting.
func (h *Host) SetAgentRemote(sinks AgentRemoteSinks) {
	if h.cfg.service == nil {
		return
	}
	h.cfg.service.agentSinks.Store(&sinks)
}

// serveAgentRemote is POST /v1/agent/remote-send and /v1/agent/remote-wanted.
// It reaches only the attached service: the bearer and both epochs were
// checked before any route ran.
func (a *controlAPI) serveAgentRemote(w http.ResponseWriter, r *http.Request, link *serviceLink, deliver bool) {
	if noService(w, link) {
		return
	}
	var req AgentRemoteSend
	if !decodeControlJSON(w, r, &req) {
		return
	}
	sinks := link.agentSinks.Load()
	if sinks == nil || sinks.Wanted == nil || sinks.Deliver == nil {
		writeControlJSON(w, http.StatusServiceUnavailable, controlError{Error: "not-ready"})
		return
	}
	if !deliver {
		writeControlJSON(w, http.StatusOK, sinks.Wanted())
		return
	}
	writeControlJSON(w, http.StatusOK, sinks.Deliver(r.Context(), req))
}

// serveAgentPasskeys is POST /v1/agent/remote-passkeys.
func (a *controlAPI) serveAgentPasskeys(w http.ResponseWriter, r *http.Request, link *serviceLink) {
	if noService(w, link) {
		return
	}
	var req AgentRemotePasskeys
	if !decodeControlJSON(w, r, &req) {
		return
	}
	sinks := link.agentSinks.Load()
	if sinks == nil || sinks.Passkeys == nil {
		writeControlJSON(w, http.StatusServiceUnavailable, controlError{Error: "not-ready"})
		return
	}
	sinks.Passkeys(req)
	writeControlJSON(w, http.StatusOK, struct{}{})
}
