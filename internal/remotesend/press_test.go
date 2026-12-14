package remotesend

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// The same text and hash are in hyperclay's tests/unit/remote-send-commitment.test.js.
const sharedCommitment = "hyperclay-send-v1\nsend 0f8e2a54-4b0c-4d3e-9a51-6f0e1c2d3b4a\nnode 42\nfolder 7\nbinding binding-one\n" +
	"action answers\nsha256 abababababababababababababababababababababababababababababababab\nexpires 2026-12-20T00:00:00Z"

const sharedChallenge = "9276fc41458ec3050cc8dd43e5c1fad8151b9ec469a0e95f4b5695b43cbba931"

// TestCommitmentReadsOnlyTheServersText: the fields come from the exact bytes
// hyperclay.com wrote and hashed. Bug that fails it: a lenient parse that
// reads "node 042" or an extra line, so two texts with different hashes
// approve the same Send.
func TestCommitmentReadsOnlyTheServersText(t *testing.T) {
	c, ok := ParseCommitment(sharedCommitment)
	want := Commitment{SendID: "0f8e2a54-4b0c-4d3e-9a51-6f0e1c2d3b4a", NodeID: 42, FolderNodeID: 7, Binding: "binding-one",
		Action: "answers", ContentSha256: strings.Repeat("ab", 32), Expires: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)}
	if !ok || c != want {
		t.Fatalf("parse = %+v %v, want %+v", c, ok, want)
	}
	if sum := Challenge(sharedCommitment); hex.EncodeToString(sum[:]) != sharedChallenge {
		t.Fatalf("challenge = %x, want the server's %s", sum, sharedChallenge)
	}
	for _, bad := range []string{sharedCommitment + "\n", strings.Replace(sharedCommitment, "node 42", "node 042", 1),
		strings.Replace(sharedCommitment, "node 42", "node  42", 1), strings.Replace(sharedCommitment, "v1", "v2", 1),
		strings.Replace(sharedCommitment, "00:00:00Z", "00:00:00.000Z", 1), strings.ReplaceAll(sharedCommitment, "\n", "\r\n"),
		strings.Replace(sharedCommitment, "action answers", "action delete", 1)} {
		if _, ok := ParseCommitment(bad); ok {
			t.Errorf("read %q, want refused", bad)
		}
	}
}

type signer struct {
	key  Passkey
	sign func([]byte) []byte
}

func es256Signer(t *testing.T) signer {
	priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	return signer{key: spkiKey(t, AlgES256, &priv.PublicKey), sign: func(m []byte) []byte {
		d := sha256.Sum256(m)
		sig, _ := ecdsa.SignASN1(rand.Reader, priv, d[:])
		return sig
	}}
}

func spkiKey(t *testing.T, alg int, pub any) Passkey {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return Passkey{ID: "cred-" + base64.RawURLEncoding.EncodeToString(der[len(der)-6:]), Alg: alg,
		SPKI: base64.RawURLEncoding.EncodeToString(der), Trusted: true}
}

type pressed struct {
	origin, topOrigin, rpID, challenge string
	crossOrigin                        *bool
	flags                              byte
}

func press(s signer, commitment string, p pressed) Proof {
	sum := Challenge(commitment)
	if p.challenge == "" {
		p.challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	}
	if p.rpID == "" {
		p.rpID = "hyperclay.com"
	}
	cd := map[string]any{"type": "webauthn.get", "challenge": p.challenge, "origin": p.origin}
	if p.crossOrigin != nil {
		cd["crossOrigin"] = *p.crossOrigin
	}
	if p.topOrigin != "" {
		cd["topOrigin"] = p.topOrigin
	}
	clientData, _ := json.Marshal(cd)
	rp := sha256.Sum256([]byte(p.rpID))
	authData := append(append(rp[:], p.flags), 0, 0, 0, 0)
	clientHash := sha256.Sum256(clientData)
	sig := s.sign(append(append([]byte{}, authData...), clientHash[:]...))
	b := base64.RawURLEncoding.EncodeToString
	return Proof{CredentialID: s.key.ID, ClientDataJSON: b(clientData), AuthenticatorData: b(authData), Signature: b(sig)}
}

var (
	yes     = true
	no      = false
	frame   = "https://wsx-" + strings.Repeat("a", 32) + ".hyperclay.com"
	ownSite = Site{Host: "hyperclay.com", Username: "david"}
)

