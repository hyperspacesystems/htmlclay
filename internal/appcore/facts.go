package appcore

import (
	"time"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// Facts is everything the rules read, gathered by the app (cmd/htmlclay) from
// config, live sites, the served host, the service and the clock. It holds raw
// state only: no sentence, no count, no can or why. Build turns it into a
// Snapshot, and Plan decides actions against it. A fixture is a Facts in JSON.
type Facts struct {
	Now   time.Time `json:"now"`
	Rev   uint64    `json:"rev"`
	Epoch string    `json:"epoch"`
	Home  string    `json:"home"`

	Host        HostFacts      `json:"host"`
	Documents   []DocumentFact `json:"documents"`
	Folders     []FolderFact   `json:"folders"`
	Programs    []Program      `json:"programs"`
	ReadAccess  []ReadAccess   `json:"readAccess"`
	Requests    []RequestFact  `json:"requests"`
	Events      []EventFact    `json:"events"`
	Seen        []string       `json:"seen"`
	Sync        SyncFacts      `json:"sync"`
	Update      UpdateState    `json:"update"`
	Preferences Preferences    `json:"preferences"`
	Move        *Move          `json:"move"`

	RecoveredChanges      int            `json:"recoveredChanges"`
	FileTypes             FileTypes      `json:"fileTypes"`
	Offline               OfflineState   `json:"offline"`
	DeniedDocuments       []string       `json:"deniedDocuments,omitempty"`
	ProgramsRetiredNotice bool           `json:"programsRetiredNotice,omitempty"`
	ServicesRetiredNotice bool           `json:"servicesRetiredNotice,omitempty"`
	InstalledApps         []InstalledApp `json:"installedApps"`
	RunningNow            []RunningItem  `json:"runningNow"`
	LinkedFiles           []LinkedFile   `json:"linkedFiles,omitempty"`
	PageGrants            []PageGrant    `json:"pageGrants"`
	ServiceGrants         []ServiceGrant `json:"serviceGrants,omitempty"`
	// NewApp is New App writing a file, or nil.
	NewApp *NewAppRun `json:"newApp,omitempty"`
	Notice string     `json:"notice,omitempty"`
}

type HostFacts struct {
	Version string `json:"version"`
	OS      string `json:"os"`
	Port    int    `json:"port"`
	Service string `json:"service"`
	Stopped bool   `json:"stopped"`

	AppsAvailable bool   `json:"appsAvailable,omitempty"`
	AppsNeed      string `json:"appsNeed,omitempty"`

	// Implemented is every action type this host runs; Build marks the rest false in host.can.
	Implemented []string `json:"implemented"`
}

type DocumentFact struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Path         string     `json:"path"`
	FolderID     string     `json:"folderID"`
	URL          string     `json:"url"`
	OpenNow      bool       `json:"openNow"`
	OpenedAt     *time.Time `json:"openedAt"`
	FileMissing  bool       `json:"fileMissing"`
	VersionsKept int        `json:"versionsKept"`
	// AppID is the installed app that opens this document in a window of its
	// own, so opening the row opens the app. Empty for every other document.
	AppID string `json:"appID,omitempty"`
}

// FolderFact is one folder the app knows: trusted, served, synced from the
// account, or a team folder that is not on this computer.
type FolderFact struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Path     string `json:"path"`
	Origin   Origin `json:"origin"`
	ParentID string `json:"parentID"`
	// OwnAddress is set on a trusted folder that keeps the address it already
	// answers at when a folder around it is trusted: only such a folder has an
	// address of its own to give up, so only it may merge into its parent.
	OwnAddress bool `json:"ownAddress"`

	Trusted    bool   `json:"trusted"`
	Served     bool   `json:"served"`
	ServedName string `json:"servedName"`
	Synced     bool   `json:"synced"`

	Team bool `json:"team"`

	OnThisComputer   bool `json:"onThisComputer"`
	Missing          bool `json:"missing"`
	IdentityChanged  bool `json:"identityChanged"`
	ServedByLocal    bool `json:"servedByLocal"`
	BoundToLocalSync bool `json:"boundToLocalSync"`
	Viewer           bool `json:"viewer"`

	DocumentCount int        `json:"documentCount"`
	StorageBytes  int64      `json:"storageBytes"`
	Sync          FolderSync `json:"sync"`

	// SharedService names what shares the folder ("" when nothing does);
	// SharedOn is its shared switch now.
	SharedService string `json:"sharedService"`
	SharedOn      bool   `json:"sharedOn"`

	RemoteSend     []FolderRemoteSend    `json:"remoteSend,omitempty"`
	RemotePasskeys []FolderRemotePasskey `json:"remotePasskeys,omitempty"`
}

