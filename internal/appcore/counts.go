package appcore

import (
	"fmt"
	"path/filepath"

	"github.com/panphora/htmlclay/internal/builtin"
)

// waitingPane and waitingEarnsDot are the preview's waiting kinds
// (macos/Sources/PreviewCore/Model.swift WaitingItem.Kind).
var waitingPane = map[string]string{
	WaitingConflict:           PaneFolders,
	WaitingFolderMissing:      PaneFolders,
	WaitingFileTooBig:         PaneFolders,
	WaitingTeamToSetUp:        PaneFolders,
	WaitingFileNotText:        PaneFolders,
	WaitingNameClash:          PaneFolders,
	WaitingRemovalHeld:        PaneFolders,
	WaitingProgramRequest:     PanePrograms,
	WaitingProgramFileMissing: PanePrograms,
	WaitingSyncKeyRefused:     PaneSync,
	WaitingServiceFailed:      PaneAdvanced,
}

var waitingEarnsDot = map[string]bool{
	WaitingConflict:       true,
	WaitingProgramRequest: true,
	WaitingSyncKeyRefused: true,
	WaitingFolderMissing:  true,
	WaitingServiceFailed:  true,
	WaitingRemovalHeld:    true,
}

// waitingCounts says which kinds the red counts include: only what a person must
// act on and only they can fix (SCREEN-AUDIT.md section 2). A file too big to sync
// and a team folder to set up are listed but not counted.
var waitingCounts = map[string]bool{
	WaitingConflict:           true,
	WaitingProgramRequest:     true,
	WaitingProgramFileMissing: true,
	WaitingSyncKeyRefused:     true,
	WaitingFolderMissing:      true,
	WaitingServiceFailed:      true,
	WaitingRemovalHeld:        true,
}

// countedPanes are the panes that can hold a waiting item; each appears in
// Counts.ByPane even at zero.
var countedPanes = []string{PaneFolders, PanePrograms, PaneSync, PaneAdvanced}

// appsCountedPanes are the panes a Mac with apps can hold a waiting item in: the
// Programs pane is gone there, and app questions wait under Apps.
var appsCountedPanes = []string{PaneFolders, PaneApps, PaneAI, PaneSync, PaneAdvanced}

// requestPane is the Settings pane a waiting question belongs to. Where apps
// replaced programs, the Programs pane is gone: app questions wait under
// Apps, a ⌘J team question under AI Editing, and every other question (a
// folder read, the warning for an HTML file nobody vouches for) under Folders.
func requestPane(f Facts, r RequestFact) string {
	if !f.Host.AppsAvailable {
		return PanePrograms
	}
	switch r.Kind {
	case RequestInstallApp, RequestAppPower, RequestAppCodeChange, RequestAppFullAccess, RequestAppUnpinned, RequestServiceCaller, RequestRunCommand:
		return PaneApps
	case RequestClaimDocument:
		for _, app := range f.InstalledApps {
			if app.Path == r.Document {
				return PaneApps
			}
		}
	case RequestTeamDocument:
		if r.Program == AIEditProgram {
			return PaneAI
		}
	}
	return PaneFolders
}

// waitingPrefix starts the id of every waiting item.
const waitingPrefix = "w-"