// TestVerifyPressAcceptsTheTwoPlacesAPressComesFrom: a dashboard frame and
// the owner's own address, with ES256, RS256 and EdDSA keys.
func TestVerifyPressAcceptsTheTwoPlacesAPressComesFrom(t *testing.T) {
	rsaKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	_, edPriv, _ := ed25519.GenerateKey(rand.Reader)
	signers := map[string]signer{
		"es256": es256Signer(t),
		"rs256": {key: spkiKey(t, AlgRS256, &rsaKey.PublicKey), sign: func(m []byte) []byte {
			d := sha256.Sum256(m)
			sig, _ := rsa.SignPKCS1v15(rand.Reader, rsaKey, crypto.SHA256, d[:])
			return sig
		}},
		"eddsa": {key: spkiKey(t, AlgEdDSA, edPriv.Public()), sign: func(m []byte) []byte { return ed25519.Sign(edPriv, m) }},
	}
	for name, s := range signers {
		for _, p := range []pressed{
			{origin: frame, crossOrigin: &yes, topOrigin: "https://hyperclay.com", flags: 0x05},
			{origin: frame, flags: 0x05},
			{origin: "https://david.hyperclay.com", crossOrigin: &no, flags: 0x05},
			{origin: "https://david.hyperclay.com", flags: 0x05},
		} {
			if err := VerifyPress(sharedCommitment, press(s, sharedCommitment, p), s.key, ownSite); err != nil {
				t.Errorf("%s from %s = %v, want accepted", name, p.origin, err)
			}
		}
	}
}

// TestVerifyPressRefusesAnythingButThisSendFromThoseTwoPlaces: each check
// alone refuses. Bug that fails it: dropping any one of them, such as
// accepting another user's address (evil.hyperclay.com can ask for a press
// for the same RP ID) or a press with no user verification.
func TestVerifyPressRefusesAnythingButThisSendFromThoseTwoPlaces(t *testing.T) {
	s := es256Signer(t)
	other := strings.Replace(sharedCommitment, "node 42", "node 43", 1)
	good := pressed{origin: "https://david.hyperclay.com", flags: 0x05}
	cases := map[string]func() (Proof, Passkey, string){
		"another Send's press": func() (Proof, Passkey, string) { return press(s, other, good), s.key, sharedCommitment },
		"another user's address": func() (Proof, Passkey, string) {
			return press(s, sharedCommitment, pressed{origin: "https://evil.hyperclay.com", flags: 0x05}), s.key, sharedCommitment
		},
		"the owner's address inside a frame": func() (Proof, Passkey, string) {
			return press(s, sharedCommitment, pressed{origin: "https://david.hyperclay.com", crossOrigin: &yes, flags: 0x05}), s.key, sharedCommitment
		},
		"the owner's address under another top page": func() (Proof, Passkey, string) {
			return press(s, sharedCommitment, pressed{origin: "https://david.hyperclay.com", topOrigin: "https://evil.example", flags: 0x05}), s.key, sharedCommitment
		},
		"a frame claiming to be the top page": func() (Proof, Passkey, string) {
			return press(s, sharedCommitment, pressed{origin: frame, crossOrigin: &no, flags: 0x05}), s.key, sharedCommitment
		},
		"a frame under another page": func() (Proof, Passkey, string) {
			return press(s, sharedCommitment, pressed{origin: frame, topOrigin: "https://evil.example", flags: 0x05}), s.key, sharedCommitment
		},
		"plain http": func() (Proof, Passkey, string) {
			return press(s, sharedCommitment, pressed{origin: "http://david.hyperclay.com", flags: 0x05}), s.key, sharedCommitment
		},
		"another relying party": func() (Proof, Passkey, string) {
			return press(s, sharedCommitment, pressed{origin: "https://david.hyperclay.com", rpID: "evil.example", flags: 0x05}), s.key, sharedCommitment
		},
		"no user verification": func() (Proof, Passkey, string) {
			return press(s, sharedCommitment, pressed{origin: "https://david.hyperclay.com", flags: 0x01}), s.key, sharedCommitment
		},
		"no user presence": func() (Proof, Passkey, string) {
			return press(s, sharedCommitment, pressed{origin: "https://david.hyperclay.com", flags: 0x04}), s.key, sharedCommitment
		},
		"another key's signature": func() (Proof, Passkey, string) {
			proof := press(es256Signer(t), sharedCommitment, good)
			proof.CredentialID = s.key.ID
			return proof, s.key, sharedCommitment
		},
		"a key listed under another algorithm": func() (Proof, Passkey, string) {
			k := s.key
			k.Alg = AlgEdDSA
			return press(s, sharedCommitment, good), k, sharedCommitment
		},
	}
	for name, c := range cases {
		proof, key, commitment := c()
		if err := VerifyPress(commitment, proof, key, ownSite); err == nil {
			t.Errorf("%s: accepted, want refused", name)
		}
	}
	if err := VerifyPress(sharedCommitment, press(s, sharedCommitment, good), s.key, Site{Host: "hyperclay.com"}); err == nil {
		t.Error("the owner's address with no signed-in account: accepted, want refused")
	}
}

