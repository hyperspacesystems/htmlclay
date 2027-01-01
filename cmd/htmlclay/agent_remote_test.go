//go:build darwin || linux

package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/remotesend"
	"github.com/panphora/htmlclay/internal/served"
	"github.com/panphora/htmlclay/internal/service"
	"github.com/panphora/htmlclay/internal/sessionbind"
	"github.com/panphora/htmlclay/internal/sessions"
	"github.com/panphora/htmlclay/internal/testutil"
)

const remoteTestSend = "6f1c2a3b-4d5e-4f60-8a1b-2c3d4e5f6a7b"

// remoteFixture is one app with a personal synced folder served, its forms
// folder switched on, and one bound form in it: the state a Send from
// hyperclay.com reaches the relay from.
type remoteFixture struct {
	a      *app
	relay  *fakeRelay
	root   string
	rootID string
	form   string
	b      sessionbind.Binding
	key    *ecdsa.PrivateKey
	keyID  string
}

func newRemoteFixture(t *testing.T) *remoteFixture {
	t.Helper()
	a, relay := agentSessionApp(t)
	root := filepath.Join(a.rt.home, "synced")
	form := filepath.Join(root, "forms", "q.html")
	writeTestFile(t, form, "<html><body>answers</body></html>")
	folder, refusal, err := a.serveFolder(root, "synced")
	if err != nil || refusal != nil {
		t.Fatalf("serveFolder: refusal=%+v err=%v", refusal, err)
	}
	a.rt.syncMu.Lock()
	record, err := a.syncRecordLocked()
	if err != nil {
		a.rt.syncMu.Unlock()
		t.Fatalf("sync record: %v", err)
	}
	record.Account = &config.SyncAccount{Username: "dana"}
	record.SyncSessions = []config.SyncSession{{ID: "s1", RootID: folder.ID, AccountID: 7, Kind: "personal", Enabled: true,
		AgentFolders: []config.SyncAgentFolder{{Rel: "forms", On: true}}}}
	a.rt.syncMu.Unlock()
	f := &remoteFixture{a: a, relay: relay, root: canonicalPath(root), rootID: folder.ID, form: canonicalPath(form)}
	f.b = f.bind(t, f.form)
	f.key, f.keyID = f.listKey(t, true)
	return f
}

// listKey makes one of the owner's passkeys, lists it as hyperclay.com would,
// and trusts it on this computer when trusted is set.
func (f *remoteFixture) listKey(t *testing.T, trusted bool) (*ecdsa.PrivateKey, string) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	id := base64.RawURLEncoding.EncodeToString(der[len(der)-12:])
	session, _, _ := f.a.personalSync()
	account, _ := f.a.remoteSendSite(session)
	listed, _ := f.a.remotePasskeys().List(account)
	f.a.listRemotePasskeys(served.AgentRemotePasskeys{V: 1, Passkeys: append(listed,
		remotesend.Passkey{ID: id, Name: "Phone", Alg: remotesend.AlgES256, SPKI: base64.RawURLEncoding.EncodeToString(der)})})
	if found, err := f.a.remotePasskeys().SetTrusted(account, id, trusted, false); !found || err != nil {
		t.Fatalf("trust the fixture key: %v %v", found, err)
	}
	return key, id
}

// sign writes the commitment for req as hyperclay.com would and presses the
// fixture key on it at the owner's own address.
func (f *remoteFixture) sign(t *testing.T, req *served.AgentRemoteSend) {
	t.Helper()
	f.signWith(t, req, f.key, f.keyID, "https://dana.hyperclay.com")
}

func (f *remoteFixture) signWith(t *testing.T, req *served.AgentRemoteSend, key *ecdsa.PrivateKey, id, origin string) {
	t.Helper()
	req.NodeID, req.FolderNodeID = 42, 7
	expires := time.Now().Add(time.Hour).UTC().Format("2006-01-02T15:04:05Z")
	req.Commitment = strings.Join([]string{remotesend.CommitmentVersion, "send " + req.SendID, "node 42", "folder 7",
		"binding " + req.Binding, "action " + req.Action, "sha256 " + req.ContentSha256, "expires " + expires}, "\n")
	challenge := remotesend.Challenge(req.Commitment)
	clientData, _ := json.Marshal(map[string]any{"type": "webauthn.get", "origin": origin,
		"challenge": base64.RawURLEncoding.EncodeToString(challenge[:])})
	rp := sha256.Sum256([]byte("hyperclay.com"))
	authData := append(rp[:], 0x05, 0, 0, 0, 1)
	clientHash := sha256.Sum256(clientData)
	digest := sha256.Sum256(append(append([]byte{}, authData...), clientHash[:]...))
	sig, _ := ecdsa.SignASN1(rand.Reader, key, digest[:])
	b := base64.RawURLEncoding.EncodeToString
	req.Proof = remotesend.Proof{CredentialID: id, ClientDataJSON: b(clientData), AuthenticatorData: b(authData), Signature: b(sig)}
}

