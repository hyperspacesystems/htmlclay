package appcore

import (
	"time"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// SnapshotVersion is the wire format's version. A shell refuses a snapshot whose v
// it does not know.
const SnapshotVersion = 1

// Snapshot is everything a shell shows: the Mac app, the trays and the dashboard
// all render it and hold no rule of their own. Times are RFC 3339 and sizes are
// bytes; every sentence comes from copy.go.
type Snapshot struct {
	V           int           `json:"v"`
	Rev         uint64        `json:"rev"`
	Epoch       string        `json:"epoch"`
	Host        HostState     `json:"host"`
	Documents   []Document    `json:"documents"`
	Folders     []Folder      `json:"folders"`
	Programs    []Program     `json:"programs"`
	ReadAccess  []ReadAccess  `json:"readAccess"`
	Requests    []Request     `json:"requests"`
	Waiting     []WaitingItem `json:"waiting"`
	Counts      Counts        `json:"counts"`
	Sync        SyncState     `json:"sync"`
	Update      UpdateState   `json:"update"`
	Preferences Preferences   `json:"preferences"`
	Move        *Move         `json:"move"`
	// RecoveredChanges is how many copies Hyperclay Desktop saved aside when a page could
	// not save normally (the Recovered changes page). 0 hides every menu row for it.
	RecoveredChanges int       `json:"recoveredChanges"`
	FileTypes        FileTypes `json:"fileTypes"`
	// Offline is the space offline copies take now.
	Offline OfflineState `json:"offline"`
	// DeniedDocuments are documents for which the person chose "Don't allow" on
	// the unknown-document warning. Omitted when empty so existing snapshots do
	// not change.
	DeniedDocuments []string `json:"deniedDocuments,omitempty"`
	// ProgramsRetiredNotice is true while the one-time banner saying installed
	// HTML file apps replaced programs is due.
	ProgramsRetiredNotice bool `json:"programsRetiredNotice,omitempty"`
	// ServicesRetiredNotice is true while the one-time banner saying background
	// services are being retired shows to a person who has one installed.
	ServicesRetiredNotice bool `json:"servicesRetiredNotice,omitempty"`
	// InstalledApps is every installed HTML file app, always an array on the wire.
	InstalledApps []InstalledApp `json:"installedApps"`
	// RunningNow is what every app runs now, oldest first.
	RunningNow []RunningItem `json:"runningNow"`
	// LinkedFiles are the HTML files linked to agent sessions, newest first.
	LinkedFiles []LinkedFile `json:"linkedFiles,omitempty"`
	// PageGrants are the pages the person answered about running commands,
	// always an array on the wire.
	PageGrants []PageGrant `json:"pageGrants"`
	// ServiceGrants are the pages and apps the person answered about calling a
	// background service. Omitted when empty so existing snapshots do not
	// change.
	ServiceGrants []ServiceGrant `json:"serviceGrants,omitempty"`
	// NewApp is New App writing a file, or nil.
	NewApp *NewAppRun `json:"newApp,omitempty"`
	// Notice is a code for one line the menu bar panel shows about the apps,
	// like an Ask AI call that found no engine. Omitted when there is none.
	Notice string `json:"notice,omitempty"`
}

// InstalledApp is one installed HTML file app, for Settings, Apps and the panel.
type InstalledApp struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	Missing bool   `json:"missing"`
	Origin  string `json:"origin"`
	// Folder and Rel name the served folder holding the app's file and its
	// slash-separated path inside it, so the dashboard can open the app in its
	// own tab there. Empty when the file is not in a served folder.
	Folder string `json:"folder,omitempty"`
	Rel    string `json:"rel,omitempty"`
	// Launcher is the app bundle's path, for its icon.
	Launcher string `json:"launcher"`
	// Kept are the folders and files the app keeps for next time, Never the
	// powers the person turned off, and Activity the newest 20 records.
	Kept     []KeptRoot    `json:"kept"`
	Never    []string      `json:"never"`
	Activity []AppActivity `json:"activity"`
	// FullAccess is "allowed" when an allow row grants full access for some
	// code version, and empty when none does.
	FullAccess      string `json:"fullAccess,omitempty"`
	FullAccessTyped bool   `json:"fullAccessTyped,omitempty"`
	// Follows says the app's grants follow its HTML file while it stays the
	// person's; Claimable says This File Is Mine can make the file their own.
	Follows   bool `json:"follows,omitempty"`
	Claimable bool `json:"claimable,omitempty"`
	// Allowed are the smaller powers the app holds an allow row for, one per
	// key and scope; Scope is a shortcut's key combination.
	Allowed []AllowedPower `json:"allowed,omitempty"`
	// Commands are the answers about one exact command, newest first.
	Commands       []AppCommand `json:"commands,omitempty"`
	Owner          string       `json:"owner,omitempty"`
	CodeState      string       `json:"codeState,omitempty"`
	ClipboardReads int          `json:"clipboardReads,omitempty"`
	// Shared is the shared switch for the app file's folder (app.setShared):
	// set when something shares that folder or a switch above it is on, so
	// an app installed outside any listed folder has one too.
	Shared *FolderShared `json:"shared"`
	// Windowless marks a headless service: no window, no launcher, and
	// ServiceName is the name it provides.
	Windowless         bool     `json:"windowless,omitempty"`
	ServiceName        string   `json:"serviceName,omitempty"`
	ServiceStatus      string   `json:"serviceStatus,omitempty"`
	ServiceSummary     string   `json:"serviceSummary,omitempty"`
	ServiceOps         []string `json:"serviceOps,omitempty"`
	ServiceKeepRunning bool     `json:"serviceKeepRunning,omitempty"`
	ServiceError       string   `json:"serviceError,omitempty"`
}