// TestPasskeysKeepTrustOnlyForTheSameKey: the server lists keys, the person
// trusts them here. Bug that fails it: carrying trust across a changed public
// key, or keeping a key the server stopped listing.
func TestPasskeysKeepTrustOnlyForTheSameKey(t *testing.T) {
	store := OpenPasskeys(t.TempDir())
	a, b := es256Signer(t).key, es256Signer(t).key
	a.Trusted, b.Trusted = true, true
	if changed, err := store.Update("acct", []Passkey{a, b}); err != nil || !changed {
		t.Fatalf("first list = %v %v", changed, err)
	}
	keys, _ := store.List("acct")
	if len(keys) != 2 || keys[0].Trusted || keys[1].Trusted {
		t.Fatalf("listed keys = %+v, want two untrusted", keys)
	}
	if found, err := store.SetTrusted("acct", a.ID, true, false); !found || err != nil {
		t.Fatalf("trust = %v %v", found, err)
	}
	if changed, _ := store.Update("acct", []Passkey{a, b}); changed {
		t.Fatal("the same list changed the file")
	}
	swapped := b
	swapped.SPKI = es256Signer(t).key.SPKI
	store.SetTrusted("acct", b.ID, true, false)
	store.Update("acct", []Passkey{a, swapped})
	keys, _ = store.List("acct")
	if len(keys) != 2 || !keys[0].Trusted || keys[1].Trusted {
		t.Fatalf("after a key changed = %+v, want only the unchanged one trusted", keys)
	}
	if !keys[1].Changed {
		t.Fatalf("after a key changed = %+v, want it marked changed", keys[1])
	}
	if found, err := store.SetTrusted("acct", b.ID, true, false); found || err != nil {
		t.Fatalf("trusting a changed key = %v %v, want not found", found, err)
	}
	if keys, _ = store.List("acct"); keys[1].Trusted || !keys[1].Changed {
		t.Fatalf("after trusting a changed key = %+v, want it still untrusted and changed", keys)
	}
	if found, err := store.SetTrusted("acct", b.ID, true, true); !found || err != nil {
		t.Fatalf("confirming a changed key = %v %v, want it trusted", found, err)
	}
	if keys, _ = store.List("acct"); !keys[1].Trusted || keys[1].Changed {
		t.Fatalf("after confirming a changed key = %+v, want it trusted and not changed", keys)
	}
	store.Update("acct", []Passkey{a, swapped})
	if keys, _ = store.List("acct"); !keys[1].Trusted || keys[1].Changed {
		t.Fatalf("after confirming a changed key and listing it again = %+v, want it still trusted", keys)
	}
	store.Update("acct", []Passkey{a, b})
	if keys, _ = store.List("acct"); !keys[1].Changed || keys[1].Trusted {
		t.Fatalf("after the original key came back = %+v, want it still changed", keys)
	}
	store.Update("acct", []Passkey{})
	store.Update("acct", []Passkey{swapped})
	if keys, _ = store.List("acct"); len(keys) != 1 || keys[0].Changed || keys[0].Trusted {
		t.Fatalf("after a changed key was dropped and listed again = %+v, want it fresh", keys)
	}
	store.Update("acct", []Passkey{swapped})
	keys, _ = store.List("acct")
	if len(keys) != 1 || keys[0].ID != b.ID {
		t.Fatalf("after a key was removed = %+v", keys)
	}
	if keys, _ := store.List("another account"); len(keys) != 0 {
		t.Fatalf("another account sees %+v", keys)
	}
	if found, _ := store.SetTrusted("acct", "unknown", true, false); found {
		t.Fatal("trusted a key the list does not hold")
	}
}