func (f *remoteFixture) bind(t *testing.T, path string) sessionbind.Binding {
	t.Helper()
	_, mark, err := appPageGateHost{a: f.a}.DecideOwner(path)
	if err != nil {
		t.Fatalf("DecideOwner: %v", err)
	}
	b, err := f.a.sessionBindings().Put(sessionbind.Binding{Path: path, Kind: "claude", Session: agentTestSessionID, Mark: mark})
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	return b
}

func (f *remoteFixture) session(edit func(*config.SyncSession)) {
	f.a.rt.syncMu.Lock()
	defer f.a.rt.syncMu.Unlock()
	record, _ := f.a.syncRecordLocked()
	edit(&record.SyncSessions[0])
}

func diskSha(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (f *remoteFixture) request(t *testing.T) served.AgentRemoteSend {
	t.Helper()
	req := served.AgentRemoteSend{V: 1, SendID: remoteTestSend, RootID: f.rootID, Rel: "forms/q.html", Binding: f.b.ID,
		Action: "answers", ContentSha256: diskSha(t, f.form)}
	f.sign(t, &req)
	return req
}

func lastActivity(t *testing.T, a *app) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(a.rt.configDir, "agent", "activity.jsonl"))
	if err != nil {
		t.Fatalf("activity log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	line := map[string]any{}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &line); err != nil {
		t.Fatalf("activity line %q: %v", lines[len(lines)-1], err)
	}
	return line
}

// TestRemoteSendDeliversHostMessage guards the whole computer half: a Send
// that passes every check relays exactly Hyperclay Desktop's own message, which names
// hyperclay.com, the path and the stored command, records a delivered receipt,
// and logs the source and the Send id without the path. Bug it catches: a
// message missing its source, or a log line carrying the path.
func TestRemoteSendDeliversHostMessage(t *testing.T) {
	f := newRemoteFixture(t)
	answer := f.a.deliverRemoteSend(context.Background(), f.request(t))
	if answer.Outcome != served.AgentRemoteDelivered || answer.Via != "message" {
		t.Fatalf("answer = %+v, want delivered by message", answer)
	}
	got := f.relay.deliveries()
	if len(got) != 1 {
		t.Fatalf("the relay delivered %q, want one message", got)
	}
	msg := got[0]
	for _, want := range []string{f.form, "hyperclay.com", "htmlfile collect " + shellQuote(f.form)} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message = %q, want %q in it", msg, want)
		}
	}
	if r, ok, _ := f.a.remoteReceipts().Get(remoteTestSend); !ok || r.State != remotesend.StateDelivered {
		t.Fatalf("receipt = %+v %v, want delivered", r, ok)
	}
	line := lastActivity(t, f.a)
	if line["source"] != "hyperclay.com" || line["send"] != remoteTestSend || line["file"] != "q.html" || line["ok"] != true {
		t.Fatalf("activity line = %v, want source, send id and the file's name", line)
	}
	raw, _ := os.ReadFile(filepath.Join(f.a.rt.configDir, "agent", "activity.jsonl"))
	if strings.Contains(string(raw), f.root) || strings.Contains(string(raw), "Read the answers") {
		t.Fatalf("activity log holds a path or the message: %s", raw)
	}
}

// TestRemoteSendRelaysAtMostOnce guards the receipts rule: a Send asked for
// again is answered from its receipt without a second relay, even after the
// file changed, while the service holds it for a conflict, and after agent
// sessions went off; the relay itself refuses a Send it already began; and a
// Send a crashed process left delivering is refused as uncertain and never
// relayed. Bugs it catches: skipping the receipt check, or checking it after
// another check, so a lease retried after the person kept typing relays twice,
// waits again, or is refused although the agent has the message; or a relay
// that never records the Send before it runs.
func TestRemoteSendRelaysAtMostOnce(t *testing.T) {
	f := newRemoteFixture(t)
	req := f.request(t)
	first := f.a.deliverRemoteSend(context.Background(), req)
	writeTestFile(t, f.form, "<html><body>answers, edited after the Send</body></html>")
	again := f.a.deliverRemoteSend(context.Background(), req)
	if first.Outcome != served.AgentRemoteDelivered || again.Outcome != served.AgentRemoteDelivered {
		t.Fatalf("answers = %+v then %+v, want delivered twice", first, again)
	}
	if got := f.relay.deliveries(); len(got) != 1 {
		t.Fatalf("the relay delivered %d messages for one Send, want 1", len(got))
	}

	held := req
	held.Wait = "sync_conflict"
	if answer := f.a.deliverRemoteSend(context.Background(), held); answer.Outcome != served.AgentRemoteDelivered {
		t.Fatalf("a delivered Send the service holds for a conflict answered %+v, want delivered from its receipt", answer)
	}
	f.a.rt.cfg.SetAgentSessionsEnabled(false)
	if answer := f.a.deliverRemoteSend(context.Background(), req); answer.Outcome != served.AgentRemoteDelivered {
		t.Fatalf("a delivered Send asked again with agent sessions off answered %+v, want delivered from its receipt", answer)
	}

	direct := newRemoteFixture(t)
	req = direct.request(t)
	for i := 0; i < 2; i++ {
		if answer := direct.a.relayRemoteSend(context.Background(), direct.form, direct.b, req); answer.Outcome != served.AgentRemoteDelivered {
			t.Fatalf("relay %d = %+v, want delivered", i, answer)
		}
	}
	if got := direct.relay.deliveries(); len(got) != 1 {
		t.Fatalf("relaying one Send twice delivered %d messages, want 1", len(got))
	}

	crashed := newRemoteFixture(t)
	const left = "0b1c2d3e-4f50-4a61-9b72-c3d4e5f60718"
	if _, _, err := remotesend.Open(crashed.a.rt.configDir).Begin(left); err != nil {
		t.Fatal(err)
	}
	req = crashed.request(t)
	req.SendID = left
	answer := crashed.a.deliverRemoteSend(context.Background(), req)
	if answer.Outcome != served.AgentRemoteRefused || answer.Code != "delivery_uncertain" {
		t.Fatalf("answer = %+v, want refused delivery_uncertain", answer)
	}
	if got := crashed.relay.deliveries(); len(got) != 0 {
		t.Fatalf("the relay delivered %q for a Send left mid relay", got)
	}
}

