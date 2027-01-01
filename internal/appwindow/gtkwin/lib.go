//go:build linux

package gtkwin

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

var (
	// ErrNoDisplay: GTK found no desktop session to open a window on.
	ErrNoDisplay = errors.New("gtkwin: no display")
	// ErrNoWebKit: no WebKitGTK build loaded, or it lacks a function this window needs.
	ErrNoWebKit = errors.New("gtkwin: no usable WebKitGTK")
)

type build struct {
	gtk, gdk, webkit, jsc string
	gtk4                  bool
}

var builds = []build{
	{gtk: "libgtk-4.so.1", webkit: "libwebkitgtk-6.0.so.4", jsc: "libjavascriptcoregtk-6.0.so.1", gtk4: true},
	{gtk: "libgtk-3.so.0", gdk: "libgdk-3.so.0", webkit: "libwebkit2gtk-4.1.so.0", jsc: "libjavascriptcoregtk-4.1.so.0"},
}

// apiEnv forces one build ("4.1"), for the box test that runs both.
const apiEnv = "HTMLCLAY_TEST_WEBKIT_API"

var libDirs = []string{"/usr/lib/x86_64-linux-gnu", "/usr/lib/aarch64-linux-gnu", "/usr/lib64", "/usr/lib", "/lib/x86_64-linux-gnu", "/lib/aarch64-linux-gnu", "/lib64", "/lib"}

// Present reports whether a WebKitGTK build this window can use is installed.
// It only looks for the files, so Hyperclay Desktop can ask without loading GTK.
func Present() bool {
	dirs := append(filepath.SplitList(os.Getenv("LD_LIBRARY_PATH")), libDirs...)
	has := func(name string) bool {
		for _, d := range dirs {
			if d == "" {
				continue
			}
			if _, err := os.Stat(filepath.Join(d, name)); err == nil {
				return true
			}
		}
		return false
	}
	for _, b := range builds {
		if has(b.gtk) && has(b.webkit) && has(b.jsc) {
			return true
		}
	}
	return false
}

// gtk4 is true when WebKitGTK 6.0 on GTK 4 loaded, false for 4.1 on GTK 3.
var gtk4 bool

type gvalue [3]uint64 // a GValue: its GType and two 8-byte data words

const gTypeString = 16 << 2

