package served

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// controlArtifactBody is one POST /v1/artifact.
type controlArtifactBody struct {
	OpID       string           `json:"opId"`
	Root       string           `json:"root"`
	Name       string           `json:"name"`
	ArtifactID string           `json:"artifactId"`
	Type       string           `json:"type"`
	Logical    controlBytesBody `json:"logical"`
}

// writeKeptData writes the last known data of a page (the service's kept-data.js)
// into the folder of its versions, which every rename, move and trash of the page
// takes along. The name starts with a dot, so no list and no pruning of versions
// sees it, and it carries the page's ending, because a.html and a.htmlclay share
// the folder.
func writeKeptData(baseDir, name string, content []byte) (string, error) {
	folder := filepath.Join(baseDir, versionsDirName, filepath.FromSlash(backupSiteName(name)))
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", err
	}
	if err := AssertVersionsChain(baseDir, folder); err != nil {
		return "", err
	}
	filename := ".kept-data" + strings.ToLower(filepath.Ext(name))
	return filename, atomicWriteFile(filepath.Join(folder, filename), content, nil, false)
}

// serveArtifact is POST /v1/artifact: a recovered copy or the last known data of
// a page, which the service produced outside any consultation, written under the
// document's lock and answered with its receipt. A safety version exists only
// inside the write it protects, so it is refused here.
func (a *controlAPI) serveArtifact(w http.ResponseWriter, r *http.Request) {
	var body controlArtifactBody
	if !decodeControlJSON(w, r, &body) {
		return
	}
	root, ok := a.root(w, body.Root)
	if !ok {
		return
	}
	link := root.commit.service.active()
	if link == nil {
		writeControlJSON(w, http.StatusNotFound, controlError{Error: "artifacts need the service"})
		return
	}
	if body.Type != "recovered-copy" && body.Type != "kept-data" {
		writeControlJSON(w, http.StatusBadRequest, controlError{Error: "only a recovered-copy or kept-data is written outside a consultation"})
		return
	}
	filePath, err := root.commit.resolveWrite(body.Name)
	if err != nil {
		writeControlJSON(w, controlErrorStatus(err), controlError{Error: err.Error()})
		return
	}
	opID, ok := claimControlOp(w, root.events, body.OpID)
	if !ok {
		return
	}
	unlock := root.commit.locks.lock(filePath)
	defer unlock()

	carrier := link.begin(opID, nil, root.id, root.baseDir, body.Name, filePath, "artifact", "service")
	receipt := carrier.writeArtifact(serviceArtifact{
		ArtifactID: body.ArtifactID, Type: body.Type, Root: root.id, Name: body.Name, Logical: body.Logical,
	})
	state := "committed"
	if receipt.Error != nil {
		state = "refused"
	}
	root.events.finishOp(opID, state, "", "")
	writeControlJSON(w, http.StatusOK, receipt)
}
