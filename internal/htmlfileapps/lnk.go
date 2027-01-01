package htmlfileapps

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf16"
)

// WindowsAppIDPrefix starts the AppUserModelID of every HTML file app on
// Windows, the way BundleIDPrefix starts every Mac launcher's bundle ID.
const WindowsAppIDPrefix = "HTMLClay.HTMLFileApp."

// WindowsAppID is the AppUserModelID an installed app's shortcut and process
// both carry, so Windows groups its taskbar button, its toasts and its Start
// Menu entry.
func WindowsAppID(id string) string { return WindowsAppIDPrefix + id }

// windowsBundleID matches the bundle ID a Windows launcher records.
var windowsBundleID = regexp.MustCompile("^" + regexp.QuoteMeta(WindowsAppIDPrefix) + "([0-9a-f]{16})$")

// WindowsAppsFolder is where shortcuts go: the Start Menu's Programs folder
// every account of this computer lists.
func WindowsAppsFolder(home string) string {
	base := ""
	if v := os.Getenv("APPDATA"); filepath.IsAbs(v) {
		base = v
	} else {
		base = filepath.Join(home, "AppData", "Roaming")
	}
	return filepath.Join(base, "Microsoft", "Windows", "Start Menu", "Programs", "Hyperclay Desktop Apps")
}

// WindowsAppDataDir is the folder an installed app keeps its icon, its window
// state and (for apps installed before W3 that already created WebView2 files
// there) its legacy WebView2 folder in, under the account's local AppData.
func WindowsAppDataDir(home, id string) string {
	return filepath.Join(windowsLocalAppData(home), "htmlclay-apps", id)
}

func windowsLocalAppData(home string) string {
	if v := os.Getenv("LOCALAPPDATA"); filepath.IsAbs(v) {
		return v
	}
	return filepath.Join(home, "AppData", "Local")
}

// WindowsWebViewSharedDir is the shared WebView2 user-data folder all post-W3
// installed apps share on Windows, each isolated in its own profile.
func WindowsWebViewSharedDir(home string) string {
	return filepath.Join(windowsLocalAppData(home), "htmlclay-apps", "webview")
}

// WindowsProfileName is the WebView2 profile name for install id ("app-<id>"),
// or empty when id is not a 16-hex install id.
func WindowsProfileName(id string) string {
	if !ValidID(id) {
		return ""
	}
	return "app-" + id
}

// WindowsHasLegacyWebViewData reports whether appDir already holds pre-W3
// per-app WebView2 storage (an EBWebView or Default subfolder). Keeping a
// pre-W3 app on its existing user-data folder preserves its localStorage,
// IndexedDB and DPAPI-encrypted cookies (whose os_crypt key lives in that
// folder's Local State).
func WindowsHasLegacyWebViewData(appDir string) bool {
	if appDir == "" {
		return false
	}
	for _, sub := range []string{"EBWebView", "Default"} {
		if info, err := os.Stat(filepath.Join(appDir, sub)); err == nil && info.IsDir() {
			return true
		}
	}
	return false
}

// WindowsWebViewTarget chooses the WebView2 user-data folder and profile name
// for app id on Windows. Pre-W3 apps with existing WebView2 data keep using
// their own folder (profile == "", legacy == true) so zero storage or cookies
// are lost; all other apps use WindowsWebViewSharedDir(home) with profile
// "app-<id>".
func WindowsWebViewTarget(home, id string) (dataDir, profile string, legacy bool) {
	if !ValidID(id) {
		return "", "", false
	}
	appDir := WindowsAppDataDir(home, id)
	if WindowsHasLegacyWebViewData(appDir) {
		return appDir, "", true
	}
	return WindowsWebViewSharedDir(home), WindowsProfileName(id), false
}

const windowsProfileRecordFile = "webview-profile.txt"