var (
	gIdleAdd                 func(fn, data uintptr) uint32
	gTimeoutAdd              func(interval uint32, fn, data uintptr) uint32
	gSourceRemove            func(tag uint32) bool
	gMainLoopNew             func(ctx uintptr, running bool) uintptr
	gMainLoopRun             func(loop uintptr)
	gMainLoopQuit            func(loop uintptr)
	gSetPrgname              func(name string)
	gFree                    func(p uintptr)
	gStrdup                  func(s string) uintptr
	gErrorFree               func(e uintptr)
	gMarkupEscapeText        func(s string, n int) uintptr
	gVariantNewString        func(s string) uintptr
	gVariantNewBoolean       func(b bool) uintptr
	gSignalConnectData       func(inst uintptr, signal string, fn, data, destroy uintptr, flags int32) uint64
	gObjectRef               func(o uintptr) uintptr
	gObjectUnref             func(o uintptr)
	gObjectNewWithProperties func(typ uintptr, n uint32, names, values unsafe.Pointer) uintptr
	gValueInit               func(v unsafe.Pointer, typ uintptr) unsafe.Pointer
	gValueSetString          func(v unsafe.Pointer, s string)
	gValueSetObject          func(v unsafe.Pointer, o uintptr)
	gValueUnset              func(v unsafe.Pointer)
	gTypeNameFromInstance    func(inst uintptr) string

	gMenuNew                   func() uintptr
	gMenuRemoveAll             func(m uintptr)
	gMenuAppendSubmenu         func(m uintptr, label string, sub uintptr)
	gMenuAppendSection         func(m, label, section uintptr)
	gMenuAppendItem            func(m, item uintptr)
	gMenuItemNew               func(label, action string) uintptr
	gMenuItemSetAttributeValue func(item uintptr, attr string, v uintptr)
	gSimpleActionGroupNew      func() uintptr
	gSimpleActionNew           func(name string, ptype uintptr) uintptr
	gSimpleActionNewStateful   func(name string, ptype, state uintptr) uintptr
	gSimpleActionSetEnabled    func(a uintptr, on bool)
	gActionMapAddAction        func(m, a uintptr)
	gFileNewForPath            func(path string) uintptr
	gFileGetPath               func(f uintptr) uintptr

	soupHeadersGetOne     func(h uintptr, name string) string
	soupCookieNew         func(name, value, domain, path string, maxAge int32) uintptr
	soupCookieSetHTTPOnly func(c uintptr, on bool)
	soupCookieFree        func(c uintptr)

	jscValueToJSON      func(v uintptr, indent uint32) uintptr
	jscValueGetContext  func(v uintptr) uintptr
	jscValueNewFromJSON func(ctx uintptr, json string) uintptr
	jscValueNewNull     func(ctx uintptr) uintptr

	gtkInitCheck4                        func() bool
	gtkInitCheck3                        func(argc, argv uintptr) bool
	gtkWindowNew4                        func() uintptr
	gtkWindowNew3                        func(kind int32) uintptr
	gtkWindowSetTitle                    func(w uintptr, title string)
	gtkWindowSetDefaultSize              func(w uintptr, width, height int32)
	gtkWindowSetResizable                func(w uintptr, on bool)
	gtkWindowSetModal                    func(w uintptr, on bool)
	gtkWindowSetTransientFor             func(w, parent uintptr)
	gtkWindowPresent                     func(w uintptr)
	gtkWindowSetStartupID                func(w uintptr, id string)
	gtkWindowSetIconName                 func(w uintptr, name string)
	gtkWindowIsActive                    func(w uintptr) bool
	gtkWindowUnfullscreen                func(w uintptr)
	gtkWindowGetFocus                    func(w uintptr) uintptr
	gtkWidgetSetVisible                  func(w uintptr, on bool)
	gtkWidgetGetVisible                  func(w uintptr) bool
	gtkWidgetSetSensitive                func(w uintptr, on bool)
	gtkWidgetGrabFocus                   func(w uintptr) bool
	gtkWidgetIsAncestor                  func(w, ancestor uintptr) bool
	gtkWidgetSetVexpand                  func(w uintptr, on bool)
	gtkWidgetSetHexpand                  func(w uintptr, on bool)
	gtkWidgetSetHalign                   func(w uintptr, align int32)
	gtkWidgetSetMarginStart              func(w uintptr, m int32)
	gtkWidgetSetMarginEnd                func(w uintptr, m int32)
	gtkWidgetSetMarginTop                func(w uintptr, m int32)
	gtkWidgetSetMarginBottom             func(w uintptr, m int32)
	gtkWidgetSetSizeRequest              func(w uintptr, width, height int32)
	gtkWidgetInsertActionGroup           func(w uintptr, prefix string, group uintptr)
	gtkBoxNew                            func(orientation, spacing int32) uintptr
	gtkLabelNew                          func(text string) uintptr
	gtkLabelSetMarkup                    func(l uintptr, markup string)
	gtkLabelSetXalign                    func(l uintptr, x float32)
	gtkLabelSetMaxWidthChars             func(l uintptr, n int32)
	gtkButtonNewWithLabel                func(label string) uintptr
	gtkButtonSetLabel                    func(b uintptr, label string)
	gtkEntryNew                          func() uintptr
	gtkSearchEntryNew                    func() uintptr
	gtkExpanderNew                       func(label string) uintptr
	gtkExpanderSetLabel                  func(e uintptr, label string)
	gtkExpanderSetExpanded               func(e uintptr, on bool)
	gtkExpanderGetExpanded               func(e uintptr) bool
	gtkScrolledWindowSetMinContentHeight func(sw uintptr, height int32)
	gtkTextViewNew                       func() uintptr
	gtkTextViewSetEditable               func(tv uintptr, on bool)
	gtkTextViewSetCursorVisible          func(tv uintptr, on bool)
	gtkTextViewSetMonospace              func(tv uintptr, on bool)
	gtkTextViewGetBuffer                 func(tv uintptr) uintptr
	gtkTextBufferSetText                 func(buf uintptr, text string, length int32)
	gtkFileChooserNativeNew              func(title string, parent uintptr, action int32, accept, cancel uintptr) uintptr
	gtkNativeDialogShow                  func(d uintptr)
	gtkNativeDialogSetModal              func(d uintptr, on bool)
	gtkFileChooserSetCurrentName         func(c uintptr, name string)
	gtkFileChooserAddFilter              func(c, f uintptr)
	gtkFileFilterNew                     func() uintptr
	gtkFileFilterAddPattern              func(f uintptr, pattern string)
	gtkFileFilterSetName                 func(f uintptr, name string)
	gdkDisplayGetDefault                 func() uintptr

	// GTK 4 only.
	gtkWindowSetChild                     func(w, child uintptr)
	gtkWindowDestroy                      func(w uintptr)
	gtkBoxAppend                          func(box, child uintptr)
	gtkWidgetAddCSSClass                  func(w uintptr, class string)
	gtkWidgetRemoveCSSClass               func(w uintptr, class string)
	gtkScrolledWindowNew4                 func() uintptr
	gtkScrolledWindowSetChild             func(sw, child uintptr)
	gtkExpanderSetChild                   func(e, child uintptr)
	gtkWidgetGetWidth                     func(w uintptr) int32
	gtkWidgetGetHeight                    func(w uintptr) int32
	gtkLabelSetWrap                       func(l uintptr, on bool)
	gtkEditableGetText                    func(e uintptr) string
	gtkEditableSetText                    func(e uintptr, text string)
	gtkPopoverMenuBarNewFromModel         func(model uintptr) uintptr
	gtkEventControllerKeyNew              func() uintptr
	gtkEventControllerSetPropagationPhase func(c uintptr, phase int32)
	gtkWidgetAddController                func(w, c uintptr)
	gtkFileChooserGetFile                 func(c uintptr) uintptr
	gtkFileChooserSetCurrentFolder4       func(c, file, gerr uintptr) bool
	gdkDisplayGetClipboard                func(display uintptr) uintptr
	gdkClipboardSetText                   func(c uintptr, text string)
	gdkClipboardReadTextAsync             func(c, cancel, fn, data uintptr)
	gdkClipboardReadTextFinish            func(c, result uintptr, gerr *uintptr) uintptr
	gtkNativeGetSurface                   func(w uintptr) uintptr
	gdkX11SurfaceGetXid                   func(s uintptr) uintptr
	gdkX11DisplayGetXdisplay              func(d uintptr) uintptr

	// GTK 3 only.
	gtkContainerAdd                   func(c, child uintptr)
	gtkWidgetDestroy                  func(w uintptr)
	gtkWidgetShowAll                  func(w uintptr)
	gtkBoxPackStart                   func(box, child uintptr, expand, fill bool, padding uint32)
	gtkWidgetGetStyleContext          func(w uintptr) uintptr
	gtkStyleContextAddClass           func(c uintptr, class string)
	gtkStyleContextRemoveClass        func(c uintptr, class string)
	gtkScrolledWindowNew3             func(hadj, vadj uintptr) uintptr
	gtkWindowGetPosition              func(w uintptr, x, y *int32)
	gtkWindowGetSize                  func(w uintptr, width, height *int32)
	gtkWindowMove                     func(w uintptr, x, y int32)
	gtkWindowResize                   func(w uintptr, width, height int32)
	gtkWindowSetKeepAbove             func(w uintptr, on bool)
	gtkWindowSetUrgencyHint           func(w uintptr, on bool)
	gtkLabelSetLineWrap               func(l uintptr, on bool)
	gtkEntryGetText                   func(e uintptr) string
	gtkEntrySetText                   func(e uintptr, text string)
	gtkMenuBarNewFromModel            func(model uintptr) uintptr
	gtkFileChooserGetFilename         func(c uintptr) uintptr
	gtkFileChooserSetCurrentFolder3   func(c uintptr, folder string) bool
	gtkFileChooserSetOverwriteConfirm func(c uintptr, on bool)
	gtkClipboardGet                   func(atom uintptr) uintptr
	gtkClipboardSetText               func(c uintptr, text string, n int32)
	gtkClipboardRequestText           func(c, fn, data uintptr)
	gdkAtomIntern                     func(name string, onlyIfExists bool) uintptr
	gdkSetProgramClass                func(class string)
	gdkEventGetKeyval                 func(event uintptr, keyval *uint32) bool
	gdkEventGetState                  func(event uintptr, state *uint32) bool

	wkWebViewGetType                        func() uintptr
	wkUserContentManagerNew                 func() uintptr
	wkUserContentManagerGetType             func() uintptr
	wkRegisterWithReply                     func(m uintptr, name string, world uintptr) bool
	wkAddScript                             func(m, script uintptr)
	wkUserScriptNew                         func(source string, frames, when int32, allow, block uintptr) uintptr
	wkUserScriptUnref                       func(s uintptr)
	wkReplyReturnValue                      func(r, v uintptr)
	wkLoadURI                               func(v uintptr, uri string)
	wkReload                                func(v uintptr)
	wkGetURI                                func(v uintptr) string
	wkGetSettings                           func(v uintptr) uintptr
	wkSetZoomLevel                          func(v uintptr, z float64)
	wkEvaluateJavascript                    func(v uintptr, script string, length int, world, source, cancel, fn, data uintptr)
	wkCallAsyncJavascriptFunction           func(v uintptr, body string, length int, args, world, source, cancel, fn, data uintptr)
	wkCallAsyncJavascriptFunctionFinish     func(v, result uintptr, gerr *uintptr) uintptr
	wkExecuteEditingCommand                 func(v uintptr, command string)
	wkGetFindController                     func(v uintptr) uintptr
	wkSettingsSetEnablePageCache            func(s uintptr, on bool)
	wkSettingsSetUserAgentWithAppDetails    func(s uintptr, name, version string)
	wkSettingsSetEnableDeveloperExtras      func(s uintptr, on bool)
	wkSettingsSetJSCanOpenWindows           func(s uintptr, on bool)
	wkSettingsSetEnableWebRTC               func(s uintptr, on bool)
	wkPermissionRequestDeny                 func(r uintptr)
	wkPolicyDecisionIgnore                  func(d uintptr)
	wkResponsePolicyGetResponse             func(d uintptr) uintptr
	wkResponsePolicyIsMainFrameMainResource func(d uintptr) bool
	wkNavigationPolicyGetAction             func(d uintptr) uintptr
	wkNavigationActionGetRequest            func(a uintptr) uintptr
	wkNavigationActionGetNavigationType     func(a uintptr) uint32
	wkNavigationActionGetFrameName          func(a uintptr) uintptr
	wkNavigationActionIsUserGesture         func(a uintptr) bool
	wkURIRequestGetURI                      func(r uintptr) string
	wkURIRequestGetHTTPHeaders              func(r uintptr) uintptr
	wkURIResponseGetURI                     func(r uintptr) string
	wkURIResponseGetHTTPHeaders             func(r uintptr) uintptr
	wkCookieManagerAddCookie                func(m, cookie, cancel, fn, data uintptr)
	wkCookieManagerAddCookieFinish          func(m, result uintptr, gerr *uintptr) bool
	wkFindControllerSearch                  func(f uintptr, text string, options, max uint32)
	wkFindControllerSearchNext              func(f uintptr)
	wkFindControllerSearchPrevious          func(f uintptr)
	wkFindControllerSearchFinish            func(f uintptr)
	wkPrintOperationNew                     func(v uintptr) uintptr
	wkPrintOperationRunDialog               func(op, parent uintptr) int32
	wkNetworkSessionNew                     func(data, cache string) uintptr // 6.0
	wkNetworkSessionGetType                 func() uintptr                   // 6.0
	wkNetworkSessionGetCookieManager        func(s uintptr) uintptr          // 6.0
	wkWebsiteDataManagerGetType             func() uintptr                   // 4.1
	wkWebsiteDataManagerGetCookieManager    func(m uintptr) uintptr          // 4.1
	wkWebContextNewWithWebsiteDataManager   func(m uintptr) uintptr          // 4.1
	wkWebContextGetType                     func() uintptr                   // 4.1
)

