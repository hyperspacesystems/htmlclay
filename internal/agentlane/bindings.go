package agentlane

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// bindingBodyLimit bounds a binding write's JSON body.
const bindingBodyLimit = 64 << 10

// putBinding records a link between a file and an agent session.
func (h *handler) putBinding(w http.ResponseWriter, r *http.Request) {
	host, ok := h.host.(BindingHost)
	if !ok {
		refuse(w, http.StatusNotFound, codeNotFound, textNotFound)
		return
	}
	var req SessionBinding
	if err := json.NewDecoder(io.LimitReader(r.Body, bindingBodyLimit)).Decode(&req); err != nil {
		refuse(w, http.StatusBadRequest, codeBadRequest, textBindingBody)
		return
	}
	binding, err := host.PutBinding(r.Context(), req)
	if err != nil {
		h.bindingFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, binding)
}

// getBinding answers the link a file has.
func (h *handler) getBinding(w http.ResponseWriter, r *http.Request) {
	host, ok := h.host.(BindingHost)
	if !ok {
		refuse(w, http.StatusNotFound, codeNotFound, textNotFound)
		return
	}
	path := r.URL.Query().Get("path")
	if strings.TrimSpace(path) == "" {
		refuse(w, http.StatusBadRequest, codeBadRequest, textBindingPath)
		return
	}
	binding, found, err := host.GetBinding(r.Context(), path)
	if err != nil {
		h.bindingFail(w, err)
		return
	}
	if !found {
		refuse(w, http.StatusNotFound, codeNotFound, textBindingNotFound)
		return
	}
	writeJSON(w, http.StatusOK, binding)
}

// deleteBinding forgets one link.
func (h *handler) deleteBinding(w http.ResponseWriter, r *http.Request, id string) {
	host, ok := h.host.(BindingHost)
	if !ok {
		refuse(w, http.StatusNotFound, codeNotFound, textNotFound)
		return
	}
	removed, err := host.DeleteBinding(r.Context(), id)
	if err != nil {
		h.bindingFail(w, err)
		return
	}
	if !removed {
		refuse(w, http.StatusNotFound, codeNotFound, textBindingNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// bindingFail answers a binding error with the status its kind names.
func (h *handler) bindingFail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrBindingRefused):
		refuse(w, http.StatusForbidden, codeBindingRefused, textBindingRefused)
	case errors.Is(err, ErrInvalidBinding):
		refuse(w, http.StatusBadRequest, codeInvalidBinding, textInvalidBinding)
	default:
		h.fail(w, err)
	}
}