type RequestFact struct {
	ID                  string                   `json:"id"`
	Kind                string                   `json:"kind"`
	Revision            uint64                   `json:"revision"`
	Attention           uint64                   `json:"attention"`
	DocumentID          string                   `json:"documentID"`
	Document            string                   `json:"document"`
	Program             string                   `json:"program"`
	Folder              string                   `json:"folder"`
	Path                string                   `json:"path"`
	Detail              string                   `json:"detail"`
	Answers             []string                 `json:"answers"`
	Origin              string                   `json:"origin,omitempty"`
	Owner               string                   `json:"owner,omitempty"`
	MayAskFor           []string                 `json:"mayAskFor,omitempty"`
	Addresses           []string                 `json:"addresses,omitempty"`
	ClipboardBackground bool                     `json:"clipboardBackground,omitempty"`
	Power               string                   `json:"power,omitempty"`
	Target              string                   `json:"target,omitempty"`
	Loads               []string                 `json:"loads,omitempty"`
	CodeChange          *htmlfileapps.Change     `json:"codeChange,omitempty"`
	Typed               bool                     `json:"typed,omitempty"`
	Action              string                   `json:"action,omitempty"`
	Dir                 string                   `json:"dir,omitempty"`
	Fixes               []htmlfileapps.ScriptFix `json:"fixes,omitempty"`
	Service             bool                     `json:"service,omitempty"`
	ServiceName         string                   `json:"serviceName,omitempty"`
	ServiceSummary      string                   `json:"serviceSummary,omitempty"`
	ServiceOps          []string                 `json:"serviceOps,omitempty"`
	ReplaceService      string                   `json:"replaceService,omitempty"`
	PreferFile          bool                     `json:"preferFile,omitempty"`
	ServiceWarning      string                   `json:"serviceWarning,omitempty"`
	AIRead              *htmlfileapps.AIRead     `json:"aiRead,omitempty"`
}

// EventFact is something that happened and waits for the person, other than what
// Build can see in the state itself (requests, missing folders, missing program
// files, a failed service): a sync conflict, a refused sync key, a file too big
// to sync, a team to set up. Name and Detail fill the waiting item's sentence.
type EventFact struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	SubjectID string `json:"subjectID"`
	Name      string `json:"name"`
	Detail    string `json:"detail"`
	// Disk is where a disk belongs in the synced folder, for a removal it is behind.
	Disk string `json:"disk,omitempty"`
}

type SyncFacts struct {
	Connected bool `json:"connected"`
	// Server is the connected server's address as a sentence names it ("acme.com")
	// and ServerURL its origin. Both are absent for hyperclay.com.
	Server         string     `json:"server,omitempty"`
	ServerURL      string     `json:"serverURL,omitempty"`
	Username       string     `json:"username"`
	KeySuffix      string     `json:"keySuffix"`
	Paused         bool       `json:"paused"`
	SyncingFiles   int        `json:"syncingFiles"`
	OfflineChanges int        `json:"offlineChanges"`
	ViewOnlyTeams  int        `json:"viewOnlyTeams"`
	LastFinishedAt *time.Time `json:"lastFinishedAt"`
	FullName       string     `json:"fullName"`
	// KeyStore is where the sync key is kept: "system" (the Keychain, Credential
	// Manager or Secret Service) or "file" (a 0600 file, which the app says).
	KeyStore string `json:"keyStore"`
	// KeyStopped is a key the server refused or this computer cannot read:
	// nothing syncs until the person enters a key again.
	KeyStopped bool `json:"-"`
	EverOn     bool `json:"everOn"`
}