type symbol struct {
	fn   any
	name string
}

func bind(lib uintptr, syms []symbol) error {
	var missing []error
	for _, s := range syms {
		addr, err := purego.Dlsym(lib, s.name)
		if err != nil {
			missing = append(missing, fmt.Errorf("%s: %w", s.name, err))
			continue
		}
		purego.RegisterFunc(s.fn, addr)
	}
	return errors.Join(missing...)
}

var (
	loadOnce sync.Once
	loadErr  error
)

func load() error {
	loadOnce.Do(func() { loadErr = loadLibraries() })
	return loadErr
}

func open(name string) (uintptr, error) {
	return purego.Dlopen(name, purego.RTLD_NOW|purego.RTLD_GLOBAL)
}

func loadLibraries() error {
	var libs [4]uintptr
	for i, name := range []string{"libglib-2.0.so.0", "libgobject-2.0.so.0", "libgio-2.0.so.0", "libsoup-3.0.so.0"} {
		h, err := open(name)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrNoWebKit, err)
		}
		libs[i] = h
	}
	if err := errors.Join(bind(libs[0], glibSymbols()), bind(libs[1], gobjectSymbols()), bind(libs[2], gioSymbols()),
		bind(libs[3], soupSymbols())); err != nil {
		return fmt.Errorf("%w: %v", ErrNoWebKit, err)
	}
	var last error
	for _, b := range builds {
		if want := os.Getenv(apiEnv); want == "4.1" && b.gtk4 || want == "6.0" && !b.gtk4 {
			continue
		}
		// WebKit first: it brings its own GTK in, so a build whose WebKit is
		// missing never loads its GTK, and GTK 3 and GTK 4 never share a process.
		wk, err := open(b.webkit)
		if err != nil {
			last = err
			continue
		}
		gtk4 = b.gtk4
		jsc, err1 := open(b.jsc)
		gtk, err2 := open(b.gtk)
		gdk, err3 := gtk, error(nil)
		if b.gdk != "" {
			gdk, err3 = open(b.gdk)
		}
		if err := errors.Join(err1, err2, err3); err != nil {
			return fmt.Errorf("%w: %v", ErrNoWebKit, err)
		}
		if err := errors.Join(bind(gtk, gtkSymbols()), bind(gdk, gdkSymbols()), bind(wk, webkitSymbols()), bind(jsc, jscSymbols())); err != nil {
			return fmt.Errorf("%w: %v", ErrNoWebKit, err)
		}
		return nil
	}
	return fmt.Errorf("%w: %v", ErrNoWebKit, last)
}