// PageGrant is one page Hyperclay Desktop serves in a browser tab that the person
// answered about running commands (page scripts P2), for Settings.
type PageGrant struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Answer string `json:"answer"` // "allow" | "never"
	Owner  string `json:"owner"`  // "yours" | "elsewhere"
	Typed  bool   `json:"typed"`
	At     string `json:"at"`
	// Command is the one command line the answer is for, as a person reads it,
	// or nothing when it is for any command. Folder says the answer covers the
	// HTML files in the folder at Path, and Tree those in its subfolders too.
	Command string `json:"command,omitempty"`
	// Dir is the folder the command starts in, when it is not the one at Path or
	// holding the file there.
	Dir    string `json:"dir,omitempty"`
	Folder bool   `json:"folder,omitempty"`
	Tree   bool   `json:"tree,omitempty"`
}

// ServiceGrant is one answer about a page or app calling a headless service,
// for Settings.
type ServiceGrant struct {
	ID           string `json:"id"`
	ServiceID    string `json:"serviceId"`
	ServiceName  string `json:"serviceName"`
	CallerOrigin string `json:"callerOrigin"` // "folder:<path>" | "file:<path>" | "app:<id>"
	CallerLabel  string `json:"callerLabel"`
	Answer       string `json:"answer"` // "allow" | "never"
	At           string `json:"at"`
}

// KeptRoot is one folder or file an app keeps.
type KeptRoot struct {
	Root string `json:"root"` // the root's id, for app.removeFolder
	Name string `json:"name"`
	Path string `json:"path"`
	Kind string `json:"kind"` // "file" | "directory"
}

// AllowedPower is one smaller power an app may use.
type AllowedPower struct {
	Power string `json:"power"`
	Scope string `json:"scope,omitempty"`
}

// AppCommand is one answer the person gave an app about one exact command.
type AppCommand struct {
	ID      string `json:"id"`      // for app.removeCommand
	Command string `json:"command"` // the command line, as a person reads it
	// Dir is the folder the command starts in. The Mac app reads no snapshot
	// that lacks it, so it is always sent.
	Dir    string `json:"dir"`
	Answer string `json:"answer"` // "allow" | "never"
}

