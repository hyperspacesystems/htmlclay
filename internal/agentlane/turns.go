package agentlane

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// turnBodyLimit bounds a turn report's JSON body. Both reports carry one short
// line a person reads.
const turnBodyLimit = 4 << 10

// maxTurnText is the longest line a report may carry.
const maxTurnText = 200

// reportTurn answers a live session's own progress or done line for one turn.
// which is "status" or "done".
func (h *handler) reportTurn(w http.ResponseWriter, r *http.Request, id, which string) {
	host, ok := h.host.(TurnHost)
	if !ok {
		refuse(w, http.StatusNotFound, codeNotFound, textNotFound)
		return
	}
	var body struct {
		Text string `json:"text"`
		Note string `json:"note"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, turnBodyLimit)).Decode(&body); err != nil && err != io.EOF {
		refuse(w, http.StatusBadRequest, codeBadRequest, textTurnBody)
		return
	}
	text := strings.TrimSpace(body.Text)
	if which == "done" {
		text = strings.TrimSpace(body.Note)
	}
	if runes := []rune(text); len(runes) > maxTurnText {
		text = string(runes[:maxTurnText])
	}
	var found bool
	var err error
	if which == "status" {
		found, err = host.ReportTurnStatus(r.Context(), id, text)
	} else {
		found, err = host.ReportTurnDone(r.Context(), id, text)
	}
	if err != nil {
		h.fail(w, err)
		return
	}
	if !found {
		refuse(w, http.StatusNotFound, codeNotFound, textTurnNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
