package remotesend

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unicode/utf8"
)

// Passkey is one of the owner's passkeys as hyperclay.com lists it, and
// whether the person trusted it on this computer. Only a key trusted here can
// approve a Send: hyperclay.com can say which keys exist, never which ones
// this computer believes.
type Passkey struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Alg     int    `json:"alg"`
	SPKI    string `json:"spki"`
	Added   string `json:"added"`
	Trusted bool   `json:"trusted"`
	// Changed is a key hyperclay.com listed again with another algorithm or public key under the same id. A real passkey never does that, so it is never trusted again unless the person confirms it (SetTrusted with confirmed), which accepts its new public key.
	Changed bool `json:"changed,omitempty"`
	// FirstSeen is when this computer first saw the key listed, RFC 3339 UTC. A key dropped from the list and listed again starts over.
	FirstSeen string `json:"firstSeen,omitempty"`
}

const passkeysVersion = 1

// Passkeys is the trusted-passkeys file. It belongs to one account on one
// server; a different account starts it empty.
type Passkeys struct {
	path string
	mu   sync.Mutex
}

type passkeysFile struct {
	V       int       `json:"v"`
	Account string    `json:"account"`
	Keys    []Passkey `json:"keys"`
	// Seed records whether Send from hyperclay.com was ever switched on for this account: "" is never, "pending" is switched on and waiting for hyperclay.com to list a passkey, and "done" is the list trusted once.
	Seed string `json:"seed,omitempty"`
}

// OpenPasskeys names the trusted-passkeys file under configDir.
func OpenPasskeys(configDir string) *Passkeys {
	return &Passkeys{path: filepath.Join(configDir, "agent", "remote-passkeys.json")}
}

// List answers the account's passkeys, oldest first.
func (p *Passkeys) List(account string) ([]Passkey, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f, err := p.readLocked(account)
	return f.Keys, err
}

// Update replaces the list with the keys hyperclay.com lists now. A key keeps
// its trust only while its id, algorithm and public key stay the same; a key
// hyperclay.com stopped listing is forgotten, and a new one starts untrusted.
// A key whose algorithm or public key changed stays marked as changed while it
// is listed, even if it comes back with the old one.
// changed says whether the list on disk changed.
func (p *Passkeys) Update(account string, listed []Passkey) (changed bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f, err := p.readLocked(account)
	if err != nil {
		return false, err
	}
	was := make(map[string]Passkey, len(f.Keys))
	for _, k := range f.Keys {
		was[k.ID] = k
	}
	next := passkeysFile{V: passkeysVersion, Account: account, Keys: []Passkey{}}
	seen := map[string]bool{}
	for _, k := range listed {
		if !k.valid() || seen[k.ID] {
			continue
		}
		seen[k.ID] = true
		old, ok := was[k.ID]
		k.Changed = ok && (old.Changed || old.Alg != k.Alg || old.SPKI != k.SPKI)
		k.Trusted = ok && old.Trusted && !k.Changed
		if ok && old.FirstSeen != "" {
			k.FirstSeen = old.FirstSeen
		} else {
			k.FirstSeen = time.Now().UTC().Format(time.RFC3339)
		}
		next.Keys = append(next.Keys, k)
	}
	next.Seed = f.Seed
	seedLocked(&next)
	if same(f, next) {
		return false, nil
	}
	return true, writeJSON(p.path, next)
}

// seedLocked trusts every key of the first list hyperclay.com gave after Send
// from hyperclay.com was switched on for this account, once.
func seedLocked(f *passkeysFile) {
	if f.Seed != "pending" || len(f.Keys) == 0 {
		return
	}
	for i := range f.Keys {
		if !f.Keys[i].Changed {
			f.Keys[i].Trusted = true
		}
	}
	f.Seed = "done"
}

// TrustFirst records that Send from hyperclay.com was switched on for a folder.
// The passkeys hyperclay.com lists then (or the first ones it lists after, if
// it lists none yet) are trusted on this computer; later ones start off.
// changed is false when this account was already switched on before.
func (p *Passkeys) TrustFirst(account string) (changed bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f, err := p.readLocked(account)
	if err != nil {
		return false, err
	}
	if f.Seed != "" {
		return false, nil
	}
	f.Seed = "pending"
	seedLocked(&f)
	return true, writeJSON(p.path, f)
}

// SetTrusted trusts or stops trusting one listed key; found is false for a key
// the list does not hold. A changed key needs confirmed to be trusted again,
// which accepts its new public key.
func (p *Passkeys) SetTrusted(account, id string, on, confirmed bool) (found bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f, err := p.readLocked(account)
	if err != nil {
		return false, err
	}
	for i := range f.Keys {
		if f.Keys[i].ID == id {
			if on && f.Keys[i].Changed && !confirmed {
				return false, nil
			}
			if on && f.Keys[i].Changed {
				f.Keys[i].Trusted = true
				f.Keys[i].Changed = false
				return true, writeJSON(p.path, f)
			}
			if f.Keys[i].Trusted == on {
				return true, nil
			}
			f.Keys[i].Trusted = on
			return true, writeJSON(p.path, f)
		}
	}
	return false, nil
}

func (p *Passkeys) readLocked(account string) (passkeysFile, error) {
	empty := passkeysFile{V: passkeysVersion, Account: account, Keys: []Passkey{}}
	data, err := os.ReadFile(p.path)
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return empty, fmt.Errorf("remotesend: the trusted passkeys file cannot be read: %w", err)
	}
	var f passkeysFile
	if json.Unmarshal(data, &f) != nil || f.V != passkeysVersion {
		return empty, errors.New("remotesend: the trusted passkeys file cannot be read")
	}
	if f.Account != account {
		return empty, nil
	}
	if f.Keys == nil {
		f.Keys = []Passkey{}
	}
	return f, nil
}

func (k Passkey) valid() bool {
	if k.ID == "" || len(k.ID) > 1024 || len(k.SPKI) > 2048 || len(k.Added) > 64 ||
		!utf8.ValidString(k.Name) || utf8.RuneCountInString(k.Name) > 100 {
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(k.SPKI)
	return err == nil && (k.Alg == AlgES256 || k.Alg == AlgEdDSA || k.Alg == AlgRS256)
}

func same(a, b passkeysFile) bool {
	if a.Account != b.Account || len(a.Keys) != len(b.Keys) {
		return false
	}
	for i := range a.Keys {
		if a.Keys[i] != b.Keys[i] {
			return false
		}
	}
	return true
}
