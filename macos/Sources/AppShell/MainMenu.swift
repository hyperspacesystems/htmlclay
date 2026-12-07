import AppKit
import PreviewCore

@MainActor
public enum MainMenu {
    public static func build(settingsTarget: AnyObject?, settingsAction: Selector,
                             openTarget: AnyObject? = nil, openAction: Selector? = nil) -> NSMenu {
        let main = NSMenu()
        let appItem = NSMenuItem()
        let appMenu = NSMenu()
        let settings = NSMenuItem(title: Strings.Menu.settings, action: settingsAction, keyEquivalent: ",")
        settings.target = settingsTarget
        appMenu.addItem(settings)
        appMenu.addItem(.separator())
        appMenu.addItem(NSMenuItem(title: Strings.Menu.quit, action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q"))
        appItem.submenu = appMenu
        main.addItem(appItem)

        let fileItem = NSMenuItem(title: "File", action: nil, keyEquivalent: "")
        let file = NSMenu(title: "File")
        if let openAction {
            let open = NSMenuItem(title: Strings.Panel.openAFile, action: openAction, keyEquivalent: "o")
            open.target = openTarget
            file.addItem(open)
            file.addItem(.separator())
        }
        let copyAddress = NSMenuItem(title: Strings.SafariWindow.copyAddress,
                                     action: #selector(SafariWebWindow.safariCopyAddress(_:)),
                                     keyEquivalent: "c")
        copyAddress.keyEquivalentModifierMask = [.command, .shift]
        file.addItem(copyAddress)
        file.addItem(NSMenuItem(title: Strings.SafariWindow.print,
                                action: #selector(SafariWebWindow.safariPrintPage(_:)),
                                keyEquivalent: "p"))
        fileItem.submenu = file
        main.addItem(fileItem)

        let editItem = NSMenuItem(title: "Edit", action: nil, keyEquivalent: "")
        let edit = NSMenu(title: "Edit")
        edit.addItem(NSMenuItem(title: "Undo", action: Selector(("undo:")), keyEquivalent: "z"))
        let redo = NSMenuItem(title: "Redo", action: Selector(("redo:")), keyEquivalent: "z")
        redo.keyEquivalentModifierMask = [.command, .shift]
        edit.addItem(redo)
        edit.addItem(.separator())
        edit.addItem(NSMenuItem(title: "Cut", action: #selector(NSText.cut(_:)), keyEquivalent: "x"))
        edit.addItem(NSMenuItem(title: "Copy", action: #selector(NSText.copy(_:)), keyEquivalent: "c"))
        edit.addItem(NSMenuItem(title: "Paste", action: #selector(NSText.paste(_:)), keyEquivalent: "v"))
        edit.addItem(NSMenuItem(title: "Select All", action: #selector(NSText.selectAll(_:)), keyEquivalent: "a"))
        edit.addItem(.separator())
        let findItem = NSMenuItem(title: Strings.SafariWindow.findMenu, action: nil, keyEquivalent: "")
        let find = NSMenu(title: Strings.SafariWindow.findMenu)
        find.addItem(NSMenuItem(title: Strings.SafariWindow.findShow,
                                action: #selector(SafariWebWindow.safariShowFind(_:)),
                                keyEquivalent: "f"))
        find.addItem(NSMenuItem(title: Strings.SafariWindow.findNext,
                                action: #selector(SafariWebWindow.safariFindNext(_:)),
                                keyEquivalent: "g"))
        let findPrev = NSMenuItem(title: Strings.SafariWindow.findPrevious,
                                  action: #selector(SafariWebWindow.safariFindPrevious(_:)),
                                  keyEquivalent: "g")
        findPrev.keyEquivalentModifierMask = [.command, .shift]
        find.addItem(findPrev)
        find.addItem(NSMenuItem(title: Strings.SafariWindow.findUseSelection,
                                action: #selector(SafariWebWindow.safariUseSelectionForFind(_:)),
                                keyEquivalent: "e"))
        findItem.submenu = find
        edit.addItem(findItem)
        editItem.submenu = edit
        main.addItem(editItem)

        let viewItem = NSMenuItem(title: "View", action: nil, keyEquivalent: "")
        let view = NSMenu(title: "View")
        view.addItem(NSMenuItem(title: Strings.SafariWindow.actualSize,
                                action: #selector(SafariWebWindow.safariActualSize(_:)),
                                keyEquivalent: "0"))
        view.addItem(NSMenuItem(title: Strings.SafariWindow.zoomIn,
                                action: #selector(SafariWebWindow.safariZoomIn(_:)),
                                keyEquivalent: "+"))
        let zoomInPlain = NSMenuItem(title: Strings.SafariWindow.zoomIn,
                                     action: #selector(SafariWebWindow.safariZoomIn(_:)),
                                     keyEquivalent: "=")
        zoomInPlain.isHidden = true
        zoomInPlain.allowsKeyEquivalentWhenHidden = true
        view.addItem(zoomInPlain)
        view.addItem(NSMenuItem(title: Strings.SafariWindow.zoomOut,
                                action: #selector(SafariWebWindow.safariZoomOut(_:)),
                                keyEquivalent: "-"))
        view.addItem(.separator())
        view.addItem(NSMenuItem(title: Strings.SafariWindow.reload,
                                action: #selector(SafariWebWindow.safariReloadPage(_:)),
                                keyEquivalent: "r"))
        view.addItem(NSMenuItem(title: Strings.SafariWindow.back,
                                action: #selector(SafariWebWindow.safariGoBack(_:)),
                                keyEquivalent: "["))
        view.addItem(NSMenuItem(title: Strings.SafariWindow.forward,
                                action: #selector(SafariWebWindow.safariGoForward(_:)),
                                keyEquivalent: "]"))
        view.addItem(.separator())
        let fullScreen = NSMenuItem(title: "Enter Full Screen",
                                    action: #selector(NSWindow.toggleFullScreen(_:)),
                                    keyEquivalent: "f")
        fullScreen.keyEquivalentModifierMask = [.command, .control]
        view.addItem(fullScreen)
        viewItem.submenu = view
        main.addItem(viewItem)

        let windowItem = NSMenuItem(title: "Window", action: nil, keyEquivalent: "")
        let window = NSMenu(title: "Window")
        window.addItem(NSMenuItem(title: "Close", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w"))
        window.addItem(NSMenuItem(title: "Minimize", action: #selector(NSWindow.performMiniaturize(_:)), keyEquivalent: "m"))
        window.addItem(NSMenuItem(title: "Zoom", action: #selector(NSWindow.performZoom(_:)), keyEquivalent: ""))
        windowItem.submenu = window
        main.addItem(windowItem)
        NSApp.windowsMenu = window
        return main
    }
}