// AppActivity is one record of an app's activity log, as Settings words it.
type AppActivity struct {
	At      string `json:"at"` // RFC 3339
	Kind    string `json:"kind"`
	Power   string `json:"power,omitempty"`
	Root    string `json:"root,omitempty"`
	Reads   int    `json:"reads,omitempty"`
	Writes  int    `json:"writes,omitempty"`
	Trashed int    `json:"trashed,omitempty"`
	Files   int    `json:"files,omitempty"`
	Engine  string `json:"engine,omitempty"`
	End     string `json:"end,omitempty"`
	// A full-access record: whether the phrase was typed, whether the follow
	// checkbox covered it, and, for a command, its line, phase, exit and time.
	Typed  bool     `json:"typed,omitempty"`
	Follow bool     `json:"follow,omitempty"`
	Run    string   `json:"run,omitempty"`
	Phase  string   `json:"phase,omitempty"`
	Argv   []string `json:"argv,omitempty"`
	Exit   *int     `json:"exit,omitempty"`
	Ms     int64    `json:"ms,omitempty"`
}

// RunningItem is one thing an app runs now.
type RunningItem struct {
	ID         string `json:"id"`
	AppID      string `json:"appId"`
	AppName    string `json:"appName"`
	Kind       string `json:"kind"`
	Engine     string `json:"engine,omitempty"`
	Label      string `json:"label,omitempty"`
	Started    string `json:"started"`
	StopNotice bool   `json:"stopNotice,omitempty"`
}

// NewAppRun is New App writing a file: the person's sentence and when it began.
type NewAppRun struct {
	Sentence string `json:"sentence"`
	Started  string `json:"started"`
}

// Service states.
const (
	ServiceOff        = "off"
	ServiceStarting   = "starting"
	ServiceRunning    = "running"
	ServiceRestarting = "restarting"
	ServiceFailed     = "failed"
)

type HostState struct {
	Version      string `json:"version"`
	OS           string `json:"os"`
	Port         int    `json:"port"`
	DashboardURL string `json:"dashboardURL"`
	Service      string `json:"service"`
	Stopped      bool   `json:"stopped"`

	AppsAvailable bool   `json:"appsAvailable,omitempty"`
	AppsNeed      string `json:"appsNeed,omitempty"`

	// Can is every action type, true when this host runs it now.
	Can map[string]bool `json:"can"`
}

type Document struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Place        string     `json:"place"`
	FolderID     *string    `json:"folderID"`
	URL          string     `json:"url"`
	OpenNow      bool       `json:"openNow"`
	OpenedAt     *time.Time `json:"openedAt"`
	FileMissing  bool       `json:"fileMissing"`
	VersionsKept int        `json:"versionsKept"`
	AppID        string     `json:"appID,omitempty"`
}

// Folder origins.
const (
	OriginLocal   = "local"
	OriginAccount = "account"
	OriginTeam    = "team"
)

type Origin struct {
	Kind     string `json:"kind"`
	Username string `json:"username,omitempty"`
	Team     string `json:"team,omitempty"`
}

// Folder states, in the order Build checks them.
const (
	FolderNotOnThisComputer = "not-on-this-computer"
	FolderMissing           = "missing"
	FolderIdentityChanged   = "identity-changed"
	FolderServedByLocal     = "served-by-local"
	FolderBoundToLocalSync  = "bound-to-local-sync"
	FolderViewer            = "viewer"
	FolderOK                = "ok"
)