// TestRemoteSendRelayFailureIsRecorded guards a relay the session refused: it
// is refused with the transport's code, recorded refused, and not retried by a
// repeat. Bug it catches: recording delivered before the transport answers.
func TestRemoteSendRelayFailureIsRecorded(t *testing.T) {
	f := newRemoteFixture(t)
	f.relay.err = &sessions.DeliveryError{Code: sessions.CodeResumeFailed, Message: "no"}
	answer := f.a.deliverRemoteSend(context.Background(), f.request(t))
	if answer.Outcome != served.AgentRemoteRefused || answer.Code != sessions.CodeResumeFailed {
		t.Fatalf("answer = %+v, want refused resume_failed", answer)
	}
	if r, _, _ := f.a.remoteReceipts().Get(remoteTestSend); r.State != remotesend.StateRefused || r.Code != sessions.CodeResumeFailed {
		t.Fatalf("receipt = %+v, want refused resume_failed", r)
	}
	f.relay.err = nil
	if again := f.a.deliverRemoteSend(context.Background(), f.request(t)); again.Code != sessions.CodeResumeFailed {
		t.Fatalf("repeat = %+v, want the recorded refusal", again)
	}
	if got := f.relay.deliveries(); len(got) != 1 {
		t.Fatalf("the relay was asked %d times, want 1", len(got))
	}
}

// TestRemoteSendCooldownIsDeferredAndRetried guards a Send whose session an
// earlier Send is starting again: nothing was relayed, so it is deferred with
// "session_starting" and leaves no receipt, and the next pass delivers it.
// Bugs it catches: a cooldown recorded as a final refusal, so the Send is
// lost, or told to hyperclay.com as a sync wait the person cannot act on.
func TestRemoteSendCooldownIsDeferredAndRetried(t *testing.T) {
	f := newRemoteFixture(t)
	f.relay.err = &sessions.DeliveryError{Code: sessions.CodeResumeCooldown, Message: "wait"}
	answer := f.a.deliverRemoteSend(context.Background(), f.request(t))
	if answer.Outcome != served.AgentRemoteDeferred || answer.Code != "session_starting" {
		t.Fatalf("answer = %+v, want deferred session_starting", answer)
	}
	if r, ok, _ := f.a.remoteReceipts().Get(remoteTestSend); ok {
		t.Fatalf("receipt = %+v, want none after a cooldown", r)
	}
	f.relay.err = nil
	if again := f.a.deliverRemoteSend(context.Background(), f.request(t)); again.Outcome != served.AgentRemoteDelivered {
		t.Fatalf("second pass = %+v, want delivered", again)
	}
	if r, ok, _ := f.a.remoteReceipts().Get(remoteTestSend); !ok || r.State != remotesend.StateDelivered {
		t.Fatalf("receipt = %+v %v, want delivered", r, ok)
	}
}