func glibSymbols() []symbol {
	return []symbol{
		{&gIdleAdd, "g_idle_add"}, {&gTimeoutAdd, "g_timeout_add"}, {&gSourceRemove, "g_source_remove"},
		{&gMainLoopNew, "g_main_loop_new"}, {&gMainLoopRun, "g_main_loop_run"},
		{&gMainLoopQuit, "g_main_loop_quit"}, {&gSetPrgname, "g_set_prgname"}, {&gFree, "g_free"}, {&gStrdup, "g_strdup"},
		{&gErrorFree, "g_error_free"}, {&gMarkupEscapeText, "g_markup_escape_text"},
		{&gVariantNewString, "g_variant_new_string"}, {&gVariantNewBoolean, "g_variant_new_boolean"},
	}
}

func gobjectSymbols() []symbol {
	return []symbol{
		{&gSignalConnectData, "g_signal_connect_data"}, {&gObjectRef, "g_object_ref"}, {&gObjectUnref, "g_object_unref"},
		{&gObjectNewWithProperties, "g_object_new_with_properties"}, {&gValueInit, "g_value_init"},
		{&gValueSetString, "g_value_set_string"}, {&gValueSetObject, "g_value_set_object"}, {&gValueUnset, "g_value_unset"},
		{&gTypeNameFromInstance, "g_type_name_from_instance"},
	}
}