type Folder struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	Path          string     `json:"path"`
	DisplayPath   string     `json:"displayPath"`
	Origin        Origin     `json:"origin"`
	ParentID      *string    `json:"parentID"`
	Trusted       bool       `json:"trusted"`
	Served        bool       `json:"served"`
	Synced        bool       `json:"synced"`
	Address       string     `json:"address"`
	URL           string     `json:"url"`
	State         string     `json:"state"`
	DocumentCount int        `json:"documentCount"`
	StorageBytes  int64      `json:"storageBytes"`
	Sync          FolderSync `json:"sync"`
	Can           FolderCan  `json:"can"`
	Why           FolderWhy  `json:"why"`
	// Shared is the shared folder switch, present only when a sync service, a
	// git remote or a Hyperclay team shares the folder (folder.setShared).
	Shared *FolderShared `json:"shared"`
	// RemoteSend is the personal synced folder's folders and their switch for
	// Send from hyperclay.com (folder.setRemoteSend); absent on every other folder.
	RemoteSend []FolderRemoteSend `json:"remoteSend,omitempty"`
	// RemotePasskeys is the owner's passkeys as hyperclay.com lists them, on the
	// personal synced folder, with whether each one is trusted on this computer
	// (folder.setRemotePasskey); absent on every other folder.
	RemotePasskeys []FolderRemotePasskey `json:"remotePasskeys,omitempty"`
}

// FolderRemoteSend is one folder directly inside the personal synced folder:
// its switch for Send from hyperclay.com, how far hyperclay.com has it, the
// refusal code when it could not, and how many Sends wait for it.
type FolderRemoteSend struct {
	Rel     string `json:"rel"`
	State   string `json:"state"`
	Code    string `json:"code,omitempty"`
	Waiting int    `json:"waiting"`
}

// FolderRemotePasskey is one of the owner's passkeys: its id, the name the
// owner gave it on hyperclay.com, when it was added there, and whether this
// computer trusts it to approve a Send.
type FolderRemotePasskey struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Added   string `json:"added"`
	Trusted bool   `json:"trusted"`
	// Changed is a key hyperclay.com listed again with another public key under
	// the same id. Switching it on needs the person to confirm it first.
	Changed bool `json:"changed,omitempty"`
	// FirstSeen is when this computer first saw the key listed.
	FirstSeen string `json:"firstSeen,omitempty"`
}

// Send from hyperclay.com folder states.
const (
	RemoteSendOff       = "off"
	RemoteSendSettingUp = "setting-up"
	RemoteSendError     = "error"
	RemoteSendOn        = "on"
)

// FolderShared is a folder's shared switch: the service that shares it, as the
// switch names it, and whether the switch is on for the folder now (its own
// switch, or the nearest one above it).
type FolderShared struct {
	Service string `json:"service"`
	On      bool   `json:"on"`
}

// Folder sync states.
const (
	FolderSyncOff       = "off"
	FolderSyncUpToDate  = "up-to-date"
	FolderSyncSyncing   = "syncing"
	FolderSyncConflicts = "conflicts"
	FolderSyncPaused    = "paused"
)

type FolderSync struct {
	State           string     `json:"state"`
	Files           int        `json:"files"`
	LastFinishedAt  *time.Time `json:"lastFinishedAt"`
	UploadedToday   int        `json:"uploadedToday"`
	DownloadedToday int        `json:"downloadedToday"`
	Role            string     `json:"role,omitempty"`
	// Download is a first download's progress while it runs, from the engine's
	// own counts (08-sync.md decision 20); null otherwise.
	Download *SyncDownload `json:"download"`
	// SetUpFailed is why the last first download on this computer failed, for a
	// folder not set up here: the engine's reason ("disk-full", "offline", ...).
	SetUpFailed string `json:"setUpFailed,omitempty"`
	// DisksAway lists the disks and servers mounted in the folder that are not there
	// now. What is on them stays online.
	DisksAway []DiskAway `json:"disksAway,omitempty"`
}

// DiskAway is one of them. ID is folder.resolveRemoval's key to delete its Files
// online, refused while something else is in its place (Replaced).
type DiskAway struct {
	ID       string `json:"id"`
	Folder   string `json:"folder"`
	Files    int    `json:"files"`
	Replaced bool   `json:"replaced,omitempty"`
}

type SyncDownload struct {
	Done       int   `json:"done"`
	Total      int   `json:"total"`
	BytesDone  int64 `json:"bytesDone"`
	BytesTotal int64 `json:"bytesTotal"`
}

