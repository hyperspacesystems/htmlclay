package platform

import (
	"testing"
	"time"
)

// Each digest recipe gives the value an app record stored, so an app stays
// the same download after an update. The expected values were worked out
// outside this code: the first 32 hex characters of SHA-256 over the kind, a
// zero byte and the value. Bug that fails it: any change to a recipe, such as
// digesting the quarantine flags, which would make every app from elsewhere
// look like a fresh download and ask again.
func TestMarkDigestRecipesAreStable(t *testing.T) {
	for name, c := range map[string]struct{ got, want string }{
		"quarantine": {quarantineDigest("0081;6720a3b1;Safari;4E1B5C2A-0000-0000-0000-000000000001"), "4a85d1e924e2cf0a350e1268bba3c705"},
		"zone":       {zoneDigest("[ZoneTransfer]\r\nZoneId=3\r\nReferrerUrl=https://example.com/\r\nHostUrl=https://example.com/app.html\r\n"), "3a0519fe5759021b98e4236e60a2dc9d"},
		"origin":     {originDigest("https://example.com/app.html"), "09a0a2bb70dce6f102c30b3acf376ede"},
		"seen":       {seenDigest(16777234, 4242, time.Unix(1764700000, 5)), "efda6786763741d4a6f668aaad544f64"},
	} {
		if c.got != c.want {
			t.Errorf("%s digest = %q, want %q", name, c.got, c.want)
		}
	}
}

// The Mac counts a quarantine record only when its flags carry the download
// bit: browsers and AirDrop write 0081, 0083, 0281, while Preview and other
// sandboxed apps mark their own saves 0082. The digest leaves the flags out,
// since macOS adds to them later, and a fresh download (new time and id) gets a
// new digest. Bugs that fail it: counting any quarantine record, as Downloaded
// did, or hashing the flags.
func TestMarkDigestQuarantineFlags(t *testing.T) {
	downloaded := "0081;6720a3b1;Safari;4E1B5C2A-0000-0000-0000-000000000001"
	for _, value := range []string{downloaded, "0083;6720a3b1;Chrome;", "0281;6720a3b1;AirDrop;", "zz;6720a3b1;Odd;"} {
		if quarantineDigest(value) == "" {
			t.Errorf("quarantine %q must count as a download", value)
		}
	}
	for _, value := range []string{"0082;6720a3b1;Preview;", "0002;6720a3b1;TextEdit;"} {
		if got := quarantineDigest(value); got != "" {
			t.Errorf("a sandboxed app's own save %q counts as a download: %q", value, got)
		}
	}
	if quarantineDigest("00c1;6720a3b1;Safari;4E1B5C2A-0000-0000-0000-000000000001") != quarantineDigest(downloaded) {
		t.Error("the flags macOS adds after a download changed the digest")
	}
	if quarantineDigest("0081;6720ffff;Safari;4E1B5C2A-0000-0000-0000-000000000002") == quarantineDigest(downloaded) {
		t.Error("a fresh download kept the old digest")
	}
}

// Windows counts a Zone.Identifier stream from the internet (3) or restricted
// sites (4), not this machine, the intranet or trusted sites, and reads the
// stream the same whatever its line endings. Bugs that fail it: counting every
// stream, or hashing the raw bytes so a CRLF rewrite looks like a new download.
func TestMarkDigestZoneIdentifier(t *testing.T) {
	internet := "[ZoneTransfer]\r\nZoneId=3\r\nReferrerUrl=https://example.com/\r\nHostUrl=https://example.com/app.html\r\n"
	if zoneDigest(internet) == "" || zoneDigest("[ZoneTransfer]\nZoneId=4\n") == "" || zoneDigest("[ZoneTransfer]\nZoneId=x\n") == "" {
		t.Fatal("an internet, restricted or unreadable zone must count")
	}
	for _, stream := range []string{"[ZoneTransfer]\r\nZoneId=2\r\n", "[ZoneTransfer]\r\nZoneId=0\r\n", "[ZoneTransfer]\r\n", ""} {
		if got := zoneDigest(stream); got != "" {
			t.Errorf("zone stream %q counts as a download: %q", stream, got)
		}
	}
	if zoneDigest(internet) != zoneDigest("[ZoneTransfer]\nZoneId=3\nReferrerUrl=https://example.com/\nHostUrl=https://example.com/app.html\n") {
		t.Error("line endings changed the digest")
	}
}

// Linux counts a recorded origin on the internet, never one on this machine.
// Bug that fails it: digesting any recorded origin.
func TestMarkDigestLinuxOrigin(t *testing.T) {
	if originDigest("https://example.com/app.html") == "" {
		t.Fatal("an internet origin must count")
	}
	for _, origin := range []string{"", "file:///home/sam/app.html", "http://htmlclay1.localhost:1212/app.html", "http://192.168.1.4/app.html"} {
		if got := originDigest(origin); got != "" {
			t.Errorf("origin %q counts as a download: %q", origin, got)
		}
	}
}