func gioSymbols() []symbol {
	return []symbol{
		{&gMenuNew, "g_menu_new"}, {&gMenuRemoveAll, "g_menu_remove_all"}, {&gMenuAppendSubmenu, "g_menu_append_submenu"},
		{&gMenuAppendSection, "g_menu_append_section"}, {&gMenuAppendItem, "g_menu_append_item"}, {&gMenuItemNew, "g_menu_item_new"},
		{&gMenuItemSetAttributeValue, "g_menu_item_set_attribute_value"}, {&gSimpleActionGroupNew, "g_simple_action_group_new"},
		{&gSimpleActionNew, "g_simple_action_new"}, {&gSimpleActionNewStateful, "g_simple_action_new_stateful"},
		{&gSimpleActionSetEnabled, "g_simple_action_set_enabled"}, {&gActionMapAddAction, "g_action_map_add_action"},
		{&gFileNewForPath, "g_file_new_for_path"}, {&gFileGetPath, "g_file_get_path"},
	}
}

func jscSymbols() []symbol {
	return []symbol{
		{&jscValueToJSON, "jsc_value_to_json"}, {&jscValueGetContext, "jsc_value_get_context"},
		{&jscValueNewFromJSON, "jsc_value_new_from_json"}, {&jscValueNewNull, "jsc_value_new_null"},
	}
}

func soupSymbols() []symbol {
	return []symbol{
		{&soupHeadersGetOne, "soup_message_headers_get_one"},
		{&soupCookieNew, "soup_cookie_new"},
		{&soupCookieSetHTTPOnly, "soup_cookie_set_http_only"},
		{&soupCookieFree, "soup_cookie_free"},
	}
}