// FolderCan is what a person may do to a folder now. A shell renders a control
// from it and never decides on its own.
type FolderCan struct {
	Serve         bool `json:"serve"`
	StopServing   bool `json:"stopServing"`
	Sync          bool `json:"sync"`
	StopSyncing   bool `json:"stopSyncing"`
	StopTrusting  bool `json:"stopTrusting"`
	Merge         bool `json:"merge"`
	OpenWorkspace bool `json:"openWorkspace"`
}

// FolderWhy says why a FolderCan entry is false, for the ones a person might
// expect to be true. Absent means no explanation is shown.
type FolderWhy struct {
	Serve        *Reason `json:"serve,omitempty"`
	Sync         *Reason `json:"sync,omitempty"`
	StopTrusting *Reason `json:"stopTrusting,omitempty"`
	Merge        *Reason `json:"merge,omitempty"`
}

// Reason is a code a program can act on and the sentence a person reads.
type Reason struct {
	Code string `json:"code"`
	Text string `json:"text"`
}

type Program struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Path              string   `json:"path"`
	FileMissing       bool     `json:"fileMissing"`
	AllowedDocuments  []string `json:"allowedDocuments"`
	AllTrustedFolders bool     `json:"allTrustedFolders"`
	RemovedDocuments  []string `json:"removedDocuments"`
	// Builtin is a program Hyperclay Desktop runs itself: it has no file and no path.
	// On is its switch; ai-edit's On is the AI Editing switch.
	Builtin bool `json:"builtin"`
	On      bool `json:"on"`
}

// ReadAccess is one folder a site's pages may read because the person allowed
// it on the read prompt. Pages are the documents that share the permission:
// the open tabs' documents on a live site, the kept files for a site no tab
// has reached since a restart. Remove is
// readAccess.remove with ID; the page asks again on its next read.
type ReadAccess struct {
	ID     string `json:"id"`
	Folder string `json:"folder"`
	// Place is Folder as a person reads it (~/Documents/Receipts); Build sets it.
	Place string   `json:"place"`
	Pages []string `json:"pages"`
}

// Request kinds. UnknownDocument is the one warning a document nobody vouches
// for shows before its programs or AI reach a folder.
const (
	RequestFound           = "found"
	RequestNoFile          = "noFile"
	RequestTeamDocument    = "teamDocument"
	RequestRiskyFile       = "riskyFile"
	RequestFolderRead      = "folderRead"
	RequestFolderReadAgain = "folderReadAgain"
	RequestBuiltinProgram  = "builtinProgram"
	RequestUnknownDocument = "unknownDocument"
	// RequestClaimDocument asks, behind a typed I UNDERSTAND, whether an HTML
	// file nobody vouches for is one the person made.
	RequestClaimDocument = "claimDocument"
	// RequestAITools asks the person for the folder a page's AI agent reads,
	// or, when Program is not AIToolsProgram, the folder one of the page's own
	// carried programs reads.
	RequestAITools = "aiTools"
	// RequestInstallApp asks before a page's "Install as app" makes a launcher, so
	// a page's script can never install itself.
	RequestInstallApp = "installApp"
	// RequestAppPower asks an installed app's window for one power or for
	// keeping a folder or file it picked.
	RequestAppPower = "appPower"
	// RequestAppCodeChange asks whether an app's new code keeps what the version
	// the person allowed held, with the diff.
	RequestAppCodeChange = "appCodeChange"
	// RequestAppFullAccess asks an installed app's window for full access: one
	// click on the person's own file, the typed warning on anyone else's.
	RequestAppFullAccess = "appFullAccess"
	// RequestAppUnpinned says the file's outside scripts are unpinned, and offers
	// to pin or copy them on a file that is the person's.
	RequestAppUnpinned = "appUnpinned"
	// RequestServiceCaller asks whether a page may call an installed headless
	// service: for this file alone, or for every page in its folder.
	RequestServiceCaller = "serviceCaller"
	// RequestRunCommand asks whether an HTML file in a browser tab may run one
	// exact command line (action, whose program is target): for this file, for
	// the HTML files of a folder, or, with any-command, by going on to
	// RequestAppFullAccess.
	RequestRunCommand = "runCommand"
)