// TestRemoteSendChecks guards each check in order. Every case starts from the
// fixture that delivers (the first case proves it) and changes one fact; each
// must answer its own code and relay nothing.
func TestRemoteSendChecks(t *testing.T) {
	cases := []struct {
		name    string
		change  func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend)
		outcome string
		code    string
	}{
		{name: "the fixture delivers", change: func(*testing.T, *remoteFixture, *served.AgentRemoteSend) {}, outcome: served.AgentRemoteDelivered},
		{name: "agent sessions switched off", outcome: served.AgentRemoteRefused, code: "sessions_disabled",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) {
				f.a.rt.cfg.SetAgentSessionsEnabled(false)
			}},
		{name: "an action outside the closed set", outcome: served.AgentRemoteRefused, code: "invalid_request",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) { req.Action = "run" }},
		{name: "a root that is not the personal sync folder", outcome: served.AgentRemoteRefused, code: "not_bound",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) {
				f.session(func(s *config.SyncSession) { s.Kind = "team" })
			}},
		{name: "a root id the service did not get from this computer", outcome: served.AgentRemoteRefused, code: "not_bound",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) { req.RootID = "b1b2b3b4b5b6b7b8" }},
		{name: "a path that climbs out of the root", outcome: served.AgentRemoteRefused, code: "invalid_request",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) {
				req.Rel = "forms/../../outside.html"
			}},
		{name: "a symlink that escapes the root", outcome: served.AgentRemoteRefused, code: "invalid_request",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) {
				outside := filepath.Join(f.a.rt.home, "outside.html")
				writeTestFile(t, outside, "<html><body>outside</body></html>")
				if err := os.Symlink(outside, filepath.Join(f.root, "forms", "link.html")); err != nil {
					t.Fatal(err)
				}
				req.Rel = "forms/link.html"
			}},
		{name: "a file that is not an HTML file", outcome: served.AgentRemoteRefused, code: "invalid_request",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) {
				writeTestFile(t, filepath.Join(f.root, "forms", "notes.txt"), "notes")
				req.Rel = "forms/notes.txt"
			}},
		{name: "the folder switched off", outcome: served.AgentRemoteRefused, code: "folder_off",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) {
				f.session(func(s *config.SyncSession) { s.AgentFolders[0].On = false })
			}},
		{name: "a bound file outside the switched-on folder", outcome: served.AgentRemoteRefused, code: "folder_off",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) {
				other := filepath.Join(f.root, "notes", "q.html")
				writeTestFile(t, other, "<html><body>other</body></html>")
				b := f.bind(t, canonicalPath(other))
				req.Rel, req.Binding, req.ContentSha256 = "notes/q.html", b.ID, diskSha(t, other)
			}},
		{name: "another binding id than this computer's", outcome: served.AgentRemoteRefused, code: "not_bound",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) {
				req.Binding = "ffffffffffffffffffffffffffffffff"
			}},
		{name: "the folder's shared switch on", outcome: served.AgentRemoteRefused, code: "shared_folder",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) {
				if err := f.a.rt.cfg.SetShared(filepath.Join(f.root, "forms"), "Dropbox", true, platform.DirIdentity); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "the file became a download", outcome: served.AgentRemoteRefused, code: "caller_untrusted",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) { markDownloaded(t, f.form) }},
		{name: "a binding whose mark no longer matches", outcome: served.AgentRemoteRefused, code: "not_bound",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) {
				b := f.b
				b.Mark = "mark-from-before"
				if _, err := f.a.sessionBindings().Put(b); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "disk bytes that are not the sent version", outcome: served.AgentRemoteDeferred, code: "syncing",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) {
				req.ContentSha256 = strings.Repeat("0", 64)
				f.sign(t, req)
			}},
		{name: "a press by a passkey not trusted on this computer yet", outcome: served.AgentRemoteDeferred, code: "passkey_new",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) {
				key, id := f.listKey(t, false)
				f.signWith(t, req, key, id, "https://dana.hyperclay.com")
			}},
		{name: "a press by a passkey hyperclay.com does not list", outcome: served.AgentRemoteDeferred, code: "passkey_new",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) {
				key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
				f.signWith(t, req, key, "unlisted", "https://dana.hyperclay.com")
			}},
		{name: "a press for another file", outcome: served.AgentRemoteRefused, code: "passkey_mismatch",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) { req.NodeID = 43 }},
		{name: "a press made at another account's address", outcome: served.AgentRemoteRefused, code: "passkey_mismatch",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) {
				f.signWith(t, req, f.key, f.keyID, "https://evil.hyperclay.com")
			}},
		{name: "a commitment rewritten after the press", outcome: served.AgentRemoteRefused, code: "passkey_mismatch",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) {
				req.Action = "review"
				req.Commitment = strings.Replace(req.Commitment, "action answers", "action review", 1)
			}},
		{name: "a Send the service holds for a sync conflict", outcome: served.AgentRemoteDeferred, code: "sync_conflict",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) { req.Wait = "sync_conflict" }},
		{name: "a Send whose file the service's node map does not have yet", outcome: served.AgentRemoteDeferred, code: "syncing",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) { req.Rel, req.Wait = "", "syncing" }},
		{name: "a hold the service may not ask for", outcome: served.AgentRemoteRefused, code: "invalid_request",
			change: func(t *testing.T, f *remoteFixture, req *served.AgentRemoteSend) { req.Wait = "later" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newRemoteFixture(t)
			req := f.request(t)
			tc.change(t, f, &req)
			answer := f.a.deliverRemoteSend(context.Background(), req)
			if answer.Outcome != tc.outcome || answer.Code != tc.code {
				t.Fatalf("answer = %+v, want %s %q", answer, tc.outcome, tc.code)
			}
			delivered := len(f.relay.deliveries())
			if tc.outcome == served.AgentRemoteDelivered && delivered != 1 || tc.outcome != served.AgentRemoteDelivered && delivered != 0 {
				t.Fatalf("the relay delivered %d messages", delivered)
			}
		})
	}
	t.Run("a passkey hyperclay.com relisted with another public key", func(t *testing.T) {
		f := newRemoteFixture(t)
		key, id := f.listKey(t, true)
		other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		der, _ := x509.MarshalPKIXPublicKey(&other.PublicKey)
		session, _, _ := f.a.personalSync()
		account, _ := f.a.remoteSendSite(session)
		listed, _ := f.a.remotePasskeys().List(account)
		for i := range listed {
			if listed[i].ID == id {
				listed[i].SPKI = base64.RawURLEncoding.EncodeToString(der)
			}
		}
		f.a.listRemotePasskeys(served.AgentRemotePasskeys{V: 1, Passkeys: listed})
		offered := false
		for _, folder := range f.a.snapshot().Folders {
			for _, key := range folder.RemotePasskeys {
				if key.ID == id {
					offered = true
					if !key.Changed || key.Trusted {
						t.Fatalf("a changed key is offered as %+v, want changed and untrusted", key)
					}
				}
			}
		}
		if !offered {
			t.Fatal("a changed key is not offered at all")
		}
		req := f.request(t)
		f.signWith(t, &req, key, id, "https://dana.hyperclay.com")
		if answer := f.a.deliverRemoteSend(context.Background(), req); answer.Outcome != served.AgentRemoteDeferred || answer.Code != "passkey_new" {
			t.Fatalf("answer = %+v, want deferred passkey_new", answer)
		}
		if _, ok, _ := f.a.remoteReceipts().Get(remoteTestSend); ok {
			t.Fatal("a Send pressed with a changed key left a receipt")
		}
		ctx := context.Background()
		args := map[string]any{"id": f.rootID, "key": id, "on": true}
		if _, refusal := f.a.do(ctx, coreAction(t, "changed-unconfirmed", "folder.setRemotePasskey", args), ChannelShell); refusal == nil || refusal.Code != appcore.RefuseConfirmPasskeyChanged {
			t.Fatalf("switching on a changed key = %+v, want %q", refusal, appcore.RefuseConfirmPasskeyChanged)
		}
		args["confirmed"] = true
		if _, refusal := f.a.do(ctx, coreAction(t, "changed-confirmed", "folder.setRemotePasskey", args), ChannelShell); refusal != nil {
			t.Fatalf("confirming a changed key = %+v, want it switched on", refusal)
		}
		keys, _ := f.a.remotePasskeys().List(account)
		for _, k := range keys {
			if k.ID == id && (!k.Trusted || k.Changed) {
				t.Fatalf("after confirming a changed key = %+v, want it trusted and not changed", k)
			}
		}
	})
	t.Run("a stale mark clears the binding", func(t *testing.T) {
		f := newRemoteFixture(t)
		b := f.b
		b.Mark = "mark-from-before"
		if _, err := f.a.sessionBindings().Put(b); err != nil {
			t.Fatal(err)
		}
		f.a.deliverRemoteSend(context.Background(), f.request(t))
		if _, ok := f.a.sessionBindings().ForPath(f.form); ok {
			t.Fatal("a binding whose mark no longer matches survived a Send from hyperclay.com")
		}
	})
}