func gtkSymbols() []symbol {
	s := []symbol{
		{&gtkWindowSetTitle, "gtk_window_set_title"}, {&gtkWindowSetDefaultSize, "gtk_window_set_default_size"},
		{&gtkWindowSetResizable, "gtk_window_set_resizable"}, {&gtkWindowSetModal, "gtk_window_set_modal"},
		{&gtkWindowSetTransientFor, "gtk_window_set_transient_for"}, {&gtkWindowPresent, "gtk_window_present"},
		{&gtkWindowSetStartupID, "gtk_window_set_startup_id"}, {&gtkWindowSetIconName, "gtk_window_set_icon_name"},
		{&gtkWindowIsActive, "gtk_window_is_active"}, {&gtkWindowUnfullscreen, "gtk_window_unfullscreen"},
		{&gtkWindowGetFocus, "gtk_window_get_focus"}, {&gtkWidgetSetVisible, "gtk_widget_set_visible"},
		{&gtkWidgetGetVisible, "gtk_widget_get_visible"}, {&gtkWidgetSetSensitive, "gtk_widget_set_sensitive"},
		{&gtkWidgetGrabFocus, "gtk_widget_grab_focus"}, {&gtkWidgetIsAncestor, "gtk_widget_is_ancestor"},
		{&gtkWidgetSetVexpand, "gtk_widget_set_vexpand"}, {&gtkWidgetSetHexpand, "gtk_widget_set_hexpand"},
		{&gtkWidgetSetHalign, "gtk_widget_set_halign"}, {&gtkWidgetSetMarginStart, "gtk_widget_set_margin_start"},
		{&gtkWidgetSetMarginEnd, "gtk_widget_set_margin_end"}, {&gtkWidgetSetMarginTop, "gtk_widget_set_margin_top"},
		{&gtkWidgetSetMarginBottom, "gtk_widget_set_margin_bottom"}, {&gtkWidgetSetSizeRequest, "gtk_widget_set_size_request"},
		{&gtkWidgetInsertActionGroup, "gtk_widget_insert_action_group"}, {&gtkBoxNew, "gtk_box_new"},
		{&gtkLabelNew, "gtk_label_new"}, {&gtkLabelSetMarkup, "gtk_label_set_markup"}, {&gtkLabelSetXalign, "gtk_label_set_xalign"},
		{&gtkLabelSetMaxWidthChars, "gtk_label_set_max_width_chars"}, {&gtkButtonNewWithLabel, "gtk_button_new_with_label"},
		{&gtkButtonSetLabel, "gtk_button_set_label"},
		{&gtkEntryNew, "gtk_entry_new"}, {&gtkSearchEntryNew, "gtk_search_entry_new"},
		{&gtkExpanderNew, "gtk_expander_new"}, {&gtkExpanderSetLabel, "gtk_expander_set_label"},
		{&gtkExpanderSetExpanded, "gtk_expander_set_expanded"}, {&gtkExpanderGetExpanded, "gtk_expander_get_expanded"},
		{&gtkScrolledWindowSetMinContentHeight, "gtk_scrolled_window_set_min_content_height"},
		{&gtkTextViewNew, "gtk_text_view_new"}, {&gtkTextViewSetEditable, "gtk_text_view_set_editable"},
		{&gtkTextViewSetCursorVisible, "gtk_text_view_set_cursor_visible"}, {&gtkTextViewSetMonospace, "gtk_text_view_set_monospace"},
		{&gtkTextViewGetBuffer, "gtk_text_view_get_buffer"}, {&gtkTextBufferSetText, "gtk_text_buffer_set_text"},
		{&gtkFileChooserNativeNew, "gtk_file_chooser_native_new"},
		{&gtkNativeDialogShow, "gtk_native_dialog_show"}, {&gtkNativeDialogSetModal, "gtk_native_dialog_set_modal"},
		{&gtkFileChooserSetCurrentName, "gtk_file_chooser_set_current_name"}, {&gtkFileChooserAddFilter, "gtk_file_chooser_add_filter"},
		{&gtkFileFilterNew, "gtk_file_filter_new"}, {&gtkFileFilterAddPattern, "gtk_file_filter_add_pattern"},
		{&gtkFileFilterSetName, "gtk_file_filter_set_name"},
	}
	if gtk4 {
		return append(s,
			symbol{&gtkInitCheck4, "gtk_init_check"}, symbol{&gtkWindowNew4, "gtk_window_new"},
			symbol{&gtkWindowSetChild, "gtk_window_set_child"}, symbol{&gtkWindowDestroy, "gtk_window_destroy"},
			symbol{&gtkBoxAppend, "gtk_box_append"}, symbol{&gtkWidgetAddCSSClass, "gtk_widget_add_css_class"},
			symbol{&gtkWidgetRemoveCSSClass, "gtk_widget_remove_css_class"},
			symbol{&gtkScrolledWindowNew4, "gtk_scrolled_window_new"}, symbol{&gtkScrolledWindowSetChild, "gtk_scrolled_window_set_child"},
			symbol{&gtkExpanderSetChild, "gtk_expander_set_child"},
			symbol{&gtkWidgetGetWidth, "gtk_widget_get_width"}, symbol{&gtkWidgetGetHeight, "gtk_widget_get_height"},
			symbol{&gtkLabelSetWrap, "gtk_label_set_wrap"}, symbol{&gtkEditableGetText, "gtk_editable_get_text"},
			symbol{&gtkEditableSetText, "gtk_editable_set_text"}, symbol{&gtkPopoverMenuBarNewFromModel, "gtk_popover_menu_bar_new_from_model"},
			symbol{&gtkEventControllerKeyNew, "gtk_event_controller_key_new"},
			symbol{&gtkEventControllerSetPropagationPhase, "gtk_event_controller_set_propagation_phase"},
			symbol{&gtkWidgetAddController, "gtk_widget_add_controller"}, symbol{&gtkFileChooserGetFile, "gtk_file_chooser_get_file"},
			symbol{&gtkFileChooserSetCurrentFolder4, "gtk_file_chooser_set_current_folder"},
			symbol{&gtkNativeGetSurface, "gtk_native_get_surface"},
		)
	}
	return append(s,
		symbol{&gtkInitCheck3, "gtk_init_check"}, symbol{&gtkWindowNew3, "gtk_window_new"},
		symbol{&gtkContainerAdd, "gtk_container_add"}, symbol{&gtkWidgetDestroy, "gtk_widget_destroy"},
		symbol{&gtkWidgetShowAll, "gtk_widget_show_all"}, symbol{&gtkBoxPackStart, "gtk_box_pack_start"},
		symbol{&gtkWidgetGetStyleContext, "gtk_widget_get_style_context"}, symbol{&gtkStyleContextAddClass, "gtk_style_context_add_class"},
		symbol{&gtkStyleContextRemoveClass, "gtk_style_context_remove_class"},
		symbol{&gtkScrolledWindowNew3, "gtk_scrolled_window_new"},
		symbol{&gtkWindowGetPosition, "gtk_window_get_position"}, symbol{&gtkWindowGetSize, "gtk_window_get_size"},
		symbol{&gtkWindowMove, "gtk_window_move"}, symbol{&gtkWindowResize, "gtk_window_resize"},
		symbol{&gtkWindowSetKeepAbove, "gtk_window_set_keep_above"}, symbol{&gtkWindowSetUrgencyHint, "gtk_window_set_urgency_hint"},
		symbol{&gtkLabelSetLineWrap, "gtk_label_set_line_wrap"}, symbol{&gtkEntryGetText, "gtk_entry_get_text"},
		symbol{&gtkEntrySetText, "gtk_entry_set_text"}, symbol{&gtkMenuBarNewFromModel, "gtk_menu_bar_new_from_model"},
		symbol{&gtkFileChooserGetFilename, "gtk_file_chooser_get_filename"},
		symbol{&gtkFileChooserSetCurrentFolder3, "gtk_file_chooser_set_current_folder"},
		symbol{&gtkFileChooserSetOverwriteConfirm, "gtk_file_chooser_set_do_overwrite_confirmation"},
		symbol{&gtkClipboardGet, "gtk_clipboard_get"}, symbol{&gtkClipboardSetText, "gtk_clipboard_set_text"},
		symbol{&gtkClipboardRequestText, "gtk_clipboard_request_text"},
	)
}