// ValidAppProfileDir reports whether candidate is a per-app profile directory
// belonging to app id inside sharedDir (either directly under sharedDir or
// under sharedDir/EBWebView), and never sharedDir itself, EBWebView, Default,
// Local State, or another app's profile.
func ValidAppProfileDir(sharedDir, id, candidate string) bool {
	if !ValidID(id) || !filepath.IsAbs(sharedDir) || !filepath.IsAbs(candidate) {
		return false
	}
	cleanShared := filepath.Clean(sharedDir)
	cleanCand := filepath.Clean(candidate)
	parent := filepath.Dir(cleanCand)
	ebRoot := filepath.Join(cleanShared, "EBWebView")
	if !strings.EqualFold(parent, cleanShared) && !strings.EqualFold(parent, ebRoot) {
		return false
	}
	base := strings.ToLower(filepath.Base(cleanCand))
	if got, ok := webViewProfileID(base); ok {
		return got == id
	}
	if rest, ok := strings.CutPrefix(base, "profile "); ok && len(rest) > 0 && len(rest) <= 6 {
		for i := 0; i < len(rest); i++ {
			if rest[i] < '0' || rest[i] > '9' {
				return false
			}
		}
		return true
	}
	return false
}

// WindowsRecordProfilePath records the on-disk profile path WebView2 reported
// for app id inside appDir, refusing any path outside sharedDir's profile slots.
func WindowsRecordProfilePath(appDir, sharedDir, id, profilePath string) error {
	if !ValidAppProfileDir(sharedDir, id, profilePath) {
		return fmt.Errorf("htmlfileapps: invalid WebView2 profile path %q for %s", profilePath, id)
	}
	if err := os.MkdirAll(appDir, 0o700); err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(appDir, windowsProfileRecordFile), []byte(filepath.Clean(profilePath)+"\n"), 0o600)
}

// WindowsRecordedProfilePath reads back the validated WebView2 profile folder
// recorded for app id, or empty when none is recorded or valid.
func WindowsRecordedProfilePath(home, id string) string {
	if !ValidID(id) {
		return ""
	}
	recFile := filepath.Join(WindowsAppDataDir(home, id), windowsProfileRecordFile)
	info, err := os.Lstat(recFile)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return ""
	}
	data, err := os.ReadFile(recFile)
	if err != nil {
		return ""
	}
	candidate := strings.TrimSpace(string(data))
	if !ValidAppProfileDir(WindowsWebViewSharedDir(home), id, candidate) {
		return ""
	}
	return filepath.Clean(candidate)
}

// webViewProfileID is the install id in a WebView2 profile folder's name:
// app-<id> as Hyperclay Desktop names the profile, or WV2Profile_app-<id> as WebView2
// names the folder on disk.
func webViewProfileID(name string) (string, bool) {
	name = strings.TrimPrefix(strings.ToLower(name), webViewProfilePrefix)
	id, ok := strings.CutPrefix(name, "app-")
	return id, ok && ValidID(id)
}

// webViewProfilePrefix starts the folder WebView2 keeps a named profile in.
const webViewProfilePrefix = "wv2profile_"

func windowsAppDataPaths(home, id string) []string {
	shared := WindowsWebViewSharedDir(home)
	profile := WindowsProfileName(id)
	candidates := []string{
		WindowsRecordedProfilePath(home, id),
		filepath.Join(shared, "EBWebView", "WV2Profile_"+profile),
		filepath.Join(shared, "EBWebView", profile),
		filepath.Join(shared, profile),
		WindowsAppDataDir(home, id),
	}
	var out []string
	for _, p := range candidates {
		if p == "" {
			continue
		}
		dup := false
		for _, seen := range out {
			if strings.EqualFold(seen, p) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, p)
		}
	}
	return out
}