// TestPasskeysTrustTheFirstListedOnce: switching Send from hyperclay.com on for
// any folder trusts the keys hyperclay.com lists at that moment (or the first
// ones it lists after), once per account; keys listed later start off. Bugs it
// catches: a fresh key trusted without the person asking, a second switch
// trusting more keys, and a changed key seeded as trusted.
func TestPasskeysTrustTheFirstListedOnce(t *testing.T) {
	store := OpenPasskeys(t.TempDir())
	a, b, c := es256Signer(t).key, es256Signer(t).key, es256Signer(t).key
	if changed, err := store.TrustFirst("acct"); !changed || err != nil {
		t.Fatalf("TrustFirst on no list = %v %v, want changed", changed, err)
	}
	if keys, _ := store.List("acct"); len(keys) != 0 {
		t.Fatalf("after TrustFirst with no keys = %+v, want none", keys)
	}
	if changed, err := store.Update("acct", []Passkey{}); err != nil || changed {
		t.Fatalf("an empty list = %v %v, want no change", changed, err)
	}
	if changed, err := store.Update("acct", []Passkey{a, b}); !changed || err != nil {
		t.Fatalf("the first list = %v %v", changed, err)
	}
	keys, _ := store.List("acct")
	if len(keys) != 2 || !keys[0].Trusted || !keys[1].Trusted {
		t.Fatalf("the first listed keys = %+v, want both trusted", keys)
	}
	if keys[0].FirstSeen == "" || keys[1].FirstSeen == "" {
		t.Fatalf("the first listed keys = %+v, want a first-seen date", keys)
	}
	first := keys[0].FirstSeen
	if changed, _ := store.Update("acct", []Passkey{a, b, c}); !changed {
		t.Fatal("a new key did not change the list")
	}
	keys, _ = store.List("acct")
	if len(keys) != 3 || keys[2].Trusted {
		t.Fatalf("after hyperclay.com listed a third key = %+v, want it untrusted", keys)
	}
	if keys[0].FirstSeen != first {
		t.Fatalf("a listed key's first-seen date = %q, want %q kept", keys[0].FirstSeen, first)
	}
	if changed, err := store.TrustFirst("acct"); changed || err != nil {
		t.Fatalf("TrustFirst after the first list = %v %v, want no change", changed, err)
	}
	store.Update("acct", []Passkey{a, b, c})
	if keys, _ = store.List("acct"); len(keys) != 3 || keys[2].Trusted {
		t.Fatalf("after TrustFirst again = %+v, want the third key still untrusted", keys)
	}
	kept := OpenPasskeys(t.TempDir())
	seen := a
	seen.FirstSeen = "2001-01-01T00:00:00Z"
	if err := writeJSON(kept.path, passkeysFile{V: passkeysVersion, Account: "acct", Keys: []Passkey{seen}}); err != nil {
		t.Fatal(err)
	}
	kept.Update("acct", []Passkey{a})
	if keys, _ := kept.List("acct"); keys[0].FirstSeen != seen.FirstSeen {
		t.Fatalf("a listed key's first-seen date = %q, want %q kept", keys[0].FirstSeen, seen.FirstSeen)
	}
	kept.Update("acct", []Passkey{})
	kept.Update("acct", []Passkey{a})
	if keys, _ := kept.List("acct"); keys[0].FirstSeen == seen.FirstSeen || keys[0].FirstSeen == "" {
		t.Fatalf("a key dropped and listed again = %+v, want a new first-seen date", keys[0])
	}
	swapped := c
	swapped.SPKI = es256Signer(t).key.SPKI
	store.Update("acct", []Passkey{a, b, swapped})
	if keys, _ = store.List("acct"); !keys[2].Changed || keys[2].Trusted {
		t.Fatalf("a changed key after the first list = %+v, want it changed and untrusted", keys[2])
	}

	seeded := OpenPasskeys(t.TempDir())
	seeded.Update("acct", []Passkey{a, b})
	if changed, err := seeded.TrustFirst("acct"); !changed || err != nil {
		t.Fatalf("TrustFirst with two listed keys = %v %v", changed, err)
	}
	if keys, _ := seeded.List("acct"); !keys[0].Trusted || !keys[1].Trusted {
		t.Fatalf("the keys listed when Send was switched on = %+v, want both trusted", keys)
	}
	mixed := OpenPasskeys(t.TempDir())
	changedB := b
	changedB.SPKI = es256Signer(t).key.SPKI
	mixed.Update("acct", []Passkey{a, b})
	mixed.Update("acct", []Passkey{a, changedB})
	mixed.TrustFirst("acct")
	if keys, _ := mixed.List("acct"); !keys[0].Trusted || keys[1].Trusted || !keys[1].Changed {
		t.Fatalf("the first list with a changed key = %+v, want only the unchanged one trusted", keys)
	}

	later := OpenPasskeys(t.TempDir())
	if changed, err := later.TrustFirst("acct"); !changed || err != nil {
		t.Fatalf("TrustFirst with no list = %v %v", changed, err)
	}
	if changed, _ := later.TrustFirst("acct"); changed {
		t.Fatal("TrustFirst twice reported a change the second time")
	}
	if _, err := later.Update("acct", []Passkey{a, b}); err != nil {
		t.Fatal(err)
	}
	if keys, _ := later.List("acct"); !keys[0].Trusted || !keys[1].Trusted {
		t.Fatalf("the first list after TrustFirst on an empty one = %+v, want both trusted", keys)
	}

	if changed, err := OpenPasskeys(t.TempDir()).TrustFirst("another account"); !changed || err != nil {
		t.Fatalf("TrustFirst on another account = %v %v", changed, err)
	}
}
