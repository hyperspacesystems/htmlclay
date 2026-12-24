package served

import "log"

// observeOutside tells the service what the watcher saw happen to a page
// document: Local's observer, run as a consultation under the document's lock.
// A rebase answer is written through the external-rebase lane, against the
// checksum the service judged, so an edit that landed meanwhile refuses
// `changed` and is observed on its own. Failures are logged: the watcher has
// no caller to answer. A committed rebase returns its file and stored bytes.
func (h *commitHost) observeOutside(event, rel string) (string, any) {
	svc := h.service.active()
	if svc == nil || !isDocumentName(rel) {
		return "", nil
	}
	filePath, err := h.resolveWrite(rel)
	if err != nil {
		log.Printf("observe %s: %v", rel, err)
		return "", nil
	}
	unlock := h.locks.lock(filePath)
	defer unlock()
	if svc.barred(filePath) {
		// The service reconciles an unconfirmed document from a fresh read.
		return "", nil
	}
	current, err := readSnapshot(h.baseDir, rel, filePath)
	if err != nil {
		log.Printf("observe %s: %v", rel, err)
		return "", nil
	}
	consult := svc.begin(newOpID(), nil, h.rootID, h.baseDir, rel, filePath, "observe", "external")
	answer, err := consult.observe(event, current)
	if err != nil {
		consult.end(err)
		log.Printf("observe %s: %v", rel, err)
		return "", nil
	}
	if answer.Action != "rebase" {
		return "", nil
	}
	logical, _, err := answer.Logical.decode()
	if err != nil {
		log.Printf("observe %s: %v", rel, err)
		return "", nil
	}
	checksum, _ := snapshotField(current, "checksum").(string)
	request := &commitRequest{
		Kind: "external-rebase", Name: rel, Bytes: logical, Text: true,
		Expected:   &commitExpectation{Type: "checksum", Value: checksum},
		Generation: answer.Generation,
	}
	result, err := h.commitLocked(request, commitKinds["external-rebase"], filePath)
	if err != nil {
		log.Printf("observe %s: rebase: %v", rel, err)
		return "", nil
	}
	if result.Outcome != "committed" {
		log.Printf("observe %s: rebase %s: %s", rel, result.Outcome, result.Reason)
		return "", nil
	}
	return filePath, result.Stored
}

// snapshotField is one field of a snapshot, or nil.
func snapshotField(snapshot orderedObject, key string) any {
	for _, field := range snapshot {
		if field.Key == key {
			return field.Value
		}
	}
	return nil
}