// waiting lists what waits for the person: events (conflicts, a refused key, a file
// too big, a team to set up) in order, then program requests, missing program files,
// missing folders, and a failed service. A refused key is one item however many
// folders reported it.
func waiting(f Facts) []WaitingItem {
	seen := make(map[string]bool, len(f.Seen))
	for _, id := range f.Seen {
		seen[id] = true
	}
	items := []WaitingItem{}
	add := func(id, kind, title, detail, subject string) {
		item := WaitingItem{
			ID: waitingPrefix + id, Kind: kind, Pane: waitingPane[kind], EarnsDot: waitingEarnsDot[kind],
			Title: title, Detail: detail, SubjectID: optionalText(subject),
		}
		item.Seen = seen[item.ID]
		items = append(items, item)
	}

	keyRefused := false
	for _, e := range f.Events {
		switch e.Kind {
		case WaitingConflict:
			add(e.ID, e.Kind, fmt.Sprintf(TextWaitingConflict, e.Name), e.Detail, e.SubjectID)
		case WaitingSyncKeyRefused:
			if !keyRefused {
				keyRefused = true
				title := TextWaitingSyncKeyRefused
				if e.Detail == SyncKeyUnreadable {
					title = TextWaitingSyncKeyUnreadable
				}
				// The detail only picks the title: a dashboard prints any detail it gets.
				add(e.ID, e.Kind, title, "", e.SubjectID)
			}
		case WaitingFileTooBig:
			add(e.ID, e.Kind, fmt.Sprintf(TextWaitingFileTooBig, e.Name), e.Detail, e.SubjectID)
		case WaitingFileNotText:
			add(e.ID, e.Kind, fmt.Sprintf(TextWaitingFileNotText, e.Detail, e.Name), e.Detail, e.SubjectID)
		case WaitingNameClash:
			add(e.ID, e.Kind, fmt.Sprintf(TextWaitingNameClash, e.Detail, e.Name), e.Detail, e.SubjectID)
		case WaitingRemovalHeld:
			title := fmt.Sprintf(TextWaitingRemovalHeld, e.Detail, e.Name)
			if e.Disk != "" {
				title = fmt.Sprintf(TextWaitingDiskRemovalHeld, e.Detail, e.Name+"/"+e.Disk)
				if e.Detail == "1" {
					title = fmt.Sprintf(TextWaitingDiskRemovalHeldOne, e.Name+"/"+e.Disk)
				}
			}
			add(e.ID, e.Kind, title, e.Detail, e.SubjectID)
		}
	}
	for _, r := range f.Requests {
		document := documentName(r.Document)
		programTitle := builtin.Title(r.Program)
		if r.Program == AIToolsProgram {
			programTitle = "AI agent"
		}
		title := fmt.Sprintf(TextWaitingProgramRequest, document, programTitle)
		if r.Program == AIEditProgram {
			title = fmt.Sprintf(TextWaitingAIEditRequest, document)
		}
		switch r.Kind {
		case RequestFolderRead:
			title = fmt.Sprintf(TextWaitingFolderRead, document, r.Folder)
		case RequestFolderReadAgain:
			title = fmt.Sprintf(TextWaitingFolderReadAgain, document, r.Folder)
		case RequestUnknownDocument:
			title = fmt.Sprintf(TextWaitingUnknownDocument, document, r.Folder)
		case RequestClaimDocument:
			title = fmt.Sprintf(TextWaitingClaimDocument, document)
		case RequestAppPower:
			name := r.Detail
			if name == "" {
				name = document
			}
			title = appPowerTitle(name, r.Power, r.Target)
		case RequestAppCodeChange:
			name := r.Detail
			if name == "" {
				name = document
			}
			title = fmt.Sprintf(TextWaitingAppCodeChange, name)
		case RequestAppFullAccess:
			name := r.Detail
			if name == "" {
				name = document
			}
			title = fmt.Sprintf(TextWaitingAppFullAccess, name)
		case RequestRunCommand:
			title = fmt.Sprintf(TextWaitingRunCommand, document, r.Target)
		case RequestAppUnpinned:
			name := r.Detail
			if name == "" {
				name = document
			}
			title = fmt.Sprintf(TextWaitingAppUnpinned, name)
		case RequestServiceCaller:
			caller := document
			if caller == "" {
				caller = r.Detail
			}
			svc := r.ServiceName
			if svc == "" {
				svc = r.Program
			}
			title = fmt.Sprintf(TextWaitingServiceCaller, caller, svc)
		case RequestInstallApp:
			name := r.Detail
			if name == "" {
				name = document
			}
			if r.Service {
				title = fmt.Sprintf(TextWaitingInstallService, name)
			} else {
				title = fmt.Sprintf(TextWaitingInstallApp, name)
			}
		case RequestAITools:
			if r.Program == AIToolsProgram {
				if r.Detail == "change" {
					title = fmt.Sprintf(TextWaitingAIToolsChange, document)
				} else {
					title = fmt.Sprintf(TextWaitingAITools, document)
				}
			} else if r.Detail == "change" {
				title = fmt.Sprintf(TextWaitingProgramFolderChange, document, r.Program)
			} else {
				title = fmt.Sprintf(TextWaitingProgramFolder, document, r.Program)
			}
		}
		add(r.ID, WaitingProgramRequest, title, r.Folder, r.ID)
		items[len(items)-1].Pane = requestPane(f, r)
	}
	for _, p := range f.Programs {
		if p.FileMissing {
			add(p.ID, WaitingProgramFileMissing, fmt.Sprintf(TextWaitingProgramMissing, builtin.Title(p.Name)), DisplayPath(f.Home, p.Path), p.ID)
		}
	}
	for _, ff := range f.Folders {
		if folderState(ff) == FolderMissing && ff.Trusted {
			add(ff.ID, WaitingFolderMissing, fmt.Sprintf(TextWaitingFolderMissing, ff.Name), DisplayPath(f.Home, ff.Path), ff.ID)
		}
	}
	if f.Host.Service == ServiceFailed {
		add("service", WaitingServiceFailed, TextWaitingServiceFailed, "", "")
	}
	return items
}

// documentName is the name a waiting row shows for a document, which the host
// names by its path.
func documentName(document string) string {
	if document == "" {
		return ""
	}
	return filepath.Base(document)
}

// counts is the total, the count per pane (a subset of the total) and the dot: an
// item that earns the dot and the person has not seen yet.
func counts(items []WaitingItem, panes []string) Counts {
	c := Counts{ByPane: make(map[string]int, len(panes))}
	for _, pane := range panes {
		c.ByPane[pane] = 0
	}
	for _, item := range items {
		if waitingCounts[item.Kind] {
			c.Total++
			c.ByPane[item.Pane]++
		}
		if item.EarnsDot && !item.Seen {
			c.Dot = true
		}
	}
	return c
}

// appPowerTitle is a power question's waiting row: the question's own title
// for a smaller power, else the keep question's.
func appPowerTitle(name, power, target string) string {
	switch power {
	case "ai":
		return fmt.Sprintf(TextWaitingAppAI, name)
	case "ai-hourly":
		return fmt.Sprintf(TextWaitingAppAIHourly, name)
	case "notifications":
		return fmt.Sprintf(TextWaitingAppNotifications, name)
	case "clipboard":
		return fmt.Sprintf(TextWaitingAppClipboardWrite, name)
	case "clipboard-read":
		return fmt.Sprintf(TextWaitingAppClipboardRead, name)
	case "shortcuts":
		return fmt.Sprintf(TextWaitingAppShortcut, name, target)
	case "menu-bar":
		return fmt.Sprintf(TextWaitingAppMenuBar, name)
	case "always-on-top":
		return fmt.Sprintf(TextWaitingAppAlwaysOnTop, name)
	}
	return fmt.Sprintf(TextWaitingAppKeep, name, target)
}