const (
	AIEditProgram        = "ai-edit"        // the program name the built-in AI editing asks under
	AIToolsProgram       = "ai-tools"       // the program name an AI agent's folder question asks under
	DocumentTrustProgram = "document-trust" // programID for program.askAgain clearing a stored Don't allow
)

// Request is one question waiting for the person. Attention counts how many
// times somebody asked for it to be shown: the Mac app raises its window when
// the count goes up, and nothing else about the request changes.
type Request struct {
	ID                  string   `json:"id"`
	Kind                string   `json:"kind"`
	Revision            uint64   `json:"revision"`
	Attention           uint64   `json:"attention"`
	DocumentID          *string  `json:"documentID"`
	Document            string   `json:"document"`
	Program             string   `json:"program"`
	Folder              string   `json:"folder"`
	Path                string   `json:"path"`
	Detail              string   `json:"detail"`
	Answers             []string `json:"answers"`
	Origin              string   `json:"origin,omitempty"`
	Owner               string   `json:"owner,omitempty"`
	MayAskFor           []string `json:"mayAskFor,omitempty"`
	Addresses           []string `json:"addresses,omitempty"`
	ClipboardBackground bool     `json:"clipboardBackground,omitempty"`
	// Power, Target and Loads belong to an app window's questions: the power
	// asked for, the folder or file it names, and the hosts of the loaded code's
	// unpinned outside scripts. CodeChange is the code-change question's diff.
	Power      string               `json:"power,omitempty"`
	Target     string               `json:"target,omitempty"`
	Loads      []string             `json:"loads,omitempty"`
	CodeChange *htmlfileapps.Change `json:"codeChange,omitempty"`
	// Typed asks for the typed phrase, Action is what the app is trying to do,
	// and Fixes are the unpinned scripts the refusal panel lists.
	Typed  bool   `json:"typed,omitempty"`
	Action string `json:"action,omitempty"`
	// Dir is the folder a one-command question's command starts in.
	Dir   string                   `json:"dir,omitempty"`
	Fixes []htmlfileapps.ScriptFix `json:"fixes,omitempty"`
	// Service, ServiceName, ServiceSummary, ServiceOps and ReplaceService
	// describe a headless service's install question.
	Service        bool     `json:"service,omitempty"`
	ServiceName    string   `json:"serviceName,omitempty"`
	ServiceSummary string   `json:"serviceSummary,omitempty"`
	ServiceOps     []string `json:"serviceOps,omitempty"`
	ReplaceService string   `json:"replaceService,omitempty"`
	// PreferFile puts the service caller question's focus on this file alone,
	// and ServiceWarning is the sentence about a service that holds powers.
	PreferFile     bool   `json:"preferFile,omitempty"`
	ServiceWarning string `json:"serviceWarning,omitempty"`
	// AIRead is the person's AI read of an HTML file from elsewhere, on its
	// install question: advice that grants and refuses nothing.
	AIRead *htmlfileapps.AIRead `json:"aiRead,omitempty"`
}

// Waiting kinds: the preview's eight, and a removal sync holds (08-sync.md 8.34).
const (
	WaitingConflict           = "conflict"
	WaitingProgramRequest     = "programRequest"
	WaitingSyncKeyRefused     = "syncKeyRefused"
	WaitingFolderMissing      = "folderMissing"
	WaitingServiceFailed      = "serviceFailed"
	WaitingProgramFileMissing = "programFileMissing"
	WaitingFileTooBig         = "fileTooBig"
	WaitingRemovalHeld        = "removalHeld"
	WaitingTeamToSetUp        = "teamToSetUp"
	WaitingFileNotText        = "fileNotText"
	WaitingNameClash          = "nameClash"
)

// Settings panes a waiting item belongs to.
const (
	PaneGeneral  = "general"
	PaneFolders  = "folders"
	PaneApps     = "apps"
	PaneAI       = "ai"
	PanePrograms = "programs"
	PaneSync     = "sync"
	PaneYourName = "yourName"
	PaneUpdates  = "updates"
	PaneAdvanced = "advanced"
)

