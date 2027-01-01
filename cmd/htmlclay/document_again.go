package main

import (
	"fmt"

	"github.com/panphora/htmlclay/internal/appcore"
)

// deniedDocumentFacts lists documents with a stored "Don't allow" so the
// Programs page can offer "Ask again".
func (a *app) deniedDocumentFacts() []string {
	store := a.tierStore()
	if store == nil {
		return nil
	}
	return store.DeniedDocuments()
}

// clearDocumentDeny removes a stored "Don't allow" and quiet window for
// document so its next action asks again.
func (a *app) clearDocumentDeny(document string) error {
	path := closedPath(document)
	store := a.tierStore()
	if store == nil {
		return fmt.Errorf("Hyperclay Desktop has no settings folder to record this in")
	}
	if err := store.ClearDeny(path); err != nil {
		return err
	}
	a.helperStateMu.Lock()
	delete(a.documentQuiet, path)
	a.helperStateMu.Unlock()
	a.changed()
	return nil
}

func (a *app) askDocumentAgainEffect(e appcore.Effect) *appcore.Refusal {
	if e.DocumentID == "" {
		return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "documentID"}
	}
	if err := a.clearDocumentDeny(e.DocumentID); err != nil {
		a.rt.logger.Printf("Could not clear Don't allow for %s: %v", e.DocumentID, err)
		return &appcore.Refusal{Code: appcore.RefuseFailed, SubjectID: e.DocumentID}
	}
	return nil
}
