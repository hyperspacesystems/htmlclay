# Changelog

Releases before 1.9.0 are recorded in the ecosystem changelog at
[changelog.hyperclay.com](https://changelog.hyperclay.com).

## [2.6.0] - 2027-01-02

### Added
- "Download as one HTML file…" in a recent file's menu, above "Export as zip…", opens your browser to download one HTML file with the photos, fonts, style sheets, and scripts the page shows. It works without internet for everything on your computer.

### Changed
- Scripts inside an HTML file no longer count as loading from other websites. Hyperclay Desktop reads the code in the file, asks once before new scripts from somebody else run, and shows that code in "Show what changed".
- Hyperclay Desktop opens a downloaded HTML file with its own ClayJS instead of the one in the file. Saving writes https://clayjs.com/v1/ back, so the file needs Hyperclay Desktop or internet again. "Download as one HTML file…" makes a file that works without internet anywhere.
- When you allow an HTML file from somebody else, photos, style sheets and scripts in its folder appear in the open tab as soon as you answer. You no longer need to reload the page or answer a second question about that folder.
- On a Mac, the question asking whether to allow an HTML file comes to the front by itself when the page waits for files in its folder. If you close the question without an answer, it stays in the background until you open the file again.

## [2.5.0] - 2027-01-01

HTML Clay is now called Hyperclay Desktop. The app updates itself, restarts once more under the new name, and keeps your files, settings, folders and permissions.

### Added
- HTML files in browser tabs or app windows can run programs on your computer: call `clay.use("full-access")`, then `run()`. Hyperclay Desktop shows the exact command the first time. Your answer covers that file or its folder.
- With permission to run any command, an HTML file in a browser tab can also read and change files on your computer, as app windows already could.
- When a disk or server inside a synced folder is not connected, the folder says so in the Hyperclay Desktop dashboard and in Sync settings on a Mac. Its files stay on hyperclay.com.
- When a reconnected disk is missing files, Hyperclay Desktop asks in Needs you on the dashboard whether to "Restore here" or "Delete everywhere". Nothing is deleted or downloaded until you answer.
- You can serve a folder inside a trusted folder to give it a web address of its own on your computer. The files around it stay in the trusted folder.
- Connect Hyperclay Desktop to your own Hyperclay server: type its address in Connect, or run `hyperclay sync connect <username> --server <address>`.

### Changed
- Apps you make or download now end in `.hyperclay`. Existing `.htmlclay` files still open, save, sync and keep their history the same way, so you do not need to rename anything.
- The terminal command is now `hyperclay`. The old `htmlclay` command still works.
- If you use two computers, update both. Until you update the second one, a synced folder with a `.hyperclay` file stops syncing there and says "Update Hyperclay Desktop to sync this folder." Nothing is changed or deleted, and sync resumes after updating.
- On Windows, saved commands and shortcuts with the full path to `htmlclay.exe` now need `%LOCALAPPDATA%\Programs\Hyperclay Desktop\hyperclay.exe`. Running `htmlclay` alone still works when the program folder is in `PATH`.
- Leaving the dashboard open no longer keeps your processor busy. On a Mac with 100,000 files, Hyperclay Desktop dropped from 96% of one processor core to 0.34%, measured over ten minutes.
- Changes another program makes to an HTML file appear in the open file and in the Hyperclay Desktop dashboard after about 1.3 seconds, even in very large folders.
- Hyperclay Desktop does less work at startup by reading only new or changed HTML files. With 10,000 HTML files on a Mac, that step dropped from 3.7 seconds of processor time to 0.06 seconds.
- On Windows, you can rename, move or delete a folder, or any folder above it, while Hyperclay Desktop serves it.
- Hyperclay Desktop pauses a served folder while it is moved away, and serves it again when it is back.
- An HTML file stored only online in OneDrive or iCloud appears in the Hyperclay Desktop dashboard without a download.
- Hyperclay Desktop no longer installs new background services. Installed ones keep working for now, and a later version removes them. An HTML file can run a program itself instead.
- On Linux, Hyperclay Desktop uses at most a quarter of the folder watches the system allows, so your other programs keep theirs.

### Fixed
- When you delete a file on hyperclay.com and add it again, the copy on your computer stays in place instead of going to the trash.
- HTML files with capital letters in their ending, such as `NOTES.HTML`, now save changes instead of refusing each save.
- When a disk or server in a synced folder disconnects, Hyperclay Desktop no longer deletes its HTML files on hyperclay.com, and another disk in the same place no longer replaces them.
- Deleting a folder on your computer no longer deletes it on hyperclay.com when a teammate has renamed or moved it there, or is adding an HTML file to it.
- One HTML file that cannot be read no longer stops Hyperclay Desktop from syncing the rest of the folder.
- One file that cannot be read no longer makes the whole list in the Hyperclay Desktop dashboard fail.
- When another program moves an HTML file aside during a save, no content is lost.
- When another program empties an HTML file and refills it a few seconds later, Hyperclay Desktop no longer sets off the warning about lost data.
- When an update cannot restart Hyperclay Desktop, it accepts saves again after 75 seconds instead of refusing every save until you reopen it.
- Quitting Hyperclay Desktop with the dashboard open no longer takes three seconds longer.
- The number of HTML files shown for a served folder no longer counts files in folders that Hyperclay Desktop ignores, such as `node_modules`, and no longer stops at 20,000.
- A synced folder that you remove from Hyperclay Desktop can be set up again.

## [2.4.0] - 2026-12-25

### Added
- Pages made with Claude now keep what people add inside the HTML file itself, with no changes to the page. Open the file in a folder or by itself, and HTML Clay saves what people add back into it without needing an internet connection.
- When Claude Code or another program writes a page made with Claude again, HTML Clay puts what people added into the new file about one second later, or the next time the app sees a file written while closed.
- Pages synced with Hyperclay keep what people added on this computer, on other computers, and on the web. When both sides change the page itself and HTML Clay asks which page to keep, what people added on both sides stays.
- What people add creates at most one version an hour in version history, and taking something out always saves a version from right before. Putting back an older version changes the page and keeps what people added until today.

### Fixed
- "New list", "New table" and the other New items in an app's menu now make a new, empty copy beside the HTML file and open it, also when the file is in a folder HTML Clay serves. Before, the browser downloaded the copy instead.
- Downloaded pages in HTML Clay folders no longer stay without scripts after "Allow for this HTML file" or show "Could not verify this page". HTML Clay asks in the browser and dashboard, reopens after Allow, and applies your answer to the named folder.
- When a whole list or section is added to an HTML file or deleted from it, version history names that list or section instead of an item inside a different one.
- When syncing a folder stopped after an error, Settings says the folder is paused instead of "Up to date".

### Changed
- Bundles ClayJS 1.36.0, up from 1.34.0. A page made with Claude that asks Claude questions works once it runs as an installed app, with the AI chosen in Settings under AI Editing.
- HTML Clay tells hyperclay.com its name and version when it syncs a folder, so the server can tell it apart from the older Hyperclay Local.

## [2.3.4] - 2026-12-20

### Added
- HTML Clay turns on ordered rooms and editing presence (`ordered-room` and `presence-editing`) for Sheets opened inside served folders, so two tabs or collaborators editing the same Sheet merge edits live instead of overwriting the whole HTML file. Room saves recalculate formulas so array and formula results are written into the file, and the shared data worker forwards room events to open tabs immediately.

### Fixed
- Served folder metadata (`/_/meta`) includes `blockeditorState.principal: "device"` and `generation`, so closed-tab recovery journals and browser recovery copies work for Block editor pages in served folders.
- Restoring a version of a loose Block editor HTML file broadcasts the restored page on the live sync lane so open tabs update without locking, and both kept versions and restored files strip internal Block editor page tags before writing.

## [2.3.3] - 2026-12-19

### Added
- When an HTML file open in a browser tab changes on disk (for example, an agent, git or another editor writes to it), HTML Clay merges the change into the open Block editor page instead of interrupting you. The tab keeps your unsaved typing.
- If an outside change replaces words you typed but had not saved, HTML Clay keeps your typing as a labeled version in the file's version history so you can restore it.

### Changed
- When no tab has a page open, HTML Clay folds the page's long editing history into one so the page opens faster next time.
- Bundles ClayJS 1.34.0 in the desktop service, up from 1.27.0.

## [2.3.2] - 2026-12-19

### Added
- The data API reads and writes a Block editor page as blocks: `GET /_/api/<file>?page` returns `{ blocks, revision }`, and `POST /_/api/<file>` with `{ page: { blocks } }` writes the whole page while it is open and answers `{ page: { blocks, revision } }`.
- In served folders, the data API answers Sheet queries (`shape`, `sheet`, `range` and `render`) to list tabs or read a tab and cell range instead of returning the whole HTML file's data.
- Open tabs of a Sheet can share cell cursors and selections on loose HTML files and in served folders (`grid-awareness-v1`).

### Changed
- Bundles ClayJS 1.33.0, with fixes to the comment moderation dropdown and comment spacing.
- Folder sync uploads attachments larger than 8 MiB in raw parts when the server offers raw uploads, and falls back to base64 when it does not. Attachment uploads check the server's size limit instead of a fixed 10 MB cap.

### Fixed
- Open tabs in a served folder keep their live sync connection (`/_/sync`) open past 60 seconds instead of dropping every 75 seconds and reconnecting.
- When a served folder's live sync worker reconnects, tabs that missed nothing no longer refetch their whole HTML file.

## [2.3.1] - 2026-12-11

### Added
- **Install an app…** on the dashboard's Apps page works on the Mac. HTML Clay shows its own file chooser, and the page never names the file.

### Changed
- On the Mac, opening HTML Clay after the welcome screen is done opens the dashboard.
- On the Mac, the restart that installs an update no longer shows the welcome screen.
- The Mac menu bar panel no longer shows New app or the installed apps. They are on the dashboard's Apps page.

### Fixed
- On the Mac, clicking the menu bar icon to close the panel no longer opens it again.

## [2.3.0] - 2026-12-11

### Added
- **Allow HTML file apps** in Settings, Apps turns every installed app on or off. While it is off, installed apps do not open, and opening one says how to turn apps back on.
- **Treat apps from somewhere else as yours** in Settings, Apps lets every HTML file app from elsewhere run like one you made, with no questions or network limit, until you turn it off. A banner shows while it is on.
- **Read apps from elsewhere with AI** in Settings, Apps is off by default. When on, installing an app from elsewhere sends its code and page structure, never its text, saved data or images, to your AI tool, and shows the advice beside the install question. The advice never allows or blocks anything.
- `htmlclay service install <file>` asks the running HTML Clay to install an HTML file as a background service, with the same question **Install as service…** asks.

### Changed
- Every Recent list (the Mac menu and panel, the Windows and Linux tray, and the dashboard) opens an installed HTML file app as the app, the same way a double-click in the file manager does.
- Recent rows for an installed app show the app's name, and long names and paths wrap.
- When an app cannot open, HTML Clay says why instead of opening the file in the browser.
- Opening an app that is already open brings its window forward and moves it to the top of Recent.
- On the Mac, updating turns **Allow HTML file apps** back on once if it was off.

### Fixed
- Installed apps that have saved open from the dashboard Recent list.
- Pages in a trusted folder keep their commands and background services.
- Shortcuts to installed apps and app windows behave correctly in more cases on Mac, Windows and Linux.

## [2.2.1] - 2026-12-10

### Changed
- Bundles ClayJS 1.32.0, so pages can call background services with `clay.use("service:<name>")`, link to agent sessions with `clay.use("agent")`, and offer **Install as service…** in the ClayJS menu.

## [2.2.0] - 2026-12-09

### Added
- **Background services**: install an HTML file as a background service with no window or app icon, and let the HTML files you allow call its operations through ClayJS's `clay.use("service:<name>")`. Settings > Apps lists each service, the pages allowed to call it, and its activity.
- **Agent sessions**: link an HTML file to a Claude Code or Antigravity session so the page can notify that session, and send ⌘J edit requests straight to a live session.

### Changed
- Service permission questions use clearer wording on Mac and Windows, and the question dialog fits inside the window.
- Bundles the updated dashboard.

### Fixed
- Removing a page's permission to call a service now records a "Removed permission for …" activity line.
- On Windows, the trust dialog buttons stay on screen.


## [2.1.0] - 2026-12-07

### Added
- **Redesigned Version history**: loose HTML files under **Recent** now open the same timeline screen as workspaces, with retention period groups (**Last 48 hours**, **Past 2 weeks**, **Past 3 months**, **Past year**, and **Older**), a jump bar, **Pinned** and source filters, side-by-side and unified **Compare** diffs against the current HTML file, **Pin / Unpin**, and **Save a copy**.
- **One-line change summaries**: each saved version records a plain summary of what changed from the previous version (such as added rows, checked boxes, or edited text), computed locally without AI.
- **Years of history in a fraction of the space**: older unpinned versions are stored as standard `zstd` keyframes and raw-dictionary delta frames (`<stamp>.key.html.zst` and `<id>.from-<stamp>.zst`) that you can recover with the stock `zstd` CLI even without HTML Clay, while the newest version and every pinned or kept copy keep a plain `.html` copy on disk.

### Changed
- **Tiered retention schedule**: instead of keeping every save for 60 days and then dropping them, HTML Clay now keeps every version from the last 48 hours, the newest per hour for 14 days, per day for 90 days, per ISO week for 1 year, and per month forever (evaluated in UTC, shown in local time), alongside the newest 20 versions, every pinned version, and every **Before restore** safety copy.

## [2.0.3] - 2026-12-07

### Added
- **Installed HTML file apps**: open any HTML file and choose **Install as app…** in its menu, or choose **Install an app…** in the HTML Clay menu or **Settings › Apps**. The app opens in its own window, saves back into the same HTML file, syncs live with open tabs and Hyperclay, and adds an app launcher on Mac, a Start Menu shortcut on Windows, or an applications menu entry on Linux. Double clicking the HTML file opens its installed app, and **Uninstall…** (or moving a Mac app to the Trash) removes the app and its permissions while leaving your HTML file and version history untouched.
- **App permissions**: installed HTML file apps can ask for notifications, clipboard access, global keyboard shortcuts, a menu bar or tray item that keeps running when closed, staying on top of other windows, **Ask AI**, picked files and folders, or **full access** to run commands and change files. **Settings › Apps** shows what is **Running now** with a **Stop** button, along with each app's permissions, kept folders and files, clipboard read counts, recent activity, and controls to rename the app or locate a moved file.
- **New app**: describe an HTML file app in one sentence in the HTML Clay panel (on Mac and Windows) or **Settings › Apps** to have your AI Editing tool write a new `.htmlclay` file, pin outside scripts, and offer to install it.
- **Limits for apps from elsewhere**: apps you did not make on this computer can reach only the websites named in their code, ask whether the file is yours when blocked from reaching a local service, require typing `I UNDERSTAND` for full access, and pause full access, kept folders and clipboard reads after code changes until you review what changed. Full access requires outside scripts to be pinned with a hash or copied into the file, which HTML Clay offers to do for your own HTML files.
- **Shared folder protection**: folders shared through Dropbox, iCloud Drive, Google Drive, OneDrive, Box, Hyperclay teams or a git remote get an **Ask before new code from … runs** switch in **Settings › Folders** and **Settings › Apps**, so apps there ask before running code that changed on another computer.
- **Works offline**: **Settings › Advanced** keeps local copies of the online scripts, stylesheets, fonts, data and images your HTML files load (and ahead of time for trusted and served folders, except images) so pages still work offline without changing your saved HTML files. **Default** keeps up to 500 MB, 2 GB or 10 GB and clears copies unused for 180 days; **Fully offline** also copies video, audio and images ahead of time, with optional media and space limits. Services on your own computer and local network are never cached.
- **File actions and commands in browser tabs**: any page HTML Clay serves can show a file in Finder or your file manager, open a folder, or open a PDF, image, audio, video or office file in its default app without a prompt. A page open in a browser tab outside a shared folder can also ask once to run commands on your computer, managed under **Pages that can run commands** in **Settings › Apps**.
- On macOS 14 and 15 when Safari is your default browser, HTML Clay opens the Dashboard and your HTML files in its own window so `.localhost` addresses open without switching browsers.
- On Mac, the Welcome window adds an **Open an .htmlclay file** button beside **Open Dashboard**.

### Changed
- Installed HTML file apps replace **Programs** and folder AI tools on Mac, Windows and Linux. Existing script files in your programs folder and old settings stay untouched, and a notice on the Dashboard explains the move.
- Installed apps and loose HTML files opened outside a trusted folder now get readable word addresses on `.localhost` so each keeps a stable browser origin of its own.
- The Dashboard template shelf now offers **Blank**, **Block editor**, **Journal**, **Kanban** and **Freelance Rate Calculator**.
- Code change checks now count SapJS binding and mount attributes as code, without resetting trust for HTML files that do not use them.
- HTML Clay closes localhost connections from other user accounts on the same computer on Mac, Windows and Linux.
- Files uploaded by a downloaded HTML file keep its download mark, and **Ask AI** folder reads skip hidden files and folders whose names start with a dot.

### Fixed
- Choosing **Trust this folder** in a folder read prompt keeps the read permission it just granted when the folder starts serving, so the waiting request succeeds instead of failing with `404`.
- Opening and saving HTML files inside the Dashboard works in Safari instead of showing Forbidden or refusing saves.
- Editing an open HTML file outside HTML Clay no longer hangs requests for that file.
- A browser tab left at an HTML file's old name keeps saving and receiving live updates after the file is renamed more than once.
- On Mac, opening the gear menu in the menu bar panel while another app is active keeps the menu open instead of closing it right away.
- On Mac, a refused download in an HTML Clay window cancels with a message instead of saving an error response as a file.
- On Windows, reading a folder's git history closes loose git objects right away so `git gc` can remove them while HTML Clay runs, and **Show in File Explorer** selects files whose path contains spaces.

## [2.0.1] - 2026-11-25

### Added
- Pressing Set Up on a page HTML Clay does not trust yet brings the question window to the front and asks about the file first, naming the program that comes next. Allowing the file goes straight on to the program question, which is skipped when the program is already allowed.
- While a question is open, the setup bar says it is waiting and its button reads "Show question window", which raises the window again.

### Fixed
- On Mac, Quit in the menu bar responds to clicks.
- On Mac, opening Settings or a program question closes the welcome window.

## [2.0.0] - 2026-11-25

HTML Clay 2.0 is a new app. On a Mac it is a native app, and on Windows and Linux it keeps its tray. On every platform it has one Dashboard for your folders and documents, serves whole folders at their own local addresses, can sync folders with Hyperclay, and lets an AI agent on your computer edit any page. It takes over from Hyperclay Local.

### Upgrading from 1.x
- HTML Clay 2.0 needs macOS 14 or later. A Mac on macOS 11 to 13 is not offered 2.0 and stays on 1.16.4.
- If HTML Clay 1.x is still running when 2.0 opens, the Mac app quits it or says why it cannot. On Windows and Linux, a notice asks you to quit the older HTML Clay from the tray and open 2.0 again.
- The first folder you trusted used to open at `htmlclay.localhost`. That address is now the Dashboard, so the folder moves to the next free address (such as `htmlclay1.localhost`), and old links to it are sent to the new address.
- Browser storage that pages kept at `htmlclay.localhost`, such as `localStorage` and service workers, is cleared once. Cookies and everything saved in your files stay.
- When Hyperclay Local is set up on the computer, HTML Clay offers to move its folders in. The programs and document permissions you allowed in Hyperclay Local come along, and a folder that cannot move yet stays with Hyperclay Local and says why.

### Added
- **The Mac app**: a native app with a menu bar panel, a Welcome window and macOS Settings. On Windows and Linux the same menu sits in the tray, and Settings opens in the browser.
- **Dashboard**: one sidebar lists every folder and its files, with a filter and your recent documents. **New** makes a document from a template in one click, and the pencil renames it in place.
- **Served folders**: any folder can be served at its own `.localhost` address, with **Open in Dashboard**, **Open in Finder** (or **Open in File Explorer**) and a **Trusted** switch for each folder.
- **Sync with Hyperclay**: connect a Hyperclay account with a sync key to back up folders, give each file a web address, and edit together live. When both sides changed a file, you choose **Keep mine**, **Keep theirs** or **Keep both**.
- **AI Editing** settings: pick Claude Code, Codex, Gemini (`agy`) or your own command, with a model and an effort level. Select something on a page and press `⌘J` (`Ctrl+J` on Windows and Linux) to ask for a change.
- Built-in programs for file search, image conversion and folder watching. Each is off until you switch it on, and each comes with an example document.
- A new install starts on login, updates automatically, and has a `~/htmlclay/playground` folder with a welcome page and three starter documents.
- Programs on your computer, such as the `clay-agent` command-line tool, can list, read, save and restore documents with an agent token that only your user account can read.
- A page with a live room, such as a sheet, can store the edits it could not save in the document's private history folder, so the edits outlive the window that made them.
- A new optional `data-program-file` attribute on a helper declaration names the program's file when it differs from the name the document uses.
- **Recovered changes…** in the HTML Clay menu opens a page listing the copies HTML Clay kept before a change made outside a page removed data or before you restored an earlier version, with each one's date and size. It shows in the menu only when there is something to recover. Each one can be shown in Finder (or the file manager) or deleted, one at a time or all recovered changes of a document at once.
- **New blank document** in a page's menu makes a copy of the document with its data emptied, beside it as `<name>-new.html`, and opens it. The page must name its starting values (a `clay-new-document` tag) and use a ClayJS that offers the item. A blank copy of a downloaded document is treated as a download too.
- Pages using ClayJS `plugins=ai` can ask your AI agent (Claude Code, Codex, or Antigravity) to read a folder you choose and answer questions about its code and git history. HTML Clay runs a read-only self-test once for each agent version before letting it answer, and **Ask again** in Settings clears **Don't allow**.
- Pages can carry small JavaScript programs in `<script type="text/x-clay-program">` tags that HTML Clay runs in a separate worker process with memory and time limits. Depending on its `can` attribute and the document's trust, a program can read files and git history in a folder you choose, edit and create files there, or reach public web addresses.
- `htmlclay trust <file>`, `htmlclay untrust <file>`, `htmlclay developer-mode [on|off]`, and `htmlclay programs [enable|disable]` manage document trust, developer mode, and your programs folder from the command line.

### Changed
- On Windows and Linux, turning off automatic updates (`updates: off`) now stops only automatic checks. Check now still checks for and downloads an update.
- Document trust now follows a file's code and where it came from rather than its folder alone. Files you made and signed ecosystem apps run without warnings, while downloaded files, files with no origin record, and files whose signature does not match their code get their own browser origin and ask once per document until their code changes.
- Attaching sibling `@file` context in AI editing now requires a document you made or trusted.

## [1.16.4] - 2026-11-14

### Added
- The **Kept Copies** page lists the copies HTML Clay kept when an outside change removed data from a document, with actions to show a copy in Finder or delete one copy or all copies for a document. **Delete All** removes only the copies listed on the confirmation page.

### Changed
- The bundled ClayJS runtime is now 1.26.0.

## [1.16.3] - 2026-11-14

### Added
- Host metadata announces `data-guard-v2`: the data loss guard now tracks typed values and canonical sheet grids across saves and opens, and offers **Put it back** when data is lost.
- The data API reads canonical sheet grids, and sheet patches can delete a tab with `{ sheet, delete: true }`.

### Changed
- A program writing through the data API with a matching `If-Match` header can remove data without raising a loss notice unless 90 percent or more of the values are removed.
- A program write through the data API that would remove data without `If-Match` is refused with `428` (`read-required`) and the current `etag`.
- Silent data removal from an outside edit keeps a pinned copy of the replaced version, and a program write answers `503` when that copy cannot be kept.
- The bundled ClayJS runtime is now 1.25.0.

### Fixed
- Rows cloned by the data API from a hidden `cms-template` seed element are now visible.

## [1.16.2] - 2026-11-12

Nothing changed in the app in this release.

## [1.16.1] - 2026-11-11

### Added
- HTML Clay checks saves, data API writes and outside edits for data loss, announces `data-guard-v1` in `/_/meta`, and shows a notice bar inside `<body>` that survives restarts. The notice offers **Restore** when restoring is possible, and **Restore** and **Revert** keep a copy of what they replace, recheck that the folder is trusted, warn about new items added after the loss that restoring would remove, and send the result to every open tab.
- The data API supports `[*]` rules to match all elements for a selector.

### Changed
- Saves strip the `sitevisibility` attribute from `<html>`.
- The bundled ClayJS runtime is now 1.24.0.

### Fixed
- Hidden tabs receive live sync updates immediately rather than waiting to be shown, avoiding stale version conflicts on their next save, and silent hidden tabs stay connected for five minutes.
- Relinking a program whose folder was moved or deleted opens the file picker at the nearest existing parent folder instead of failing on macOS.

## [1.16.0] - 2026-11-08

### Changed
- The bundled ClayJS runtime is now 1.23.0.

## [1.15.1] - 2026-11-03

### Fixed
- Offline copy exports strip `no-copy` sections.
- Configured local programs are restored after HTML Clay restarts for an update.

## [1.15.0] - 2026-11-01

### Added
- Setting up a document's program uses one native dialog that shows the file that would run, suggests a match from programs already set up or from folders where you keep programs (matching `.exe`, `.bat` or `.cmd` extensions regardless of case on Windows), and records the file's identity before opening so a file replaced during approval is refused. It never suggests a file from the document's folder, Downloads, a temporary folder, the internet, a file changed in the last ten minutes, or a shell or script interpreter, and choosing one of those by hand asks for confirmation first.
- Documents with unset programs show a setup bar that starts program setup, which can also be started from a click on the page or from the tray.
- A **Programs** page at `127.0.0.1/programs`, opened from **Manage Programs** in the tray, lets you remove a document's access, relink a program whose file moved, or widen a grant through native dialogs.

### Changed
- Opening a document no longer prompts about its programs. Requests for a program that is not set up wait up to two minutes for setup and then fail with `helper_setup_expired`.
- The program setup dialog has no default button, so pressing Return does not approve a program.
- Program grants for any document apply only inside trusted folders, and removing access is remembered and overrides a grant for any document.
- **Manage Programs**, **Open Documents** and relink items for missing program files replace **Add a Program** and the individual program management dialog in the tray.

### Fixed
- On Windows, the program file picker opens in front of the browser instead of behind it.
- On macOS, clicking **Cancel** in a dialog counts as a refusal rather than an error.

## [1.14.1] - 2026-10-30

### Added
- A page's first request to a declared helper program that nobody has answered now opens the permission dialog and waits, instead of failing until the file is reopened.
- Requests for the same program name share one dialog, and answering a dialog no longer cancels another helper's running request.
- A new optional `data-program-folder` attribute on a helper declaration sets where the program picker opens. A value starting with `~/` opens that folder under your home folder from any document, and other values stay relative to the document.
- The `/_/meta/{token}` endpoint takes `reveal`, `versions-folder` and `export` actions, so a page can ask HTML Clay to show its file in the file manager, open its versions folder, or zip it into Downloads.

### Changed
- A dialog that grants nothing spaces the next page-raised dialog by a minute per document, and Deny stops page-raised dialogs until the page is opened directly again.
- HTML Clay no longer advertises live-data or page-room capability to pages.
- The project is now released under the Competing Service license.

### Fixed
- Assets in a folder that was deleted and recreated under the same name now serve from the new folder instead of answering 404 until the app restarts.
- A page saved with a compacted v1 page tag reopens byte-identical.

## [1.14.0] - 2026-10-27

### Added
- `@--name` rules in the data API read and write a single custom property in the style attribute, with the same value checks as the reference; raw `@style` writes are still refused.
- Host metadata reports the document save limit the host enforces, and that the host keeps version history, as `document.versions`.
- Documents that name a clayjs.com runtime URL are served with those URLs pointing at the bundled ClayJS 1.17.0 runtime at `/_/clayjs/`.
- Saves, data writes, restore, export and Clay-Source reads never write a `/_/clayjs/` URL, and the disk ETag stays the same.
- A document that cannot be projected says why in the `Clay-Runtime-Unavailable` header.
- Host metadata advertises same-browser presence: `page-awareness-v1` and `record-awareness-v1`, with awareness carried over a broadcast channel scoped to the browser. There is no HTTP presence endpoint.
- `GET /_/page-state/{token}`, named in `/_/meta/{token}`, returns the page state stored with the exact bytes on disk, and `page-recovery-v1` tells a client it may retire journaled page work against it.
- `GET /_/page-state/{token}` answers `428` without `If-Match`, `412` for a different ETag, and `404` when no state is stored.
- Saves carry a `clay-page-format` marker and an `X-Clay-Page-Format` capability header, and host metadata advertises `page-format-v1`.

### Changed
- A page save that would write exactly the bytes already on disk is refused with `409 page-nothing-to-write` when the client sends `Page-Write: v1`; nothing is written.
- A save that would lower a document's page format floor is refused with `409 page-format-upgrade-required` before anything is written, and a relay from a host with a lower capability is refused.
- A page's Yjs tag survives save and reopen. Serving puts back only the state stored for the exact bytes on disk, and the disk ETag does not change.
- The bundled runtime keeps an author's own `<title>` in the head.
- Documents that name no runtime URL and hold no local runtime address skip projection and canonicalization, so large saves and serves are not parsed for nothing.

### Fixed
- The shipped Journal 1.0.0 and 1.1.0 documents and the current template open, late-load their libraries, languages and fonts, and save and reopen with every outside request refused; old CDN URLs answer with the exact classic builds.
- Opening a Document, Kanban or blank page for editing works offline: every file the edit boot loads comes from the bundled runtime, and the first edit saves canonical bytes and reopens.
- A stray `</noscript>` or `</template>` inside a template no longer exposes the content that was inside it.

## [1.13.8] - 2026-10-23

### Added
- A document can link `/tailwindcss/<name>.css` to get a stylesheet built from the classes that document uses, with Tailwind v4.1.17, typography, forms in class mode and the ClayJS ephemeral variant.
- The Tailwind compiler ships inside the binary and is unpacked on first use, so stylesheets build with no network and the one-file self-update keeps working on Linux and Windows.
- The stylesheet is built from the page that asked for it, then `<name>.html`, then `<name>.htmlclay`, and only from a registered document or one inside an opened folder. The document itself is never modified.
- Built stylesheets are cached under the config directory by a fingerprint of the compiler and the document's class list. Builds run one at a time per process and finish even if the request that started them drops.
- A build that fails answers an empty `no-store` stylesheet and logs the failure once.
- Paths under `/tailwindcss/` that are not `.css` fall through to the ordinary file handler, so a real `~/tailwindcss/` folder keeps working.

## [1.13.7] - 2026-10-22

### Added
- HTML Clay advertises the page extension, so editors mount a writable Yjs page on this host.

### Changed
- Saving a document that holds a converted page with a hybrid, mixed or missing page capture is refused with the same error codes as hosted Hyperclay, and nothing is written.
- A hybrid page converts only with a valid `source=file` Page-Conversion header and one current `If-Match` stamp.
- Saves and data writes no longer store the editor's `merge="page"` tag. Open tabs keep sharing the page through their tab-hosted room, and a fresh open rebuilds the page from its article.
- A save without the `merge="page"` tag counts as an outside edit, and a stored page document saved with its tag is an ordinary save rather than a first conversion.

## [1.13.6] - 2026-10-17

### Added
- **The data API reads rules that start with `:scope`.** A nested rule such as
  `:scope > section.checklist` now matches the rows directly inside its context, as ClayJS reads it,
  so the Kanban template's data opens in HTML Clay instead of failing with "Invalid selector".

### Fixed
- **An empty attribute reads as `""`, and writing `null` removes it.** The data API matches
  ClayJS again: a present but empty attribute such as Kanban's `data-done=""` used to read as `null`
  and could not be written back.

## [1.13.5] - 2026-10-15

### Added
- **`htmlclay update-now` asks the running copy of HTML Clay to update now.** It answers only the app that is the same install, on macOS it starts a Sparkle check and install, and the app advertises the command with `HCUpdateNowCommand`.

### Changed
- **A running app is never replaced by an update it refused, after a rollback, or by an older version.** An install interrupted halfway leaves the next run able to finish the swap.

## [1.13.4] - 2026-10-15

### Added
- **HTML Clay updates itself on Windows and Linux.** A background check verifies a signed update feed, downloads and stages the new version, and the tray row becomes Restart to Update.
- **On macOS, HTML Clay updates itself through Sparkle.** The tray offers Restart to Update once the update is ready, and falls back to the download link when Sparkle is missing or cannot update this copy.
- **An update restart keeps saves and open tabs.** Every open document comes back at the address it had, with its save token and grants, and a write that arrives during the restart is answered with a retry.
- **An update that fails to start puts the previous version back.** That version is skipped from then on, and the open sessions move back with it.

## [1.13.3] - 2026-10-14

### Changed
- **Folder addresses are htmlclay, htmlclay1, htmlclay2, and the default port is 1212.** The 1.13.1
  addresses, such as `notes-3f2a.localhost:24190`, become `htmlclay.localhost:1212`,
  `htmlclay1.localhost:1212` and so on, in the order folders are first served. The move happens once, on
  the first launch of this version; bookmarks to the 1.13.1 addresses stop working and page data stored in
  the browser under them starts over.
- **If every default port is taken, HTML Clay picks a random free port** between 10000 and 32767 and keeps it,
  instead of quitting. The defaults are 1212, 4545, 9797, 3434 and 1111.

## [1.13.2] - 2026-10-12

### Added
- **A program that is not a browser reaches a folder's data API at `127.0.0.1:<port>` without knowing the folder's hostname.** It names the file by the home-relative path the address bar shows, and a path no open folder serves answers `404` with a message saying no folder is open.
- **`htmlclay wire --port` finds the folder when it is given HTML Clay's own port**, instead of asking for the folder's hostname.

## [1.13.1] - 2026-10-12

### Added
- **One port, an address per folder.** HTML Clay serves every folder from one port, 1212 unless it
  is taken, at an address such as `http://htmlclay.localhost:1212/`. The address is chosen once per folder
  and never changes, so bookmarks survive restarts and opening a file again lands on the same page
  data. If another program holds the port at launch, a dialog names it and offers to quit it, move
  HTML Clay to a new port, or quit.

### Changed
- **Old `127.0.0.1:<port>` bookmarks redirect to the new address while their port is free.** Browser
  storage written under an old address does not carry over; the first launch says so once.
- **`htmlclay wire` takes `--origin` for an HTML Clay address**; `--port` is for Hyperclay Local.
- **Links between folders work under the default referrer policy**; a page that sets `no-referrer`
  cannot link to another folder.
- **The format is called a malleable document** in HTML Clay's own copy, with the old name left in addresses, identifiers and history.

### Note
- **Downgrading to 1.13 drops `port`, `siteSlugs` and `retiredSlugs` from `config.json`** on its next
  save (unknown fields are discarded), so the addresses are chosen afresh on the next upgrade.

### Fixed
- **A double-clicked file or a Start on Login launch no longer opens a terminal window on Windows.** `htmlclay wire` still prints in a terminal.
- **PowerShell dialogs, the browser launch and an AI editing agent no longer open console windows of their own on Windows.**
- **Dialogs and prompts come to the front on Windows**, including the error a forwarded open shows and the Trust this folder prompt, which now uses the real button labels.
- **Trust a Folder on Windows opens the modern Explorer-style picker**, a browser navigation to a path outside the folder gets a plain `403` page instead of a read prompt naming the page, and Stop Trusting labels its refusing button Cancel.
- **A save on Windows replaces a file another program has open.**
- **Exporting a file confirms the zip with an ordinary notice**, and says something only when the Downloads folder cannot be opened.

## [1.13.0] - 2026-10-08

### Added
- **Export an open file and its attachments as a zip.** A tray submenu lists every open document; choosing one writes `<name>.zip` to Downloads, holding the document and its `assets-<name>` folder under one folder, and opens Downloads.
- **Uploads live in `~/htmlclay/uploads` and every site serves them at `/_/uploads/`.** A document links its files by host path, so they stay with it when it moves, and a zip export carries them along.
- **A profile name that travels with your files.** Profile in the tray turns on Use My Profile in Files and sets the name a document reports under `document.people.me` in `/_/meta`, and the id it mints survives renames and toggles.
- **The Programs menu lists every open document's helpers with their state**, such as allowed, approval needed, denied for this open, or a program file that has gone missing.

### Changed
- **A bookmark to a remembered port now lands on the folder's current address.** A navigation to a port that no longer serves the folder redirects to where it is served now, and a folder that is no longer trusted keeps its old address on the recovery page.
- **An uploaded file is never served back as a page.** Uploads refuse web-page and script types, an attachment is sent with `nosniff` and an explicit type, and a page type found inside an `assets-` folder is handed over as a download.
- **The uploads library is never served as a page**, its names are keyed per folder so a name learned in one folder says nothing about another's, and a symlinked `~/htmlclay` no longer exposes it.

### Fixed
- **Start on Login works on macOS.** The LaunchAgent is written as plain text, so launchd accepts it and the app starts at login.
- **A file of exactly the advertised 25 MiB is accepted on upload**, and an upload never lands half written: bytes go to a hidden temporary file and are published in one step inside the document's folder.
- **An upload's token stays out of the access log.**
- **Configure an Open File picks the registration whose name matches** when several share the chosen program.

## [1.12.0] - 2026-10-04

### Added
- **AI editing names the agent it runs and falls back when the default program is missing.** The
  first status names Claude Code, Fable or Codex, and requests that name no agent use the other
  built in program if the built in default is unavailable; explicit agents never fall back.
- **A served document names the version it was served from** in a `documentetag` attribute on `<html>`, so a tab can tell the version it opened from the one on disk now. The attribute is response metadata and is never written to the file.

## [1.11.0] - 2026-10-03

### Added
- **A write can carry its own rules.** Sending JSON to a document's page address with a `data` parameter writes through those rules instead of the document's `api` rules tag, and sending `data` twice is refused with a message asking for one.
- **`/_/meta` announces `data-read` and `data-write`**, so a caller can see the JSON API is available before trying it.

## [1.10.1] - 2026-10-01

### Added
- **AI editing is built in.** Select text in any HTML file that loads ClayJS, press ⌘J, and say
  what you want: HTML Clay runs Claude Code, Fable or Codex on your computer with no tools, and the
  rewrite appears in place until you keep or revert it. It is on by default, needs no declaration
  or approval prompt, and never takes the document's handler slot. Turn it off with **AI Editing**
  in the tray. A request needs the document's `Save-Token`, one runs per document at a time, and
  `@name.ext` context stays inside the document's folder. agy is refused, because it can read files
  without asking.
- **AI editing keeps `@file` context to ordinary files in the document's folder**, refusing dotfiles, dot folders and HTML Clay's own state, by name and after symlinks.
- **An AI editing reply stops at 4 MiB.**

## [1.10.0] - 2026-09-28

### Added
- **`POST /_/api/<file>` writes JSON into a document.** The body is applied through the page's
  own `api` rules tag, the same map `GET /_/api` reads with, and only content is written: text as
  text, and attributes that cannot run script. Only the changed elements are rewritten, so every
  other byte of the file stays as it was. The write is versioned and reaches open tabs like a save.
  A local program needs nothing extra, and a browser page must send the file's `Save-Token`.
- **The data API sends an `ETag`**, and a write carrying `If-Match` is refused with `412` when
  the file changed since it was read.
- **Trusted folders stay trusted across a macOS reboot.** Folders are pinned by volume and inode rather than by the device number macOS renumbers on mount, and a trusted folder whose folder is gone answers with a page saying it needs approving again.

### Changed
- **The document-programs prompt no longer remembers a refusal.** Deny, Return, Escape, closing it or letting it time out applies to that open only, and the next double click asks again. Refusals stored by earlier versions are dropped. If exactly one program with that name is allowed for any document, a document that refused it now uses it without asking. The prompt shows the program path behind each name and asks which one when several share a name.
- **`no-data` and `editor-ui` regions are invisible to the data API**, on reads as well as writes,
  matching hyper-html-api.
- **A browser page proves it holds the file's `Save-Token` before the data API looks the file up**, and every failure answers the same way, so a page cannot tell a missing file from one it may not write. A write against a read-only rule answers `400`.

### Fixed
- **Data API writes land in documents that start with a byte order mark, and in SVG or MathML markup**, whose camelCase names now pair case-insensitively.

## [1.9.1] - 2026-09-24

### Changed
- **`htmlclay wire` reads the folders Hyperclay Local serves from where that app actually publishes them**, and looks past a remembered folder that does not serve the file, so a file still reaches the app that serves it.

## [1.9.0] - 2026-08-30

This release makes HTML Clay speak the Malleable HTML File protocol: it announces what
it can do, stamps what it stores, and refuses a save that would land on top of someone
else's. It is also the compatibility half of a change in the client libraries, so read
the first entry below before upgrading either side.

### Changed

- **The save token is injected under both names, `savetoken` and `htmlclaytoken`.**
  `savetoken` is the name spec §9 gives it and the only name ClayJS 1.2.0 and
  HyperclayJS 1.38.0 read. 1.8.0 and earlier injected only `htmlclaytoken`, so a
  document served by an older HTML Clay looks editable to a current client and every
  save fails. **Upgrading to 1.9.0 is the fix for every document at once**, and serving
  both names means a document opened in an older client keeps working too.
- **A document's durable identity is written as `documentid`.** `htmlclayid` was a
  product name in a file format that outlives the product. The old spelling is still
  recognised and removed on save, so a document written by an earlier version is not
  left carrying two identities.
- **The 415 on a save that is not a document answers `unsupported-type`.** It was
  `unsupported-media-type`, which is in the spec's registry nowhere; the upload route
  already answered the registered name.
- **The six-tab limit is gone.** It was a browser limit the host documented as
  unfixable; the shared stream under Added and the matching ClayJS client integration are the fix.

### Added

- **One live-sync stream for every tab.** The `/_/sync` stream now carries any
  number of documents and lanes at once, listed as `s=lane:since:document-url`, each
  resuming from its own position, and the host serves a small worker at
  `/_/sync/worker.js` through which every tab on the origin shares that one stream.
  A browser allows six connections per origin and each tab used to hold one for the
  life of the page, so the seventh tab of one project never loaded. With ClayJS
  shared-worker support, tabs share one connection. The one-document spelling still works for documents that
  vendor an older runtime.
- The `sync-worker` compatibility marker identifies workers that preserve separate peer and disk updates across notifications and invalidate cached content after a replay gap. Clients can keep the direct transport on older hosts.
- **The wire stream opens with a cursor for pages**, so a page whose stream drops
  before any frame arrives can still resume from a position rather than from nothing.
  Processes tailing the wire receive no cursor.
- **`/_/meta` discovery.** A page can ask what the host supports rather than probing
  for it: the protocol version, the two scopes, and the capability list, which on this
  host is `conditional`, `receipts`, `sync` and `upload`. `format` is deliberately absent: this host
  stores the bytes it was sent, so it ignores `formathtml` entirely, and §4 says a host
  that does not declare `format` is telling every client exactly that. The `document`
  block is withheld by omission rather than by an error, per §5.
- **Save receipts.** A save may carry a `Save-ID`, an opaque id a client mints for that
  one attempt, and this host remembers which id belongs to the bytes it currently stores.
  It reports that id as `saveId` in `/_/meta`, on every accepted save, and on every 412.
  A client whose save timed out can then ask the one question it cannot answer alone,
  whether its own write is what landed, instead of guessing and either overwriting
  somebody else's work or showing a conflict notice over a few seconds of bad wifi.

  The id is remembered beside the stamp of the bytes that save wrote and is reported
  only while that stamp still matches what is on disk. So a write from anywhere else, a
  text editor, a git checkout, an agent on the filesystem, invalidates it by moving the
  bytes, with nothing having to notice. An id is never minted here and never accepted as
  authorization for anything; the host only ever echoes what a client sent.
- **Conditional saves.** Every save answer carries an `etag`, and a save sent with
  `If-Match` is refused with 412 and a `conflict` code, nothing written, when the
  document changed underneath it. The stamp is computed over the bytes on disk rather
  than over the bytes the host was sent, since those differ whenever a host normalises
  and stamping what was sent would tell a client its disk holds something it does not.
- **`changedBy` on the conflict refusal**, naming what moved the file when the host
  actually knows (`another-tab`, `another-person`, `an-agent`) and omitted when it does
  not. A host must not guess: a plain filesystem write has no author.
- **The live-sync relay forwards `etag` on the editor lane.** The saving browser sends
  the stamp along with the bytes it just saved, so a receiving tab adopts a stamp only
  as part of applying the content that stamp describes. The viewer lane drops it, since
  a viewer holds a whole document rather than a pre-strip snapshot and has no save to
  condition.
- **A disk change carries the stamp of the bytes it delivers.** When the watcher sees
  a file edited outside the browser, the notification it sends the editors now carries
  that version's `etag` alongside the content. A tab used to apply the change and then
  ask `/_/meta` for a replacement stamp, which answers about whatever is stored at that
  later moment: if a second write landed in between, the tab adopted a stamp for bytes
  it had never seen and overwrote them on its next save. The stamp is taken from the
  bytes on disk rather than from the rendering sent to the browser, so it matches what
  a later `If-Match` is compared against. The viewer lane still carries no stamp.
- **A favicon**, so an opened document is identifiable in a row of tabs.
- **The protocol conformance page ships with the host** (`testdata/conformance/`) and
  runs in CI on every push, so a release cannot quietly stop conforming.
- **`website/llms.txt`**, a full reference for agents reading the site.

### Fixed

- A refusal the host answers itself carries a readable `msg`, and invents no `code`
  outside the spec's registry. The 409 on a truncated write used to answer a `conflict`
  code, which reads to a client as a stale-stamp conflict it can retry past, rather
  than as a write it must not repeat.
