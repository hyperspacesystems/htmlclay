package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/secret"
	"github.com/panphora/htmlclay/internal/served"
)

// discoverOwn is Maya's account on her own server: the number is the one she has
// on hyperclay.com, as it is for the first people of any server.
const discoverOwn = `{"ok":true,"actor":{"id":12,"username":"owner","fullName":"Maya Lin"},"accounts":[` +
	`{"id":12,"kind":"personal","username":"owner","displayName":"owner","role":"owner","sync":{"enabled":true,"reason":null}}]}`

func connectToServer(t *testing.T, a *app, id, server, key string) *appcore.Refusal {
	t.Helper()
	_, refusal := a.do(context.Background(), coreAction(t, id, "sync.connect", map[string]string{"key": key, "server": server}), ChannelTray)
	return refusal
}

func storedServerKey(t *testing.T, a *app) string {
	t.Helper()
	value, _, err := a.rt.syncStore.Get(syncServerKeyName)
	if err != nil {
		t.Fatal(err)
	}
	item, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(item)
}

func TestParseSyncServer(t *testing.T) {
	setSyncServer(t, "http://127.0.0.1:9")
	for typed, want := range map[string]string{
		"":                                     "",
		"hyperclay.com":                        "",
		" https://www.hyperclay.com/dashboard": "",
		"http://127.0.0.1:9":                   "",
		"acme.com":                             "https://acme.com",
		"ACME.com.":                            "https://acme.com",
		"https://acme.com:443/_/team/x?a=1#b":  "https://acme.com",
		"sites.acme.com:8443":                  "https://sites.acme.com:8443",
		"http://localhost:8845/sync-keys":      "http://localhost:8845",
		"http://[::1]:8845":                    "http://[::1]:8845",
		"https://bücher.example":               "https://xn--bcher-kva.example",
	} {
		got, refusal := parseSyncServer(typed)
		if refusal != nil || got != want {
			t.Errorf("parseSyncServer(%q) = %q, %+v, want %q", typed, got, refusal, want)
		}
	}
	for _, typed := range []string{"http://acme.com", "https://user:pw@acme.com", "user@acme.com", "ftp://acme.com", "acme .com", "https://", "acme.com:99999", "http://localhost.acme.com", "http://127.0.0.1.acme.com"} {
		if got, refusal := parseSyncServer(typed); refusal == nil || refusal.Code != appcore.RefuseSyncServerAddress {
			t.Errorf("parseSyncServer(%q) = %q, %+v, want a refusal", typed, got, refusal)
		}
	}
}