// SweepWindowsWebViewProfiles removes leftover app-<id> and WV2Profile_app-<id> profile folders inside
// the shared WebView2 folder whose 16-hex install id is not in installed. It
// never touches an installed app's profile, Default, Local State, shared caches
// or legacy per-app folders, and does nothing when installed is nil.
func SweepWindowsWebViewProfiles(home string, installed map[string]bool) []string {
	if installed == nil {
		return nil
	}
	shared := WindowsWebViewSharedDir(home)
	var removed []string
	for _, root := range []string{filepath.Join(shared, "EBWebView"), shared} {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			id, ok := webViewProfileID(entry.Name())
			if !ok || installed[id] {
				continue
			}
			target := filepath.Join(root, entry.Name())
			if os.RemoveAll(target) == nil {
				removed = append(removed, target)
			}
		}
	}
	return removed
}

// WindowsIconPath is the .ico a shortcut and its window show.
func WindowsIconPath(home, id string) string {
	return filepath.Join(WindowsAppDataDir(home, id), "app.ico")
}

// windowsReservedNames are the device names Windows refuses as a file name,
// with or without an extension.
var windowsReservedNames = func() map[string]bool {
	m := map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true}
	for n := 1; n <= 9; n++ {
		m[fmt.Sprintf("COM%d", n)] = true
		m[fmt.Sprintf("LPT%d", n)] = true
	}
	return m
}()

// WindowsShortcutName turns a document title into a shortcut file name: no
// character Windows forbids in a name, no trailing dot or space, and a leading
// "_" for the device names it refuses ("CON", "LPT1").
func WindowsShortcutName(name string) string {
	clean := strings.Map(func(r rune) rune {
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			return ' '
		}
		return r
	}, SafeName(name, "App"))
	clean = strings.Join(strings.Fields(clean), " ")
	clean = strings.Trim(clean, ". ")
	if clean == "" {
		clean = "App"
	}
	if windowsReservedNames[strings.ToUpper(clean)] {
		clean = "_" + clean
	}
	return clean
}

var (
	lnkCLSID = [16]byte{0x01, 0x14, 0x02, 0x00, 0x00, 0x00, 0x00, 0x00, 0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}
	// appUserModelFMTID is FMTID_AppUserModel, {9F4C2855-9F79-4B39-A8D0-E1D42DE1D5F3}.
	appUserModelFMTID = [16]byte{0x55, 0x28, 0x4C, 0x9F, 0x79, 0x9F, 0x39, 0x4B, 0xA8, 0xD0, 0xE1, 0xD4, 0x2D, 0xE1, 0xD5, 0xF3}
	pngMagic          = []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}
)

const (
	lnkHeaderSize uint32 = 0x4C
	// lnkShowMinNoActive is SW_SHOWMINNOACTIVE. A shortcut launches
	// htmlclay.exe --app <id>, which gives up the console Explorer handed it;
	// with SW_SHOWNORMAL that console shows for a moment first. The app's own
	// window is spawned by the running Hyperclay Desktop and is unaffected.
	lnkShowMinNoActive uint32 = 7

	lnkFlagHasLinkTargetIDList uint32 = 0x00000001
	lnkFlagHasLinkInfo         uint32 = 0x00000002
	lnkFlagHasName             uint32 = 0x00000004
	lnkFlagHasRelativePath     uint32 = 0x00000008
	lnkFlagHasWorkingDir       uint32 = 0x00000010
	lnkFlagHasArguments        uint32 = 0x00000020
	lnkFlagHasIconLocation     uint32 = 0x00000040
	lnkFlagIsUnicode           uint32 = 0x00000080

	lnkPropStoreSig    uint32 = 0xA0000009
	lnk1SPSVersion     uint32 = 0x53505331
	lnkVT_LPWSTR       uint16 = 0x001F
	lnkPIDAppUserModel uint32 = 5
)

// LNKSpec describes a Windows Start Menu shortcut for an installed HTML file
// app: the program to run, the install id to hand it, and the identity and
// icon Windows shows.
type LNKSpec struct {
	Target       string
	Arguments    string
	WorkingDir   string
	Name         string
	IconLocation string
	AppUserModel string
	IDList       []byte
}

