package main

import (
	"encoding/base64"
	"encoding/json"
	"net"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/idna"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/secret"
)

// A server is named by its origin ("https://acme.com"), and "" is hyperclay.com,
// so everything stored before other servers existed keeps its meaning.

// syncServerKeyName is the secret store's item for a key of another server. It
// holds the address and the key together (syncServerKey), so the key goes only to
// the address the person connected to, in base64 because the Keychain takes no quotes. An older version reads only syncKeyName.
const syncServerKeyName = "sync-key-server"

type syncServerKey struct {
	Server string `json:"server"`
	Key    string `json:"key"`
}

// hyperclayServerName is defaultSyncServer as a person types it.
const hyperclayServerName = "hyperclay.com"

// parseSyncServer reads the address a person typed or pasted: a bare name gets
// https, and a path, query or fragment is dropped. http is only for this computer.
func parseSyncServer(typed string) (string, *appcore.Refusal) {
	refused := &appcore.Refusal{Code: appcore.RefuseSyncServerAddress, Field: "server"}
	typed = strings.TrimSpace(typed)
	if typed == "" {
		return "", nil
	}
	if !strings.Contains(typed, "://") {
		typed = "https://" + typed
	}
	u, err := url.Parse(typed)
	if err != nil || u.User != nil {
		return "", refused
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if ip := net.ParseIP(host); ip == nil {
		if host, err = idna.Lookup.ToASCII(host); err != nil || host == "" {
			return "", refused
		}
	} else if ip.To4() == nil {
		host = "[" + ip.String() + "]"
	}
	port := u.Port()
	switch {
	case u.Scheme == "https" && port == "443", u.Scheme == "http" && port == "80":
		port = ""
	case u.Scheme == "https":
	case u.Scheme == "http" && (host == "localhost" || host == "127.0.0.1" || host == "[::1]"):
	default:
		return "", refused
	}
	origin := u.Scheme + "://" + host
	if port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return "", refused
		}
		origin += ":" + port
	}
	if origin == defaultSyncServer || origin == "https://www.hyperclay.com" || origin == syncServerURL() {
		return "", nil
	}
	return origin, nil
}

// syncServerAddress is the origin the key of server goes to.
func syncServerAddress(server string) string {
	if server == "" {
		return syncServerURL()
	}
	return server
}

// syncServerName is a server as a sentence names it, "acme.com", or "" for
// hyperclay.com, whose sentences are written out.
func syncServerName(server string) string {
	_, name, _ := strings.Cut(server, "://")
	return name
}

// syncAccountKey names an account on its server: 5 on hyperclay.com and 5 on
// another server are two accounts.
func syncAccountKey(server string, accountID int64) string {
	id := strconv.FormatInt(accountID, 10)
	if server == "" {
		return id
	}
	return syncServerName(server) + "#" + id
}

// connectedSyncServer is the server of the connected account, "" with none.
func (a *app) connectedSyncServer() string {
	a.rt.syncMu.Lock()
	defer a.rt.syncMu.Unlock()
	record, err := a.syncRecordLocked()
	if err != nil || record.Account == nil {
		return ""
	}
	return record.Account.Server
}

// syncKeyItem is the secret store item that keeps key for server.
func syncKeyItem(server, key string) (name, value string, err error) {
	if server == "" {
		return syncKeyName, key, nil
	}
	data, err := json.Marshal(syncServerKey{Server: server, Key: key})
	return syncServerKeyName, base64.RawURLEncoding.EncodeToString(data), err
}

// readSyncKeyFor reads the key kept for server. An item that names another
// address than sync.json does is no key: which of the two is right is the
// person's to say, by connecting again.
func (a *app) readSyncKeyFor(server string) (string, bool) {
	if server == "" {
		return a.readSyncItem(syncKeyName)
	}
	value, found := a.readSyncItem(syncServerKeyName)
	data, err := base64.RawURLEncoding.DecodeString(value)
	var item syncServerKey
	if !found || err != nil || json.Unmarshal(data, &item) != nil || item.Server != server || !syncKeyShape.MatchString(item.Key) {
		return "", false
	}
	return item.Key, true
}

// deleteSyncItem removes one item from the store and from the private file a
// locked keyring leaves it in.
func (a *app) deleteSyncItem(name string) error {
	if err := a.rt.syncStore.Delete(name); err != nil {
		return err
	}
	if a.rt.syncStore.Kind() == secret.KindSystem {
		return a.syncKeyFile().Delete(name)
	}
	return nil
}

// stopOtherServers switches off every session that is not on server, for a
// connect that replaces the connection to another one. Its files and its row stay.
func stopOtherServers(record *config.Sync, server string) {
	for i := range record.SyncSessions {
		s := &record.SyncSessions[i]
		if s.Server == server || !s.Enabled {
			continue
		}
		s.Enabled = false
		if record.Account != nil && record.Account.Server == s.Server {
			s.OffAtDisconnect = record.Account.ActorID
		}
	}
}