type WaitingItem struct {
	ID        string  `json:"id"`
	Kind      string  `json:"kind"`
	Pane      string  `json:"pane"`
	EarnsDot  bool    `json:"earnsDot"`
	Seen      bool    `json:"seen"`
	Title     string  `json:"title"`
	Detail    string  `json:"detail"`
	SubjectID *string `json:"subjectID"`
}

type Counts struct {
	Total  int            `json:"total"`
	ByPane map[string]int `json:"byPane"`
	Dot    bool           `json:"dot"`
}

type SyncState struct {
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
	KeyStore       string     `json:"keyStore"`
	// EverOn is true when sync has been on at some point on this computer:
	// sync.json has an account, an account row or a session row. Show sync log
	// appears with it.
	EverOn bool `json:"everOn"`
}

type UpdateState struct {
	Current   string     `json:"current"`
	Ready     *string    `json:"ready"`
	CheckedAt *time.Time `json:"checkedAt"`
	Automatic bool       `json:"automatic"`
	Finishing bool       `json:"finishing"`
	// Checking is true while a check runs (Windows and Linux; the Mac app reads Sparkle).
	Checking bool `json:"checking"`
	// DownloadURL is set when a newer version exists that this build cannot
	// install itself: the update row opens it.
	DownloadURL string `json:"downloadURL"`
	// Downloading is the newer version being downloaded now, or empty.
	Downloading string `json:"downloading"`
	// LastCheck is how the last finished check ended; nil before the first.
	LastCheck *UpdateCheck `json:"lastCheck"`
}

// UpdateCheck is one finished update check: when, and what it found.
type UpdateCheck struct {
	At     time.Time `json:"at"`
	Result string    `json:"result"`
}

// Update check results.
const (
	UpdateLatest = "latest"
	UpdateFound  = "found"
	UpdateFailed = "failed"
)

// Appearances.
const (
	AppearanceSystem = "system"
	AppearanceLight  = "light"
	AppearanceDark   = "dark"
)

type Preferences struct {
	OpenAtLogin       bool   `json:"openAtLogin"`
	OpenAtLoginChosen bool   `json:"openAtLoginChosen"`
	AIEditing         bool   `json:"aiEditing"`
	Appearance        string `json:"appearance"`
	YourName          string `json:"yourName"`
	UseName           bool   `json:"useName"`
	// AIEditTool is the engine AI editing uses when a request names none: "claude",
	// "codex", or a custom command's name.
	AIEditTool  string       `json:"aiEditTool"`
	AIEditTools []AIEditTool `json:"aiEditTools"`
	// HTMLFileApps shows "Install as app" in document menus. Off only hides the
	// item; installed apps keep opening.
	HTMLFileApps bool `json:"htmlFileApps"`
	// OfflineCopies is whether Hyperclay Desktop keeps offline copies of the files documents
	// load; OfflinePolicy is what those copies keep.
	OfflineCopies bool          `json:"offlineCopies"`
	OfflinePolicy OfflinePolicy `json:"offlinePolicy"`
	// AgentSessions lets HTML files send to agent sessions from their own Cmd+J
	// bar.
	AgentSessions bool `json:"agentSessions"`
	// AIReadApps runs the person's Claude Code over an HTML file app from
	// elsewhere while its install question is open. Off by default.
	AIReadApps bool `json:"aiReadApps,omitempty"`
	// DangerApps is the danger switch: every installed app from somewhere else
	// counts as yours when Hyperclay Desktop decides what it may do.
	DangerApps bool `json:"dangerApps"`
}

