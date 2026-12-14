package remotesend

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

// Proof is one passkey press as the browser returned it, each part base64url.
type Proof struct {
	CredentialID      string `json:"credentialId"`
	ClientDataJSON    string `json:"clientDataJSON"`
	AuthenticatorData string `json:"authenticatorData"`
	Signature         string `json:"signature"`
}

// Site is where a press may come from. Host is hyperclay.com's host as the
// browser saw it (with a port only in tests); Username is the signed-in
// account, whose own address yourname.<host> may ask for a press at the top
// of a tab. A press from the dashboard comes from a wsx-<32 hex> frame inside
// https://<host> or https://www.<host>.
type Site struct {
	Host     string
	Username string
}

// COSE algorithm numbers this computer can check.
const (
	AlgES256 = -7
	AlgEdDSA = -8
	AlgRS256 = -257
)

// ErrPress is a press that does not prove the owner approved this Send.
var ErrPress = errors.New("remotesend: the passkey press does not match this Send")

const (
	flagUserPresent  = 0x01
	flagUserVerified = 0x04
)

var frameLabel = regexp.MustCompile(`^wsx-[0-9a-f]{32}$`)

// VerifyPress checks that key signed this exact commitment text in a browser
// at site, with the person present and verified: the same checks
// hyperclay.com makes, made again here so a server that was taken over
// cannot invent or alter a press.
func VerifyPress(commitment string, proof Proof, key Passkey, site Site) error {
	if proof.CredentialID != key.ID || site.Host == "" {
		return ErrPress
	}
	clientData, err1 := base64.RawURLEncoding.DecodeString(proof.ClientDataJSON)
	authData, err2 := base64.RawURLEncoding.DecodeString(proof.AuthenticatorData)
	signature, err3 := base64.RawURLEncoding.DecodeString(proof.Signature)
	if err1 != nil || err2 != nil || err3 != nil {
		return ErrPress
	}
	var cd struct {
		Type        string `json:"type"`
		Challenge   string `json:"challenge"`
		Origin      string `json:"origin"`
		CrossOrigin *bool  `json:"crossOrigin"`
		TopOrigin   string `json:"topOrigin"`
	}
	if json.Unmarshal(clientData, &cd) != nil || cd.Type != "webauthn.get" {
		return ErrPress
	}
	challenge := Challenge(commitment)
	if cd.Challenge != base64.RawURLEncoding.EncodeToString(challenge[:]) || !site.allows(cd.Origin, cd.CrossOrigin, cd.TopOrigin) {
		return ErrPress
	}
	rpID := sha256.Sum256([]byte(hostname(site.Host)))
	if len(authData) < 37 || !bytes.Equal(authData[:32], rpID[:]) ||
		authData[32]&flagUserPresent == 0 || authData[32]&flagUserVerified == 0 {
		return ErrPress
	}
	clientHash := sha256.Sum256(clientData)
	signed := append(append([]byte{}, authData...), clientHash[:]...)
	if !key.verify(signed, signature) {
		return ErrPress
	}
	return nil
}

// allows reads the two places a press may come from: a dashboard frame,
// which the browser marks cross-origin under the dashboard, and the owner's
// own address at the top of a tab, never inside another page's frame.
func (s Site) allows(origin string, crossOrigin *bool, topOrigin string) bool {
	label, ok := strings.CutPrefix(origin, "https://")
	if !ok {
		return false
	}
	label, ok = strings.CutSuffix(label, "."+s.Host)
	if !ok {
		return false
	}
	if frameLabel.MatchString(label) {
		return (crossOrigin == nil || *crossOrigin) &&
			(topOrigin == "" || topOrigin == "https://"+s.Host || topOrigin == "https://www."+s.Host)
	}
	return s.Username != "" && label == strings.ToLower(s.Username) && (crossOrigin == nil || !*crossOrigin) && topOrigin == ""
}

func (k Passkey) verify(signed, signature []byte) bool {
	der, err := base64.RawURLEncoding.DecodeString(k.SPKI)
	if err != nil {
		return false
	}
	pub, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return false
	}
	switch k.Alg {
	case AlgES256:
		ec, ok := pub.(*ecdsa.PublicKey)
		digest := sha256.Sum256(signed)
		return ok && ec.Curve == elliptic.P256() && ecdsa.VerifyASN1(ec, digest[:], signature)
	case AlgRS256:
		rk, ok := pub.(*rsa.PublicKey)
		digest := sha256.Sum256(signed)
		return ok && rk.N.BitLen() >= 2048 && rsa.VerifyPKCS1v15(rk, crypto.SHA256, digest[:], signature) == nil
	case AlgEdDSA:
		ed, ok := pub.(ed25519.PublicKey)
		return ok && ed25519.Verify(ed, signed, signature)
	}
	return false
}

func hostname(host string) string {
	if i := strings.LastIndexByte(host, ':'); i >= 0 {
		return host[:i]
	}
	return host
}