// BuildICO wraps a PNG image in a single-image PNG-compressed .ico file. The
// 256 by 256 PNG `PNGFromICNS(icns, "ic08")` gives is what Windows asks a
// shortcut's icon for.
func BuildICO(pngBytes []byte) ([]byte, error) {
	if len(pngBytes) < len(pngMagic) || !bytes.Equal(pngBytes[:len(pngMagic)], pngMagic) {
		return nil, errors.New("htmlfileapps: an icon needs a PNG image")
	}
	var buf bytes.Buffer
	buf.Grow(22 + len(pngBytes))
	// ICONDIR: reserved 0, type 1 (icon), one image.
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	// ICONDIRENTRY: 0 means 256 pixels, no palette, one plane, 32 bits a pixel.
	buf.Write([]byte{0, 0, 0, 0})
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(32))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(pngBytes)))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(22))
	buf.Write(pngBytes)
	return buf.Bytes(), nil
}

// BuildLNK encodes spec as a Shell Link (.lnk) file, the format Windows Explorer
// writes: a header, the target, the strings Explorer shows, and the property
// store that carries the AppUserModelID.
func BuildLNK(spec LNKSpec) ([]byte, error) {
	if strings.TrimSpace(spec.Target) == "" {
		return nil, errors.New("htmlfileapps: a shortcut needs a target")
	}
	flags := lnkFlagHasLinkInfo | lnkFlagIsUnicode
	if len(spec.IDList) > 0 && len(spec.IDList) <= 0xFFFF {
		flags |= lnkFlagHasLinkTargetIDList
	}
	if spec.Name != "" {
		flags |= lnkFlagHasName
	}
	if spec.WorkingDir != "" {
		flags |= lnkFlagHasWorkingDir
	}
	if spec.Arguments != "" {
		flags |= lnkFlagHasArguments
	}
	if spec.IconLocation != "" {
		flags |= lnkFlagHasIconLocation
	}

	var buf bytes.Buffer
	// ShellLinkHeader, 76 bytes.
	_ = binary.Write(&buf, binary.LittleEndian, lnkHeaderSize)
	buf.Write(lnkCLSID[:])
	_ = binary.Write(&buf, binary.LittleEndian, flags)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0x20)) // FILE_ATTRIBUTE_ARCHIVE
	buf.Write(make([]byte, 24))                               // creation, access and write times
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))    // FileSize
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))    // IconIndex
	_ = binary.Write(&buf, binary.LittleEndian, lnkShowMinNoActive)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0)) // HotKey
	buf.Write(make([]byte, 10))                            // Reserved1, Reserved2, Reserved3

	if flags&lnkFlagHasLinkTargetIDList != 0 {
		_ = binary.Write(&buf, binary.LittleEndian, uint16(len(spec.IDList)))
		buf.Write(spec.IDList)
	}
	writeLNKLinkInfo(&buf, spec.Target)

	// StringData, in the order the flags above name it.
	for _, s := range []string{spec.Name, spec.WorkingDir, spec.Arguments, spec.IconLocation} {
		if s != "" {
			writeLNKString(&buf, s)
		}
	}

	if spec.AppUserModel != "" {
		writeLNKAppUserModel(&buf, spec.AppUserModel)
	}
	// TerminalBlock: no more ExtraData.
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	return buf.Bytes(), nil
}

