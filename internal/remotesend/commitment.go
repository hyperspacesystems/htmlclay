package remotesend

import (
	"crypto/sha256"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// CommitmentVersion opens every commitment text. hyperclay.com writes the text
// (server-lib/remote-send/commitment.js), the browser signs its SHA-256 as the
// WebAuthn challenge, and this computer reads every field from those same
// bytes, so neither side ever re-encodes what the other wrote.
const CommitmentVersion = "hyperclay-send-v1"

// Commitment is what one passkey press approved: this Send, this file and
// folder on hyperclay.com, this binding and action, these bytes, until Expires.
type Commitment struct {
	SendID        string
	NodeID        int64
	FolderNodeID  int64
	Binding       string
	Action        string
	ContentSha256 string
	Expires       time.Time
}

var (
	commitUUID    = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	commitBinding = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
	commitSha256  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	commitID      = regexp.MustCompile(`^[1-9][0-9]{0,17}$`)
	commitExpires = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$`)
	commitFields  = []string{"send", "node", "folder", "binding", "action", "sha256", "expires"}
)

// ParseCommitment reads a commitment text, and only the exact text
// hyperclay.com writes: any other spacing, order, number form or extra line
// answers false.
func ParseCommitment(text string) (Commitment, bool) {
	lines := strings.Split(text, "\n")
	if len(lines) != len(commitFields)+1 || lines[0] != CommitmentVersion {
		return Commitment{}, false
	}
	v := make(map[string]string, len(commitFields))
	for i, name := range commitFields {
		value, ok := strings.CutPrefix(lines[i+1], name+" ")
		if !ok {
			return Commitment{}, false
		}
		v[name] = value
	}
	if !commitUUID.MatchString(v["send"]) || !commitID.MatchString(v["node"]) || !commitID.MatchString(v["folder"]) ||
		!commitBinding.MatchString(v["binding"]) || !commitAction(v["action"]) || !commitSha256.MatchString(v["sha256"]) ||
		!commitExpires.MatchString(v["expires"]) {
		return Commitment{}, false
	}
	expires, err := time.Parse(time.RFC3339, v["expires"])
	if err != nil {
		return Commitment{}, false
	}
	node, _ := strconv.ParseInt(v["node"], 10, 64)
	folder, _ := strconv.ParseInt(v["folder"], 10, 64)
	return Commitment{SendID: v["send"], NodeID: node, FolderNodeID: folder, Binding: v["binding"], Action: v["action"],
		ContentSha256: v["sha256"], Expires: expires}, true
}

// Challenge is the WebAuthn challenge a commitment text stands for.
func Challenge(text string) [32]byte { return sha256.Sum256([]byte(text)) }

func commitAction(action string) bool {
	switch action {
	case "answers", "review", "feedback", "done", "send":
		return true
	}
	return false
}