// LinkedFile is one HTML file linked to an agent session, for Settings.
type LinkedFile struct {
	ID           string `json:"id"`
	Path         string `json:"path"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	ProgramLabel string `json:"programLabel"`
	SessionLabel string `json:"sessionLabel"`
	CreatedAt    string `json:"createdAt"`
}

// OfflinePolicy is what offline copies keep while they are on.
type OfflinePolicy struct {
	Mode    string `json:"mode"`    // OfflineModeDefault or OfflineModeFull
	Space   string `json:"space"`   // Default's space: OfflineSpace500, OfflineSpace2, OfflineSpace10
	Limited bool   `json:"limited"` // Fully offline: the switches and LimitMB apply
	Images  bool   `json:"images"`
	Video   bool   `json:"video"`
	Audio   bool   `json:"audio"`
	LimitMB int    `json:"limitMB"` // Fully offline with limits: 0 unlimited, else >= 50
}

// Offline copies modes, the values prefs.set takes for offlinePolicy's mode.
const (
	OfflineModeDefault = "default"
	OfflineModeFull    = "full"
)

// Offline copies space choices, the values prefs.set takes for offlinePolicy's space.
const (
	OfflineSpace500 = "500mb"
	OfflineSpace2   = "2gb"
	OfflineSpace10  = "10gb"
)

// OfflineState is what the offline copies take on disk now. Available is false when
// Hyperclay Desktop could not open its cache folder.
type OfflineState struct {
	Available bool  `json:"available"`
	Bytes     int64 `json:"bytes"`
	Files     int   `json:"files"`
}

// Move is the offer, and later the progress, of moving from Hyperclay Local.
// Nil means there is nothing to move.
type Move struct {
	State   string       `json:"state"`
	Folders []MoveFolder `json:"folders"`
	// LocalRunning is true while Hyperclay Local is open: nothing moves until it quits.
	LocalRunning bool `json:"localRunning"`
	// NeedsKey is true when a folder offered syncs and this app has no working sync key.
	NeedsKey bool `json:"needsKey"`
}

// Move states.
const (
	MoveOffered = "offered"
	MoveRunning = "running"
	MoveDone    = "done"
)

type MoveFolder struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Port    int    `json:"port"`
	Address string `json:"address"`
	// Synced is true when Hyperclay Local syncs the folder.
	Synced bool `json:"synced"`
	// Skip is why the last move left the folder with Hyperclay Local, or empty.
	Skip string `json:"skip,omitempty"`
}

// SyncKeyUnreadable is the detail of a syncKeyRefused item raised because the
// saved key cannot be read, not because the server refused it.
const SyncKeyUnreadable = "unreadable"

// AIEditTool is one choice in the AI editing tool picker.
type AIEditTool struct {
	ID     string `json:"id"`
	Custom bool   `json:"custom"`
	Found  bool   `json:"found"`
	// ScriptOnly is a Windows install Hyperclay Desktop found only as a .cmd or .bat
	// script, which it will not run: the tool is set up, so a page may send.
	ScriptOnly   bool     `json:"-"`
	Model        string   `json:"model"`
	DefaultModel string   `json:"defaultModel"`
	Models       []string `json:"models"`
	// Effort is the reasoning effort chosen for the tool, "" for Hyperclay Desktop's
	// default; Efforts is empty for a tool with no effort setting.
	Effort        string              `json:"effort"`
	DefaultEffort string              `json:"defaultEffort"`
	Efforts       []string            `json:"efforts"`
	ModelEfforts  map[string][]string `json:"modelEfforts,omitempty"`
	Command       string              `json:"command"`
}

// FileTypes is what Hyperclay Desktop knows about the system's file types. Managed is
// false where the host does not own them (the Mac app reads and sets its own).
type FileTypes struct {
	Managed bool `json:"managed"`
	// Default is "htmlclay" when Hyperclay Desktop opens .hyperclay files, "other" when
	// another app does, and "unknown" when the system cannot say.
	Default string `json:"default"`
	// HTMLOpenWith is Hyperclay Desktop being offered in Open With for .html files.
	HTMLOpenWith bool `json:"htmlOpenWith"`
	// Stopped is true after Stop opening .hyperclay files.
	Stopped bool `json:"stopped"`
}

// FileTypes.Default values.
const (
	DefaultAppHTMLClay = "htmlclay"
	DefaultAppOther    = "other"
	DefaultAppUnknown  = "unknown"
)
