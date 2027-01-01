package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/pagecall"
	"github.com/panphora/htmlclay/internal/pagegate"
	"github.com/panphora/htmlclay/internal/pagename"
	"github.com/panphora/htmlclay/internal/pathrel"
	"github.com/panphora/htmlclay/internal/remotesend"
	"github.com/panphora/htmlclay/internal/served"
	"github.com/panphora/htmlclay/internal/sessionbind"
	"github.com/panphora/htmlclay/internal/sessions"
)

// remoteSource is the activity log's source for a Send from hyperclay.com.
const remoteSource = "hyperclay.com"

var (
	remoteBindingRe = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
	remoteSha256Re  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// remoteBusy defers a Send whose file another relay is using, or whose own
// relay is still running, so nothing was sent, with the wait code
// hyperclay.com takes for "ask again on a later pass". It writes no receipt.
var remoteBusy = served.AgentRemoteAnswer{Outcome: served.AgentRemoteDeferred, Code: "syncing"}

// remoteStarting defers a Send whose session an earlier Send is starting
// again: Hyperclay Desktop waits out the restart before it tries that session again.
var remoteStarting = served.AgentRemoteAnswer{Outcome: served.AgentRemoteDeferred, Code: "session_starting"}

// remoteWaits is what the service may hold a Send back for: its file is not
// in the node map or on disk yet, or sync holds a conflict on it.
var remoteWaits = map[string]bool{"syncing": true, "sync_conflict": true}

// remoteCodes is every refusal code hyperclay.com accepts from a computer
// (its device lane's closed set). A code outside it is sent as relay_failed.
var remoteCodes = map[string]bool{
	"not_bound": true, "folder_off": true, "file_changed": true, "sessions_disabled": true,
	"caller_untrusted": true, "shared_folder": true, "invalid": true, "invalid_request": true,
	"io_error": true, "folder_downloads": true, "not_live": true, "resume_cooldown": true,
	"relay_failed": true, "resume_failed": true, "delivery_uncertain": true, "rate_limited": true,
	"passkey_mismatch": true,
}

// checkRemotePress answers "" when a passkey the person trusts on this
// computer approved exactly this Send, from hyperclay.com's own pages, and is
// unexpired. A key the person has not trusted here yet, including one
// hyperclay.com listed again with another public key, defers the Send with
// passkey_new until they trust or confirm it (or it expires); any other press
// is refused with passkey_mismatch. This is what keeps a hyperclay.com that was
// taken over from starting a relay: it can store and lease Sends, but it cannot
// sign one with the owner's passkey.
func (a *app) checkRemotePress(req served.AgentRemoteSend, session config.SyncSession) (outcome, code string) {
	c, ok := remotesend.ParseCommitment(req.Commitment)
	if !ok || c.SendID != req.SendID || c.NodeID != req.NodeID || c.FolderNodeID != req.FolderNodeID ||
		c.Binding != req.Binding || c.Action != req.Action || c.ContentSha256 != req.ContentSha256 || !time.Now().Before(c.Expires) {
		return served.AgentRemoteRefused, "passkey_mismatch"
	}
	account, site := a.remoteSendSite(session)
	keys, err := a.remotePasskeys().List(account)
	if err != nil {
		return served.AgentRemoteRefused, "io_error"
	}
	for _, k := range keys {
		if k.ID != req.Proof.CredentialID {
			continue
		}
		if !k.Trusted {
			return served.AgentRemoteDeferred, "passkey_new"
		}
		if remotesend.VerifyPress(req.Commitment, req.Proof, k, site) != nil {
			return served.AgentRemoteRefused, "passkey_mismatch"
		}
		return "", ""
	}
	return served.AgentRemoteDeferred, "passkey_new"
}

// remoteSendSite names the trusted-passkeys list's account (the sync server
// and the account on it) and where a press for it may come from.
func (a *app) remoteSendSite(session config.SyncSession) (string, remotesend.Site) {
	a.rt.syncMu.Lock()
	username := ""
	if record, err := a.syncRecordLocked(); err == nil && record.Account != nil {
		username = record.Account.Username
		for _, row := range record.Accounts {
			if row.AccountID == session.AccountID && row.Username != "" {
				username = row.Username
				break
			}
		}
	}
	a.rt.syncMu.Unlock()
	server := syncServerURL()
	host := remoteSendHostFromBuild()
	if host == "" {
		if u, err := url.Parse(server); err == nil {
			host = u.Host
		}
	}
	return server + "#" + strconv.FormatInt(session.AccountID, 10), remotesend.Site{Host: host, Username: username}
}

// remotePasskeys is the trusted-passkeys file, made on first use.
func (a *app) remotePasskeys() *remotesend.Passkeys {
	a.passkeysOnce.Do(func() {
		a.passkeys = remotesend.OpenPasskeys(a.rt.configDir)
	})
	return a.passkeys
}

// listRemotePasskeys is the served host's sink for the owner's passkeys as
// hyperclay.com listed them on this pass.
func (a *app) listRemotePasskeys(req served.AgentRemotePasskeys) {
	session, _, ok := a.personalSync()
	if !ok || req.V != 1 || req.Passkeys == nil {
		return
	}
	account, _ := a.remoteSendSite(session)
	changed, err := a.remotePasskeys().Update(account, req.Passkeys)
	if err != nil {
		a.rt.logger.Printf("Could not keep the passkeys listed by hyperclay.com: %v", err)
	}
	if changed {
		a.changed()
	}
}

// setRemotePasskey trusts or stops trusting one of the owner's passkeys on this
// computer, then wakes the service so Sends waiting for that key go out.
func (a *app) setRemotePasskey(e appcore.Effect) *appcore.Refusal {
	session, _, ok := a.personalSync()
	if !ok || session.RootID != e.FolderID {
		return &appcore.Refusal{Code: appcore.RefuseNotAllowedNow, SubjectID: e.FolderID}
	}
	account, _ := a.remoteSendSite(session)
	found, err := a.remotePasskeys().SetTrusted(account, e.Key, e.On, e.Confirmed)
	if err != nil {
		a.rt.logger.Printf("Could not change a trusted passkey: %v", err)
		return &appcore.Refusal{Code: appcore.RefuseFailed}
	}
	if !found {
		return &appcore.Refusal{Code: appcore.RefuseNotAllowedNow, SubjectID: e.FolderID}
	}
	a.changed()
	go a.sendSyncWanted()
	return nil
}

// remoteReceipts is the receipts file, made on first use.
func (a *app) remoteReceipts() *remotesend.Store {
	a.receiptsOnce.Do(func() {
		a.receipts = remotesend.Open(a.rt.configDir)
	})
	return a.receipts
}

// deliverRemoteSend is the served host's sink for a Send that came through
// hyperclay.com. The service found the file in its node map. In this order it
// checks the request, answers a Send that has a receipt from that receipt,
// checks agent sessions and what the service holds the Send back for, then runs
// every check the local Send runs, before one relay at most. It never joins
// another relay of the same file, so only the relay it starts records how the
// Send ended.
func (a *app) deliverRemoteSend(ctx context.Context, req served.AgentRemoteSend) served.AgentRemoteAnswer {
	note := remoteActivity{Source: remoteSource, Send: req.SendID}
	refuse := func(path, kind, code string) served.AgentRemoteAnswer {
		if path == "" {
			path = req.Rel
		}
		a.noteAgentActivity(path, kind, req.Action, "", &sessions.DeliveryError{Code: code}, note)
		return served.AgentRemoteAnswer{Outcome: served.AgentRemoteRefused, Code: code}
	}
	if req.V != 1 || !sessions.ValidUUID(req.SendID) || !remoteAction(req.Action) ||
		!remoteBindingRe.MatchString(req.Binding) || !remoteSha256Re.MatchString(req.ContentSha256) ||
		(req.Wait != "" && !remoteWaits[req.Wait]) {
		return refuse("", "", "invalid_request")
	}
	if r, ok, err := a.remoteReceipts().Get(req.SendID); err != nil {
		return refuse("", "", "io_error")
	} else if ok {
		return remoteAnswerFor(r)
	}
	if !a.rt.cfg.AgentSessionsEnabled() {
		return refuse("", "", "sessions_disabled")
	}
	if req.Wait != "" {
		return served.AgentRemoteAnswer{Outcome: served.AgentRemoteDeferred, Code: req.Wait}
	}
	session, root, ok := a.personalSync()
	if !ok || session.RootID != req.RootID {
		return refuse("", "", "not_bound")
	}
	path, ok := remoteSendPath(root, req.Rel)
	if !ok {
		return refuse("", "", "invalid_request")
	}
	if !remoteSendFolderOn(session, root, path) {
		return refuse(path, "", "folder_off")
	}
	b, ok := a.sessionBindings().ForPath(path)
	if !ok || b.ID != req.Binding {
		return refuse(path, "", "not_bound")
	}
	switch outcome, code := a.checkRemotePress(req, session); outcome {
	case served.AgentRemoteRefused:
		return refuse(path, b.Kind, code)
	case served.AgentRemoteDeferred:
		a.noteAgentActivity(path, b.Kind, req.Action, "", &sessions.DeliveryError{Code: code}, note)
		return served.AgentRemoteAnswer{Outcome: outcome, Code: code}
	}
	res, code, _ := a.pageGate().Check(ctx, pagecall.Ref{Path: path, Root: root}, pagegate.RemoteNotifyNeed())
	if code != "" {
		return refuse(path, b.Kind, remoteCode(code))
	}
	if res.Mark != b.Mark {
		a.sessionBindings().Delete(b.ID)
		return refuse(path, b.Kind, "not_bound")
	}
	sum, err := fileSha256(path)
	if err != nil {
		return refuse(path, b.Kind, "io_error")
	}
	if sum != req.ContentSha256 {
		a.noteAgentActivity(path, b.Kind, req.Action, "", &sessions.DeliveryError{Code: "syncing"}, note)
		return served.AgentRemoteAnswer{Outcome: served.AgentRemoteDeferred, Code: "syncing"}
	}
	var answer served.AgentRemoteAnswer
	switch a.agentHubInstance().lead(ctx, path, func(relayCtx context.Context) (int, []byte) {
		answer = a.relayRemoteSend(relayCtx, path, b, req)
		return http.StatusOK, remoteReply(answer)
	}) {
	case leadBusy:
		return remoteBusy
	case leadRateLimited:
		return refuse(path, b.Kind, "rate_limited")
	}
	return answer
}

// relayRemoteSend records the Send before its relay runs, relays Hyperclay Desktop's
// own message, and records how the relay ended. A Send that already has a
// receipt is answered from it and never relayed again.
func (a *app) relayRemoteSend(ctx context.Context, path string, b sessionbind.Binding, req served.AgentRemoteSend) served.AgentRemoteAnswer {
	receipts := a.remoteReceipts()
	r, begun, err := receipts.Begin(req.SendID)
	if err != nil {
		return served.AgentRemoteAnswer{Outcome: served.AgentRemoteRefused, Code: "io_error"}
	}
	if !begun {
		return remoteAnswerFor(r)
	}
	msg := fmt.Sprintf(appcore.TextAgentRemoteMessage, path, notifyCommand(path, b))
	delivery, err := a.relayToBinding(ctx, b, msg)
	failure := ""
	if err != nil {
		failure, _ = relayFailure(err)
	}
	if failure == sessions.CodeResumeCooldown {
		if err := receipts.Abandon(req.SendID); err != nil {
			failure = "io_error"
		} else {
			a.noteAgentActivity(path, b.Kind, req.Action, "", &sessions.DeliveryError{Code: remoteStarting.Code}, remoteActivity{Source: remoteSource, Send: req.SendID})
			return remoteStarting
		}
	}
	a.noteAgentActivity(path, b.Kind, req.Action, delivery.Via, err, remoteActivity{Source: remoteSource, Send: req.SendID})
	answer := served.AgentRemoteAnswer{Outcome: served.AgentRemoteDelivered, Via: delivery.Via}
	state, code := remotesend.StateDelivered, ""
	if err != nil {
		code = remoteCode(failure)
		answer = served.AgentRemoteAnswer{Outcome: served.AgentRemoteRefused, Code: code}
		state = remotesend.StateRefused
	}
	if err := receipts.Settle(req.SendID, state, code); err != nil {
		a.rt.logger.Printf("Could not record the end of a Send from hyperclay.com: %v", err)
	}
	return answer
}

func remoteAction(action string) bool {
	switch action {
	case "answers", "review", "feedback", "done", "send":
		return true
	}
	return false
}

func remoteCode(code string) string {
	if remoteCodes[code] {
		return code
	}
	return sessions.CodeRelayFailed
}

// remoteAnswerFor is the answer a Send that already has a receipt gets. A
// receipt still delivering belongs to a relay running in this process, so that
// Send waits for a later pass.
func remoteAnswerFor(r remotesend.Receipt) served.AgentRemoteAnswer {
	switch r.State {
	case remotesend.StateDelivered:
		return served.AgentRemoteAnswer{Outcome: served.AgentRemoteDelivered}
	case remotesend.StateRefused:
		return served.AgentRemoteAnswer{Outcome: served.AgentRemoteRefused, Code: remoteCode(r.Code)}
	case remotesend.StateDelivering:
		return remoteBusy
	}
	return served.AgentRemoteAnswer{Outcome: served.AgentRemoteRefused, Code: remotesend.CodeUncertain}
}

// remoteReply is an answer in the shape every Send to Agent flight answers
// with, so a Send on this computer that joins a remote relay reads the same
// reply.
func remoteReply(answer served.AgentRemoteAnswer) []byte {
	data, _ := json.Marshal(struct {
		OK   bool   `json:"ok"`
		Code string `json:"code,omitempty"`
		Via  string `json:"via,omitempty"`
	}{answer.Outcome == served.AgentRemoteDelivered, answer.Code, answer.Via})
	return data
}

// personalSync answers the row and the folder of the enabled personal sync
// session, when its key is accepted and its folder is served. Another server has
// none: a Send is approved with a passkey that belongs to hyperclay.com.
func (a *app) personalSync() (config.SyncSession, string, bool) {
	a.rt.syncMu.Lock()
	record, err := a.syncRecordLocked()
	var session config.SyncSession
	found := false
	if err == nil && record.Account != nil && record.Account.Server == "" && record.KeyRefused == nil {
		for _, s := range record.SyncSessions {
			if s.Kind == "personal" && s.Enabled {
				session, found = s, true
				break
			}
		}
	}
	a.rt.syncMu.Unlock()
	if !found {
		return config.SyncSession{}, "", false
	}
	a.servedMu.RLock()
	defer a.servedMu.RUnlock()
	for _, m := range a.servedByName {
		if m.folder.ID == session.RootID {
			return session, canonicalPath(m.folder.Path), true
		}
	}
	return config.SyncSession{}, "", false
}

// remoteWanted is the service's view of Send from hyperclay.com: the personal
// sync session, its folders with their switch, and the link of every HTML file
// bound to an agent session on this computer inside a switched-on folder. With
// agent sessions off no file is linked, so hyperclay.com offers no Send.
func (a *app) remoteWanted() served.AgentRemoteWanted {
	wanted := served.AgentRemoteWanted{Folders: []served.AgentRemoteFolder{}, Links: []served.AgentRemoteLink{}}
	session, root, ok := a.personalSync()
	if !ok {
		return wanted
	}
	wanted.SessionID, wanted.RootID = session.ID, session.RootID
	for _, f := range session.AgentFolders {
		if validAgentRel(f.Rel) {
			wanted.Folders = append(wanted.Folders, served.AgentRemoteFolder{Rel: f.Rel, On: f.On})
		}
	}
	if !a.rt.cfg.AgentSessionsEnabled() {
		return wanted
	}
	for _, b := range a.sessionBindings().List() {
		if b.Path == root || !pathrel.Within(b.Path, root) || !isHTMLName(b.Path) {
			continue
		}
		rel, err := filepath.Rel(root, b.Path)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		for _, f := range wanted.Folders {
			if f.On && strings.HasPrefix(rel, f.Rel+"/") {
				wanted.Links = append(wanted.Links, served.AgentRemoteLink{Folder: f.Rel, Rel: rel, Binding: b.ID})
				break
			}
		}
	}
	return wanted
}

// syncFolderNameRe is the sync engine's folder name rule (validateFolderName in
// service/local/src/sync-engine/validation.js). Sync never uploads a folder
// whose name fails it, so hyperclay.com can never switch that folder on.
var syncFolderNameRe = regexp.MustCompile(`^[a-z0-9_-]{1,255}$`)

// remoteSendFacts lists the folders a person can switch on for Send from
// hyperclay.com: each real folder directly inside the personal synced folder
// whose name sync uploads, with its switch, what hyperclay.com last said about
// it, and the Sends that wait for it.
func (a *app) remoteSendFacts(ff *appcore.FolderFact) {
	if ff.Path == "" || !ff.OnThisComputer || ff.Missing || ff.IdentityChanged {
		return
	}
	session, root, ok := a.personalSync()
	if !ok || session.RootID != ff.ID {
		return
	}
	reported := map[string]served.AgentRemoteFolderState{}
	a.rt.syncMu.Lock()
	if last := a.rt.syncLast; last != nil && last.Agent != nil && last.Agent.SessionID == session.ID {
		for _, f := range last.Agent.Folders {
			reported[f.Rel] = f
		}
	}
	a.rt.syncMu.Unlock()
	switched := map[string]bool{}
	for _, f := range session.AgentFolders {
		switched[f.Rel] = f.On
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !syncFolderNameRe.MatchString(name) {
			continue
		}
		row := appcore.FolderRemoteSend{Rel: name, State: appcore.RemoteSendOff}
		if switched[name] {
			row.State = appcore.RemoteSendSettingUp
			if r, ok := reported[name]; ok {
				switch r.State {
				case "on":
					row.State = appcore.RemoteSendOn
				case "error":
					row.State = appcore.RemoteSendError
					if r.Code != nil {
						row.Code = *r.Code
					}
				}
				row.Waiting = r.Waiting
			}
		}
		ff.RemoteSend = append(ff.RemoteSend, row)
	}
	account, _ := a.remoteSendSite(session)
	if keys, err := a.remotePasskeys().List(account); err == nil {
		for _, k := range keys {
			ff.RemotePasskeys = append(ff.RemotePasskeys, appcore.FolderRemotePasskey{ID: k.ID, Name: k.Name, Added: k.Added,
				Trusted: k.Trusted, Changed: k.Changed, FirstSeen: k.FirstSeen})
		}
	}
}

// setFolderRemoteSend turns Send from hyperclay.com on or off for one folder
// directly inside the personal synced folder. A folder switched off stays in
// sync.json, off, until the service reports hyperclay.com has it off too.
func (a *app) setFolderRemoteSend(e appcore.Effect) *appcore.Refusal {
	refused := &appcore.Refusal{Code: appcore.RefuseNotAllowedNow, SubjectID: e.FolderID}
	session, root, ok := a.personalSync()
	if !ok || session.RootID != e.FolderID || !validAgentRel(e.Rel) || strings.Contains(e.Rel, "/") || strings.HasPrefix(e.Rel, ".") ||
		(e.On && !syncFolderNameRe.MatchString(e.Rel)) {
		return refused
	}
	if info, err := os.Lstat(filepath.Join(root, e.Rel)); e.On && (err != nil || !info.IsDir()) {
		return refused
	}
	a.rt.syncMu.Lock()
	record, err := a.syncRecordLocked()
	if err != nil {
		a.rt.syncMu.Unlock()
		a.rt.logger.Printf("Could not change Send from hyperclay.com: sync.json: %v", err)
		return &appcore.Refusal{Code: appcore.RefuseFailed}
	}
	changed := false
	for i := range record.SyncSessions {
		s := &record.SyncSessions[i]
		if s.ID != session.ID {
			continue
		}
		next := []config.SyncAgentFolder{}
		found := false
		for _, f := range s.AgentFolders {
			if f.Rel == e.Rel {
				found = true
				f.On = e.On
			}
			next = append(next, f)
		}
		if !found && e.On {
			next = append(next, config.SyncAgentFolder{Rel: e.Rel, On: true})
		}
		if !reflect.DeepEqual(next, s.AgentFolders) && (found || e.On) {
			s.AgentFolders = next
			changed = true
		}
	}
	if changed {
		if err := record.Save(); err != nil {
			a.rt.syncMu.Unlock()
			a.rt.logger.Printf("Could not change Send from hyperclay.com: sync.json: %v", err)
			return &appcore.Refusal{Code: appcore.RefuseFailed}
		}
	}
	a.rt.syncMu.Unlock()
	if changed && e.On {
		account, _ := a.remoteSendSite(session)
		if _, err := a.remotePasskeys().TrustFirst(account); err != nil {
			a.rt.logger.Printf("Could not trust the passkeys hyperclay.com lists: %v", err)
		}
	}
	go a.sendSyncWanted()
	return nil
}

// pruneAgentFolders forgets each folder switched off on this computer once the
// service reports that hyperclay.com has it off too.
func pruneAgentFolders(record *config.Sync, report *served.AgentRemoteReport) bool {
	if report == nil {
		return false
	}
	off := map[string]bool{}
	for _, f := range report.Folders {
		if f.State == "off" {
			off[f.Rel] = true
		}
	}
	changed := false
	for i := range record.SyncSessions {
		s := &record.SyncSessions[i]
		if s.ID != report.SessionID {
			continue
		}
		var kept []config.SyncAgentFolder
		for _, f := range s.AgentFolders {
			if f.On || !off[f.Rel] {
				kept = append(kept, f)
			}
		}
		if len(kept) != len(s.AgentFolders) {
			s.AgentFolders = kept
			changed = true
		}
	}
	return changed
}

// validAgentRel reports a slash path inside a folder: no empty, dot or dot-dot
// part, no backslash, no control character.
func validAgentRel(rel string) bool {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, "\\") || sessionbind.HasControlChars(rel) {
		return false
	}
	for _, part := range strings.Split(rel, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// remoteSendPath is the file rel names inside root: a regular HTML file,
// strictly inside root once every link is followed, with a path that is safe
// to put in a message.
func remoteSendPath(root, rel string) (string, bool) {
	if !validAgentRel(rel) || strings.Contains(rel, ">>>") || !isHTMLName(rel) {
		return "", false
	}
	joined := filepath.Join(root, filepath.FromSlash(rel))
	info, err := os.Lstat(joined)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	path := canonicalPath(joined)
	if path == root || !pathrel.Within(path, root) || !isHTMLName(path) || sessionbind.HasControlChars(path) || strings.Contains(path, ">>>") {
		return "", false
	}
	return path, true
}

func isHTMLName(name string) bool {
	return pagename.Is(name)
}

// remoteSendFolderOn reports whether a folder switched on for Send from
// hyperclay.com holds path. The folder must be strictly inside root once its
// links are followed, and path strictly inside the folder.
func remoteSendFolderOn(session config.SyncSession, root, path string) bool {
	for _, f := range session.AgentFolders {
		if !f.On || !validAgentRel(f.Rel) {
			continue
		}
		dir := canonicalPath(filepath.Join(root, filepath.FromSlash(f.Rel)))
		if dir == root || !pathrel.Within(dir, root) {
			continue
		}
		if path != dir && pathrel.Within(path, dir) {
			return true
		}
	}
	return false
}

func fileSha256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