// writeLNKLinkInfo writes an extended LinkInfo for an absolute local path: a
// volume, the ANSI path Explorer needs on an old system, and the UTF-16 path.
func writeLNKLinkInfo(dst *bytes.Buffer, target string) {
	ansi := ansiFallback(target)
	wide := utf16LEZ(target)
	vol := make([]byte, 17)
	binary.LittleEndian.PutUint32(vol[0:4], 17) // VolumeIDSize
	binary.LittleEndian.PutUint32(vol[4:8], 3)  // DRIVE_FIXED
	binary.LittleEndian.PutUint32(vol[8:12], 0) // DriveSerialNumber
	binary.LittleEndian.PutUint32(vol[12:16], 16)
	vol[16] = 0 // empty volume label

	const headerSize uint32 = 0x24
	volOff := headerSize
	ansiOff := volOff + uint32(len(vol))
	suffixOff := ansiOff + uint32(len(ansi))
	wideOff := suffixOff + 1
	wideSuffixOff := wideOff + uint32(len(wide))
	total := wideSuffixOff + 2

	_ = binary.Write(dst, binary.LittleEndian, total)
	_ = binary.Write(dst, binary.LittleEndian, headerSize)
	_ = binary.Write(dst, binary.LittleEndian, uint32(1)) // VolumeIDAndLocalBasePath
	_ = binary.Write(dst, binary.LittleEndian, volOff)
	_ = binary.Write(dst, binary.LittleEndian, ansiOff)
	_ = binary.Write(dst, binary.LittleEndian, uint32(0)) // CommonNetworkRelativeLinkOffset
	_ = binary.Write(dst, binary.LittleEndian, suffixOff)
	_ = binary.Write(dst, binary.LittleEndian, wideOff)
	_ = binary.Write(dst, binary.LittleEndian, wideSuffixOff)
	dst.Write(vol)
	dst.Write(ansi)
	dst.WriteByte(0) // empty common path suffix
	dst.Write(wide)
	dst.Write([]byte{0, 0}) // and its UTF-16 form
}

func writeLNKString(dst *bytes.Buffer, s string) {
	units := utf16.Encode([]rune(s))
	_ = binary.Write(dst, binary.LittleEndian, uint16(len(units)))
	for _, u := range units {
		_ = binary.Write(dst, binary.LittleEndian, u)
	}
}

// writeLNKAppUserModel writes the PropertyStoreDataBlock that sets
// PKEY_AppUserModel_ID: the identity Windows gives the shortcut's processes,
// its taskbar button and its toasts.
func writeLNKAppUserModel(dst *bytes.Buffer, aumid string) {
	raw := utf16LEZ(aumid)
	pad := (4 - len(raw)%4) % 4
	bodyLen := 2 + 2 + 4 + len(raw) + pad    // type, padding, character count, string, padding
	valueSize := uint32(4 + 4 + 1 + bodyLen) // itself, the property id, the reserved byte, the value
	storageSize := uint32(4 + 4 + 16 + int(valueSize) + 4)
	blockSize := uint32(4 + 4 + int(storageSize) + 4)

	_ = binary.Write(dst, binary.LittleEndian, blockSize)
	_ = binary.Write(dst, binary.LittleEndian, lnkPropStoreSig)
	_ = binary.Write(dst, binary.LittleEndian, storageSize)
	_ = binary.Write(dst, binary.LittleEndian, lnk1SPSVersion)
	dst.Write(appUserModelFMTID[:])
	_ = binary.Write(dst, binary.LittleEndian, valueSize)
	_ = binary.Write(dst, binary.LittleEndian, lnkPIDAppUserModel)
	dst.WriteByte(0) // Reserved
	_ = binary.Write(dst, binary.LittleEndian, lnkVT_LPWSTR)
	_ = binary.Write(dst, binary.LittleEndian, uint16(0))
	_ = binary.Write(dst, binary.LittleEndian, uint32(len(raw)/2))
	dst.Write(raw)
	dst.Write(make([]byte, pad))
	_ = binary.Write(dst, binary.LittleEndian, uint32(0)) // no more properties
	_ = binary.Write(dst, binary.LittleEndian, uint32(0)) // no more stores
}

// ansiFallback is s as the single-byte path an old Windows reads: every
// character it cannot spell becomes "?".
func ansiFallback(s string) []byte {
	out := make([]byte, 0, len(s)+1)
	for _, r := range s {
		if r >= 0x20 && r <= 0x7E {
			out = append(out, byte(r))
		} else {
			out = append(out, '?')
		}
	}
	return append(out, 0)
}

// utf16LEZ is s as little-endian UTF-16 with its terminating NUL.
func utf16LEZ(s string) []byte {
	units := append(utf16.Encode([]rune(s)), 0)
	out := make([]byte, len(units)*2)
	for i, u := range units {
		binary.LittleEndian.PutUint16(out[i*2:], u)
	}
	return out
}

