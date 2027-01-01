package platform

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// MarkDigest names the download mark the operating system put on path, or is
// empty when path carries none: macOS's com.apple.quarantine when its flags say
// downloaded, Windows' Zone.Identifier with an internet zone, and on Linux the
// user.xdg.origin.url attribute with an internet origin or, while Hyperclay Desktop
// notes the Downloads folder, the file's first sight there. A save that keeps
// the mark (KeepDownloadMark) keeps the digest, and so does an edit in place; a
// fresh download gets a new one. It never reads the modification time.
func MarkDigest(path string) (string, error) {
	return markDigest(path)
}

// FileDownloadMark reports whether path itself carries an operating-system
// download attribute (macOS quarantine with the download bit, Windows
// Zone.Identifier for the internet, or Linux user.xdg.origin.url with an
// internet origin), without consulting the Linux Downloads-folder first-sight
// table. Used for files Hyperclay Desktop itself created, which are not downloads even
// when saved inside ~/Downloads on Linux.
func FileDownloadMark(path string) bool {
	mark, err := fileMarkDigest(path)
	return err == nil && mark != ""
}

// LocalSaveMark reports whether path carries a mark that says a program on
// this computer saved it: on the Mac, a quarantine record whose flags lack the
// download bit 0x0001, which Preview and other sandboxed apps put on their own
// saves. Hyperclay Desktop 2.0 counted any quarantine record as a download when it
// first saw a file, and this mark overrules that first sight. It is false on
// other systems.
func LocalSaveMark(path string) bool {
	return localSaveMark(path)
}

func digest(kind, value string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + value))
	return hex.EncodeToString(sum[:16])
}

// quarantineDigest reads a com.apple.quarantine value, flags;time;agent;id.
// Only flags with the download bit 0x0001 count: a sandboxed app such as
// Preview marks its own saves 0082. The flags stay out of the digest because
// macOS adds to them later.
func quarantineDigest(value string) string {
	if quarantineLocalSave(value) {
		return ""
	}
	_, rest, _ := strings.Cut(strings.TrimSpace(value), ";")
	return digest("quarantine", rest)
}

// quarantineLocalSave reports whether a com.apple.quarantine value's flags lack
// the download bit. Flags that do not parse count as a download, so a damaged
// mark never makes a download look made here.
func quarantineLocalSave(value string) bool {
	flags, _, _ := strings.Cut(strings.TrimSpace(value), ";")
	n, err := strconv.ParseUint(flags, 16, 32)
	return err == nil && n&0x0001 == 0
}

// zoneDigest reads a Zone.Identifier stream. Zone 3 is the internet and 4
// restricted sites; 0 to 2 are this machine, the local intranet and trusted
// sites. A ZoneId that does not parse counts, as Downloaded reads it.
func zoneDigest(stream string) string {
	zone := -1
	var lines []string
	scanner := bufio.NewScanner(strings.NewReader(stream))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		lines = append(lines, line)
		if value, ok := strings.CutPrefix(line, "ZoneId="); ok && zone < 0 {
			z, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil {
				z = 3
			}
			zone = z
		}
	}
	if zone < 3 {
		return ""
	}
	return digest("zone", strings.Join(lines, "\n"))
}

// seenDigest is the mark of a file's first sight in the Downloads folder on
// Linux: its device and inode, and when it was seen.
func seenDigest(dev, ino uint64, at time.Time) string {
	return digest("seen", fmt.Sprintf("%d:%d:%d", dev, ino, at.UnixNano()))
}

// originDigest reads the origin a Linux browser recorded when it saved a file.
func originDigest(origin string) string {
	if !internetOrigin(origin) {
		return ""
	}
	return digest("origin", strings.TrimSpace(origin))
}

// internetOrigin reports whether a recorded origin is on the internet: a file
// copied from another folder on this machine or from a page served here
// carries an origin too, and nobody downloaded it.
func internetOrigin(mark string) bool {
	u, err := url.Parse(strings.TrimSpace(mark))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsPrivate()) {
		return false
	}
	return true
}

// DownloadsDir is the Linux Downloads folder: XDG_DOWNLOAD_DIR from the
// environment or from user-dirs.dirs in the config folder, else ~/Downloads.
func DownloadsDir(home string) string {
	if dir := os.Getenv("XDG_DOWNLOAD_DIR"); downloadsFolder(home, dir) {
		return filepath.Clean(dir)
	}
	config := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(config) {
		config = filepath.Join(home, ".config")
	}
	data, _ := os.ReadFile(filepath.Join(config, "user-dirs.dirs"))
	return downloadsDirIn(home, string(data))
}

// downloadsDirIn reads XDG_DOWNLOAD_DIR from a user-dirs.dirs file, whose
// values are an absolute path or one starting $HOME/.
func downloadsDirIn(home, userDirs string) string {
	scanner := bufio.NewScanner(strings.NewReader(userDirs))
	for scanner.Scan() {
		value, ok := strings.CutPrefix(strings.TrimSpace(scanner.Text()), "XDG_DOWNLOAD_DIR=")
		if !ok {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"`)
		if rest, ok := strings.CutPrefix(value, "$HOME"); ok && (rest == "" || strings.HasPrefix(rest, "/")) {
			value = home + rest
		}
		if downloadsFolder(home, value) {
			return filepath.Clean(value)
		}
	}
	return filepath.Join(home, "Downloads")
}

// downloadsFolder reports whether dir can be the Downloads folder. When
// ~/Downloads is deleted, xdg-user-dirs-update points XDG_DOWNLOAD_DIR at the
// home folder, and every HTML file there would count as a download.
func downloadsFolder(home, dir string) bool {
	dir = filepath.Clean(dir)
	return filepath.IsAbs(dir) && dir != filepath.Clean(home) && dir != string(filepath.Separator)
}