// gdkSymbols: GTK 4 has GDK inside libgtk-4; GTK 3 has its own libgdk-3.
func gdkSymbols() []symbol {
	s := []symbol{{&gdkDisplayGetDefault, "gdk_display_get_default"}}
	if gtk4 {
		return append(s,
			symbol{&gdkDisplayGetClipboard, "gdk_display_get_clipboard"}, symbol{&gdkClipboardSetText, "gdk_clipboard_set_text"},
			symbol{&gdkClipboardReadTextAsync, "gdk_clipboard_read_text_async"}, symbol{&gdkClipboardReadTextFinish, "gdk_clipboard_read_text_finish"},
		)
	}
	return append(s,
		symbol{&gdkAtomIntern, "gdk_atom_intern"}, symbol{&gdkSetProgramClass, "gdk_set_program_class"},
		symbol{&gdkEventGetKeyval, "gdk_event_get_keyval"}, symbol{&gdkEventGetState, "gdk_event_get_state"},
	)
}

func webkitSymbols() []symbol {
	s := []symbol{
		{&wkWebViewGetType, "webkit_web_view_get_type"}, {&wkUserContentManagerNew, "webkit_user_content_manager_new"},
		{&wkUserContentManagerGetType, "webkit_user_content_manager_get_type"},
		{&wkRegisterWithReply, "webkit_user_content_manager_register_script_message_handler_with_reply"},
		{&wkAddScript, "webkit_user_content_manager_add_script"}, {&wkUserScriptNew, "webkit_user_script_new"},
		{&wkUserScriptUnref, "webkit_user_script_unref"}, {&wkReplyReturnValue, "webkit_script_message_reply_return_value"},
		{&wkLoadURI, "webkit_web_view_load_uri"}, {&wkReload, "webkit_web_view_reload"}, {&wkGetURI, "webkit_web_view_get_uri"},
		{&wkGetSettings, "webkit_web_view_get_settings"}, {&wkSetZoomLevel, "webkit_web_view_set_zoom_level"},
		{&wkEvaluateJavascript, "webkit_web_view_evaluate_javascript"},
		{&wkCallAsyncJavascriptFunction, "webkit_web_view_call_async_javascript_function"},
		{&wkCallAsyncJavascriptFunctionFinish, "webkit_web_view_call_async_javascript_function_finish"},
		{&wkExecuteEditingCommand, "webkit_web_view_execute_editing_command"}, {&wkGetFindController, "webkit_web_view_get_find_controller"},
		{&wkSettingsSetEnablePageCache, "webkit_settings_set_enable_page_cache"},
		{&wkSettingsSetUserAgentWithAppDetails, "webkit_settings_set_user_agent_with_application_details"},
		{&wkSettingsSetEnableDeveloperExtras, "webkit_settings_set_enable_developer_extras"},
		{&wkSettingsSetJSCanOpenWindows, "webkit_settings_set_javascript_can_open_windows_automatically"},
		{&wkSettingsSetEnableWebRTC, "webkit_settings_set_enable_webrtc"},
		{&wkPermissionRequestDeny, "webkit_permission_request_deny"},
		{&wkPolicyDecisionIgnore, "webkit_policy_decision_ignore"},
		{&wkResponsePolicyGetResponse, "webkit_response_policy_decision_get_response"},
		{&wkResponsePolicyIsMainFrameMainResource, "webkit_response_policy_decision_is_main_frame_main_resource"},
		{&wkNavigationPolicyGetAction, "webkit_navigation_policy_decision_get_navigation_action"},
		{&wkNavigationActionGetRequest, "webkit_navigation_action_get_request"},
		{&wkNavigationActionGetNavigationType, "webkit_navigation_action_get_navigation_type"},
		{&wkNavigationActionGetFrameName, "webkit_navigation_action_get_frame_name"},
		{&wkNavigationActionIsUserGesture, "webkit_navigation_action_is_user_gesture"},
		{&wkURIRequestGetURI, "webkit_uri_request_get_uri"},
		{&wkURIRequestGetHTTPHeaders, "webkit_uri_request_get_http_headers"},
		{&wkURIResponseGetURI, "webkit_uri_response_get_uri"},
		{&wkURIResponseGetHTTPHeaders, "webkit_uri_response_get_http_headers"},
		{&wkCookieManagerAddCookie, "webkit_cookie_manager_add_cookie"},
		{&wkCookieManagerAddCookieFinish, "webkit_cookie_manager_add_cookie_finish"},
		{&wkFindControllerSearch, "webkit_find_controller_search"}, {&wkFindControllerSearchNext, "webkit_find_controller_search_next"},
		{&wkFindControllerSearchPrevious, "webkit_find_controller_search_previous"},
		{&wkFindControllerSearchFinish, "webkit_find_controller_search_finish"},
		{&wkPrintOperationNew, "webkit_print_operation_new"}, {&wkPrintOperationRunDialog, "webkit_print_operation_run_dialog"},
	}
	if gtk4 {
		return append(s,
			symbol{&wkNetworkSessionNew, "webkit_network_session_new"},
			symbol{&wkNetworkSessionGetType, "webkit_network_session_get_type"},
			symbol{&wkNetworkSessionGetCookieManager, "webkit_network_session_get_cookie_manager"},
		)
	}
	return append(s,
		symbol{&wkWebsiteDataManagerGetType, "webkit_website_data_manager_get_type"},
		symbol{&wkWebsiteDataManagerGetCookieManager, "webkit_website_data_manager_get_cookie_manager"},
		symbol{&wkWebContextNewWithWebsiteDataManager, "webkit_web_context_new_with_website_data_manager"},
		symbol{&wkWebContextGetType, "webkit_web_context_get_type"},
	)
}