func TestConnectToOwnServer(t *testing.T) {
	t.Run("the address and the key are kept together, apart from hyperclay.com's key", func(t *testing.T) {
		a, setDiscovery, record := connectTestApp(t, true)
		if refusal := connectThroughDo(t, a, "c1", "", connectKeyOne); refusal != nil {
			t.Fatalf("connect refused: %+v", refusal)
		}
		setDiscovery(discoverOwn)
		if refusal := connectToServer(t, a, "c2", "acme.com/sync-keys", connectKeyTwo); refusal != nil {
			t.Fatalf("connect to acme.com refused: %+v", refusal)
		}
		if want := `{"sync":{"v":1,"serverUrl":"https://acme.com","key":"` + connectKeyTwo + `"}}`; lastSyncLine(t, record) != want {
			t.Fatalf("the service was sent %q", lastSyncLine(t, record))
		}
		if got := storedKey(t, a); got != "" {
			t.Fatal("an older version would find a key and send it to hyperclay.com")
		}
		if got, want := storedServerKey(t, a), `{"server":"https://acme.com","key":"`+connectKeyTwo+`"}`; got != want {
			t.Fatalf("stored %q", got)
		}
		if url, key, ok := a.syncKey(); !ok || url != "https://acme.com" || key != connectKeyTwo {
			t.Fatalf("the key reads back for %q %v", url, ok)
		}
		if sync := a.snapshot().Sync; sync.Server != "acme.com" || sync.ServerURL != "https://acme.com" || sync.Username != "owner" {
			t.Fatalf("snapshot sync = %+v", sync)
		}
		saved := savedSync(t, a)
		if saved.V != config.SyncVersionServers || saved.Account.Server != "https://acme.com" || saved.Accounts[0].Server != "https://acme.com" {
			t.Fatalf("sync.json = %+v", saved)
		}

		// sync.json alone never decides where the key goes.
		editSyncRecord(t, a, func(r *config.Sync) { r.Account.Server = "https://evil.example" })
		if url, _, ok := a.syncKey(); ok {
			t.Fatalf("an edited sync.json sends the key to %s", url)
		}
		editSyncRecord(t, a, func(r *config.Sync) { r.Account.Server = "https://acme.com" })

		setDiscovery(discoverMaya)
		if refusal := connectToServer(t, a, "c3", "hyperclay.com", connectKeyOne); refusal != nil {
			t.Fatalf("connect back refused: %+v", refusal)
		}
		if storedKey(t, a) != connectKeyOne || storedServerKey(t, a) != "" {
			t.Fatal("going back to hyperclay.com did not put its key where it always was")
		}
		if back := savedSync(t, a); back.V != config.SyncVersion {
			t.Fatalf("sync.json stays at version %d with only hyperclay.com in it", back.V)
		}
	})

	t.Run("disconnect removes the key of another server from the store and the file", func(t *testing.T) {
		a, setDiscovery, _ := connectTestApp(t, true)
		a.rt.syncStore = systemStore{secret.NewMemory()}
		setDiscovery(discoverOwn)
		if refusal := connectToServer(t, a, "c1", "acme.com", connectKeyOne); refusal != nil {
			t.Fatalf("connect refused: %+v", refusal)
		}
		_, item, err := syncKeyItem("https://acme.com", connectKeyOne)
		if err != nil {
			t.Fatal(err)
		}
		if err := a.syncKeyFile().Set(syncServerKeyName, item); err != nil {
			t.Fatal(err)
		}
		if refusal := a.disconnectSync(); refusal != nil {
			t.Fatalf("disconnect refused: %+v", refusal)
		}
		if _, found, _ := a.syncKeyFile().Get(syncServerKeyName); found || storedServerKey(t, a) != "" {
			t.Fatal("the key is still stored after Disconnect")
		}
	})

	t.Run("a wrong address changes nothing and says why", func(t *testing.T) {
		a, setDiscovery, record := connectTestApp(t, true)
		if refusal := connectThroughDo(t, a, "c1", "", connectKeyOne); refusal != nil {
			t.Fatalf("connect refused: %+v", refusal)
		}
		lines := len(syncLinesSent(t, record))
		if refusal := connectToServer(t, a, "c2", "http://acme.com", connectKeyTwo); refusal == nil || refusal.Code != appcore.RefuseSyncServerAddress || refusal.Field != "server" {
			t.Fatalf("http on another computer = %+v", refusal)
		}
		if len(syncLinesSent(t, record)) != lines {
			t.Fatal("a refused address reached the service")
		}
		for _, c := range []struct{ answer, code, text string }{
			{`{"ok":false,"code":"not-hyperclay"}`, appcore.RefuseSyncServerUnknown, "acme.com does not answer as a Hyperclay server"},
			{`{"ok":false,"code":"server-update-required","status":404}`, appcore.RefuseSyncServerUnknown, "acme.com does not answer"},
			{`{"ok":false,"code":"server-update-required"}`, appcore.RefuseSyncServerUpdate, "acme.com needs an update before Hyperclay Desktop"},
			{`{"ok":false,"code":"offline"}`, appcore.RefuseSyncOffline, "Hyperclay Desktop couldn't reach acme.com"},
			{discoverRefused, appcore.RefuseSyncKeyRefused, "acme.com didn't accept that sync key. Get a new one on acme.com."},
		} {
			setDiscovery(c.answer)
			refusal := connectToServer(t, a, "c-"+c.code+c.answer, "acme.com", connectKeyTwo)
			if refusal == nil || refusal.Code != c.code || !strings.Contains(appcore.RefusalMessage(refusal), c.text) {
				t.Fatalf("%s = %+v %q", c.answer, refusal, appcore.RefusalMessage(refusal))
			}
		}
		if storedKey(t, a) != connectKeyOne || storedServerKey(t, a) != "" || savedSync(t, a).Account.Server != "" {
			t.Fatal("a failed connect replaced the connection to hyperclay.com")
		}
		if want := `"serverUrl":"http://127.0.0.1:9","key":"` + connectKeyOne; !strings.Contains(lastSyncLine(t, record), want) {
			t.Fatal("the service was not given hyperclay.com's key back")
		}
		// The same answers about hyperclay.com keep the sentences they had.
		setDiscovery(`{"ok":false,"code":"not-hyperclay"}`)
		if refusal := connectThroughDo(t, a, "c9", "", connectKeyOne); refusal == nil || appcore.RefusalMessage(refusal) != appcore.RefusalText[appcore.RefuseSyncOffline] {
			t.Fatalf("a stray page in front of hyperclay.com = %+v", refusal)
		}
	})
}

