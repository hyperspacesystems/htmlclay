package wire

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// NoStoreJSON marks a response as JSON that no cache may keep.
func NoStoreJSON(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
}

// IsJSONContentType reports whether a Content-Type's media type is
// application/json or ends in +json, after cutting parameters and lowercasing.
func IsJSONContentType(ct string) bool {
	mediaType, _, _ := strings.Cut(ct, ";")
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}

// DecodeEnvelope reads the envelope an SSE frame carries.
func DecodeEnvelope(framed []byte) (Envelope, error) {
	var data []string
	for _, line := range strings.Split(string(framed), "\n") {
		if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if len(data) == 0 {
		return Envelope{}, errors.New("SSE frame has no data line")
	}
	var env Envelope
	if err := json.Unmarshal([]byte(strings.Join(data, "\n")), &env); err != nil {
		return Envelope{}, err
	}
	return env, nil
}