// ptr turns an address a C library handed back into a pointer without the
// uintptr-to-pointer conversion go vet flags; the memory is C's, never Go's.
func ptr(addr uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&addr))
}

// cString copies a C string the library still owns.
func cString(p uintptr) string {
	if p == 0 {
		return ""
	}
	n := 0
	for *(*byte)(unsafe.Add(ptr(p), n)) != 0 {
		n++
	}
	return string(unsafe.Slice((*byte)(ptr(p)), n))
}

// takeString copies a C string GLib allocated and frees it.
func takeString(p uintptr) string {
	if p == 0 {
		return ""
	}
	defer gFree(p)
	return cString(p)
}

// errorMessage reads a GError's message (after its domain and code) and frees it.
func errorMessage(e uintptr) string {
	if e == 0 {
		return ""
	}
	defer gErrorFree(e)
	if m := cString(*(*uintptr)(unsafe.Add(ptr(e), 8))); m != "" {
		return m
	}
	return "unknown error"
}

type prop struct {
	name string
	typ  uintptr // the property's GType for an object; 0 for a string
	obj  uintptr
	str  string
}

// newObject is g_object_new with properties, without C varargs: each value
// is a GValue of the property's own type, so GObject takes it as is.
func newObject(typ uintptr, props ...prop) uintptr {
	names := make([]uintptr, len(props))
	values := make([]gvalue, len(props))
	for i, p := range props {
		names[i] = gStrdup(p.name)
		v := unsafe.Pointer(&values[i])
		if p.typ != 0 {
			gValueInit(v, p.typ)
			gValueSetObject(v, p.obj)
		} else {
			gValueInit(v, gTypeString)
			gValueSetString(v, p.str)
		}
	}
	obj := gObjectNewWithProperties(typ, uint32(len(props)), unsafe.Pointer(&names[0]), unsafe.Pointer(&values[0]))
	for i := range props {
		gValueUnset(unsafe.Pointer(&values[i]))
		gFree(names[i])
	}
	return obj
}