// TestAccountNumbersOfTwoServers is the case that would mix two people's files:
// account 12 of hyperclay.com and account 12 of another server.
func TestAccountNumbersOfTwoServers(t *testing.T) {
	log := filepath.Join(t.TempDir(), "configure")
	t.Setenv("HTMLCLAY_STUB_CONFIGURE_LOG", log)
	a, setDiscovery, _ := connectTestApp(t, true)
	if refusal := connectThroughDo(t, a, "c1", "", connectKeyOne); refusal != nil {
		t.Fatalf("connect refused: %+v", refusal)
	}
	root := waitForConfigure(t, log, 0, func(syncWanted) bool { return true }).Roots[0]
	editSyncRecord(t, a, func(r *config.Sync) {
		r.SyncSessions = []config.SyncSession{{ID: "s1", RootID: root.ID, AccountID: 12, Kind: "personal", Enabled: true}}
		r.Accounts[0].FolderID = root.ID
	})
	metaDir := a.conflictsMetaDir(config.SyncSession{ID: "s1"})
	if err := os.MkdirAll(metaDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(metaDir, "conflicts.json"), []byte(`{"k":{"kind":"both-edited","path":"index.html","detectedAt":1}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if list := a.dashboardConflicts(); len(list) != 1 {
		t.Fatalf("hyperclay.com's own conflict is not listed: %+v", list)
	}
	page := filepath.Join(root.Path, "index.html")
	before, err := os.ReadFile(page)
	if err != nil {
		t.Fatal(err)
	}
	sent := len(configuresSent(t, log))
	setDiscovery(discoverOwn)
	if refusal := connectToServer(t, a, "c2", "acme.com", connectKeyTwo); refusal != nil {
		t.Fatalf("connect to acme.com refused: %+v", refusal)
	}

	off := func(when string) {
		t.Helper()
		for _, w := range configuresSent(t, log)[sent:] {
			if w.Server != "https://acme.com" || len(w.Sessions) != 0 {
				t.Fatalf("%s: hyperclay.com's folder was sent to acme.com: %+v", when, w)
			}
		}
		saved := savedSync(t, a)
		if s := saved.SyncSessions[0]; s.Enabled || s.OffAtDisconnect != 12 || s.Server != "" {
			t.Fatalf("%s: the folder's row is %+v", when, s)
		}
		if saved.Accounts[0].FolderID == root.ID {
			t.Fatalf("%s: acme.com's account took hyperclay.com's folder", when)
		}
	}
	waitForConfigure(t, log, sent, func(syncWanted) bool { return true })
	off("after the connect")
	if list := a.dashboardConflicts(); len(list) != 0 {
		t.Fatalf("a conflict with hyperclay.com is listed as acme.com's: %+v", list)
	}
	if refusal := a.setFolderSynced(root.ID, true); refusal == nil {
		t.Fatal("hyperclay.com's folder was switched on while acme.com is connected")
	}
	off("after switching the folder on")
	// Another connect to the same server resumes nothing of the other one.
	if refusal := connectToServer(t, a, "c3", "acme.com", connectKeyTwo); refusal != nil {
		t.Fatalf("connect again refused: %+v", refusal)
	}
	off("after connecting again")
	// A row wrongly left on is still never sent.
	editSyncRecord(t, a, func(r *config.Sync) { r.SyncSessions[0].Enabled = true })
	a.sendSyncWanted()
	for _, w := range configuresSent(t, log)[sent:] {
		if len(w.Sessions) != 0 {
			t.Fatalf("a row of hyperclay.com was sent to acme.com: %+v", w)
		}
	}
	editSyncRecord(t, a, func(r *config.Sync) { r.SyncSessions[0].Enabled = false })
	if after, err := os.ReadFile(page); err != nil || !bytes.Equal(after, before) {
		t.Fatalf("the folder's file changed: %v", err)
	}

	// A late report about hyperclay.com says nothing about acme.com's connection.
	a.takeSyncReport(served.SyncReport{Seq: 1, Server: "http://127.0.0.1:9", KeyRefused: true,
		Accounts: json.RawMessage(`[{"id":12,"kind":"personal","username":"maya","role":"owner","sync":{"enabled":true,"reason":null}}]`)})
	if saved := savedSync(t, a); saved.KeyRefused != nil || saved.Accounts[0].Username != "owner" {
		t.Fatalf("hyperclay.com's report changed acme.com's connection: %+v", saved)
	}

	sent = len(configuresSent(t, log))
	setDiscovery(discoverMaya)
	if refusal := connectThroughDo(t, a, "c4", "", connectKeyOne); refusal != nil {
		t.Fatalf("connect back refused: %+v", refusal)
	}
	back := waitForConfigure(t, log, sent, func(syncWanted) bool { return true })
	if back.Server != "http://127.0.0.1:9" || len(back.Sessions) != 1 || back.Sessions[0].ID != "s1" || !back.Sessions[0].Enabled {
		t.Fatalf("back on hyperclay.com the folder did not resume: %+v", back)
	}
	if saved := savedSync(t, a); saved.Accounts[0].FolderID != root.ID {
		t.Fatalf("the account lost its folder: %+v", saved.Accounts[0])
	}
}

func TestTeamKeysOfTwoServers(t *testing.T) {
	if here, there := syncAccountKey("", 40), syncAccountKey("https://acme.com", 40); here != "40" || there != "acme.com#40" {
		t.Fatalf("team 40 is %q on hyperclay.com and %q on acme.com", here, there)
	}
}

func TestSyncCLIConnectsToAServer(t *testing.T) {
	a, setDiscovery, _ := connectTestApp(t, true)
	setDiscovery(discoverOwn)
	si := &appSI{app: a}
	run := func(args ...string) (int, string) {
		var out, errOut bytes.Buffer
		code := runSync(si, a.rt.configDir, args, strings.NewReader(connectKeyOne+"\n"), &out, &errOut)
		return code, out.String() + errOut.String()
	}
	for _, args := range [][]string{{"connect", "--server"}, {"connect", "--server="}, {"connect", "a", "b"}, {"connect", "--other", "x"}} {
		if code, _ := run(args...); code != serveExitUsage || len(si.sent) != 0 {
			t.Fatalf("%q = %d, sent %q", args, code, si.sent)
		}
	}
	if code, out := run("connect", "--server", "http://acme.com"); code != serveExitRefused || len(si.sent) != 0 {
		t.Fatalf("http = %d %q", code, out)
	}
	if code, out := run("connect", "owner", "--server", "acme.com"); code != serveExitOK || !strings.Contains(out, "Connected as owner on acme.com") {
		t.Fatalf("connect = %d %q", code, out)
	}
	if code, out := run("status"); code != serveExitOK || !strings.Contains(out, "Connected as owner on acme.com") {
		t.Fatalf("status = %d %q", code, out)
	}
	if savedSync(t, a).Account.Server != "https://acme.com" {
		t.Fatal("the server was not kept")
	}
	// A new key without --server is for the server that is connected, never for hyperclay.com.
	if code, out := run("connect", "owner"); code != serveExitOK || !strings.HasSuffix(si.sent[len(si.sent)-1], " https://acme.com") {
		t.Fatalf("connect again = %d %q", code, out)
	}
	setDiscovery(discoverMaya)
	if code, out := run("connect", "--server", "hyperclay.com"); code != serveExitOK || savedSync(t, a).Account.Server != "" {
		t.Fatalf("connect to hyperclay.com = %d %q", code, out)
	}
}

// TestDashboardConnectAsksForTheServer guards the Windows and Linux way in: the
// host asks where the key goes, and a page that names a server is refused.
func TestDashboardConnectAsksForTheServer(t *testing.T) {
	c, _ := grantDashboard(t)
	status, body := c.act("k0", "sync.connect", map[string]any{"server": "evil.example"})
	if code := refusalOf(t, status, body); code != appcore.RefuseBadArguments {
		t.Fatalf("sync.connect with a server from the page = %s", code)
	}
	asked := make(chan string, 2)
	c.app.rt.promptText = func(_, _, initial string) (string, bool, error) {
		asked <- initial
		return "acme.com", true, nil
	}
	c.app.rt.promptSecret = func(_, message string) (string, bool, error) {
		asked <- message
		return "", false, nil
	}
	if status, body := c.act("k1", "sync.connect", nil); status != http.StatusAccepted {
		t.Fatalf("sync.connect = %d %s", status, body)
	}
	for _, want := range []string{"hyperclay.com", "https://"} {
		select {
		case got := <-asked:
			if want == "hyperclay.com" && got != want {
				t.Fatalf("the server prompt started with %q", got)
			}
			if want != "hyperclay.com" && !strings.Contains(got, "acme.com/sync-keys") {
				t.Fatalf("the key prompt said %q", got)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a prompt never opened")
		}
	}
	grantWait(t, "the dialog to be done", func() bool { return !c.app.grantOpen.Load() })
}