func remoteRows(t *testing.T, a *app, id string) []appcore.FolderRemoteSend {
	t.Helper()
	for _, folder := range a.snapshot().Folders {
		if folder.ID == id {
			return folder.RemoteSend
		}
	}
	t.Fatalf("the snapshot has no folder %s", id)
	return nil
}

func storedAgentFolders(t *testing.T, a *app) []config.SyncAgentFolder {
	t.Helper()
	record, err := config.LoadSync(a.rt.configDir)
	if err != nil {
		t.Fatal(err)
	}
	return record.SyncSessions[0].AgentFolders
}

// TestRemoteSendFolderSwitch guards Settings, Folders: the personal synced
// folder lists each real folder directly inside it with what hyperclay.com last
// said, a switch turned on is kept in sync.json, and one turned off stays, off,
// until the service reports hyperclay.com has it off. Bugs it catches: a hidden
// folder, a link or a folder sync never uploads offered as a row, a switch that
// is not saved, a refusal shown as off on a switched-on folder, and an off
// forgotten before hyperclay.com stopped offering Send.
func TestRemoteSendFolderSwitch(t *testing.T) {
	f := newRemoteFixture(t)
	ctx := context.Background()
	for _, dir := range []string{"notes", ".hyperclay", "My Forms"} {
		if err := os.MkdirAll(filepath.Join(f.root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(f.a.rt.home, filepath.Join(f.root, "elsewhere")); err != nil {
		t.Fatal(err)
	}
	f.a.rt.syncMu.Lock()
	record, _ := f.a.syncRecordLocked()
	err := record.Save()
	f.a.rt.syncMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	rows := remoteRows(t, f.a, f.rootID)
	want := []appcore.FolderRemoteSend{{Rel: "forms", State: appcore.RemoteSendSettingUp}, {Rel: "notes", State: appcore.RemoteSendOff}}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("rows = %+v, want %+v", rows, want)
	}
	code := "nested_folder"
	nested := served.SyncReport{Agent: &served.AgentRemoteReport{SessionID: "s1", Folders: []served.AgentRemoteFolderState{
		{Rel: "forms", State: "on", Waiting: 2}, {Rel: "notes", State: "error", Code: &code}}}}
	f.a.takeSyncReport(nested)
	rows = remoteRows(t, f.a, f.rootID)
	want = []appcore.FolderRemoteSend{{Rel: "forms", State: appcore.RemoteSendOn, Waiting: 2}, {Rel: "notes", State: appcore.RemoteSendOff}}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("rows after a report = %+v, want %+v", rows, want)
	}

	for _, rel := range []string{"elsewhere", ".hyperclay", "forms/sub", "missing", "My Forms"} {
		if _, refusal := f.a.do(ctx, coreAction(t, "on-"+rel, "folder.setRemoteSend", map[string]any{"id": f.rootID, "rel": rel, "on": true}), ChannelShell); refusal == nil || refusal.Code != appcore.RefuseNotAllowedNow {
			t.Fatalf("switching on %q answered %+v, want not-allowed-now", rel, refusal)
		}
	}
	if _, refusal := f.a.do(ctx, coreAction(t, "notes-on", "folder.setRemoteSend", map[string]any{"id": f.rootID, "rel": "notes", "on": true}), ChannelShell); refusal != nil {
		t.Fatalf("switch notes on: %+v", refusal)
	}
	if got := storedAgentFolders(t, f.a); !reflect.DeepEqual(got, []config.SyncAgentFolder{{Rel: "forms", On: true}, {Rel: "notes", On: true}}) {
		t.Fatalf("sync.json holds %+v after notes on", got)
	}
	f.a.takeSyncReport(nested)
	if rows := remoteRows(t, f.a, f.rootID); rows[1] != (appcore.FolderRemoteSend{Rel: "notes", State: appcore.RemoteSendError, Code: code}) {
		t.Fatalf("notes row after hyperclay.com refused it = %+v, want an error with its code", rows[1])
	}

	if _, refusal := f.a.do(ctx, coreAction(t, "forms-off", "folder.setRemoteSend", map[string]any{"id": f.rootID, "rel": "forms", "on": false}), ChannelShell); refusal != nil {
		t.Fatalf("switch forms off: %+v", refusal)
	}
	if got := storedAgentFolders(t, f.a); !reflect.DeepEqual(got, []config.SyncAgentFolder{{Rel: "forms", On: false}, {Rel: "notes", On: true}}) {
		t.Fatalf("sync.json holds %+v after forms off, want forms kept off", got)
	}
	if rows := remoteRows(t, f.a, f.rootID); rows[0].State != appcore.RemoteSendOff {
		t.Fatalf("forms row after off = %+v", rows[0])
	}
	f.a.takeSyncReport(served.SyncReport{Agent: &served.AgentRemoteReport{SessionID: "s1", Folders: []served.AgentRemoteFolderState{
		{Rel: "forms", State: "off"}, {Rel: "notes", State: "off"}}}})
	if got := storedAgentFolders(t, f.a); !reflect.DeepEqual(got, []config.SyncAgentFolder{{Rel: "notes", On: true}}) {
		t.Fatalf("sync.json holds %+v after hyperclay.com confirmed forms off, want only notes on", got)
	}

	t.Run("switching a folder on trusts the passkeys hyperclay.com lists", func(t *testing.T) {
		g := newRemoteFixture(t)
		session, _, _ := g.a.personalSync()
		account, _ := g.a.remoteSendSite(session)
		_, id := g.listKey(t, false)
		if err := os.MkdirAll(filepath.Join(g.root, "notes"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, refusal := g.a.do(ctx, coreAction(t, "notes-first-on", "folder.setRemoteSend",
			map[string]any{"id": g.rootID, "rel": "notes", "on": true}), ChannelShell); refusal != nil {
			t.Fatalf("switching notes on: %+v", refusal)
		}
		keys, _ := g.a.remotePasskeys().List(account)
		if len(keys) == 0 {
			t.Fatal("no passkeys listed")
		}
		for _, k := range keys {
			if k.ID == id && !k.Trusted {
				t.Fatalf("after switching a folder on = %+v, want the listed key trusted", k)
			}
		}
		_, later := g.listKey(t, false)
		keys, _ = g.a.remotePasskeys().List(account)
		for _, k := range keys {
			if k.ID == later && k.Trusted {
				t.Fatalf("a key listed after the first switch = %+v, want it untrusted", k)
			}
		}
	})
}

// TestRemoteSendWantedLinks guards what hyperclay.com is told to offer: only an
// HTML file bound to an agent session on this computer, inside a switched-on
// folder, by its slash path and binding id; nothing with agent sessions off.
// Bugs it catches: a bound file outside every switched-on folder offered, or
// a link sent while agent sessions are switched off.
func TestRemoteSendWantedLinks(t *testing.T) {
	f := newRemoteFixture(t)
	other := filepath.Join(f.root, "notes", "plan.html")
	writeTestFile(t, other, "<html><body>plan</body></html>")
	f.bind(t, canonicalPath(other))
	deep := filepath.Join(f.root, "forms", "2026", "deep.html")
	writeTestFile(t, deep, "<html><body>deep</body></html>")
	deepBinding := f.bind(t, canonicalPath(deep))

	wanted := f.a.remoteWanted()
	if wanted.SessionID != "s1" || wanted.RootID != f.rootID || !reflect.DeepEqual(wanted.Folders, []served.AgentRemoteFolder{{Rel: "forms", On: true}}) {
		t.Fatalf("wanted = %+v, want session s1 with forms on", wanted)
	}
	links := map[string]string{}
	for _, l := range wanted.Links {
		if l.Folder != "forms" {
			t.Fatalf("link %+v is outside the switched-on folder", l)
		}
		links[l.Rel] = l.Binding
	}
	if !reflect.DeepEqual(links, map[string]string{"forms/q.html": f.b.ID, "forms/2026/deep.html": deepBinding.ID}) {
		t.Fatalf("links = %v, want the two bound forms under forms", links)
	}

	f.a.rt.cfg.SetAgentSessionsEnabled(false)
	if wanted := f.a.remoteWanted(); len(wanted.Links) != 0 || len(wanted.Folders) != 1 {
		t.Fatalf("with agent sessions off wanted = %+v, want the folder and no links", wanted)
	}
	f.session(func(s *config.SyncSession) { s.Enabled = false })
	if wanted := f.a.remoteWanted(); wanted.SessionID != "" || len(wanted.Folders) != 0 {
		t.Fatalf("with no personal session wanted = %+v, want nothing", wanted)
	}
}

// remoteAnswerWithin is deliverRemoteSend's answer. It fails the test when the
// answer takes over two seconds, as a Send waiting on another relay does.
func remoteAnswerWithin(t *testing.T, f *remoteFixture, ctx context.Context, req served.AgentRemoteSend) served.AgentRemoteAnswer {
	t.Helper()
	got := make(chan served.AgentRemoteAnswer, 1)
	go func() { got <- f.a.deliverRemoteSend(ctx, req) }()
	select {
	case answer := <-got:
		return answer
	case <-time.After(2 * time.Second):
		t.Fatal("a Send from hyperclay.com waited on a relay it did not start")
		return served.AgentRemoteAnswer{}
	}
}

// waitForRelay waits until the fake relay has a message in hand.
func waitForRelay(t *testing.T, entered chan struct{}) {
	t.Helper()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the relay never started")
	}
}

// TestRemoteSendNeverJoinsAnotherRelay guards the receipts rule while another
// relay runs: a Send from hyperclay.com that arrives while a Send on this
// computer relays the same form waits, with no receipt, and is
// relayed exactly once after that relay ends; a Send whose own relay is still
// running waits too, and neither its cancelled request nor a second ask changes
// the receipt that relay writes. Bugs it catches: a remote Send joining another
// flight and recording that flight's answer as its own delivery, and a
// cancelled request turning a delivering receipt into a refusal.
func TestRemoteSendNeverJoinsAnotherRelay(t *testing.T) {
	f := newRemoteFixture(t)
	gate, entered := make(chan struct{}), make(chan struct{}, 4)
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	f.relay.mu.Lock()
	f.relay.gate, f.relay.entred = gate, entered
	f.relay.mu.Unlock()
	local := make(chan agentSendAnswer, 1)
	go func() {
		answer, _ := sendAgentMessage(t, f.a, f.form, f.root, `{"action":"answers"}`)
		local <- answer
	}()
	waitForRelay(t, entered)
	req := f.request(t)
	if answer := remoteAnswerWithin(t, f, context.Background(), req); answer != remoteBusy {
		t.Fatalf("a Send during a local relay answered %+v, want %+v", answer, remoteBusy)
	}
	if r, ok, _ := f.a.remoteReceipts().Get(remoteTestSend); ok {
		t.Fatalf("a Send that only waited has the receipt %+v", r)
	}
	release()
	if answer := <-local; !answer.OK {
		t.Fatalf("the local Send answered %+v", answer)
	}
	for i := 0; i < 2; i++ {
		if answer := f.a.deliverRemoteSend(context.Background(), req); answer.Outcome != served.AgentRemoteDelivered {
			t.Fatalf("ask %d after the local relay = %+v, want delivered", i, answer)
		}
	}
	if got := f.relay.deliveries(); len(got) != 2 || !strings.Contains(got[1], "hyperclay.com") {
		t.Fatalf("the relay delivered %q, want the local message and then one remote message", got)
	}

	own := newRemoteFixture(t)
	gate, entered = make(chan struct{}), make(chan struct{}, 4)
	release = sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	own.relay.mu.Lock()
	own.relay.gate, own.relay.entred = gate, entered
	own.relay.mu.Unlock()
	req = own.request(t)
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan served.AgentRemoteAnswer, 1)
	go func() { first <- own.a.deliverRemoteSend(ctx, req) }()
	waitForRelay(t, entered)
	cancel()
	select {
	case answer := <-first:
		if answer != remoteBusy {
			t.Fatalf("a Send whose request ended mid relay answered %+v, want %+v", answer, remoteBusy)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a Send whose request ended kept waiting on its relay")
	}
	ended, stop := context.WithCancel(context.Background())
	stop()
	if answer := remoteAnswerWithin(t, own, ended, req); answer != remoteBusy {
		t.Fatalf("a Send asked again mid relay answered %+v, want %+v", answer, remoteBusy)
	}
	if r, _, _ := own.a.remoteReceipts().Get(remoteTestSend); r.State != remotesend.StateDelivering {
		t.Fatalf("receipt mid relay = %+v, want delivering", r)
	}
	release()
	testutil.Eventually(t, 5*time.Second, "the relay's own receipt", func() bool {
		r, _, _ := own.a.remoteReceipts().Get(remoteTestSend)
		return r.State == remotesend.StateDelivered
	})
	if answer := own.a.deliverRemoteSend(context.Background(), req); answer.Outcome != served.AgentRemoteDelivered {
		t.Fatalf("the next ask answered %+v, want delivered", answer)
	}
	if got := own.relay.deliveries(); len(got) != 1 {
		t.Fatalf("the relay delivered %d messages for one Send, want 1", len(got))
	}
}

// countConfigures gives a a running service runner and a host linked to it,
// built in the order main builds them, with a stand-in service at the other
// end, and answers how many times that service has been sent the sync state.
func countConfigures(t *testing.T, a *app) func() int {
	t.Helper()
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sync/v1/configure" {
			sent.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	runner := &serviceRunner{a: a, command: []string{"test-service"}}
	now := time.Now()
	runner.machine.Step(now, service.Event{Kind: service.Want, On: true})
	runner.machine.Step(now, service.Event{Kind: service.Spawned})
	runner.machine.Step(now, service.Event{Kind: service.Attached})
	runner.proc = &service.Process{}
	a.service = runner
	a.served.Close()
	a.served = a.newServedHost()
	if err := a.served.SetServicePeer(srv.URL, strings.Repeat("cd", 32), "0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		runner.mu.Lock()
		runner.proc = nil
		runner.mu.Unlock()
	})
	return func() int { return int(sent.Load()) }
}

// TestRemoteSendWakesTheServiceWhenLinksChange guards how soon hyperclay.com
// learns which forms to offer: binding a form, unlinking it, and switching
// agent sessions off each send the service the wanted state at once.
// Bug it catches: a link change that waits for the next poll, so a Send made
// meanwhile names a binding this computer no longer has and is refused.
func TestRemoteSendWakesTheServiceWhenLinksChange(t *testing.T) {
	f := newRemoteFixture(t)
	f.a.rt.syncMu.Lock()
	record, _ := f.a.syncRecordLocked()
	err := record.Save()
	f.a.rt.syncMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	sent := countConfigures(t, f.a)
	ctx := context.Background()
	step := func(what string, change func()) {
		t.Helper()
		for last := -1; last != sent(); time.Sleep(50 * time.Millisecond) {
			last = sent()
		}
		before := sent()
		change()
		testutil.Eventually(t, 5*time.Second, what, func() bool { return sent() > before })
	}
	step("the sync state after a new binding", func() { f.b = f.bind(t, f.form) })
	step("the sync state after an unlink", func() {
		if _, refusal := f.a.do(ctx, coreAction(t, "unlink", "agent.unlink", map[string]any{"id": f.b.ID}), ChannelShell); refusal != nil {
			t.Fatalf("unlink: %+v", refusal)
		}
	})
	step("the sync state after agent sessions went off", func() {
		if _, refusal := f.a.do(ctx, coreAction(t, "sessions-off", "prefs.set", map[string]any{"key": "agentSessions", "value": false}), ChannelShell); refusal != nil {
			t.Fatalf("agent sessions off: %+v", refusal)
		}
	})
}

// TestRemoteSendSiteUsesTheCurrentUsername guards a renamed account: a press
// from the owner's own address compares against the username the last sync
// report carried, not the one saved at connect. Bugs it catches: a username
// change refusing every owner-address Send with passkey_mismatch.
func TestRemoteSendSiteUsesTheCurrentUsername(t *testing.T) {
	f := newRemoteFixture(t)
	f.a.rt.syncMu.Lock()
	record, err := f.a.syncRecordLocked()
	if err != nil {
		f.a.rt.syncMu.Unlock()
		t.Fatal(err)
	}
	record.Account.Username = "dave"
	record.Accounts = []config.SyncAccountRow{{AccountID: 7, Username: "david"}}
	f.a.rt.syncMu.Unlock()
	session, _, ok := f.a.personalSync()
	if !ok {
		t.Fatal("no personal sync session")
	}
	if _, site := f.a.remoteSendSite(session); site.Username != "david" {
		t.Fatalf("username = %q, want the one the last sync report carried", site.Username)
	}
	f.a.rt.syncMu.Lock()
	record.Accounts = nil
	f.a.rt.syncMu.Unlock()
	if _, site := f.a.remoteSendSite(session); site.Username != "dave" {
		t.Fatalf("username with no account row = %q, want the one saved at connect", site.Username)
	}
}

func TestSendFromHyperclayIsOffOnAnotherServer(t *testing.T) {
	f := newRemoteFixture(t)
	if _, _, ok := f.a.personalSync(); !ok {
		t.Fatal("the fixture has no personal sync")
	}
	editSyncRecord(t, f.a, func(r *config.Sync) {
		r.Account.Server, r.SyncSessions[0].Server = "https://acme.com", "https://acme.com"
	})
	if _, _, ok := f.a.personalSync(); ok {
		t.Fatal("a folder of another server offers Send from hyperclay.com")
	}
}