// ParseLNK reads back what BuildLNK wrote, and what Explorer writes too.
func ParseLNK(data []byte) (LNKSpec, error) {
	if len(data) < 76 || binary.LittleEndian.Uint32(data[0:4]) != lnkHeaderSize || !bytes.Equal(data[4:20], lnkCLSID[:]) {
		return LNKSpec{}, errors.New("htmlfileapps: not a Shell Link")
	}
	flags := binary.LittleEndian.Uint32(data[20:24])
	pos := 76
	var spec LNKSpec
	if flags&lnkFlagHasLinkTargetIDList != 0 {
		if pos+2 > len(data) {
			return LNKSpec{}, errors.New("htmlfileapps: truncated link target")
		}
		idLen := int(binary.LittleEndian.Uint16(data[pos : pos+2]))
		if pos+2+idLen > len(data) {
			return LNKSpec{}, errors.New("htmlfileapps: truncated link target")
		}
		spec.IDList = append([]byte(nil), data[pos+2:pos+2+idLen]...)
		pos += 2 + idLen
	}
	if flags&lnkFlagHasLinkInfo != 0 {
		if pos+4 > len(data) {
			return LNKSpec{}, errors.New("htmlfileapps: truncated LinkInfo")
		}
		liSize := int(binary.LittleEndian.Uint32(data[pos : pos+4]))
		if liSize < 28 || pos+liSize > len(data) {
			return LNKSpec{}, errors.New("htmlfileapps: bad LinkInfo size")
		}
		li := data[pos : pos+liSize]
		header := binary.LittleEndian.Uint32(li[4:8])
		if binary.LittleEndian.Uint32(li[8:12])&1 != 0 {
			if header >= 0x24 && len(li) >= 32 {
				if off := int(binary.LittleEndian.Uint32(li[28:32])); off > 0 && off < len(li) {
					spec.Target = readUTF16LEZ(li[off:])
				}
			}
			if spec.Target == "" {
				if off := int(binary.LittleEndian.Uint32(li[16:20])); off > 0 && off < len(li) {
					spec.Target = readCString(li[off:])
				}
			}
		}
		pos += liSize
	}
	unicode := flags&lnkFlagIsUnicode != 0
	readString := func() (string, error) {
		if pos+2 > len(data) {
			return "", errors.New("htmlfileapps: truncated string data")
		}
		n := int(binary.LittleEndian.Uint16(data[pos : pos+2]))
		pos += 2
		if unicode {
			if pos+n*2 > len(data) {
				return "", errors.New("htmlfileapps: truncated UTF-16 string")
			}
			units := make([]uint16, n)
			for i := range units {
				units[i] = binary.LittleEndian.Uint16(data[pos+i*2:])
			}
			pos += n * 2
			return string(utf16.Decode(units)), nil
		}
		if pos+n > len(data) {
			return "", errors.New("htmlfileapps: truncated ANSI string")
		}
		s := string(data[pos : pos+n])
		pos += n
		return s, nil
	}
	for _, f := range []struct {
		flag uint32
		at   *string
	}{
		{lnkFlagHasName, &spec.Name},
		{lnkFlagHasRelativePath, nil},
		{lnkFlagHasWorkingDir, &spec.WorkingDir},
		{lnkFlagHasArguments, &spec.Arguments},
		{lnkFlagHasIconLocation, &spec.IconLocation},
	} {
		if flags&f.flag == 0 {
			continue
		}
		s, err := readString()
		if err != nil {
			return LNKSpec{}, err
		}
		if f.at != nil {
			*f.at = s
		}
	}
	for pos+4 <= len(data) {
		size := int(binary.LittleEndian.Uint32(data[pos : pos+4]))
		if size < 4 || pos+size > len(data) {
			break
		}
		if size >= 8 && binary.LittleEndian.Uint32(data[pos+4:pos+8]) == lnkPropStoreSig {
			if aumid := appUserModelOf(data[pos+8 : pos+size]); aumid != "" {
				spec.AppUserModel = aumid
			}
		}
		pos += size
	}
	return spec, nil
}

