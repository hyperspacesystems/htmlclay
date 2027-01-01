package platform

import (
	"errors"
	"strings"

	"golang.org/x/sys/windows/registry"

	"github.com/panphora/htmlclay/internal/pagename"
)

func readFileTypes() FileTypeState {
	state := FileTypeState{Default: "other"}
	if len(notOurs(effectiveOpener)) == 0 {
		state.Default = "htmlclay"
	}
	if k, err := registry.OpenKey(registry.CURRENT_USER, classesPath+`\.html\OpenWithProgids`, registry.QUERY_VALUE); err == nil {
		_, _, err := k.GetValue(progID, nil)
		k.Close()
		state.HTMLOpenWith = err == nil
	}
	return state
}

func makeDefault(exePath string) error {
	return runMakeDefault(windowsDefaultApp{exePath: exePath})
}

// stopOpening removes Hyperclay Desktop as the opener of its files: each choice
// the person made in Windows (UserChoiceLatest and UserChoice, which win over
// the class default) that names Hyperclay Desktop, and the class default it registered.
// A choice naming another app is that app's, and stays.
func stopOpening() error {
	var errs []error
	for _, ending := range pagename.AppEndings {
		for _, path := range choiceKeys(ending) {
			if id, ok := choiceProgID(path); ok && strings.EqualFold(id, progID) {
				errs = append(errs, deleteTree(registry.CURRENT_USER, path))
			}
		}
		if classDefaultIs(ending, progID) {
			errs = append(errs, deleteClassTree(ending))
		}
	}
	notifyAssociationsChanged()
	return errors.Join(errs...)
}

func setHTMLOpenWith(exePath string, on bool) error {
	for _, ext := range []string{`.html`, `.htm`} {
		var err error
		if on {
			_, err = addOpenWithProgID(ext)
		} else {
			err = deleteOpenWithProgID(ext)
		}
		if err != nil {
			return err
		}
	}
	notifyAssociationsChanged()
	return nil
}