// appUserModelOf reads PKEY_AppUserModel_ID out of a PropertyStoreDataBlock.
func appUserModelOf(b []byte) string {
	for pos := 0; pos+4 <= len(b); {
		storage := int(binary.LittleEndian.Uint32(b[pos : pos+4]))
		if storage < 24 || pos+storage > len(b) {
			break
		}
		store := b[pos : pos+storage]
		if binary.LittleEndian.Uint32(store[4:8]) == lnk1SPSVersion && bytes.Equal(store[8:24], appUserModelFMTID[:]) {
			for p := 24; p+4 <= len(store); {
				size := int(binary.LittleEndian.Uint32(store[p : p+4]))
				if size < 17 || p+size > len(store) {
					break
				}
				id := binary.LittleEndian.Uint32(store[p+4 : p+8])
				kind := binary.LittleEndian.Uint16(store[p+9 : p+11])
				if id == lnkPIDAppUserModel && kind == lnkVT_LPWSTR {
					chars := int(binary.LittleEndian.Uint32(store[p+13 : p+17]))
					if p+17+chars*2 <= p+size {
						return strings.TrimRight(readUTF16LE(store[p+17:p+17+chars*2]), "\x00")
					}
				}
				p += size
			}
		}
		pos += storage
	}
	return ""
}

func readUTF16LE(b []byte) string {
	units := make([]uint16, len(b)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(b[i*2:])
	}
	return string(utf16.Decode(units))
}

func readUTF16LEZ(b []byte) string {
	var units []uint16
	for i := 0; i+1 < len(b); i += 2 {
		u := binary.LittleEndian.Uint16(b[i:])
		if u == 0 {
			break
		}
		units = append(units, u)
	}
	return string(utf16.Decode(units))
}

func readCString(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		return string(b[:i])
	}
	return string(b)
}

// LNKInstallID is the install id a shortcut carries: its AppUserModelID, or the
// `--app <id>` it runs with. It answers "" for a shortcut Hyperclay Desktop did not
// write.
func LNKInstallID(data []byte) string {
	spec, err := ParseLNK(data)
	if err != nil {
		return ""
	}
	if id, ok := strings.CutPrefix(spec.AppUserModel, WindowsAppIDPrefix); ok && ValidID(id) {
		return id
	}
	fields := strings.Fields(spec.Arguments)
	for i := 0; i+1 < len(fields); i++ {
		if fields[i] == "--app" {
			if id := strings.Trim(fields[i+1], `"`); ValidID(id) {
				return id
			}
			return ""
		}
	}
	return ""
}

// lnkInstallID reads the install id out of the shortcut at path, refusing
// anything that is not a small plain file.
func init() {
	lnkInstallID = func(path string) string { return LNKInstallID(readLNK(path)) }
}

func readLNK(path string) []byte {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return data
}

// RepairLNK points the shortcut at path, app id's own, at spec.Target when it
// runs another program or passes other arguments, by writing spec over it. It rewrites that file and
// nothing more: the icon and the app's data stay as they are.
func RepairLNK(path string, spec LNKSpec, id string) (bool, error) {
	data := readLNK(path)
	if LNKInstallID(data) != id {
		return false, fmt.Errorf("htmlfileapps: %s is not the shortcut of %s", path, id)
	}
	if old, err := ParseLNK(data); err == nil && sameShortcut(old, spec) {
		return false, nil
	}
	fresh, err := BuildLNK(spec)
	if err != nil {
		return false, err
	}
	return true, writeFileAtomic(path, fresh, 0o644)
}

// sameShortcut reports whether a shortcut already starts what spec starts: the
// same program in any letter case, with the same arguments and app id. Its icon
// and working folder stay as they are.
func sameShortcut(old, spec LNKSpec) bool {
	return strings.EqualFold(old.Target, spec.Target) && old.Arguments == spec.Arguments && old.AppUserModel == spec.AppUserModel
}
